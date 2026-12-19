package httplog

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclient"
)

// Client sends calls through an [httpclient.Client] and records each one.
// Make it with [Via].
type Client struct {
	client *httpclient.Client
	call   Call
}

// Via returns a client that records every call it sends, described by call,
// as one record:
//
//	res, err := httplog.Via(httpclient.Token(key).JSON(payload), httplog.Call{
//		Provider: "stripe",
//		Event:    "payment_charge",
//		Entity:   httplog.Entity{Type: "order", ID: id},
//	}).Post(ctx, url)
//
// It returns what client returns. A call that is not recorded, because the log
// is off, the call was not sampled or the record failed, is made all the same.
func Via(client *httpclient.Client, call Call) *Client {
	return &Client{client: client, call: call}
}

// Get sends a GET request, following [Client.Send].
func (c *Client) Get(ctx context.Context, url string) (*httpclient.Response, error) {
	return c.Send(ctx, http.MethodGet, url)
}

// Post sends a POST request, following [Client.Send].
func (c *Client) Post(ctx context.Context, url string) (*httpclient.Response, error) {
	return c.Send(ctx, http.MethodPost, url)
}

// Put sends a PUT request, following [Client.Send].
func (c *Client) Put(ctx context.Context, url string) (*httpclient.Response, error) {
	return c.Send(ctx, http.MethodPut, url)
}

// Patch sends a PATCH request, following [Client.Send].
func (c *Client) Patch(ctx context.Context, url string) (*httpclient.Response, error) {
	return c.Send(ctx, http.MethodPatch, url)
}

// Delete sends a DELETE request, following [Client.Send].
func (c *Client) Delete(ctx context.Context, url string) (*httpclient.Response, error) {
	return c.Send(ctx, http.MethodDelete, url)
}

// Send sends a request with method to url, as [httpclient.Client.Send] does,
// and records it once it is answered or has failed: the request as the last
// attempt sent it, the response, the number of attempts, and the time the
// whole call took.
//
// The record is queued even when ctx has ended, which may be what ended the
// call, and outside any database transaction in ctx, because the call
// happened whether or not the transaction commits. On SQLite it is queued
// when the transaction commits, and lost if it rolls back.
func (c *Client) Send(ctx context.Context, method, url string) (*httpclient.Response, error) {
	h := From(ctx)
	if !h.sampled() {
		return c.client.Send(ctx, method, url)
	}

	var mu sync.Mutex
	x := exchange{direction: "outgoing", call: c.call, method: strings.ToUpper(method), url: url}
	// Added last, so it sees the request as the client's own hooks left it.
	client := c.client.BeforeSending(func(req *http.Request) error {
		var body []byte
		if !multipartForm(req.Header) {
			body = peek(req, h.cfg.BodyCaptureMaxBytes)
		}
		mu.Lock()
		defer mu.Unlock()
		x.attempts++
		x.url = req.URL.String()
		x.traceparent = req.Header.Get("traceparent")
		x.request = message{headers: req.Header.Clone(), body: body}

		return nil
	})

	start := time.Now()
	res, err := client.Send(ctx, method, url)
	latency := time.Since(start)

	mu.Lock()
	defer mu.Unlock()
	x.latency = latency
	answer := res
	var failed *httpclient.StatusError
	var connection *httpclient.ConnectionError
	switch {
	// A status the client was told to fail on: the status is the record's
	// failure, as in the Laravel package.
	case errors.As(err, &failed):
		if answer == nil {
			answer = failed.Response
		}
	case err != nil:
		x.err = err
		x.timedOut = errors.As(err, &connection) && connection.Timeout() || errors.Is(err, context.DeadlineExceeded)
	}
	if answer != nil {
		x.status = answer.Status
		x.response = message{headers: answer.Header, body: answer.Body}
	}
	h.write(recordContext(ctx), x)

	return res, err
}

// recordContext is the context an outgoing call's record is queued with.
func recordContext(ctx context.Context) context.Context {
	ctx = context.WithoutCancel(ctx)
	// SQLite has one writer, which is the transaction itself, so a record
	// queued outside it would wait for a lock it can't get.
	if db.InTransaction(ctx) && db.From(ctx).Dialect() == db.SQLite {
		return ctx
	}

	return db.Outside(ctx)
}

// peek returns up to limit+1 bytes of a request's body without consuming it,
// so that a body over the limit is known to be one.
func peek(req *http.Request, limit int) []byte {
	if req.Body == nil || req.Body == http.NoBody {
		return nil
	}
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil
		}
		defer body.Close()
		read, _ := io.ReadAll(io.LimitReader(body, int64(limit)+1))

		return read
	}
	read, _ := io.ReadAll(io.LimitReader(req.Body, int64(limit)+1))
	req.Body = readCloser{io.MultiReader(bytes.NewReader(read), req.Body), req.Body}

	return read
}

// readCloser reads from a reader and closes a closer.
type readCloser struct {
	io.Reader
	io.Closer
}
