# Writing a log type

- [When to write one](#when-to-write-one)
- [Declaring the log](#declaring-the-log)
- [Settings and services](#settings-and-services)
- [Writing a document](#writing-a-document)
- [The fields every document has](#the-fields-every-document-has)
- [The queue](#the-queue)
- [Transactions](#transactions)

`activity` and `httplog` are log types built on the core package. This page is for writing another: a kind of
document with fields of its own, in indexes of its own, set up and checked by the same commands.

The snippets that declare and write the `deployments` log are examples in [`example_test.go`](../example_test.go),
which compile with the tests.

## When to write one

Write a log type when the documents have fields that neither log has, such as the version of a deployment. To record
another kind of action, use `activity.Record` with an action name of its own instead: the activity log already has an
actor, an entity, changes and metadata, and its dashboards show it.

A log type of your own is not in the Laravel package, so its dashboards don't show it. Search it through its read
alias, for example in Kibana.

## Declaring the log

A log type is a function that `audit.New` runs with the configuration. It adds its `audit.Log`:

```go
deployments := func(cfg *audit.Config) {
	cfg.Logs = append(cfg.Logs, audit.Log{
		Name:          "deployments",
		SchemaVersion: 1,
		Properties: map[string]any{
			"version":     map[string]any{"type": "keyword"},
			"environment": map[string]any{"type": "keyword"},
		},
	})
}

audit.New(deployments)
```

| Field | Meaning |
| --- | --- |
| `Name` | Identifies the log in `Write`, in the default names (`<prefix>_deployments`) and in its variables (`ELASTIC_AUDIT_DEPLOYMENTS_ALIAS`). Lowercase letters, digits and underscores, starting with a letter. |
| `SchemaVersion` | Written to every document and to the mapping, which health compares. Raise it when `Properties` change, and see [after a mapping change](indexes.md#after-a-mapping-change). |
| `Properties` | The log's own fields, as Elasticsearch mapping properties. They join [the fields every document has](#the-fields-every-document-has), and a property of the same name replaces the core's. |
| `Alias`, `Index`, `WriteAlias` | Names, when code sets them. Left empty, they come from the log's variables or the defaults. |

The mapping is strict: a document with a field that `Properties` does not map is refused by Elasticsearch, and its job
fails. Map an object whose fields you don't know in advance as `{"type": "object", "enabled": false}`: it is stored
and shown, but not searchable, as activity logs store `changes`.

Setup creates the log's template and first index, and health checks them, like any other log.

## Settings and services

`cfg.App` is the registrar of the application being built. Read the log type's settings from its environment, and
register what the log type needs. A sketch, with `Deployments` and `properties` your own:

```go
func Install() func(cfg *audit.Config) {
	return func(cfg *audit.Config) {
		env := cfg.App.Env()
		enabled := env.Bool("ELASTIC_AUDIT_DEPLOYMENTS_ENABLED", true)
		days := env.Int("ELASTIC_AUDIT_DEPLOYMENTS_RETENTION_DAYS", 360)
		if days < 1 || days > 32767 {
			cfg.Errors = append(cfg.Errors, fmt.Errorf("ELASTIC_AUDIT_DEPLOYMENTS_RETENTION_DAYS is %d: use 1 to 32767", days))
		}

		cfg.Logs = append(cfg.Logs, audit.Log{Name: "deployments", SchemaVersion: 1, Properties: properties()})
		cfg.App.Services(&Deployments{enabled: enabled, days: days})
	}
}
```

- Append a setting that can never work to `cfg.Errors`. The application does not start, and the error names the
  setting, as the core's own checks do.
- Register the log type's own service with `cfg.App.Services`, and its listeners with `cfg.App.Listeners`, so code
  can reach it with `laravel.ServicesOf`.
- Don't contact Elasticsearch here: an application must start while the cluster is down.

`activity.Install` and `httplog.Install` are written this way; read them for a full example.

## Writing a document

```go
err := audit.From(ctx).Write(ctx, "deployments", map[string]any{
	"version":     version,
	"environment": "production",
	"success":     true,
	"execution":   map[string]any{"type": "command", "name": "deploy"},
})
if err != nil {
	laravel.Report(ctx, err)
}
```

`Write` adds [the fields every document has](#the-fields-every-document-has) and queues the document. A field you pass
wins over one of these, and where both are objects, such as `execution`, their keys are merged. An `event_id` you pass
becomes the document's id.

`Write` returns an error when the log is not installed, the document can't be encoded as JSON, or it could not be
queued. Report it and carry on: a failed audit write should not fail the work being audited.

`Write` stores the fields as they are given. The queue holds the document as plain JSON, so mask what it must not hold
first, for example with [`redact`](redaction.md#using-the-package-directly):

```go
fields = redact.New(redact.Rules{}).Fields(fields)
```

## The fields every document has

| Field | Value |
| --- | --- |
| `@timestamp` | The time of the `Write`, in UTC to the millisecond, such as `2026-12-17T08:09:22.058Z`. It follows Laravel Go's clock, which tests can freeze. |
| `event_id` | A new ULID, which is also the document's id. |
| `schema_version` | The log's `SchemaVersion`. |
| `service.name` | The application's name, `APP_NAME`. |
| `service.environment` | The application's environment, `APP_ENV`. |
| `execution.type` | `http` inside a request, `unknown` everywhere else. |
| `request_id` | The request's id, inside a request only. It is the `X-Request-Id` the request arrived with, or one Laravel made. |
| `trace.id`, `trace.span_id` | The OpenTelemetry span in the context, when there is one. |

Laravel Go 0.2 does not let a package see that a job, a command or a scheduled task is running, so `execution.type`
can't tell them apart. Pass `execution` yourself where you know it, as in the example above: `type` such as `queue`,
`console` or `schedule`, `name` such as the job's or the command's, and `action`.

The core also maps `trace.traceparent`, `retention_days`, `success`, `error.class` and `error.message`, which it does
not fill: a log type sets them when they apply. See [mapped fields](indexes.md#mapped-fields).

## The queue

`Write` queues an `audit.IndexDocument` job, which writes the document through the log's write alias:

- on the default queue connection, on the queue `ELASTIC_AUDIT_QUEUE` names, or the connection's default queue;
- with the event id as the document's id, so a job that is tried again does not write the document twice into the same
  index;
- with `require_alias`, so a write before setup fails, saying to run setup, instead of creating an index named like
  the alias, which would stop setup from ever working;
- tried 5 times, waiting 10 seconds, 1 minute, then 5 minutes between tries.

Keep a queue worker running, such as `laravel queue:work`. With a database configured, Laravel Go's default queue
connection is the database queue, which needs its jobs table. A job that fails for good goes to the failed jobs table,
with its document.

On the `sync` connection there is no queue: the document is written before `Write` returns, once, and a failure comes
back as `Write`'s error. This is Laravel Go's default without a database, and in tests.

Each document is one request to Elasticsearch. A log that writes thousands of documents a second needs batching, which
this package does not do yet.

## Transactions

Inside a database transaction, pass the transaction's `ctx`. The queue holds the job until the transaction commits, and
drops it if the transaction rolls back, so the log never records work that did not happen. `Write` then returns as soon
as the job is held, and a failure to queue or, on the `sync` connection, to write it after the commit is reported by
`db.Transaction`.

To record something whether or not the transaction commits, as HTTP logs do for a call that was made either way, pass
a context outside it: `db.Outside(ctx)`. On SQLite with the database queue, don't: SQLite has one write lock, which the
transaction holds until it ends, so a job queued outside it waits for a lock it can't get.
