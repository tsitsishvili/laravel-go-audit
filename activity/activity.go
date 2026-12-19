// Package activity records who changed what, by hand and from model events,
// as the activity_logs log of the audit package.
package activity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	laravel "go.laravel.com"
	"go.laravel.com/auth"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/redact"
)

// LogName is the name of the log in the audit package.
const LogName = "activity_logs"

// maxRetentionDays is the largest value the retention_days field holds.
const maxRetentionDays = 32767

// Actor is who did something. Type is free text, such as user or system.
type Actor struct {
	Type string
	ID   string
}

// Entity is what it was done to. Type is free text, such as order.
type Entity struct {
	Type string
	ID   string
}

// Change is one field's value before and after.
type Change struct {
	Old any `json:"old"`
	New any `json:"new"`
}

// Event is one activity record.
type Event struct {
	// Action names what happened, such as order.status_updated.
	Action string
	// Actor is who did it. Left empty, it is the signed-in user (type user),
	// or system when nobody is signed in.
	Actor Actor
	// Entity is what it was done to.
	Entity Entity
	// Changes are the fields that changed. Each passes the redactor.
	Changes map[string]Change
	// Metadata is anything else worth keeping. It passes the redactor, and it
	// is stored but not searchable.
	Metadata map[string]any
	// Err marks the action as failed and records the error's type and its
	// message with credentials removed.
	Err error
	// RetentionDays keeps this record that many days, from 1 to 32767,
	// instead of the configured number.
	RetentionDays int
	// Forever keeps this record until its index is deleted. Don't set it
	// together with RetentionDays.
	Forever bool
}

// Config is the activity log's settings.
type Config struct {
	// Enabled is ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED, on unless set. When it
	// is off nothing is recorded.
	Enabled bool
	// RetentionDays is how long a record is kept.
	// ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS sets it, and it is 360
	// unless set.
	RetentionDays int
	// Forever keeps records until their index is deleted.
	// ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER sets it.
	Forever bool
	// Redaction adds to the redactor's built-in names.
	Redaction redact.Rules
}

// Activity is an application's activity log.
type Activity struct {
	cfg      Config
	redactor *redact.Redactor
}

// Option changes what [Install] installs.
type Option func(in *install)

type install struct {
	configure []func(cfg *Config)
	listeners []laravel.Listener
	errors    []error
}

// Configure changes the settings read from the environment.
func Configure(change func(cfg *Config)) Option {
	return func(in *install) { in.configure = append(in.configure, change) }
}

// Install adds the activity log to the audit package:
//
//	audit.New(activity.Install(activity.Model[models.Order]()))
func Install(options ...Option) func(cfg *audit.Config) {
	return func(cfg *audit.Config) {
		env := cfg.App.Env()
		settings := Config{
			Enabled:       env.Bool("ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED", true),
			RetentionDays: env.Int("ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS", 360),
			Forever:       env.Bool("ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER", false),
		}
		var in install
		for _, option := range options {
			option(&in)
		}
		for _, change := range in.configure {
			change(&settings)
		}
		if !settings.Forever && (settings.RetentionDays < 1 || settings.RetentionDays > maxRetentionDays) {
			in.errors = append(in.errors, fmt.Errorf(
				"ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS is %d: use 1 to %d, or turn ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER on",
				settings.RetentionDays, maxRetentionDays,
			))
		}

		cfg.Errors = append(cfg.Errors, in.errors...)
		cfg.Logs = append(cfg.Logs, audit.Log{Name: LogName, SchemaVersion: 4, Properties: properties()})
		cfg.App.Services(&Activity{cfg: settings, redactor: redact.New(settings.Redaction)})
		cfg.App.Listeners(in.listeners...)
	}
}

// properties are the activity log's own mapping, as in the Laravel package.
func properties() map[string]any {
	keyword := map[string]any{"type": "keyword"}
	pair := func() map[string]any {
		return map[string]any{"properties": map[string]any{"type": keyword, "id": keyword}}
	}
	stored := func() map[string]any { return map[string]any{"type": "object", "enabled": false} }

	return map[string]any{
		"actor":    pair(),
		"action":   keyword,
		"entity":   pair(),
		"changes":  stored(),
		"metadata": stored(),
	}
}

// From returns the Activity that ctx's application installed.
func From(ctx context.Context) *Activity {
	return laravel.ServicesOf[*Activity](ctx)
}

// Record writes one activity record. Changes, metadata and the error message
// pass the redactor before anything is queued.
//
// Record never fails the caller: a record that can't be written, or that
// panics while it is built, is passed to Laravel's error reporting. Inside a
// database transaction pass the transaction's ctx, so a rollback discards the
// record.
//
// Like every Laravel package's From, Record panics when ctx does not carry an
// application that installed the activity log. That is a mistake in the
// application's setup, not in one record.
func Record(ctx context.Context, event Event) {
	a := From(ctx)
	defer reportPanic(ctx, event.Action)
	if err := a.record(ctx, event); err != nil {
		laravel.Report(ctx, fmt.Errorf("activity: the record %q was not written: %w", event.Action, err))
	}
}

// reportPanic, deferred, turns a panic while a record is built into a report.
func reportPanic(ctx context.Context, action string) {
	if fault := recover(); fault != nil {
		laravel.Report(ctx, fmt.Errorf("activity: the record %q was not written: panic: %v", action, fault))
	}
}

func (a *Activity) record(ctx context.Context, event Event) error {
	if !a.cfg.Enabled {
		return nil
	}
	if event.Action == "" {
		return errors.New("it has no action")
	}

	retention := a.cfg.RetentionDays
	switch {
	case event.Forever && event.RetentionDays != 0:
		return errors.New("it sets both RetentionDays and Forever")
	case event.RetentionDays < 0 || event.RetentionDays > maxRetentionDays:
		return fmt.Errorf("its RetentionDays is %d: use 1 to %d", event.RetentionDays, maxRetentionDays)
	case event.Forever, event.RetentionDays == 0 && a.cfg.Forever:
		retention = 0
	case event.RetentionDays != 0:
		retention = event.RetentionDays
	}

	actor := event.Actor
	if actor == (Actor{}) {
		actor = Actor{Type: "system"}
		if id := auth.ID(ctx); id != "" {
			actor = Actor{Type: "user", ID: id}
		}
	}
	who := map[string]any{"type": actor.Type}
	if actor.ID != "" {
		who["id"] = actor.ID
	}

	// Through JSON, so that the redactor sees every nested value as a plain
	// map or list, whatever type the caller passed.
	changes, err := plain(event.Changes)
	if err != nil {
		return fmt.Errorf("its changes can't be stored as JSON: %w", err)
	}
	changes = a.redactor.Fields(changes)
	for field, value := range changes {
		// A masked field keeps the old and new shape.
		if value == redact.Mask {
			changes[field] = map[string]any{"old": redact.Mask, "new": redact.Mask}
		}
	}
	metadata, err := plain(event.Metadata)
	if err != nil {
		return fmt.Errorf("its metadata can't be stored as JSON: %w", err)
	}

	fields := map[string]any{
		"action":   event.Action,
		"actor":    who,
		"entity":   map[string]any{"type": event.Entity.Type, "id": event.Entity.ID},
		"changes":  changes,
		"metadata": a.redactor.Fields(metadata),
		"success":  event.Err == nil,
	}
	// A record kept forever has no retention_days, as in the Laravel package.
	if retention != 0 {
		fields["retention_days"] = retention
	}
	if event.Err != nil {
		fields["error"] = map[string]any{
			"class":   fmt.Sprintf("%T", event.Err),
			"message": a.redactor.Message(event.Err.Error()),
		}
	}

	return audit.From(ctx).Write(ctx, LogName, fields)
}

// plain returns value as the maps, lists and scalars that JSON decodes to. A
// nil or empty value is an empty object.
func plain(value any) (map[string]any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if string(raw) == "null" {
		return out, nil
	}
	// Numbers keep their digits: a float64 rounds an integer above 2^53.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	return out, decoder.Decode(&out)
}
