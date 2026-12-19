# HTTP logs

- [Installing](#installing)
- [Outgoing calls](#outgoing-calls)
- [Retries, failures and timeouts](#retries-failures-and-timeouts)
- [Webhooks](#webhooks)
- [What is stored of headers and bodies](#what-is-stored-of-headers-and-bodies)
- [Payment providers](#payment-providers)
- [Sampling](#sampling)
- [What a record holds](#what-a-record-holds)
- [Settings](#settings)
- [When nothing is recorded](#when-nothing-is-recorded)
- [Beside the Laravel package](#beside-the-laravel-package)

An HTTP record keeps one call your application made to a third-party API, or one webhook it received: what was sent,
what came back, how long it took and whether it worked, with secrets removed. Records go to the `http_logs` log,
whose read alias is `<prefix>_http_logs`.

The snippets on this page are the examples in [`httplog/example_test.go`](../httplog/example_test.go), which compile
with the tests.

## Installing

Pass `httplog.Install` to `audit.New`:

```go
audit.New(httplog.Install())
```

Listing it turns HTTP logs on; there is no separate switch to flip. Then run `laravel elastic-audit:setup` once, so the
log's index exists.

## Outgoing calls

Wrap the [`httpclient`](https://laravel.com/go/docs/http-client) client you would use anyway in `httplog.Via`, and
describe the call:

```go
res, err := httplog.Via(httpclient.Token(key).JSON(payload), httplog.Call{
	Provider:   "stripe",
	Event:      "payment_charge",
	Entity:     httplog.Entity{Type: "order", ID: orderID},
	ExternalID: intentID,
}).Post(ctx, "https://api.stripe.com/v1/payment_intents")
```

`Via` returns a client with `Get`, `Post`, `Put`, `Patch`, `Delete` and `Send`. Each returns exactly what the
`httpclient` client returns, and a failure to record never changes that.

| Field | Meaning |
| --- | --- |
| `Provider` | The third party, such as `stripe`. Required. |
| `Event` | What the call does, such as `payment_charge`. Required. |
| `Entity` | What the call is about, such as an order. An empty type is stored as `none`, an empty id as `unknown`. |
| `ExternalID` | The provider's own id for it, such as a payment intent's. |
| `UserID` | The user the call is made for. |
| `RetentionDays`, `Forever` | Override the configured retention for this record, as for [activity records](activity-logs.md#retention). |

Set these from your own code, never from request input. A caller who chooses the provider, the event or the entity
can make the log say what they want.

Only calls made through `Via` are recorded. A streamed response (`Stream`) is not, because its body is read after
the call returns.

The record is queued when the call has been answered or has failed:

- even when `ctx` has ended, which may be what ended the call;
- outside any database transaction in `ctx`, because the call happened whether or not the transaction commits. On
  SQLite it is queued when the transaction commits, and lost if it rolls back: SQLite's only write lock belongs to the
  transaction, so a record queued outside it would wait for a lock it can't get.

The stored URL has no query, fragment or credentials: `https://api.stripe.com/v1/payment_intents?expand=charges` is
stored as `https://api.stripe.com/v1/payment_intents`, and its host and path are stored on their own as well.

## Retries, failures and timeouts

One call is one record, however many times the client sent it:

```go
res, err := httplog.Via(httpclient.Retry(3, time.Second), httplog.Call{
	Provider: "delivery",
	Event:    "shipment_status",
	Entity:   httplog.Entity{Type: "shipment", ID: shipment},
}).Get(ctx, "https://api.delivery.example/v1/shipments/"+shipment)
```

- `attempt` holds the number of attempts, and `http.latency_ms` the time the whole call took, waits included.
- The request is stored as the last attempt sent it, after the client's own hooks, such as one that signs it.
- `success` is true when there was no error and the status is under 400.
- A status the client was told to fail on, with `EnsureSuccessful` or `Retry`, is stored as the status, without an
  error, as the Laravel package stores it.
- A call that got no answer stores no status. It stores the error's Go type in `error.class`, its message with
  credentials removed in `error.message`, and whether it timed out, by the client's timeout or by `ctx`, in
  `http.timed_out`.
- When the request carries a `traceparent` header, it is stored in `trace.traceparent`. Webhooks don't store it.

## Webhooks

Add `httplog.Incoming` to the route. Webhooks come from the provider's servers, not from a browser, so register them
with Laravel Go's `Bare` routes, which have no session and no CSRF check. The handler names what the webhook is about,
from what it looked up itself:

```go
func Webhooks(route *routing.Router, _ *config.Config) {
	route.Post("/webhooks/delivery", func(r *web.Request) *web.Response {
		order, err := findOrder(r, r.FormValue("order"))
		if err != nil {
			return web.Fail(err)
		}
		httplog.Describe(r, httplog.Subject{Entity: httplog.Entity{Type: "order", ID: order}})

		return web.Text("ok")
	}).Middleware(httplog.Incoming{Provider: "delivery", Event: "status_callback"})
}
```

```go
laravel.Routes{
	// ...
	Bare: routes.Webhooks,
}
```

- `Describe` takes the entity, the provider's id and the user. Call it from trusted code, such as with the order the
  handler found, never with the webhook's own fields unchecked. Outside a route with `Incoming` it does nothing.
- The handler reads the body as usual: `Incoming` reads a copy of it.
- The record is built when the handler returns and queued from background work, so the response does not wait for it.
- A handler that fails or panics is recorded with its error and the status of the error page Laravel answers with.
- The stored URL is the scheme, host and path the request arrived with; the query is left out. Behind a proxy that
  ends TLS, the scheme is the one the proxy used to reach the application.

Middleware run in the order they are listed. A signature check listed before `Incoming` keeps forged webhooks out of
the log; listed after it, they are recorded with the status the check answered. Choose which you want.

## What is stored of headers and bodies

Headers and bodies of both directions pass the [redactor](redaction.md) before anything is queued.

**Headers** are masked by name: `Authorization`, `Cookie`, `X-Api-Key` and more. URLs in `Location` and `Referer` lose
their query. See [headers](redaction.md#headers).

**Bodies** are stored by what they are:

| Body | What is stored |
| --- | --- |
| JSON or a form (`application/x-www-form-urlencoded`) | The decoded body, masked by field name; a preview of the masked text; its `sha256` hash; whether it was cut. |
| Masked, and longer than `BODY_MAX_BYTES` | The preview and the hash, `body_truncated: true`, no decoded body. |
| Neither JSON nor a form, such as XML or text | A keyed hash only (`hmac-sha256:`), because it can't be masked by field name. `UNDECODABLE_BODY_MODE=preview` stores its first `BODY_PREVIEW_BYTES`, unmasked, as `body_preview`, with a `sha256` hash. |
| A `multipart/form-data` request, such as an upload | Nothing. Never read or stored, as in the Laravel package. |
| Binary, or over `BODY_CAPTURE_MAX_BYTES` | Nothing: the headers only. |
| Of a [payment provider](#payment-providers) | Nothing, unless `PAYMENT_BODY_MODE=preview`. |

See [bodies](redaction.md#bodies) for how a body is decoded and hashed.

Treat every `preview` mode and every `Allow` entry like a password in clear text: they store what redaction would
hide.

## Payment providers

The bodies of the providers you list as payment providers are not stored at all, only their headers, masked as usual.
Only code can list them:

```go
httplog.Install(httplog.Configure(func(cfg *httplog.Config) {
	cfg.PaymentProviders = []string{"stripe", "tbc"}
	cfg.Redaction.Headers.Block = []string{"X-Tenant"}
	cfg.Redaction.Body.Block = []string{"internal_note"}
}))
```

A name in the list is compared with `Call.Provider` and `Incoming.Provider` exactly. `PAYMENT_BODY_MODE=preview`
stores their bodies as any other, masked by field name.

## Sampling

`ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE` records a share of the calls and webhooks: `0.1` records about one in ten, chosen
at random. A call that is not sampled is made as usual, and nothing of it is read. `0` records nothing, as does
`ELASTIC_AUDIT_HTTP_LOGS_ENABLED=false`.

## What a record holds

Beside the [fields every log has](log-types.md#the-fields-every-document-has):

| Field | Mapping | Holds |
| --- | --- | --- |
| `provider` | keyword | `Provider` |
| `event_type` | keyword | `Event` |
| `direction` | keyword | `outgoing` or `incoming` |
| `user_id` | keyword | `UserID`, when set |
| `attempt` | short | the number of attempts; 1 for a webhook |
| `http.method`, `http.host`, `http.path` | keyword | the request |
| `http.url` | keyword, not indexed | the URL without query, fragment or credentials |
| `http.status_code`, `http.status_class` | short, keyword | such as `200` and `2xx`; absent when no answer came |
| `http.latency_ms` | integer | the whole call, rounded to the millisecond |
| `http.timed_out` | boolean | whether the call timed out |
| `entity.type`, `entity.id` | keyword | `Entity`; an empty type is `none`, an empty id `unknown` |
| `external.id` | keyword | `ExternalID`, when set |
| `request`, `response` | object | `headers` and `body` (stored, not indexed), `body_preview` (text), `body_hash` (keyword), `body_truncated` (boolean) |
| `success` | boolean | no error and a status under 400 |
| `error.class`, `error.message` | keyword, text | for a call that got no answer, or a webhook handler that failed |
| `trace.traceparent` | keyword, not indexed | the `traceparent` header of an outgoing call |
| `retention_days` | short | the retention in days; absent when kept forever |

The schema version is 5. An outgoing call:

```json
{
  "@timestamp": "2026-12-17T08:09:22.058Z",
  "event_id": "01MA1GRXWA8HCVCVZQY1GD2GDS",
  "schema_version": 5,
  "service": {"name": "Shop", "environment": "production"},
  "execution": {"type": "unknown"},
  "provider": "stripe",
  "event_type": "payment_charge",
  "direction": "outgoing",
  "attempt": 1,
  "success": true,
  "http": {
    "method": "POST",
    "url": "https://api.stripe.com/v1/payment_intents",
    "host": "api.stripe.com",
    "path": "/v1/payment_intents",
    "status_code": 200,
    "status_class": "2xx",
    "latency_ms": 184,
    "timed_out": false
  },
  "entity": {"type": "order", "id": "1001"},
  "external": {"id": "pi_1"},
  "request": {
    "headers": {"Authorization": "[REDACTED]", "Content-Type": ["application/json"], "User-Agent": ["Laravel-Go/0.1.0"]},
    "body": {"amount": 5},
    "body_preview": "{\"amount\":5}",
    "body_hash": "sha256:7e84cbf0f7a7c92c037058665d66152f8eb8580ab2534e52c877bccceb9cc7bf",
    "body_truncated": false
  },
  "response": {
    "headers": {"Content-Type": ["application/json"]},
    "body": {"id": "pi_1"},
    "body_preview": "{\"id\":\"pi_1\"}",
    "body_hash": "sha256:4f44db78493cc09d77a52a03dffc6dc6407ecc7efce0596ba932e7a02aff87c2",
    "body_truncated": false
  },
  "retention_days": 360
}
```

A header's value is a list of its values, or the mask in place of the list.

## Settings

| Variable | Default | Meaning |
| --- | --- | --- |
| `ELASTIC_AUDIT_HTTP_LOGS_ENABLED` | `true` | Off makes the calls without recording them. |
| `ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE` | `1` | Share of calls recorded, 0 to 1. |
| `ELASTIC_AUDIT_HTTP_LOGS_RETENTION_DAYS` | `360` | Days a record is kept, 1 to 32767. |
| `ELASTIC_AUDIT_HTTP_LOGS_RETAIN_FOREVER` | `false` | Keep records until their index is deleted. |
| `ELASTIC_AUDIT_HTTP_LOGS_BODY_PREVIEW_BYTES` | `4096` | Length of the stored preview. |
| `ELASTIC_AUDIT_HTTP_LOGS_BODY_MAX_BYTES` | `32768` | Largest masked body stored whole. |
| `ELASTIC_AUDIT_HTTP_LOGS_BODY_CAPTURE_MAX_BYTES` | `1048576` | Largest body looked at. |
| `ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE` | `metadata` | `preview` stores bodies that can't be masked. |
| `ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE` | `metadata` | `preview` stores payment providers' bodies. |

`httplog.Configure` changes them in code, after the environment is read, together with the payment providers and the
redaction rules, which only code can set. `httplog.Metadata` and `httplog.Preview` name the two modes. Retention works
as for [activity records](activity-logs.md#retention).

## When nothing is recorded

A call or webhook is made without a record when:

- the HTTP log is turned off, or the call was not sampled;
- it was made without `Via`, or streamed.

A record is reported, and not written, when:

- `Provider` or `Event` is empty;
- it sets both `RetentionDays` and `Forever`, or `RetentionDays` outside 1 to 32767;
- it could not be queued. On the `sync` connection, that includes a failure to write it to Elasticsearch.

## Beside the Laravel package

A record has the fields and mapping of the Laravel package's HTTP logs, so its dashboards show it. Where Go works
differently, it differs:

- Go rewrites header names (`X-SessionId` arrives as `X-Sessionid`), which hides where a word starts, so a header
  whose name holds a secret word anywhere is masked: a few more names than the Laravel package masks.
- The preview lists JSON keys in alphabetical order, because Go does not keep their order, and numbers keep the
  digits they were sent with, where PHP rewrites some (`1.10` becomes `1.1`). The `sha256` hash, made from that text,
  differs with it.
- A JSON body PHP can't decode, such as one holding `1E400`, is stored masked here and only hashed by the Laravel
  package.
- `request_id` is set only inside a request, and `execution.type` is `http` or `unknown`, as for
  [activity records](activity-logs.md#beside-the-laravel-package).
