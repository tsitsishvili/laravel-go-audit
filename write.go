package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/queue"
	"go.laravel.com/str"
	"go.laravel.com/web"
	"go.opentelemetry.io/otel/trace"
)

// Write queues one document of the named log. To fields it adds the ones every
// log has: @timestamp, event_id, schema_version, service and execution, and
// from ctx request_id and trace. A field in fields wins over one of these;
// where both are objects, such as execution, their keys are merged.
//
// The queue stores the document as plain JSON, so fields must hold no secret.
//
// On the sync queue connection the document is written to Elasticsearch
// before Write returns, once and without retries, and a failure to write
// comes back as Write's error. A caller should report that error and carry
// on: a failed audit write must not fail the work being audited.
func (a *Audit) Write(ctx context.Context, log string, fields map[string]any) error {
	target, ok := a.Log(log)
	if !ok {
		return fmt.Errorf("audit: the log %q is not installed: add it to Config.Logs", log)
	}

	id := str.ULID()
	doc := map[string]any{
		"@timestamp":     date.Now(ctx).UTC().Format("2006-01-02T15:04:05.000Z"),
		"event_id":       id,
		"schema_version": target.SchemaVersion,
		"service":        map[string]any{"name": a.service, "environment": a.environment},
		"execution":      execution(ctx),
	}
	if request := web.RequestID(ctx); request != "" {
		doc["request_id"] = request
	}
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		doc["trace"] = map[string]any{"id": span.TraceID().String(), "span_id": span.SpanID().String()}
	}
	for key, value := range fields {
		own, isObject := value.(map[string]any)
		core, wasObject := doc[key].(map[string]any)
		if isObject && wasObject {
			maps.Copy(core, own)

			continue
		}
		doc[key] = value
	}
	if own, ok := doc["event_id"].(string); ok && own != "" {
		id = own
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("audit: the %s document can't be stored as JSON: %w", log, err)
	}
	job := IndexDocument{Log: log, ID: id, Document: raw}
	if a.cfg.Queue != "" {
		_, err = queue.OnQueue(a.cfg.Queue).Dispatch(ctx, job)
	} else {
		_, err = queue.Dispatch(ctx, job)
	}
	if err != nil {
		return fmt.Errorf("audit: the %s document was not queued or written: %w", log, err)
	}

	return nil
}

// execution says where the document was written from. Laravel Go 0.2 lets a
// package see only whether a request is running, so a job, a command and a
// scheduled task are all "unknown" unless the caller passes execution fields.
func execution(ctx context.Context) map[string]any {
	if web.RequestID(ctx) != "" {
		return map[string]any{"type": "http"}
	}

	return map[string]any{"type": "unknown"}
}

// IndexDocument is the queued job that writes one document to Elasticsearch.
type IndexDocument struct {
	Log      string          `json:"log"`
	ID       string          `json:"id"`
	Document json.RawMessage `json:"document"`
}

// JobOptions retries a failed write with a growing wait.
func (IndexDocument) JobOptions() queue.Options {
	return queue.Options{
		Tries:   5,
		Backoff: []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute},
	}
}

// Handle writes the document through the log's write alias.
//
// shortcut: one request for each document; batch them with the bulk API when
// the volume asks for it.
func (j IndexDocument) Handle(ctx context.Context) error {
	target, ok := From(ctx).Log(j.Log)
	if !ok {
		return fmt.Errorf("audit: the log %q of a queued document is no longer installed", j.Log)
	}

	// require_alias: without it, a write before setup makes Elasticsearch
	// create a plain index named like the alias, and setup can never run.
	path := "/" + target.WriteAlias + "/_create/" + url.PathEscape(j.ID) + "?require_alias=true"
	status, answer, err := call(ctx, http.MethodPut, path, j.Document)
	switch {
	case err != nil:
		return err
	case status == http.StatusNotFound:
		return fmt.Errorf("audit: the write alias %s of the log %s does not exist: run elastic-audit:setup", target.WriteAlias, j.Log)
	// The id is the event's, so a conflict means an earlier attempt wrote it.
	case status == http.StatusConflict:
		return nil
	case status >= http.StatusMultipleChoices:
		return refused(http.MethodPut, path, status, answer)
	}

	return nil
}
