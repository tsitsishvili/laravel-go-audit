// Package httplog records the calls an application makes to third-party APIs
// and the webhooks it receives, as the http_logs log of the audit package.
// Headers and bodies pass the redactor before anything is queued.
package httplog

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/redact"
)

// LogName is the name of the log in the audit package.
const LogName = "http_logs"

// maxRetentionDays is the largest value the retention_days field holds.
const maxRetentionDays = 32767

// Entity is what a call is about, such as an order. Type is free text.
type Entity struct {
	Type string
	ID   string
}

// Call describes an outgoing call. Set it from your own code, never from
// request input, or a caller could forge what the log says.
type Call struct {
	// Provider names the third party, such as stripe. Required.
	Provider string
	// Event names what the call does, such as payment_charge. Required.
	Event string
	// Entity is what the call is about. Without a type it is none.
	Entity Entity
	// ExternalID is the provider's own id for it, such as a payment intent.
	ExternalID string
	// UserID is the user the call is made for.
	UserID string
	// RetentionDays keeps this record that many days, from 1 to 32767,
	// instead of the configured number.
	RetentionDays int
	// Forever keeps this record until its index is deleted. Don't set it
	// together with RetentionDays.
	Forever bool
}

// Body modes for bodies that are stored only on request.
const (
	// Metadata stores no body: only its keyed hash, or nothing.
	Metadata = "metadata"
	// Preview stores the body as it is.
	Preview = "preview"
)

// Config is the HTTP log's settings.
type Config struct {
	// Enabled is ELASTIC_AUDIT_HTTP_LOGS_ENABLED, on unless set. When it is
	// off calls are made but not recorded.
	Enabled bool
	// SampleRate is the share of calls recorded, from 0 to 1.
	// ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE sets it, and it is 1 unless set.
	SampleRate float64
	// RetentionDays is how long a record is kept.
	// ELASTIC_AUDIT_HTTP_LOGS_RETENTION_DAYS sets it, and it is 360 unless set.
	RetentionDays int
	// Forever keeps records until their index is deleted.
	// ELASTIC_AUDIT_HTTP_LOGS_RETAIN_FOREVER sets it.
	Forever bool
	// BodyPreviewBytes is the length of a stored body's preview.
	// ELASTIC_AUDIT_HTTP_LOGS_BODY_PREVIEW_BYTES sets it, and it is 4096
	// unless set.
	BodyPreviewBytes int
	// BodyMaxBytes is the largest masked body stored whole; a longer one
	// keeps only its preview and hash. ELASTIC_AUDIT_HTTP_LOGS_BODY_MAX_BYTES
	// sets it, and it is 32768 unless set.
	BodyMaxBytes int
	// BodyCaptureMaxBytes is the largest body looked at; a larger one is
	// stored headers only. ELASTIC_AUDIT_HTTP_LOGS_BODY_CAPTURE_MAX_BYTES
	// sets it, and it is 1048576 unless set.
	BodyCaptureMaxBytes int
	// UndecodableBodyMode decides what is stored of a body that is neither
	// JSON nor a form, such as XML or text, which can't be masked by field
	// name: Metadata (its keyed hash) or Preview (the body as it is).
	// ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE sets it.
	UndecodableBodyMode string
	// PaymentBodyMode decides what is stored of a payment provider's bodies:
	// Metadata (nothing) or Preview (as any other body).
	// ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE sets it.
	PaymentBodyMode string
	// PaymentProviders lists the providers whose bodies follow
	// PaymentBodyMode.
	PaymentProviders []string
	// Redaction adds to the redactor's built-in header and body names.
	Redaction redact.HTTPRules
}

// HTTPLog is an application's HTTP log.
type HTTPLog struct {
	cfg      Config
	redactor *redact.HTTP
	hashKey  string
}

// Option changes what [Install] installs.
type Option func(in *install)

type install struct {
	configure []func(cfg *Config)
}

// Configure changes the settings read from the environment.
func Configure(change func(cfg *Config)) Option {
	return func(in *install) { in.configure = append(in.configure, change) }
}

// Install adds the HTTP log to the audit package:
//
//	audit.New(httplog.Install())
func Install(options ...Option) func(cfg *audit.Config) {
	return func(cfg *audit.Config) {
		env := cfg.App.Env()
		settings := Config{
			Enabled: env.Bool("ELASTIC_AUDIT_HTTP_LOGS_ENABLED", true),
			SampleRate: env.Value("ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE", 1.0, func(value string) (float64, error) {
				rate, err := strconv.ParseFloat(value, 64)
				if err != nil {
					return 0, errors.New("isn't a number from 0 to 1")
				}

				return rate, nil
			}),
			RetentionDays:       env.Int("ELASTIC_AUDIT_HTTP_LOGS_RETENTION_DAYS", 360),
			Forever:             env.Bool("ELASTIC_AUDIT_HTTP_LOGS_RETAIN_FOREVER", false),
			BodyPreviewBytes:    env.Int("ELASTIC_AUDIT_HTTP_LOGS_BODY_PREVIEW_BYTES", 4096),
			BodyMaxBytes:        env.Int("ELASTIC_AUDIT_HTTP_LOGS_BODY_MAX_BYTES", 32768),
			BodyCaptureMaxBytes: env.Int("ELASTIC_AUDIT_HTTP_LOGS_BODY_CAPTURE_MAX_BYTES", 1048576),
			UndecodableBodyMode: env.String("ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE", Metadata),
			PaymentBodyMode:     env.String("ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE", Metadata),
		}
		var in install
		for _, option := range options {
			option(&in)
		}
		for _, change := range in.configure {
			change(&settings)
		}

		cfg.Errors = append(cfg.Errors, check(settings)...)
		cfg.Logs = append(cfg.Logs, audit.Log{Name: LogName, SchemaVersion: 5, Properties: properties()})
		cfg.App.Services(&HTTPLog{
			cfg:      settings,
			redactor: redact.NewHTTP(settings.Redaction),
			hashKey:  hashKey(cfg.App.Config().App.Key),
		})
	}
}

// check reports every setting that can never work.
func check(cfg Config) []error {
	var problems []error
	if !(cfg.SampleRate >= 0 && cfg.SampleRate <= 1) {
		problems = append(problems, fmt.Errorf("ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE is %v: use a number from 0 to 1", cfg.SampleRate))
	}
	if !cfg.Forever && (cfg.RetentionDays < 1 || cfg.RetentionDays > maxRetentionDays) {
		problems = append(problems, fmt.Errorf(
			"ELASTIC_AUDIT_HTTP_LOGS_RETENTION_DAYS is %d: use 1 to %d, or turn ELASTIC_AUDIT_HTTP_LOGS_RETAIN_FOREVER on",
			cfg.RetentionDays, maxRetentionDays,
		))
	}
	for _, size := range []struct {
		name  string
		value int
	}{
		{"ELASTIC_AUDIT_HTTP_LOGS_BODY_PREVIEW_BYTES", cfg.BodyPreviewBytes},
		{"ELASTIC_AUDIT_HTTP_LOGS_BODY_MAX_BYTES", cfg.BodyMaxBytes},
		{"ELASTIC_AUDIT_HTTP_LOGS_BODY_CAPTURE_MAX_BYTES", cfg.BodyCaptureMaxBytes},
	} {
		if size.value < 0 {
			problems = append(problems, fmt.Errorf("%s is %d: use 0 or more", size.name, size.value))
		}
	}
	for _, mode := range []struct{ name, value string }{
		{"ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE", cfg.UndecodableBodyMode},
		{"ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE", cfg.PaymentBodyMode},
	} {
		if mode.value != Metadata && mode.value != Preview {
			problems = append(problems, fmt.Errorf("%s is %q: use metadata or preview", mode.name, mode.value))
		}
	}

	return problems
}

// hashKey derives the key of a body's hash from the application's key, as the
// Laravel package does, so that the application's key is used for nothing
// but encryption. Without an application key there is no hash.
func hashKey(appKey string) string {
	if appKey == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(appKey))
	mac.Write([]byte("elastic-audit.body-hash"))

	return hex.EncodeToString(mac.Sum(nil))
}

// properties are the HTTP log's own mapping, as in the Laravel package.
func properties() map[string]any {
	keyword := func() map[string]any { return map[string]any{"type": "keyword"} }
	typed := func(kind string) map[string]any { return map[string]any{"type": kind} }
	object := func(properties map[string]any) map[string]any { return map[string]any{"properties": properties} }
	payload := func() map[string]any {
		return object(map[string]any{
			"headers":        map[string]any{"type": "object", "enabled": false},
			"body":           map[string]any{"type": "object", "enabled": false},
			"body_preview":   typed("text"),
			"body_hash":      keyword(),
			"body_truncated": typed("boolean"),
		})
	}

	return map[string]any{
		"provider":   keyword(),
		"event_type": keyword(),
		"direction":  keyword(),
		"user_id":    keyword(),
		"attempt":    typed("short"),
		"http": object(map[string]any{
			"method":       keyword(),
			"url":          map[string]any{"type": "keyword", "index": false},
			"host":         keyword(),
			"path":         keyword(),
			"status_code":  typed("short"),
			"status_class": keyword(),
			"latency_ms":   typed("integer"),
			"timed_out":    typed("boolean"),
		}),
		"entity":   object(map[string]any{"type": keyword(), "id": keyword()}),
		"external": object(map[string]any{"id": keyword()}),
		"request":  payload(),
		"response": payload(),
	}
}

// From returns the HTTPLog that ctx's application installed.
func From(ctx context.Context) *HTTPLog {
	return laravel.ServicesOf[*HTTPLog](ctx)
}

// sampled reports whether this call is recorded.
func (h *HTTPLog) sampled() bool {
	return h.cfg.Enabled && (h.cfg.SampleRate >= 1 || rand.Float64() < h.cfg.SampleRate)
}

// message is one side of an exchange as it was sent.
type message struct {
	headers http.Header
	body    []byte
}

// exchange is one call or webhook, before redaction.
type exchange struct {
	direction   string
	call        Call
	method      string
	url         string
	status      int // 0 when no response came
	latency     time.Duration
	attempts    int
	timedOut    bool
	err         error // stored as the record's error; nil for a failed status
	traceparent string
	request     message
	response    message
}

// write queues the record of an exchange. It never fails or panics into the
// call or webhook it records: anything that goes wrong is reported.
func (h *HTTPLog) write(ctx context.Context, x exchange) {
	defer func() {
		if fault := recover(); fault != nil {
			laravel.Report(ctx, fmt.Errorf("httplog: the %s %s record was not written: panic: %v", x.call.Provider, x.call.Event, fault))
		}
	}()
	if err := h.record(ctx, x); err != nil {
		laravel.Report(ctx, fmt.Errorf("httplog: the %s %s record was not written: %w", x.call.Provider, x.call.Event, err))
	}
}

func (h *HTTPLog) record(ctx context.Context, x exchange) error {
	call := x.call
	if call.Provider == "" || call.Event == "" {
		return errors.New("it has no Provider or no Event")
	}
	retention := h.cfg.RetentionDays
	switch {
	case call.Forever && call.RetentionDays != 0:
		return errors.New("it sets both RetentionDays and Forever")
	case call.RetentionDays < 0 || call.RetentionDays > maxRetentionDays:
		return fmt.Errorf("its RetentionDays is %d: use 1 to %d", call.RetentionDays, maxRetentionDays)
	case call.Forever, call.RetentionDays == 0 && h.cfg.Forever:
		retention = 0
	case call.RetentionDays != 0:
		retention = call.RetentionDays
	}

	request := map[string]any{
		"method":    x.method,
		"url":       redact.URL(x.url),
		"host":      "",
		"path":      "/",
		"timed_out": x.timedOut,
		// Rounded, as in the Laravel package.
		"latency_ms": (x.latency + time.Millisecond/2).Milliseconds(),
	}
	if u, err := url.Parse(x.url); err == nil {
		request["host"], request["path"] = u.Hostname(), cmp.Or(u.Path, "/")
	}
	if x.status > 0 {
		request["status_code"] = x.status
		request["status_class"] = fmt.Sprintf("%dxx", x.status/100)
	}

	// A payment provider's bodies are stored only on request.
	withBodies := h.cfg.PaymentBodyMode == Preview || !slices.Contains(h.cfg.PaymentProviders, call.Provider)
	fields := map[string]any{
		"provider":   call.Provider,
		"event_type": call.Event,
		"direction":  x.direction,
		"attempt":    max(x.attempts, 1),
		"success":    x.err == nil && x.status > 0 && x.status < http.StatusBadRequest,
		"http":       request,
		// As the Laravel package writes a call without an entity.
		"entity":   map[string]any{"type": cmp.Or(call.Entity.Type, "none"), "id": cmp.Or(call.Entity.ID, "unknown")},
		"request":  h.payload(x.request, withBodies),
		"response": h.payload(x.response, withBodies),
	}
	// A record kept forever has no retention_days, as in the Laravel package.
	if retention != 0 {
		fields["retention_days"] = retention
	}
	if call.UserID != "" {
		fields["user_id"] = call.UserID
	}
	if call.ExternalID != "" {
		fields["external"] = map[string]any{"id": call.ExternalID}
	}
	if x.traceparent != "" {
		fields["trace"] = map[string]any{"traceparent": x.traceparent}
	}
	if x.err != nil {
		fields["error"] = map[string]any{
			"class":   fmt.Sprintf("%T", x.err),
			"message": h.redactor.Body.Message(x.err.Error()),
		}
	}

	return audit.From(ctx).Write(ctx, LogName, fields)
}

// multipartForm reports whether a message is a multipart form, whose body the
// Laravel package never stores: its files can't be masked by field name.
func multipartForm(headers http.Header) bool {
	return strings.Contains(strings.ToLower(headers.Get("Content-Type")), "multipart/form-data")
}

// payload is what is stored of one side of an exchange.
func (h *HTTPLog) payload(m message, withBody bool) map[string]any {
	body := m.body
	if !withBody {
		body = nil
	}
	p := h.redactor.Payload(m.headers, body, redact.PayloadOptions{
		MaxBytes:         h.cfg.BodyMaxBytes,
		PreviewBytes:     h.cfg.BodyPreviewBytes,
		CaptureMaxBytes:  h.cfg.BodyCaptureMaxBytes,
		StoreUndecodable: h.cfg.UndecodableBodyMode == Preview,
		HashKey:          h.hashKey,
	})
	stored := map[string]any{"headers": p.Headers, "body_truncated": p.Truncated}
	if p.Body != nil {
		stored["body"] = p.Body
	}
	if p.Preview != "" {
		stored["body_preview"] = p.Preview
	}
	if p.Hash != "" {
		stored["body_hash"] = p.Hash
	}

	return stored
}
