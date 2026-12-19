# laravel-go-audit

Audit logs for [Laravel Go](https://laravel.com/go) applications, stored in Elasticsearch: who changed what, and the
calls an application makes to third-party APIs and the webhooks it receives, with passwords, tokens, card numbers and
other secrets removed before anything is queued.

Documents use the same aliases and field mappings as the Laravel package
[`elastic-audit`](https://github.com/tsitsishvili/elastic-audit), so its dashboards show what a Go service writes, and
a Go service and a Laravel application can share the same indexes.

Laravel Go is in beta, so this package can change with it.

## Requirements

- Go 1.27 or newer
- Laravel Go 0.2
- Elasticsearch 9
- [`laravel-go-elastic`](https://github.com/tsitsishvili/laravel-go-elastic), which provides the connection
- A queue worker, because documents are written by a queued job

## Packages

| Package | What it does |
| --- | --- |
| [`audit`](.) | Names, creates and checks the indexes, and queues documents. The module's root. |
| [`activity`](activity) | Activity logs: who changed what, recorded by hand or from model events. |
| [`httplog`](httplog) | HTTP logs: outgoing calls to third-party APIs and incoming webhooks. |
| [`redact`](redact) | Masks values by field name, and removes credentials from error messages, headers and URLs. |

## Install

```shell
go get github.com/tsitsishvili/laravel-go-audit
```

List it in `bootstrap/app.go` after `laravel-go-elastic`, with the log types you use:

```go
import (
	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/activity"
	"github.com/tsitsishvili/laravel-go-audit/httplog"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{
			elastic.New(),
			audit.New(
				activity.Install(activity.Model[models.Order]()),
				httplog.Install(),
			),
		},
		// ...
	}
}
```

Point it at your cluster in `.env`. On a single local node, keep no replicas:

```ini
ELASTICSEARCH_URL=http://localhost:9200
ELASTIC_AUDIT_REPLICAS=0
```

Create the indexes, check them, and keep a queue worker running:

```shell
laravel elastic-audit:setup
laravel elastic-audit:health
laravel queue:work
```

With a database configured, Laravel Go's default queue connection is the database queue, which needs its jobs table.

## Use

Record who changed what:

```go
activity.Record(r, activity.Event{
	Action:  "order.status_updated",
	Entity:  activity.Entity{Type: "order", ID: "1001"},
	Changes: map[string]activity.Change{"status": {Old: "new", New: "paid"}},
})
```

The actor is the signed-in user, or `system` when nobody is signed in. With `activity.Model[models.Order]()`
installed, every created, updated and deleted order is recorded as well, as `order.created`, `order.updated` and
`order.deleted`.

Record a call to a third-party API by wrapping the `httpclient` client you would use anyway:

```go
res, err := httplog.Via(httpclient.Token(key).JSON(payload), httplog.Call{
	Provider: "stripe",
	Event:    "payment_charge",
	Entity:   httplog.Entity{Type: "order", ID: orderID},
}).Post(ctx, "https://api.stripe.com/v1/payment_intents")
```

Record the webhooks a route receives:

```go
route.Post("/webhooks/delivery", webhooks.Delivery).
	Middleware(httplog.Incoming{Provider: "delivery", Event: "status_callback"})
```

Recording never fails the work it records: a record that can't be written goes to Laravel's error reporting.

## Documentation

| Guide | What it covers |
| --- | --- |
| [Activity logs](docs/activity-logs.md) | Records by hand and from models, actors, failures, retention, and what a record holds. |
| [HTTP logs](docs/http-logs.md) | Outgoing calls and webhooks, retries and failures, what is stored of headers and bodies. |
| [Redaction](docs/redaction.md) | Which names are masked, adding your own, error messages, headers, bodies and hashes. |
| [Configuration](docs/configuration.md) | Every setting, settings in code, and the checks at startup. |
| [Indexes, setup and health](docs/indexes.md) | Names, sharing indexes with a Laravel application, the lifecycle, the two commands, mapping changes. |
| [Writing a log type](docs/log-types.md) | `audit.Write`, the fields every document has, the queue and transactions. |
| [Testing](docs/testing.md) | Testing an application that records audit logs, without a cluster or against one. |
| [Troubleshooting](docs/troubleshooting.md) | Error messages at startup, from the commands and from the queue, and what to change. |

Each package's `example_test.go` holds examples that compile with the tests, and pkg.go.dev shows them beside the API.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup, the tests and the release steps. Notable changes are
listed in [CHANGELOG.md](CHANGELOG.md). Report a vulnerability, such as a secret that is stored unmasked, privately, as
[SECURITY.md](SECURITY.md) explains.

## License

MIT. See [LICENSE](LICENSE).
