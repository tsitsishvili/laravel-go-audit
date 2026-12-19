package httplog_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elastic/elastic-transport-go/v8/elastictransport"
	"github.com/elastic/go-elasticsearch/v9"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/httpclient"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/httplog"
	"github.com/tsitsishvili/laravel-go-audit/redact"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// node is a stubbed Elasticsearch that accepts every write. The tests run on
// the sync queue, so a record reaches it at once.
type node struct {
	mu       sync.Mutex
	requests [][3]string
}

func (n *node) RoundTrip(req *http.Request) (*http.Response, error) {
	// As a real connection does.
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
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

// written returns the raw body of every request whose path holds part.
func (n *node) written(part string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var found []string
	for _, req := range n.requests {
		if req[0] == http.MethodPut && strings.Contains(req[1], part) {
			found = append(found, req[2])
		}
	}

	return found
}

// only returns the one HTTP log record written, decoded and as sent.
func (n *node) only(t *testing.T) (map[string]any, string) {
	t.Helper()
	records := n.written("/app_logs_http_logs_write/_create/")
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(records[0]), &doc); err != nil {
		t.Fatal(err)
	}

	return doc, records[0]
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

func check(t *testing.T, doc map[string]any, want map[string]any) {
	t.Helper()
	for path, value := range want {
		if got := at(doc, strings.Split(path, "/")...); !reflect.DeepEqual(got, value) {
			t.Errorf("record %s = %v, want %v", path, got, value)
		}
	}
}

func options(n *node, env map[string]string, install ...httplog.Option) laravel.Options {
	vars := map[string]string{
		"APP_ENV":        string(config.Testing),
		"APP_KEY":        crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER": "memory",
		"FEATURE_STORE":  "memory",
	}
	maps.Copy(vars, env)
	environment := config.NewEnv(vars)

	return laravel.Options{
		Config: config.FromEnv(environment),
		Env:    environment,
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			webhook := httplog.Incoming{Provider: "delivery", Event: "status_callback"}
			route.Post("/webhooks/delivery", func(r *web.Request) *web.Response {
				// The handler still reads the body after the middleware did.
				status := r.FormValue("status")
				httplog.Describe(r, httplog.Subject{
					Entity:     httplog.Entity{Type: "order", ID: r.FormValue("order")},
					ExternalID: "d-9",
					UserID:     "5",
				})

				return web.JSON(map[string]any{"ok": true, "status": status, "token": "reply-secret"})
			}).Middleware(webhook)
			route.Post("/webhooks/broken", func(r *web.Request) *web.Response {
				panic("the handler broke")
			}).Middleware(webhook)
			route.Post("/webhooks/upload", func(r *web.Request) *web.Response {
				form, err := r.Bind[struct {
					Password string      `json:"password"`
					Document *web.Upload `json:"document"`
				}]()

				return web.JSON(map[string]any{"ok": err == nil && form.Password == "upload-secret" && form.Document != nil && form.Document.Size == 11})
			}).Middleware(webhook)
		}},
		Packages: []laravel.Package{
			elastic.New(func(cfg *elastic.Config) {
				cfg.Options = append(cfg.Options, elasticsearch.WithTransportOptions(elastictransport.WithTransport(n)))
			}),
			audit.New(httplog.Install(install...)),
		},
	}
}

func newApp(t *testing.T, n *node, env map[string]string, install ...httplog.Option) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, options(n, env, install...))
}

func provider(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return server
}

var charge = httplog.Call{
	Provider:   "stripe",
	Event:      "payment_charge",
	Entity:     httplog.Entity{Type: "order", ID: "1001"},
	ExternalID: "ext-1",
	UserID:     "42",
}

func accepted(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Set-Cookie", "sid=cookie-secret")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"client_secret":"s3cr3t","id":"pi_1"}`))
}

func TestAnOutgoingCallIsRecorded(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)
	server := provider(t, accepted)
	payload := map[string]any{"amount": 5, "card": map[string]any{"number": "4111"}}

	// Go stores this name as X-Sessionid, which hides its word session.
	res, err := httplog.Via(httpclient.Token("tok-123").Header("X-SessionId", "sess-secret").JSON(payload), charge).
		Post(client.Context(), server.URL+"/v1/pay?api_key=query-secret")

	if err != nil || res.Status != http.StatusCreated || string(res.Body) != `{"client_secret":"s3cr3t","id":"pi_1"}` {
		t.Fatalf("the call returned %v, %v; want the provider's own answer", res, err)
	}
	doc, raw := n.only(t)
	check(t, doc, map[string]any{
		"provider":                      "stripe",
		"event_type":                    "payment_charge",
		"direction":                     "outgoing",
		"user_id":                       "42",
		"attempt":                       1.0,
		"success":                       true,
		"retention_days":                360.0,
		"schema_version":                5.0,
		"http/method":                   "POST",
		"http/url":                      server.URL + "/v1/pay",
		"http/host":                     "127.0.0.1",
		"http/path":                     "/v1/pay",
		"http/status_code":              201.0,
		"http/status_class":             "2xx",
		"http/timed_out":                false,
		"entity/type":                   "order",
		"entity/id":                     "1001",
		"external/id":                   "ext-1",
		"request/headers/Authorization": redact.Mask,
		"request/body/card":             redact.Mask,
		"request/body/amount":           5.0,
		"request/body_truncated":        false,
		"response/headers/Set-Cookie":   redact.Mask,
		"response/body/client_secret":   redact.Mask,
		"response/body/id":              "pi_1",
	})
	if latency, ok := at(doc, "http", "latency_ms").(float64); !ok || latency < 0 {
		t.Errorf("latency_ms = %v, want a number", at(doc, "http", "latency_ms"))
	}
	if hash, _ := at(doc, "request", "body_hash").(string); !strings.HasPrefix(hash, "sha256:") {
		t.Errorf("request body_hash = %q, want a sha256", hash)
	}
	if _, has := doc["error"]; has {
		t.Errorf("a successful call has an error: %v", doc["error"])
	}
	for _, secret := range []string{"tok-123", "4111", "s3cr3t", "query-secret", "cookie-secret", "sess-secret"} {
		if strings.Contains(raw, secret) {
			t.Errorf("the stored record holds %q", secret)
		}
	}
}

func TestEveryVerbGoesThroughTheLog(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)
	var methods []string
	server := provider(t, func(w http.ResponseWriter, r *http.Request) { methods = append(methods, r.Method) })
	logged := httplog.Via(httpclient.Accept("application/json"), httplog.Call{Provider: "crm", Event: "sync"})
	ctx := client.Context()

	for _, call := range []func() (*httpclient.Response, error){
		func() (*httpclient.Response, error) { return logged.Get(ctx, server.URL) },
		func() (*httpclient.Response, error) { return logged.Post(ctx, server.URL) },
		func() (*httpclient.Response, error) { return logged.Put(ctx, server.URL) },
		func() (*httpclient.Response, error) { return logged.Patch(ctx, server.URL) },
		func() (*httpclient.Response, error) { return logged.Delete(ctx, server.URL) },
		func() (*httpclient.Response, error) { return logged.Send(ctx, http.MethodOptions, server.URL) },
	} {
		if _, err := call(); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	if !reflect.DeepEqual(methods, want) {
		t.Errorf("the provider saw %v, want %v", methods, want)
	}
	var recorded []string
	for _, raw := range n.written("/_create/") {
		var doc map[string]any
		_ = json.Unmarshal([]byte(raw), &doc)
		recorded = append(recorded, at(doc, "http", "method").(string))
		if at(doc, "entity", "type") != "none" || at(doc, "entity", "id") != "unknown" || at(doc, "http", "path") != "/" {
			t.Errorf("entity %v and path %v, want none, unknown and /", at(doc, "entity"), at(doc, "http", "path"))
		}
	}
	if !reflect.DeepEqual(recorded, want) {
		t.Errorf("recorded %v, want %v", recorded, want)
	}
}

func TestAFailedStatusIsRecordedAndReturnedAsItIs(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)
	server := provider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"card_declined"}`))
	})

	_, err := httplog.Via(httpclient.EnsureSuccessful(), charge).Get(client.Context(), server.URL)

	var failed *httpclient.StatusError
	if !errors.As(err, &failed) {
		t.Fatalf("got %v, want the client's own status error", err)
	}
	doc, _ := n.only(t)
	check(t, doc, map[string]any{
		"success":             false,
		"http/status_code":    422.0,
		"http/status_class":   "4xx",
		"response/body/error": "card_declined",
		"error":               nil,
	})
}

func TestAConnectionFailureIsRecorded(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://user:hunter2@" + listener.Addr().String() + "/pay?key=query-secret"
	_ = listener.Close()
	slow := provider(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(400 * time.Millisecond):
		}
	})

	tests := []struct {
		name     string
		client   *httpclient.Client
		url      string
		timedOut bool
	}{
		{name: "refused", client: httpclient.Timeout(time.Second), url: closed},
		{name: "timed out", client: httpclient.Timeout(50 * time.Millisecond), url: slow.URL, timedOut: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			n := &node{}
			client := newApp(t, n, nil)

			res, err := httplog.Via(test.client, charge).Get(client.Context(), test.url)

			if err == nil || res != nil {
				t.Fatalf("the call returned %v, %v; want the client's error", res, err)
			}
			doc, raw := n.only(t)
			check(t, doc, map[string]any{"success": false, "http/timed_out": test.timedOut, "http/status_code": nil, "response/body": nil})
			if class, _ := at(doc, "error", "class").(string); class == "" {
				t.Errorf("error = %v, want its type", doc["error"])
			}
			for _, secret := range []string{"hunter2", "query-secret"} {
				if strings.Contains(raw, secret) {
					t.Errorf("the stored record holds %q", secret)
				}
			}
		})
	}
}

func TestRetriesAreOneRecordWithTheAttempts(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)
	var calls atomic.Int32
	server := provider(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})

	res, err := httplog.Via(httpclient.Retry(3, time.Millisecond), charge).Get(client.Context(), server.URL)

	if err != nil || res.Status != http.StatusOK {
		t.Fatalf("the call returned %v, %v", res, err)
	}
	doc, _ := n.only(t)
	check(t, doc, map[string]any{"attempt": 3.0, "http/status_code": 200.0, "success": true})
}

func TestWhatIsStoredFollowsTheSettings(t *testing.T) {
	text := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<ok>plain reply</ok>")) }
	tests := []struct {
		name    string
		env     map[string]string
		install []httplog.Option
		want    map[string]any
		records int
	}{
		{
			name: "a payment provider's bodies are left out",
			install: []httplog.Option{httplog.Configure(func(cfg *httplog.Config) {
				cfg.PaymentProviders = []string{"stripe"}
			})},
			want:    map[string]any{"request/body": nil, "request/body_preview": nil, "request/body_hash": nil, "response/body_preview": nil, "request/headers/Authorization": redact.Mask},
			records: 1,
		},
		{
			name: "a payment provider's bodies on request",
			env:  map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE": "preview"},
			install: []httplog.Option{httplog.Configure(func(cfg *httplog.Config) {
				cfg.PaymentProviders = []string{"stripe"}
			})},
			want:    map[string]any{"request/body/amount": 5.0},
			records: 1,
		},
		{
			name:    "a body that is not JSON keeps only a keyed hash",
			want:    map[string]any{"response/body": nil, "response/body_preview": nil},
			records: 1,
		},
		{
			name:    "a body that is not JSON on request",
			env:     map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE": "preview"},
			want:    map[string]any{"response/body_preview": "<ok>plain reply</ok>"},
			records: 1,
		},
		{
			name:    "retention",
			env:     map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_RETAIN_FOREVER": "true"},
			want:    map[string]any{"retention_days": nil},
			records: 1,
		},
		{name: "nothing is sampled", env: map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE": "0"}},
		{name: "disabled", env: map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_ENABLED": "false"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			n := &node{}
			client := newApp(t, n, test.env, test.install...)
			server := provider(t, text)

			res, err := httplog.Via(httpclient.Token("tok-123").JSON(map[string]any{"amount": 5}), charge).Post(client.Context(), server.URL)

			if err != nil || string(res.Body) != "<ok>plain reply</ok>" {
				t.Fatalf("the call returned %v, %v", res, err)
			}
			if records := n.written("/_create/"); len(records) != test.records {
				t.Fatalf("got %d records, want %d", len(records), test.records)
			}
			if test.records == 1 {
				doc, _ := n.only(t)
				check(t, doc, test.want)
				if test.name == "a body that is not JSON keeps only a keyed hash" {
					if hash, _ := at(doc, "response", "body_hash").(string); !strings.HasPrefix(hash, "hmac-sha256:") {
						t.Errorf("response body_hash = %q, want a keyed hash", hash)
					}
				}
			}
		})
	}
}

func TestAnIncomingWebhookIsRecorded(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	client.Post("/webhooks/delivery?signature=query-secret", url.Values{
		"status": {"delivered"}, "order": {"77"}, "token": {"hook-secret"},
	}).AssertOK()

	doc, raw := n.only(t)
	check(t, doc, map[string]any{
		"provider":               "delivery",
		"event_type":             "status_callback",
		"direction":              "incoming",
		"user_id":                "5",
		"attempt":                1.0,
		"success":                true,
		"http/method":            "POST",
		"http/path":              "/webhooks/delivery",
		"http/status_code":       200.0,
		"http/status_class":      "2xx",
		"entity/type":            "order",
		"entity/id":              "77",
		"external/id":            "d-9",
		"request/body/status":    "delivered",
		"request/body/token":     redact.Mask,
		"response/body/ok":       true,
		"response/body/status":   "delivered",
		"response/body/token":    redact.Mask,
		"execution/type":         "http",
		"request/body_truncated": false,
	})
	if id, _ := doc["request_id"].(string); id == "" {
		t.Errorf("request_id = %v, want the request's id", doc["request_id"])
	}
	if link, _ := at(doc, "http", "url").(string); !strings.HasSuffix(link, "/webhooks/delivery") {
		t.Errorf("http url = %q, want it without the query", link)
	}
	for _, secret := range []string{"hook-secret", "reply-secret", "query-secret"} {
		if strings.Contains(raw, secret) {
			t.Errorf("the stored record holds %q", secret)
		}
	}
}

func TestABrokenHandlerIsRecordedAndStillFails(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)

	client.Post("/webhooks/broken", url.Values{"status": {"lost"}}).AssertStatus(http.StatusInternalServerError)

	doc, _ := n.only(t)
	check(t, doc, map[string]any{
		"direction":           "incoming",
		"success":             false,
		"http/status_code":    500.0,
		"entity/type":         "none",
		"request/body/status": "lost",
	})
	if message, _ := at(doc, "error", "message").(string); !strings.Contains(message, "the handler broke") {
		t.Errorf("error = %v, want the handler's panic", doc["error"])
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

	templates := n.written("/_index_template/app_logs_http_logs_template")
	if len(templates) != 1 {
		t.Fatalf("got %d templates, want 1", len(templates))
	}
	var template map[string]any
	_ = json.Unmarshal([]byte(templates[0]), &template)
	if got := at(template, "template", "mappings"); !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Errorf("mappings differ from the Laravel package's\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

func TestBadSettingsStopTheApplication(t *testing.T) {
	for _, setting := range [][2]string{
		{"ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE", "2"},
		{"ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE", "NaN"},
		{"ELASTIC_AUDIT_HTTP_LOGS_RETENTION_DAYS", "0"},
		{"ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE", "everything"},
		{"ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE", "all"},
		{"ELASTIC_AUDIT_HTTP_LOGS_BODY_CAPTURE_MAX_BYTES", "-1"},
	} {
		app, err := laravel.New(options(&node{}, map[string]string{setting[0]: setting[1]}))
		if err == nil {
			_ = app.Close()
		}
		if err == nil || !strings.Contains(err.Error(), setting[0]) {
			t.Errorf("%s=%s: got %v, want an error naming the setting", setting[0], setting[1], err)
		}
	}
}

func TestACallEndedByItsOwnContextIsRecorded(t *testing.T) {
	n := &node{}
	client := newApp(t, n, nil)
	server := provider(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(400 * time.Millisecond):
		}
	})
	ctx, cancel := context.WithTimeout(client.Context(), 50*time.Millisecond)
	defer cancel()

	_, err := httplog.Via(httpclient.Timeout(time.Second), charge).Get(ctx, server.URL)

	if err == nil {
		t.Fatal("the call succeeded, want its context to end it")
	}
	doc, _ := n.only(t)
	check(t, doc, map[string]any{"success": false, "http/timed_out": true})
}

func TestACallInsideASQLiteTransactionIsQueuedAtCommit(t *testing.T) {
	sqliteApp := options(&node{}, map[string]string{
		"DATABASE_URL":     "sqlite://" + filepath.Join(t.TempDir(), "app.sqlite"),
		"QUEUE_CONNECTION": "database",
	})
	sqliteApp.Drivers = []db.Driver{sqlite.Driver}
	sqliteApp.Migrations = []db.Migration{{Name: "0001_jobs", Run: queue.CreateTables}}
	client := laraveltest.New(t, sqliteApp)
	client.Command("migrate").AssertSuccessful()
	server := provider(t, accepted)
	ctx := client.Context()

	start := time.Now()
	err := db.Transaction(ctx, func(ctx context.Context) error {
		_, err := httplog.Via(httpclient.Accept("application/json"), charge).Get(ctx, server.URL)

		return err
	})

	if err != nil {
		t.Fatal(err)
	}
	// SQLite has one writer, the transaction itself, so a record queued
	// outside it waits for a lock it can never get.
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the call took %v inside the transaction", took)
	}
	if jobs, err := db.SelectOne[int](ctx, "select count(*) from jobs"); err != nil || jobs != 1 {
		t.Errorf("jobs = %d, %v; want the record queued when the transaction committed", jobs, err)
	}
}

func TestAMultipartBodyIsNeverStored(t *testing.T) {
	everything := map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE": "preview"}

	t.Run("outgoing", func(t *testing.T) {
		n := &node{}
		client := newApp(t, n, everything)
		received := ""
		server := provider(t, func(w http.ResponseWriter, r *http.Request) { received = r.FormValue("password") })

		upload := httpclient.Form(url.Values{"password": {"form-secret"}}).Attach("document", httpclient.AttachData([]byte("file-secret"), "a.txt"))
		if _, err := httplog.Via(upload, charge).Post(client.Context(), server.URL); err != nil {
			t.Fatal(err)
		}

		if received != "form-secret" {
			t.Errorf("the provider received %q, want the whole upload", received)
		}
		doc, raw := n.only(t)
		check(t, doc, map[string]any{"request/body": nil, "request/body_preview": nil, "request/body_hash": nil})
		for _, secret := range []string{"form-secret", "file-secret"} {
			if strings.Contains(raw, secret) {
				t.Errorf("the stored record holds %q", secret)
			}
		}
	})

	t.Run("incoming", func(t *testing.T) {
		n := &node{}
		client := newApp(t, n, everything)

		client.Upload("/webhooks/upload", url.Values{"password": {"upload-secret"}},
			webtest.File{Field: "document", Name: "a.txt", Content: []byte("file-secret")}).AssertOK()

		doc, raw := n.only(t)
		check(t, doc, map[string]any{"response/body/ok": true, "request/body": nil, "request/body_preview": nil, "request/body_hash": nil})
		for _, secret := range []string{"upload-secret", "file-secret"} {
			if strings.Contains(raw, secret) {
				t.Errorf("the stored record holds %q", secret)
			}
		}
	})
}
