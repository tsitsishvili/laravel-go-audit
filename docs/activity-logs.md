# Activity logs

- [Installing](#installing)
- [Recording by hand](#recording-by-hand)
- [The actor](#the-actor)
- [Failed actions](#failed-actions)
- [Retention](#retention)
- [Inside a transaction](#inside-a-transaction)
- [Recording models](#recording-models)
- [What a record holds](#what-a-record-holds)
- [Redaction](#redaction)
- [Settings](#settings)
- [When nothing is recorded](#when-nothing-is-recorded)
- [Beside the Laravel package](#beside-the-laravel-package)

An activity record says who did what to which entity, and which fields changed. Records go to the `activity_logs` log,
whose read alias is `<prefix>_activity_logs`.

Most snippets on this page are the examples in [`activity/example_test.go`](../activity/example_test.go), which compile
with the tests.

## Installing

Pass `activity.Install` to `audit.New`, with the models to record:

```go
audit.New(activity.Install(
	activity.Model[models.Order](),
	activity.Model[models.Shipment](),
))
```

Then run `laravel elastic-audit:setup` once, so the log's index exists. Installing it adds the log, its index
template and its settings; it does not contact Elasticsearch.

## Recording by hand

```go
activity.Record(r, activity.Event{
	Action:   "order.status_updated",
	Entity:   activity.Entity{Type: "order", ID: "1001"},
	Changes:  map[string]activity.Change{"status": {Old: "new", New: "paid"}},
	Metadata: map[string]any{"source": "checkout"},
})
```

In a handler pass the request; in a job, a listener, a command or a scheduled task pass the `ctx` it receives.

| Field | Meaning |
| --- | --- |
| `Action` | What happened, such as `order.status_updated`. Required: a record without one is not written. |
| `Actor` | Who did it. See [the actor](#the-actor). |
| `Entity` | What it was done to: a type such as `order`, and its id. Both are free text. |
| `Changes` | The fields that changed, each with its old and new value. |
| `Metadata` | Anything else worth keeping. Stored, but not searchable. |
| `Err` | Marks the action as failed. See [failed actions](#failed-actions). |
| `RetentionDays`, `Forever` | Override the configured retention for this record. See [retention](#retention). |

`Changes` and `Metadata` may hold any value that encodes as JSON: strings, numbers, maps, slices, structs. Whole
numbers of any size are stored exactly, with the digits they had, where a `float64` would round one above 2⁵³.

`Record` returns nothing. A record that can't be written, or that panics while it is built, goes to Laravel's error
reporting and never fails the caller. It does panic when the application does not install the activity log, as every
Laravel package's `From` does, because that is a mistake in the application's setup rather than in one record.

## The actor

`Actor` left empty is the signed-in user, with the type `user` and the id that `auth.ID` returns. When nobody is signed
in, as in a job, a command or a scheduled task, it is `system`, without an id. Name the actor yourself wherever you know
better:

```go
activity.Record(ctx, activity.Event{
	Action:   "orders.archived",
	Actor:    activity.Actor{Type: "job", ID: "ArchiveOldOrders"},
	Metadata: map[string]any{"count": count},
})
```

The type is free text. The Laravel package uses `user` and `system`; use those where they fit, so dashboards can filter
on them.

## Failed actions

`Err` marks the action as failed. The record's `success` is false, `error.class` is the error's Go type, such as
`*url.Error`, and `error.message` is its message with credentials removed:

```go
err := send(ctx)
activity.Record(ctx, activity.Event{
	Action: "order.refunded",
	Entity: activity.Entity{Type: "order", ID: orderID},
	Err:    err,
})
```

A nil `Err` records a success. See [error messages](redaction.md#error-messages) for what is removed from the message.

## Retention

Each record carries the number of days it is meant to be kept, in `retention_days`: the configured
`ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS`, 360 unless set. One record can ask for another number, from 1 to 32767,
or to be kept until its index is deleted:

```go
activity.Record(ctx, activity.Event{
	Action:        "user.data_exported",
	Entity:        activity.Entity{Type: "user", ID: userID},
	RetentionDays: 2555,
})
```

A record with `Forever` has no `retention_days`, and neither has one written while
`ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER` is on, unless it sets `RetentionDays` of its own. Setting both `RetentionDays` and `Forever` is a mistake, and the record is not written.

This package has no prune command. The number is what the Laravel package's prune command acts on, when an application
of it reads the same alias. Without one, records are deleted with their whole index, when the
[lifecycle policy](indexes.md#the-lifecycle) deletes it: 360 days after the index rolled over unless set. Keep the
policy's age at least as long as the longest retention you ask for, or those records go sooner.

## Inside a transaction

Pass the transaction's `ctx`. The queue holds the record until the transaction commits, and drops it if the
transaction rolls back, so the log never claims a change that did not happen:

```go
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
```

On the `sync` queue connection too, the document is written after the commit. A failure to write it then is reported
by `db.Transaction`, not returned by `Record`.

## Recording models

`activity.Model[M]()` records every created, updated and deleted `M`:

| Event | Action | Changes |
| --- | --- | --- |
| `model.Create` | `<entity>.created` | every column, as `new` |
| `model.Update`, `model.Save` | `<entity>.updated` | the columns that changed, `old` and `new` |
| `model.Delete` | `<entity>.deleted` | every column, as `old` |

The entity type is the struct's name in snake case (`OrderItem` is `order_item`), and the id is its `ID` field. The
actor is found as for any record.

- An update that changes only columns that are not recorded writes no record.
- The old values of a deleted record are those of the struct given to `model.Delete`. Load the model first when you
  want them; a struct that holds only an id records empty values.
- `created_at`, `updated_at` and `deleted_at` are left out. `activity.Except(...)` replaces that list, and
  `activity.Only(...)` records just the named columns. The two apply together, so a column named in both is left out:

```go
activity.Model[Shipment](activity.Except("created_at", "updated_at", "carrier"))
activity.Model[Shipment](activity.Only("status", "carrier"))
```

- A column is stored as `[REDACTED]`, in both `old` and `new`, when its field, or a struct that embeds it, is tagged
  `json:"-"`, the tag that already keeps it out of your JSON responses. Naming such a column in `Only` records it in
  clear text, so don't name a secret there.
- A `crypt.Encrypted` column is always `[REDACTED]`, named in `Only` or not.
- Every column also passes the [redactor](#redaction), so a column named like a secret, such as `password` or
  `api_key`, is masked without a tag.
- Listing a model makes Laravel read the previous row inside a transaction on `model.Save`, to know the old values.

Some writes raise no model event, and are not recorded:

- writes that go around the model, such as `db.Table(...)` and raw SQL;
- restores and force deletes, for which Laravel Go has no events.

Call `activity.Record` for those.

Inside a transaction, Laravel runs model events once the transaction commits, so a model's record is made then, and
none is made when the transaction rolls back. A failure to build or write a model's record never fails the model's
write.

## What a record holds

Beside the [fields every log has](log-types.md#the-fields-every-document-has):

| Field | Mapping | Holds |
| --- | --- | --- |
| `action` | keyword | `Event.Action` |
| `actor.type`, `actor.id` | keyword | the actor; `id` is absent for `system` |
| `entity.type`, `entity.id` | keyword | `Event.Entity` |
| `changes` | stored, not indexed | `{"<field>": {"old": ..., "new": ...}}`, masked |
| `metadata` | stored, not indexed | `Event.Metadata`, masked |
| `success` | boolean | false when `Err` was set |
| `error.class`, `error.message` | keyword, text | the error's type and its cleaned message |
| `retention_days` | short | the retention in days; absent when kept forever |

The schema version is 4. A record written in a request:

```json
{
  "@timestamp": "2026-12-17T08:09:22.058Z",
  "event_id": "01MA1GRXWA8HCVCVZQY1GD2GDS",
  "schema_version": 4,
  "service": {"name": "Shop", "environment": "production"},
  "execution": {"type": "http"},
  "request_id": "6f1c2a9d0b7e4c3f8a5d2e1b0c9f8e7d",
  "action": "order.status_updated",
  "actor": {"type": "user", "id": "42"},
  "entity": {"type": "order", "id": "1001"},
  "changes": {"status": {"old": "new", "new": "paid"}},
  "metadata": {"source": "checkout"},
  "success": true,
  "retention_days": 360
}
```

`changes` and `metadata` are kept for display and can't be searched. Search by `action`, `actor` and `entity`.

## Redaction

`Changes`, `Metadata` and the error message pass the [redactor](redaction.md) before anything is queued. A value is
masked when its field is named like a secret or personal data, at any depth. A masked change keeps its shape:

```json
"changes": {"password": {"old": "[REDACTED]", "new": "[REDACTED]"}}
```

Add names of your own, or store a built-in name in clear text, where you install the log:

```go
activity.Install(activity.Configure(func(cfg *activity.Config) {
	cfg.Redaction.Block = []string{"internal_note"}
	cfg.Redaction.Allow = []string{"contact_email"} // stored in clear text
}))
```

## Settings

| Variable | Default | Meaning |
| --- | --- | --- |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED` | `true` | Off records nothing. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS` | `360` | Days a record is kept, 1 to 32767. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER` | `false` | Keep records until their index is deleted. |

`activity.Configure` changes them in code, after the environment is read, together with the redaction rules, which
only code can set. The log's index names have [settings of their own](configuration.md#names).

## When nothing is recorded

A record is skipped without a word when:

- the activity log is turned off;
- it comes from a model update that changed no recorded column.

A record is reported, and not written, when:

- it has no `Action`;
- it sets both `RetentionDays` and `Forever`, or `RetentionDays` outside 1 to 32767;
- its changes or metadata can't be encoded as JSON, or panic while they are;
- it could not be queued. On the `sync` connection, that includes a failure to write it to Elasticsearch.

A record that was queued and then fails to be written fails its job, which the queue tries 5 times. See
[troubleshooting](troubleshooting.md#from-the-queue).

## Beside the Laravel package

A record has the fields and mapping of the Laravel package's activity logs, so its dashboards show it. Two values
differ, because Laravel Go 0.2 does not tell a package what is running:

- `request_id` is set only inside a request.
- `execution.type` is `http` inside a request and `unknown` everywhere else, where the Laravel package also writes
  `queue`, `console` and `schedule`.
