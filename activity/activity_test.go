package activity_test

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elastic/elastic-transport-go/v8/elastictransport"
	"github.com/elastic/go-elasticsearch/v9"
	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/event"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/activity"
	"github.com/tsitsishvili/laravel-go-audit/redact"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// node is a stubbed Elasticsearch that accepts every write and has nothing
// to read. The tests run on the sync queue, so a record reaches it at once.
type node struct {
	mu       sync.Mutex
	requests [][3]string
}

func (n *node) RoundTrip(req *http.Request) (*http.Response, error) {
	body := ""
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		body = string(raw)
	}
	n.mu.Lock()
	n.requests = append(n.requests, [3]string{req.Method, req.URL.Path, body})
	n.mu.Unlock()

	status := http.StatusCreated
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		status = http.StatusNotFound
	}

	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Elastic-Product": {"Elasticsearch"}},
		Body:       io.NopCloser(strings.NewReader("{}")),
		Request:    req,
	}, nil
}

// bodies returns the decoded body of every request whose path holds part.
func (n *node) bodies(t *testing.T, part string) []map[string]any {
	t.Helper()
	n.mu.Lock()
	defer n.mu.Unlock()
	var found []map[string]any
	for _, req := range n.requests {
		if req[0] != http.MethodPut || !strings.Contains(req[1], part) {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(req[2]), &body); err != nil {
			t.Fatalf("the body of %s %s is not JSON: %v", req[0], req[1], err)
		}
		found = append(found, body)
	}

	return found
}

func (n *node) records(t *testing.T) []map[string]any {
	return n.bodies(t, "/app_logs_activity_logs_write/_create/")
}

// only returns the one record written.
func (n *node) only(t *testing.T) map[string]any {
	t.Helper()
	records := n.records(t)
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}

	return records[0]
}

func at(doc any, keys ...string) any {
	for _, key := range keys {
		object, ok := doc.(map[string]any)
		if !ok {
			return nil
		}
		doc = object[key]
	}

	return doc
}

func options(n *node, env map[string]string, install ...activity.Option) laravel.Options {
	vars := map[string]string{
		"APP_ENV":        string(config.Testing),
		"APP_KEY":        crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER": "memory",
		"FEATURE_STORE":  "memory",
		"DATABASE_URL":   "sqlite::memory:",
		// With a database the default connection is the database queue.
		"QUEUE_CONNECTION": "sync",
	}
	maps.Copy(vars, env)
	environment := config.NewEnv(vars)

	return laravel.Options{
		Config:  config.FromEnv(environment),
		Env:     environment,
		Drivers: []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{
			elastic.New(func(cfg *elastic.Config) {
				cfg.Options = append(cfg.Options, elasticsearch.WithTransportOptions(elastictransport.WithTransport(n)))
			}),
			audit.New(activity.Install(install...)),
		},
	}
}

func newApp(t *testing.T, n *node, env map[string]string, install ...activity.Option) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, options(n, env, install...))
}

func TestARecordHasEveryField(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	activity.Record(client.Context(), activity.Event{
		Action:   "order.status_updated",
		Actor:    activity.Actor{Type: "admin", ID: "7"},
		Entity:   activity.Entity{Type: "order", ID: "1001"},
		Changes:  map[string]activity.Change{"status": {Old: "new", New: "paid"}},
		Metadata: map[string]any{"source": "checkout"},
	})

	doc := n.only(t)
	for _, check := range []struct {
		want any
		keys []string
	}{
		{"order.status_updated", []string{"action"}},
		{"admin", []string{"actor", "type"}},
		{"7", []string{"actor", "id"}},
		{"order", []string{"entity", "type"}},
		{"1001", []string{"entity", "id"}},
		{"new", []string{"changes", "status", "old"}},
		{"paid", []string{"changes", "status", "new"}},
		{"checkout", []string{"metadata", "source"}},
		{true, []string{"success"}},
		{360.0, []string{"retention_days"}},
		{4.0, []string{"schema_version"}},
		{"testing", []string{"service", "environment"}},
	} {
		if got := at(doc, check.keys...); got != check.want {
			t.Errorf("record %v = %v, want %v", check.keys, got, check.want)
		}
	}
	if _, has := doc["error"]; has {
		t.Errorf("a successful record has an error: %v", doc["error"])
	}
}

func TestWithoutAnActorTheRecordIsTheSystems(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	activity.Record(client.Context(), activity.Event{Action: "report.generated"})

	doc := n.only(t)
	if got := at(doc, "actor"); !reflect.DeepEqual(got, map[string]any{"type": "system"}) {
		t.Errorf("actor = %v, want only the type system", got)
	}
	if got := at(doc, "changes"); !reflect.DeepEqual(got, map[string]any{}) {
		t.Errorf("changes = %v, want an empty object", got)
	}
}

func TestAFailedActionRecordsItsErrorWithoutCredentials(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	activity.Record(client.Context(), activity.Event{
		Action: "payment.charged",
		Err:    errors.New("charge failed: token=abc123 at https://user:hunter2@pay.test/charge?key=k1"),
	})

	doc := n.only(t)
	message, _ := at(doc, "error", "message").(string)
	if at(doc, "success") != false || at(doc, "error", "class") != "*errors.errorString" {
		t.Errorf("success = %v and error class = %v, want false and *errors.errorString", at(doc, "success"), at(doc, "error", "class"))
	}
	for _, secret := range []string{"abc123", "hunter2", "k1"} {
		if strings.Contains(message, secret) {
			t.Errorf("the error message %q holds %q", message, secret)
		}
	}
	if !strings.Contains(message, "charge failed") {
		t.Errorf("the error message %q lost its text", message)
	}
}

func TestRetention(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		event activity.Event
		want  any
	}{
		{name: "the configured number", env: map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS": "90"}, want: 90.0},
		{name: "this record's number", event: activity.Event{RetentionDays: 30}, want: 30.0},
		{name: "this record forever", event: activity.Event{Forever: true}, want: nil},
		{name: "every record forever", env: map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER": "true"}, want: nil},
		{name: "a number beats forever by default", env: map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER": "true"}, event: activity.Event{RetentionDays: 30}, want: 30.0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			n := &node{}
			client := newApp(t, n, test.env)
			test.event.Action = "order.viewed"

			activity.Record(client.Context(), test.event)

			doc := n.only(t)
			got, has := doc["retention_days"]
			if got != test.want || has != (test.want != nil) {
				t.Errorf("retention_days = %v (present: %v), want %v", got, has, test.want)
			}
		})
	}
}

func TestChangesAndMetadataPassTheRedactor(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil, activity.Configure(func(cfg *activity.Config) {
		cfg.Redaction.Block = []string{"plan"}
	}))

	activity.Record(client.Context(), activity.Event{
		Action: "user.updated",
		Changes: map[string]activity.Change{
			"password": {Old: "old-secret", New: "new-secret"},
			"profile": {
				Old: map[string]string{"email": "ada@example.com", "name": "Ada"},
				New: struct {
					Token string `json:"token"`
					Plan  string `json:"plan"`
					Name  string `json:"name"`
				}{"t0k3n", "pro", "Ada L."},
			},
		},
		Metadata: map[string]any{
			"apiKey": "k-123",
			"nested": []map[string]string{{"secret": "s", "kept": "v"}},
		},
	})

	doc := n.only(t)
	for _, check := range []struct {
		want any
		keys []string
	}{
		{redact.Mask, []string{"changes", "password", "old"}},
		{redact.Mask, []string{"changes", "password", "new"}},
		{redact.Mask, []string{"changes", "profile", "old", "email"}},
		{"Ada", []string{"changes", "profile", "old", "name"}},
		{redact.Mask, []string{"changes", "profile", "new", "token"}},
		{redact.Mask, []string{"changes", "profile", "new", "plan"}},
		{"Ada L.", []string{"changes", "profile", "new", "name"}},
		{redact.Mask, []string{"metadata", "apiKey"}},
	} {
		if got := at(doc, check.keys...); got != check.want {
			t.Errorf("record %v = %v, want %v", check.keys, got, check.want)
		}
	}
	nested, _ := at(doc, "metadata", "nested").([]any)
	if len(nested) != 1 || at(nested[0], "secret") != redact.Mask || at(nested[0], "kept") != "v" {
		t.Errorf("metadata nested = %v, want its secret masked and the rest kept", nested)
	}
	raw, _ := json.Marshal(n.records(t))
	for _, secret := range []string{"old-secret", "new-secret", "ada@example.com", "t0k3n", "k-123"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the stored record holds %q", secret)
		}
	}
}

func TestNothingIsWrittenFor(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		event activity.Event
	}{
		{name: "a disabled log", env: map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED": "false"}, event: activity.Event{Action: "order.viewed"}},
		{name: "a record without an action"},
		{name: "a record kept both a number of days and forever", event: activity.Event{Action: "x", RetentionDays: 5, Forever: true}},
		{name: "a record with too many days", event: activity.Event{Action: "x", RetentionDays: 40000}},
		{name: "a record that can't be JSON", event: activity.Event{Action: "x", Metadata: map[string]any{"fn": func() {}}}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			n := &node{}
			client := newApp(t, n, test.env)

			activity.Record(client.Context(), test.event)

			if records := n.records(t); len(records) != 0 {
				t.Errorf("got %d records, want none", len(records))
			}
		})
	}
}

func TestBadSettingsStopTheApplication(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		install []activity.Option
		want    string
	}{
		{name: "no days", env: map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS": "0"}, want: "ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS"},
		{name: "too many days", env: map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS": "40000"}, want: "ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS"},
		{name: "a model that is not a struct", install: []activity.Option{activity.Model[int]()}, want: "activity.Model"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			app, err := laravel.New(options(&node{}, test.env, test.install...))
			if err == nil {
				_ = app.Close()
			}

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want an error containing %q", err, test.want)
			}
		})
	}
}

func TestTheMappingIsTheLaravelPackages(t *testing.T) {
	raw, err := os.ReadFile("testdata/mapping.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	n := &node{}
	client := newApp(t, n, nil)

	client.Command("elastic-audit:setup").AssertSuccessful()

	templates := n.bodies(t, "/_index_template/")
	if len(templates) != 1 {
		t.Fatalf("got %d templates, want 1", len(templates))
	}
	if got := at(templates[0], "template", "mappings"); !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Errorf("mappings differ from the Laravel package's\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

// Order is a model as an application would write it.
type Order struct {
	ID        int64
	Status    string
	Total     int
	Notes     string `json:"-"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func orders(t *testing.T, n *node, modelOptions ...activity.ModelOption) *laraveltest.Client {
	t.Helper()
	client := newApp(t, n, nil, activity.Model[Order](modelOptions...))
	_, err := db.Exec(client.Context(), `create table orders (
		id integer primary key autoincrement, status text, total integer, notes text,
		created_at datetime, updated_at datetime)`)
	if err != nil {
		t.Fatal(err)
	}

	return client
}

func TestAModelsWritesAreRecorded(t *testing.T) {
	n := &node{}
	client := orders(t, n)
	ctx := client.Context()

	order := Order{Status: "new", Total: 2500, Notes: "call before delivery"}
	if err := model.Create(ctx, &order); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &order, db.Values{"status": "paid"}); err != nil {
		t.Fatal(err)
	}
	if err := model.Delete(ctx, &order); err != nil {
		t.Fatal(err)
	}

	records := n.records(t)
	if len(records) != 3 {
		t.Fatalf("got %d records, want one each for the create, the update and the delete", len(records))
	}
	created, updated, deleted := records[0], records[1], records[2]

	if at(created, "action") != "order.created" || at(created, "entity", "type") != "order" || at(created, "entity", "id") != "1" {
		t.Errorf("created: action %v, entity %v", at(created, "action"), at(created, "entity"))
	}
	wantCreated := map[string]any{
		"id":     map[string]any{"old": nil, "new": 1.0},
		"status": map[string]any{"old": nil, "new": "new"},
		"total":  map[string]any{"old": nil, "new": 2500.0},
		"notes":  map[string]any{"old": redact.Mask, "new": redact.Mask},
	}
	if got := at(created, "changes"); !reflect.DeepEqual(got, wantCreated) {
		t.Errorf("created changes = %v, want %v", got, wantCreated)
	}

	wantUpdated := map[string]any{"status": map[string]any{"old": "new", "new": "paid"}}
	if got := at(updated, "changes"); at(updated, "action") != "order.updated" || !reflect.DeepEqual(got, wantUpdated) {
		t.Errorf("updated: action %v, changes %v, want %v", at(updated, "action"), got, wantUpdated)
	}

	if at(deleted, "action") != "order.deleted" || at(deleted, "changes", "status", "old") != "paid" || at(deleted, "changes", "status", "new") != nil {
		t.Errorf("deleted: action %v, status %v", at(deleted, "action"), at(deleted, "changes", "status"))
	}
	if at(deleted, "changes", "notes", "old") != redact.Mask {
		t.Errorf("deleted notes = %v, want them masked", at(deleted, "changes", "notes"))
	}
}

func TestOnlyAndExceptChooseTheColumns(t *testing.T) {
	create := func(t *testing.T, modelOptions ...activity.ModelOption) map[string]any {
		t.Helper()
		n := &node{}
		client := orders(t, n, modelOptions...)
		if err := model.Create(client.Context(), &Order{Status: "new", Total: 1, Notes: "fragile"}); err != nil {
			t.Fatal(err)
		}
		changes, _ := at(n.only(t), "changes").(map[string]any)

		return changes
	}

	if got := create(t, activity.Only("status", "notes")); len(got) != 2 || at(got, "status", "new") != "new" || at(got, "notes", "new") != "fragile" {
		t.Errorf("with Only: changes = %v, want status and the listed hidden column as they are", got)
	}
	got := create(t, activity.Except("total"))
	if _, has := got["total"]; has || got["created_at"] == nil || got["status"] == nil {
		t.Errorf("with Except: changes = %v, want everything but total", got)
	}
}

func TestAnUpdateOfUnrecordedColumnsIsSkipped(t *testing.T) {
	n := &node{}
	client := orders(t, n)

	err := event.Dispatch(client.Context(), model.Updated[Order]{
		Model:   Order{ID: 5},
		Changes: []model.Change{{Column: "updated_at", Old: time.Time{}, New: time.Now()}},
	})

	if err != nil || len(n.records(t)) != 0 {
		t.Errorf("err = %v, %d records, want no error and no record", err, len(n.records(t)))
	}
}

// Vault has a column that is stored encrypted.
type Vault struct {
	ID     int64
	Name   string
	Secret crypt.Encrypted[string]
}

func TestAnEncryptedColumnIsMasked(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil, activity.Model[Vault]())

	if err := event.Dispatch(client.Context(), model.Created[Vault]{Model: Vault{ID: 9, Name: "keys"}}); err != nil {
		t.Fatal(err)
	}

	doc := n.only(t)
	want := map[string]any{"old": redact.Mask, "new": redact.Mask}
	if got := at(doc, "changes", "secret"); !reflect.DeepEqual(got, want) || at(doc, "changes", "name", "new") != "keys" || at(doc, "action") != "vault.created" {
		t.Errorf("action %v, changes %v, want vault.created with the secret masked", at(doc, "action"), at(doc, "changes"))
	}
}

// raw returns the bodies of every record as they were sent.
func (n *node) raw() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var sent []string
	for _, req := range n.requests {
		if req[0] == http.MethodPut && strings.Contains(req[1], "/_create/") {
			sent = append(sent, req[2])
		}
	}

	return strings.Join(sent, "\n")
}

type Account struct{ ID int64 }

func TestTheSignedInUserIsTheActor(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	activity.Record(auth.WithUser(client.Context(), &Account{ID: 42}), activity.Event{Action: "report.generated"})

	if got := at(n.only(t), "actor"); !reflect.DeepEqual(got, map[string]any{"type": "user", "id": "42"}) {
		t.Errorf("actor = %v, want the user 42", got)
	}
}

func TestLargeIntegersAreStoredExactly(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	activity.Record(client.Context(), activity.Event{
		Action:   "account.linked",
		Changes:  map[string]activity.Change{"external_id": {Old: int64(9007199254740993), New: uint64(18446744073709551615)}},
		Metadata: map[string]any{"snowflake": int64(1234567890123456789)},
	})

	stored := n.raw()
	for _, number := range []string{"9007199254740993", "18446744073709551615", "1234567890123456789"} {
		if !strings.Contains(stored, number) {
			t.Errorf("the stored record %s lost the digits of %s", stored, number)
		}
	}
}

type Stamps struct{ Reviewed bool }

// Doc embeds a struct by pointer, which is nil unless set.
type Doc struct {
	ID    int64
	Title string
	*Stamps
}

type typedNil struct{}

func (*typedNil) Error() string { panic("Error called on a nil error") }

type exploding struct{}

func (exploding) MarshalJSON() ([]byte, error) { panic("boom in MarshalJSON") }

func TestAFaultWhileLoggingNeverReachesTheCaller(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"enabled":  nil,
		"disabled": {"ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED": "false"},
	} {
		t.Run(name, func(t *testing.T) {
			n := &node{}
			client := newApp(t, n, env, activity.Model[Doc]())
			ctx := client.Context()

			if err := event.Dispatch(ctx, model.Deleted[Doc]{Model: Doc{ID: 3, Title: "draft"}}); err != nil {
				t.Errorf("the model's event failed: %v", err)
			}
			var failed *typedNil
			activity.Record(ctx, activity.Event{Action: "payment.charged", Err: failed})
			activity.Record(ctx, activity.Event{Action: "report.generated", Metadata: map[string]any{"value": exploding{}}})

			records := n.records(t)
			if name == "disabled" {
				if len(records) != 0 {
					t.Errorf("got %d records, want none", len(records))
				}

				return
			}
			if len(records) != 1 || at(records[0], "changes", "title", "old") != "draft" {
				t.Errorf("records = %v, want the deleted doc and nothing for the two faulty records", records)
			}
			if _, has := at(records[0], "changes").(map[string]any)["reviewed"]; !has {
				t.Errorf("changes = %v, want the unset embedded column recorded as empty", at(records[0], "changes"))
			}
		})
	}
}

type Money struct {
	Amount   int
	Currency string
}

type Private struct{ Diagnosis string }

// Invoice hides an embedded column group and an embedded struct.
type Invoice struct {
	ID      int64
	Number  string
	Total   Money `db:",embed" json:"-"`
	Private `json:"-"`
}

func TestHiddenEmbeddedColumnsAreMasked(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil, activity.Model[Invoice]())

	invoice := Invoice{ID: 1, Number: "A-1", Total: Money{Amount: 990, Currency: "GEL"}, Private: Private{Diagnosis: "flu"}}
	if err := event.Dispatch(client.Context(), model.Created[Invoice]{Model: invoice}); err != nil {
		t.Fatal(err)
	}

	changes, _ := at(n.only(t), "changes").(map[string]any)
	if at(changes, "number", "new") != "A-1" || len(changes) != 5 {
		t.Errorf("changes = %v, want id, number and the three hidden columns", changes)
	}
	for _, secret := range []string{"990", "GEL", "flu"} {
		if strings.Contains(n.raw(), secret) {
			t.Errorf("the stored record holds %q of a hidden column: %s", secret, n.raw())
		}
	}
}

func TestOnlyNeverUnmasksAnEncryptedColumn(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil, activity.Model[Vault](activity.Only("name", "secret")))

	if err := event.Dispatch(client.Context(), model.Created[Vault]{Model: Vault{ID: 9, Name: "keys"}}); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"name":   map[string]any{"old": nil, "new": "keys"},
		"secret": map[string]any{"old": redact.Mask, "new": redact.Mask},
	}
	if got := at(n.only(t), "changes"); !reflect.DeepEqual(got, want) {
		t.Errorf("changes = %v, want %v", got, want)
	}
}

func TestOnlyAndExceptApplyTogether(t *testing.T) {
	n := &node{}
	client := orders(t, n, activity.Only("status", "total", "updated_at"), activity.Except("total"))

	if err := model.Create(client.Context(), &Order{Status: "new", Total: 5}); err != nil {
		t.Fatal(err)
	}

	changes, _ := at(n.only(t), "changes").(map[string]any)
	if _, has := changes["total"]; has || len(changes) != 2 || changes["status"] == nil || changes["updated_at"] == nil {
		t.Errorf("changes = %v, want status and updated_at", changes)
	}
}
