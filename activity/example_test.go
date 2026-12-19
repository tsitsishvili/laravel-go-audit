package activity_test

import (
	"context"
	"strconv"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/web"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/activity"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// The examples compile with the tests but do not run: each needs an
// application, which a handler, job or command receives in its context.

// Shipment is a model as an application would write it. The json:"-" tag
// stores Address in every record as [REDACTED].
type Shipment struct {
	ID        int64
	Status    string
	Carrier   string
	Address   string `json:"-"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Install the activity log in the audit package, with the models to record.
func ExampleInstall() {
	_ = laravel.Options{
		Packages: []laravel.Package{
			elastic.New(),
			audit.New(activity.Install(
				activity.Model[Shipment](),
			)),
		},
	}
}

// Configure changes the settings read from the environment. Redaction adds
// names to mask, or names to store in clear text, to the built-in ones.
func ExampleConfigure() {
	_ = audit.New(activity.Install(
		activity.Configure(func(cfg *activity.Config) {
			cfg.RetentionDays = 730
			cfg.Redaction.Block = []string{"internal_note"}
			cfg.Redaction.Allow = []string{"contact_email"}
		}),
	))
}

// Record who changed what. The actor left empty is the signed-in user, or
// system when nobody is signed in. Record returns nothing: a record that
// can't be written is reported and never fails the handler.
func ExampleRecord() {
	updateStatus := func(r *web.Request) *web.Response {
		// ... change the order's status from new to paid.

		activity.Record(r, activity.Event{
			Action:   "order.status_updated",
			Entity:   activity.Entity{Type: "order", ID: "1001"},
			Changes:  map[string]activity.Change{"status": {Old: "new", New: "paid"}},
			Metadata: map[string]any{"source": "checkout"},
		})

		return web.Text("updated")
	}

	_ = updateStatus
}

// Outside a request, name the actor yourself: nobody is signed in.
func ExampleActor() {
	archive := func(ctx context.Context, count int) {
		activity.Record(ctx, activity.Event{
			Action:   "orders.archived",
			Actor:    activity.Actor{Type: "job", ID: "ArchiveOldOrders"},
			Metadata: map[string]any{"count": count},
		})
	}

	_ = archive
}

// Err marks the action as failed. The record keeps the error's type and its
// message with credentials removed.
func ExampleEvent_failure() {
	refund := func(ctx context.Context, orderID string, send func(context.Context) error) error {
		err := send(ctx)
		activity.Record(ctx, activity.Event{
			Action: "order.refunded",
			Entity: activity.Entity{Type: "order", ID: orderID},
			Err:    err,
		})

		return err
	}

	_ = refund
}

// RetentionDays and Forever override the configured retention for one
// record.
func ExampleEvent_retention() {
	recordExport := func(ctx context.Context, userID string) {
		activity.Record(ctx, activity.Event{
			Action:        "user.data_exported",
			Entity:        activity.Entity{Type: "user", ID: userID},
			RetentionDays: 2555,
		})
	}

	_ = recordExport
}

// Inside a transaction, pass the transaction's ctx: the record is queued when
// the transaction commits, and dropped if it rolls back.
func ExampleRecord_transaction() {
	dispatch := func(ctx context.Context, shipment *Shipment, label func(context.Context) error) error {
		return db.Transaction(ctx, func(ctx context.Context) error {
			if err := model.Update(ctx, shipment, db.Values{"status": "dispatched"}); err != nil {
				return err
			}
			if err := label(ctx); err != nil {
				return err
			}
			activity.Record(ctx, activity.Event{
				Action: "shipment.label_printed",
				Entity: activity.Entity{Type: "shipment", ID: strconv.FormatInt(shipment.ID, 10)},
			})

			return nil
		})
	}

	_ = dispatch
}

// Model records every created, updated and deleted Shipment as
// shipment.created, shipment.updated and shipment.deleted. Except replaces
// the default list of columns left out; Only records just the named columns.
func ExampleModel() {
	_ = audit.New(activity.Install(
		activity.Model[Shipment](activity.Except("created_at", "updated_at", "carrier")),
	))

	_ = audit.New(activity.Install(
		activity.Model[Shipment](activity.Only("status", "carrier")),
	))
}
