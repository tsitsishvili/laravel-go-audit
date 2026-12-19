# Changelog

All notable changes to this package are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). While the version is `0.x`, a minor release may break the
API, a default or a document's fields; such changes are listed under **Breaking**, with what to change.

## [Unreleased]

The first release.

### Added

- `audit.New()`, a Laravel Go package that names, creates and checks the Elasticsearch indexes of audit logs and
  queues documents for indexing, on the connection of `laravel-go-elastic`.
- Index, alias, template and lifecycle policy names equal to those of the Laravel package `elastic-audit` for the same
  prefix, so both can write into the same indexes and its dashboards show what a Go service writes. The prefix comes
  from `APP_NAME` as in the Laravel package, or from `ELASTIC_AUDIT_INDEX_PREFIX`; every name can be set by a variable
  or in code.
- `elastic-audit:setup`, which installs the lifecycle policy and each log's index template when they are missing, and
  creates a log's first index only when its write alias does not exist. It never rolls over, deletes, or overwrites a
  policy or template that differs, unless `--replace` is given.
- `elastic-audit:health`, which checks the cluster, the policy, each template, each read alias, that each write alias
  has one index to write to behind the read alias, and its schema version. It exits with status 1 on a problem.
- `audit.From(ctx).Write`, which adds the fields every log has (`@timestamp`, `event_id`, `schema_version`,
  `service`, `execution`, `request_id`, `trace`) and queues the `IndexDocument` job. The job writes through the write
  alias with the event id as the document id, is tried 5 times, and never creates an index by itself.
- Package `activity`: `activity.Record` for records written by hand, and `activity.Model` for every created, updated
  and deleted model, with `Only` and `Except` to choose the columns. Columns tagged `json:"-"` and `crypt.Encrypted`
  columns are stored as `[REDACTED]`. `Record` never fails the caller.
- Package `httplog`: `httplog.Via` records calls made with Laravel Go's `httpclient`, one record per call however many
  times it was retried, and `httplog.Incoming` with `httplog.Describe` records webhooks. Headers and bodies are masked
  before anything is queued; bodies that can't be masked by field name keep only a keyed hash; multipart request
  bodies are never stored.
- Package `redact`, which masks values by field name, cleans error messages, headers and URLs, and reduces a body to
  what may be stored, with the names and rules of the Laravel package. Its tests compare it with that package's own
  redactor.
- Settings for the indexes, the lifecycle policy, the queue, and each log's switch, sampling, retention, body limits
  and body modes, read from `ELASTIC_AUDIT_*` variables. Settings that can never work stop the application at startup.
- Documentation: guides for activity logs, HTTP logs, redaction, configuration, indexes, writing a log type, testing
  and troubleshooting, and examples that compile with the tests.
