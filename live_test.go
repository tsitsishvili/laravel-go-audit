package audit_test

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
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

func TestALiveClusterRunsSetupWriteAndHealth(t *testing.T) {
	node := os.Getenv("ELASTICSEARCH_TEST_URL")
	if node == "" {
		t.Skip("set ELASTICSEARCH_TEST_URL to run against a real cluster")
	}
	prefix := fmt.Sprintf("lga_test_%d", time.Now().UnixNano())
	env := config.NewEnv(map[string]string{
		"APP_ENV":                    string(config.Testing),
		"APP_KEY":                    crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER":             "memory",
		"FEATURE_STORE":              "memory",
		"ELASTICSEARCH_URL":          node,
		"ELASTIC_AUDIT_INDEX_PREFIX": prefix,
		"ELASTIC_AUDIT_REPLICAS":     "0",
	})
	client := laraveltest.New(t, laravel.Options{
		Config:   config.FromEnv(env),
		Env:      env,
		Packages: []laravel.Package{elastic.New(), audit.New(activityLog)},
	})
	ctx := client.Context()
	send := func(method, path string) (int, map[string]any) {
		t.Helper()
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
	alias, index := prefix+"_activity_logs", prefix+"_activity_logs-000001"
	// Deferred, not t.Cleanup: the application's context ends with the test.
	// It removes only what this test created, under its own prefix.
	defer func() {
		for _, path := range []string{"/" + index, "/_index_template/" + alias + "_template", "/_ilm/policy/" + prefix + "_elastic_audit_policy"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, path, nil)
			if err != nil {
				continue
			}
			if res, err := elastic.From(ctx).Client().Perform(req); err == nil {
				_ = res.Body.Close()
			}
		}
	}()

	client.Command("elastic-audit:setup").AssertSuccessful()
	client.Command("elastic-audit:setup").AssertSuccessful()

	if err := audit.From(ctx).Write(ctx, "activity_logs", map[string]any{"action": "order.created", "success": true}); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, "/"+alias+"/_refresh")
	status, found := send(http.MethodGet, "/"+alias+"/_search?q=action:order.created")
	hits, _ := at(found, "hits", "hits").([]any)
	if status != http.StatusOK || len(hits) != 1 {
		t.Fatalf("search through %s: status %d, %d hits, want 200 and 1: %v", alias, status, len(hits), found)
	}
	if got := at(hits[0], "_index"); got != index {
		t.Errorf("the document is in %v, want %s", got, index)
	}
	if got := at(hits[0], "_source", "service", "environment"); got != "testing" {
		t.Errorf("service.environment = %v, want testing", got)
	}

	unmapped := audit.IndexDocument{Log: "activity_logs", ID: "unmapped", Document: json.RawMessage(`{"not_in_the_mapping":1}`)}
	if err := unmapped.Handle(ctx); err == nil || !strings.Contains(err.Error(), "strict") {
		t.Errorf("a document with an unmapped field: got %v, want the strict mapping to refuse it", err)
	}

	// A second application on the same prefix with a shorter retention must
	// not change the policy that the first one installed.
	shorter := config.NewEnv(map[string]string{
		"APP_ENV":                              string(config.Testing),
		"APP_KEY":                              crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER":                       "memory",
		"FEATURE_STORE":                        "memory",
		"ELASTICSEARCH_URL":                    node,
		"ELASTIC_AUDIT_INDEX_PREFIX":           prefix,
		"ELASTIC_AUDIT_REPLICAS":               "0",
		"ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER": "30d",
	})
	other := laraveltest.New(t, laravel.Options{
		Config:   config.FromEnv(shorter),
		Env:      shorter,
		Packages: []laravel.Package{elastic.New(), audit.New(activityLog)},
	})
	refusal := other.Command("elastic-audit:setup")
	refusal.AssertFailed()
	refusal.AssertErrorOutputContains("360d")
	_, policy := send(http.MethodGet, "/_ilm/policy/"+prefix+"_elastic_audit_policy")
	if got := at(policy, prefix+"_elastic_audit_policy", "policy", "phases", "delete", "min_age"); got != "360d" {
		t.Errorf("the policy deletes after %v, want the first application's 360d untouched", got)
	}

	if problems := audit.From(ctx).Health(ctx); len(problems) != 0 {
		t.Errorf("health problems = %q, want none", problems)
	}
	client.Command("elastic-audit:health").AssertSuccessful()
}
