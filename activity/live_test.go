package activity_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/laraveltest"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/activity"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// live builds an application on the real cluster in ELASTICSEARCH_TEST_URL.
func live(t *testing.T, settings map[string]string) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{
		"APP_ENV":           string(config.Testing),
		"APP_KEY":           crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER":    "memory",
		"FEATURE_STORE":     "memory",
		"ELASTICSEARCH_URL": os.Getenv("ELASTICSEARCH_TEST_URL"),
	}
	for name, value := range settings {
		vars[name] = value
	}
	env := config.NewEnv(vars)

	return laraveltest.New(t, laravel.Options{
		Config:   config.FromEnv(env),
		Env:      env,
		Packages: []laravel.Package{elastic.New(), audit.New(activity.Install())},
	})
}

func send(t *testing.T, client *laraveltest.Client, method, path string) (int, map[string]any) {
	t.Helper()
	ctx := client.Context()
	req, err := http.NewRequestWithContext(ctx, method, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := elastic.From(ctx).Client().Perform(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)

	return res.StatusCode, body
}

func TestALiveClusterStoresARecord(t *testing.T) {
	if os.Getenv("ELASTICSEARCH_TEST_URL") == "" {
		t.Skip("set ELASTICSEARCH_TEST_URL to run against a real cluster")
	}
	prefix := fmt.Sprintf("lga_test_%d", time.Now().UnixNano())
	client := live(t, map[string]string{"ELASTIC_AUDIT_INDEX_PREFIX": prefix, "ELASTIC_AUDIT_REPLICAS": "0"})
	alias := prefix + "_activity_logs"
	// It removes only what this test created, under its own prefix.
	defer func() {
		for _, path := range []string{"/" + alias + "-000001", "/_index_template/" + alias + "_template", "/_ilm/policy/" + prefix + "_elastic_audit_policy"} {
			send(t, client, http.MethodDelete, path)
		}
	}()
	client.Command("elastic-audit:setup").AssertSuccessful()

	activity.Record(client.Context(), activity.Event{
		Action:   "order.status_updated",
		Actor:    activity.Actor{Type: "user", ID: "42"},
		Entity:   activity.Entity{Type: "order", ID: "1001"},
		Changes:  map[string]activity.Change{"status": {Old: "new", New: "paid"}, "password": {Old: "a", New: "b"}},
		Metadata: map[string]any{"source": "checkout"},
	})

	send(t, client, http.MethodPost, "/"+alias+"/_refresh")
	status, found := send(t, client, http.MethodGet, "/"+alias+"/_search?q=action:order.status_updated%20AND%20actor.id:42%20AND%20entity.type:order")
	hits, _ := at(found, "hits", "hits").([]any)
	if status != http.StatusOK || len(hits) != 1 {
		t.Fatalf("search through %s: status %d and %d hits, want 200 and 1: %v", alias, status, len(hits), found)
	}
	source := at(hits[0], "_source")
	if at(source, "changes", "status", "new") != "paid" || at(source, "changes", "password", "new") != "[REDACTED]" || at(source, "retention_days") != 360.0 {
		t.Errorf("stored record = %v", source)
	}
	if problems := audit.From(client.Context()).Health(client.Context()); len(problems) != 0 {
		t.Errorf("health problems = %q, want none", problems)
	}
}

// TestWritesBesideALaravelApplication is for checking by hand that a Laravel
// application with elastic-audit shows what this package writes. It uses the
// ELASTIC_AUDIT_* variables of the process as its settings and removes
// nothing. ELASTIC_AUDIT_TEST_BESIDE is "written" when setup must succeed, and
// "refused" when it must refuse to overwrite what the Laravel side installed.
func TestWritesBesideALaravelApplication(t *testing.T) {
	mode := os.Getenv("ELASTIC_AUDIT_TEST_BESIDE")
	if mode == "" || os.Getenv("ELASTICSEARCH_TEST_URL") == "" {
		t.Skip("set ELASTIC_AUDIT_TEST_BESIDE and ELASTICSEARCH_TEST_URL to write beside a Laravel application")
	}
	settings := map[string]string{}
	for _, pair := range os.Environ() {
		if name, value, _ := strings.Cut(pair, "="); strings.HasPrefix(name, "ELASTIC_AUDIT_") && name != "ELASTIC_AUDIT_TEST_BESIDE" {
			settings[name] = value
		}
	}
	client := live(t, settings)

	setup := client.Command("elastic-audit:setup")
	if mode == "refused" {
		setup.AssertFailed()

		return
	}
	setup.AssertSuccessful()
	for _, status := range []string{"paid", "shipped"} {
		activity.Record(client.Context(), activity.Event{
			Action:   "order.status_updated",
			Actor:    activity.Actor{Type: "user", ID: "42"},
			Entity:   activity.Entity{Type: "order", ID: "go-1001"},
			Changes:  map[string]activity.Change{"status": {Old: "new", New: status}, "password": {Old: "a", New: "b"}},
			Metadata: map[string]any{"written_by": "laravel-go-audit"},
		})
	}
	if problems := audit.From(client.Context()).Health(client.Context()); len(problems) != 0 {
		t.Errorf("health problems = %q, want none", problems)
	}
}
