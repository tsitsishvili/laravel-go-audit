package httplog

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"sync"
	"time"

	"go.laravel.com/web"
)

// Incoming is route middleware that records each webhook the route receives:
//
//	route.Post("/webhooks/delivery", delivery.Callback).
//		Middleware(httplog.Incoming{Provider: "delivery", Event: "status_callback"})
//
// The handler still reads the body as usual. It names what the webhook is
// about with [Describe]. The record is queued after the response is sent. A
// handler that fails or panics is recorded with its error and the status of
// the error page Laravel answers with.
type Incoming struct {
	// Provider names the third party that sends the webhook. Required.
	Provider string
	// Event names what the webhook reports. Required.
	Event string
}

// Subject is what a webhook is about. Name it from trusted code, such as the
// order the handler looked up, never from the webhook's own fields unchecked.
type Subject struct {
	Entity     Entity
	ExternalID string
	UserID     string
}

type subjectKey struct{}

// subjectOf holds what the handler said a webhook is about.
type subjectOf struct {
	mu      sync.Mutex
	subject Subject
}

// Describe says what the webhook being handled is about. Outside a route with
// [Incoming] it does nothing.
func Describe(ctx context.Context, subject Subject) {
	if holder, ok := ctx.Value(subjectKey{}).(*subjectOf); ok {
		holder.mu.Lock()
		holder.subject = subject
		holder.mu.Unlock()
	}
}

// Handle records the webhook r and passes it on.
func (m Incoming) Handle(r *web.Request, next web.Next) *web.Response {
	h := From(r)
	if !h.sampled() {
		return next(r)
	}

	start := time.Now()
	var body []byte
	if !multipartForm(r.Header) {
		// One byte over the limit, so a body over it is known to be one.
		// PeekBody leaves the body whole for the handler and its limits.
		body, _ = r.PeekBody(h.cfg.BodyCaptureMaxBytes + 1)
		body = bytes.Clone(body)
	}
	holder := &subjectOf{}
	r = r.WithContext(context.WithValue(r.Context(), subjectKey{}, holder))

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	x := exchange{
		direction: "incoming",
		method:    r.Method,
		url:       (&url.URL{Scheme: scheme, Host: r.Host, Path: r.URL.Path}).String(),
		attempts:  1,
		request:   message{headers: r.Header.Clone(), body: body},
	}
	// Laravel recovers a handler's panic itself, so next always answers: with
	// an error page whose Cause is the failure, when the handler failed.
	res := next(r)
	x.latency = time.Since(start)
	x.status = http.StatusOK
	if res != nil {
		if res.Status != 0 {
			x.status = res.Status
		}
		x.err = res.Cause()
		// Copies: Laravel goes on writing the response while the record is
		// built.
		x.response = message{headers: res.Header.Clone(), body: bytes.Clone(res.Body)}
	}
	holder.mu.Lock()
	subject := holder.subject
	holder.mu.Unlock()
	x.call = Call{Provider: m.Provider, Event: m.Event, Entity: subject.Entity, ExternalID: subject.ExternalID, UserID: subject.UserID}
	// Background keeps the request's id and outlives its context, which ends
	// with the response.
	r.Background(func(ctx context.Context) error {
		h.write(ctx, x)

		return nil
	})

	return res
}
