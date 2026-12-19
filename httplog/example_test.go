package httplog_test

import (
	"context"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/httpclient"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/httplog"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// The examples compile with the tests but do not run: each needs an
// application, which a handler, job or command receives in its context.

// Listing Install in the audit package turns the HTTP log on.
func ExampleInstall() {
	_ = laravel.Options{
		Packages: []laravel.Package{
			elastic.New(),
			audit.New(httplog.Install()),
		},
	}
}

// Configure sets what only code can: the payment providers whose bodies are
// not stored, and names to mask in headers and bodies.
func ExampleConfigure() {
	_ = audit.New(httplog.Install(httplog.Configure(func(cfg *httplog.Config) {
		cfg.PaymentProviders = []string{"stripe", "tbc"}
		cfg.Redaction.Headers.Block = []string{"X-Tenant"}
		cfg.Redaction.Body.Block = []string{"internal_note"}
	})))
}

// Via wraps the httpclient client you would use anyway. It returns what the
// client returns, and a failure to record never changes that.
func ExampleVia() {
	charge := func(ctx context.Context, key, orderID, intentID string, payload map[string]any) (int, error) {
		res, err := httplog.Via(httpclient.Token(key).JSON(payload), httplog.Call{
			Provider:   "stripe",
			Event:      "payment_charge",
			Entity:     httplog.Entity{Type: "order", ID: orderID},
			ExternalID: intentID,
		}).Post(ctx, "https://api.stripe.com/v1/payment_intents")
		if err != nil {
			return 0, err
		}

		return res.Status, nil
	}

	_ = charge
}

// A call the client retries is one record: attempt holds the number of
// attempts, and http.latency_ms the time the whole call took.
func ExampleClient_Get() {
	track := func(ctx context.Context, shipment string) (*httpclient.Response, error) {
		return httplog.Via(httpclient.Retry(3, time.Second), httplog.Call{
			Provider: "delivery",
			Event:    "shipment_status",
			Entity:   httplog.Entity{Type: "shipment", ID: shipment},
		}).Get(ctx, "https://api.delivery.example/v1/shipments/"+shipment)
	}

	_ = track
}

// Incoming records each webhook a route receives. Webhooks belong in the
// Bare routes, which have no session and no CSRF check. The handler names
// what the webhook is about with Describe, from what it looked up itself.
func ExampleIncoming() {
	findOrder := func(ctx context.Context, id string) (string, error) { return id, nil }

	webhooks := func(route *routing.Router, _ *config.Config) {
		route.Post("/webhooks/delivery", func(r *web.Request) *web.Response {
			order, err := findOrder(r, r.FormValue("order"))
			if err != nil {
				return web.Fail(err)
			}
			httplog.Describe(r, httplog.Subject{Entity: httplog.Entity{Type: "order", ID: order}})

			return web.Text("ok")
		}).Middleware(httplog.Incoming{Provider: "delivery", Event: "status_callback"})
	}

	_ = laravel.Routes{Bare: webhooks}
}
