package audit_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.laravel.com/queuetest"

	audit "github.com/tsitsishvili/laravel-go-audit"
)

// written runs Write with the queue faked and returns the job it pushed.
func written(t *testing.T, env map[string]string, fields map[string]any) (queuetest.Job[audit.IndexDocument], map[string]any) {
	t.Helper()
	client := newApp(t, &es{}, env)
	queued := queuetest.New(client)
	ctx := client.Context()

	if err := audit.From(ctx).Write(ctx, "activity_logs", fields); err != nil {
		t.Fatal(err)
	}

	var job queuetest.Job[audit.IndexDocument]
	queued.AssertPushed(func(pushed queuetest.Job[audit.IndexDocument]) bool {
		job = pushed

		return true
	})

	return job, decode(t, string(job.Job.Document))
}

func TestWriteQueuesTheDocumentWithTheCommonFields(t *testing.T) {
	job, doc := written(t, map[string]string{"APP_NAME": "Shop"}, map[string]any{"action": "order.created"})

	if job.Job.Log != "activity_logs" {
		t.Errorf("job log = %q, want activity_logs", job.Job.Log)
	}
	if len(job.Job.ID) != 26 || doc["event_id"] != job.Job.ID {
		t.Errorf("job id = %q and event_id = %v, want one 26-character id in both", job.Job.ID, doc["event_id"])
	}
	stamp, _ := doc["@timestamp"].(string)
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", stamp); err != nil {
		t.Errorf("@timestamp = %q, want UTC with milliseconds: %v", stamp, err)
	}
	for _, check := range []struct {
		want any
		keys []string
	}{
		{"order.created", []string{"action"}},
		{4.0, []string{"schema_version"}},
		{"Shop", []string{"service", "name"}},
		{"testing", []string{"service", "environment"}},
		{"unknown", []string{"execution", "type"}},
	} {
		if got := at(doc, check.keys...); got != check.want {
			t.Errorf("document %v = %v, want %v", check.keys, got, check.want)
		}
	}
	if job.Queue != "default" {
		t.Errorf("queue = %q, want the connection's default queue", job.Queue)
	}
}

func TestAFieldFromTheLogTypeWins(t *testing.T) {
	job, doc := written(t, nil, map[string]any{
		"event_id": "from-the-log",
		"service":  map[string]any{"name": "billing"},
	})

	if job.Job.ID != "from-the-log" || doc["event_id"] != "from-the-log" {
		t.Errorf("job id = %q and event_id = %v, want from-the-log in both", job.Job.ID, doc["event_id"])
	}
	if got := at(doc, "service", "name"); got != "billing" {
		t.Errorf("service name = %v, want billing", got)
	}
}

func TestAPassedObjectIsMergedWithTheCores(t *testing.T) {
	_, doc := written(t, nil, map[string]any{
		"service":   map[string]any{"name": "billing"},
		"execution": map[string]any{"action": "orders.store"},
	})

	for _, check := range []struct {
		want any
		keys []string
	}{
		{"billing", []string{"service", "name"}},
		{"testing", []string{"service", "environment"}},
		{"unknown", []string{"execution", "type"}},
		{"orders.store", []string{"execution", "action"}},
	} {
		if got := at(doc, check.keys...); got != check.want {
			t.Errorf("document %v = %v, want %v", check.keys, got, check.want)
		}
	}
}

func TestAWriteInARequestCarriesItsOrigin(t *testing.T) {
	client := newApp(t, &es{}, nil)
	queued := queuetest.New(client)

	client.Get("/write").AssertOK()

	queued.AssertPushed(func(pushed queuetest.Job[audit.IndexDocument]) bool {
		doc := decode(t, string(pushed.Job.Document))
		request, _ := doc["request_id"].(string)
		if got := at(doc, "execution", "type"); got != "http" || request == "" {
			t.Errorf("execution type = %v and request_id = %q, want http and an id", got, request)
		}

		return true
	})
}

func TestWriteUsesTheConfiguredQueue(t *testing.T) {
	job, _ := written(t, map[string]string{"ELASTIC_AUDIT_QUEUE": "audit"}, nil)

	if job.Queue != "audit" {
		t.Errorf("queue = %q, want audit", job.Queue)
	}
}

func TestWriteRefusesAnUnknownLog(t *testing.T) {
	client := newApp(t, &es{}, nil)
	queued := queuetest.New(client)
	ctx := client.Context()

	err := audit.From(ctx).Write(ctx, "http_logs", nil)

	if err == nil || !strings.Contains(err.Error(), "http_logs") {
		t.Errorf("got %v, want an error naming http_logs", err)
	}
	queued.AssertNothingPushed()
}

func TestWriteReachesElasticsearchThroughTheQueue(t *testing.T) {
	node := &es{answer: func(string, string) (int, string) { return http.StatusCreated, "{}" }}
	client := newApp(t, node, nil)
	ctx := client.Context()

	if err := audit.From(ctx).Write(ctx, "activity_logs", map[string]any{"action": "order.created"}); err != nil {
		t.Fatal(err)
	}

	sent := node.sent()
	const before, after = "/app_logs_activity_logs_write/_create/", "?require_alias=true"
	if len(sent) != 1 || sent[0].Method != http.MethodPut || !strings.HasPrefix(sent[0].Path, before) || !strings.HasSuffix(sent[0].Path, after) {
		t.Fatalf("requests = %v, want one PUT %s<id>%s", node.lines(), before, after)
	}
	doc := decode(t, sent[0].Body)
	if id := strings.TrimSuffix(strings.TrimPrefix(sent[0].Path, before), after); doc["event_id"] != id {
		t.Errorf("event_id = %v, want the document id %q", doc["event_id"], id)
	}
}

func TestTheJobAnswersForEachReply(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "created", status: http.StatusCreated, body: "{}"},
		{name: "already written by an earlier attempt", status: http.StatusConflict, body: `{"error":{"reason":"version conflict"}}`},
		{name: "refused", status: http.StatusInternalServerError, body: `{"error":{"reason":"shard failed"}}`, want: "shard failed"},
		{name: "no write alias yet", status: http.StatusNotFound, body: `{"error":{"reason":"is not an alias"}}`, want: "elastic-audit:setup"},
		{name: "rejected by the mapping", status: http.StatusBadRequest, body: `{"error":{"reason":"strict_dynamic_mapping_exception"}}`, want: "strict_dynamic_mapping_exception"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			node := &es{answer: func(string, string) (int, string) { return test.status, test.body }}
			client := newApp(t, node, nil)
			job := audit.IndexDocument{Log: "activity_logs", ID: "01ABC", Document: json.RawMessage(`{"action":"x"}`)}

			err := job.Handle(client.Context())

			switch {
			case test.want == "" && err != nil:
				t.Fatalf("got %v, want no error", err)
			case test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)):
				t.Fatalf("got %v, want an error containing %q", err, test.want)
			}
			// require_alias keeps Elasticsearch from creating an index named
			// like the alias when setup has not run yet.
			want := request{http.MethodPut, "/app_logs_activity_logs_write/_create/01ABC?require_alias=true", `{"action":"x"}`}
			if sent := node.sent(); len(sent) != 1 || sent[0] != want {
				t.Errorf("requests = %v, want %v", sent, want)
			}
		})
	}
}
