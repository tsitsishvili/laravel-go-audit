# Security Policy

This package decides what of an application's changes, outgoing calls and incoming webhooks is stored in
Elasticsearch. A password, token, card number or other secret that reaches an index or the queue through it is a
vulnerability, and reports about one are treated as a priority.

## Supported versions

Only the latest release receives security fixes. While the package is at `0.x`, that is the latest minor version.

## Reporting a vulnerability

Do not open a public issue for a suspected vulnerability. Use
[GitHub's private vulnerability reporting](https://github.com/tsitsishvili/laravel-go-audit/security/advisories/new)
for the repository.

Do not include real credentials, API keys, cluster addresses, documents or personal data in a report. Include:

- the package version, and the Go, Laravel Go, `laravel-go-elastic` and Elasticsearch versions, and the version of
  the Laravel package `elastic-audit` if an application of it shares the indexes;
- the smallest reproduction you can make with made-up values: the field name, header, body or error message, and the
  settings that apply to it;
- what was stored, and what you expected to be stored.

A name that the Laravel package masks and this package does not is a vulnerability. Report it the same way.

## What the package does

- It masks values before anything is queued: the changes, metadata and error message of an activity record, and the
  headers, bodies, error message and URL of an HTTP record. The queue never holds the value it masked.
- It masks by field name, with the names and rules of the Laravel package, and its tests compare its answers with that
  package's own redactor. See [docs/redaction.md](docs/redaction.md).
- It stores a model's columns tagged `json:"-"`, and every `crypt.Encrypted` column, as `[REDACTED]`.
- It stores no query, fragment or credentials of a request's URL, and removes the query of URLs in `Location` and
  `Referer` headers and in error messages.
- It never reads or stores a `multipart/form-data` request body. Of a body it can't mask by field name, such as XML or text, it stores
  only a keyed hash. It stores nothing of a binary body or one over the capture limit.
- It keys that hash with a key derived from `APP_KEY`, so `APP_KEY` itself is used for nothing but encryption. Without
  `APP_KEY` there is no hash, because an unkeyed hash of a short secret can be guessed.
- It stores no body of a provider listed as a payment provider, unless `PAYMENT_BODY_MODE` says otherwise.
- It caps a stored error message at 2048 bytes after removing credentials from it.
- `elastic-audit:setup` never deletes an index, and never changes a lifecycle policy or index template that exists,
  unless it is run with `--replace`. A queued write never creates an index.
- Recording never fails the work it records: a record that can't be written is passed to Laravel's error reporting.

## What the application is responsible for

- **Names that don't look secret.** Redaction works by field name. A secret inside free text, such as a note, or under
  a name that does not look sensitive, such as `reference`, is stored as it is. Add such names with `Block`.
- **Every opt-out.** Each of these stores what redaction would hide: an entry in `Allow`,
  `ELASTIC_AUDIT_HTTP_LOGS_UNDECODABLE_BODY_MODE=preview`, `ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE=preview`, and a
  column tagged `json:"-"` that is named in `activity.Only`. Treat each like a password written in clear text.
- **Documents of your own.** `audit.From(ctx).Write` stores its fields as they are given. A log type of your own must
  mask its fields before calling it, for example with the `redact` package.
- **What a record says.** Set `Provider`, `Event` and the entity of a call or webhook from your own code, never from
  request input, or a caller could make the log say what it wants.
- **Webhook signatures.** `httplog.Incoming` records what arrives. Check the provider's signature in your own
  middleware; listed before `Incoming`, it keeps forged webhooks out of the log, and listed after it, they are
  recorded with the status your check answered.
- **The queue.** Documents wait in the queue as JSON, and a job that fails for good stays in the failed jobs table.
  Both hold what the logs hold, so protect them as you protect the logs.
- **The cluster.** Give the application an Elasticsearch user or API key with only the privileges it needs, and give
  read access to the audit indexes only to those who may see what they hold: user ids, the entities they changed, and
  the masked requests and responses of third-party calls.
- **Retention.** The lifecycle policy deletes whole indexes. Choose its age for what the records hold, remember that
  `elastic-audit:setup --replace` changes it for every application that shares it, and that a shorter age deletes old
  indexes at once.
- **`APP_KEY`.** Keep it secret. Changing it changes the keyed `hmac-sha256:` hash of the bodies that are not stored,
  so such a hash no longer matches one stored before. The `sha256:` hash of a masked body has no key.
