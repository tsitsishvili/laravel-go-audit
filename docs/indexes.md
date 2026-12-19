# Indexes, setup and health

- [How a log is stored](#how-a-log-is-stored)
- [Names](#names)
- [Sharing indexes with a Laravel application](#sharing-indexes-with-a-laravel-application)
- [Indexes of its own](#indexes-of-its-own)
- [The lifecycle](#the-lifecycle)
- [elastic-audit:setup](#elastic-auditsetup)
- [elastic-audit:health](#elastic-audithealth)
- [After a mapping change](#after-a-mapping-change)
- [Mapped fields](#mapped-fields)

## How a log is stored

Each log, such as `activity_logs`, lives in a series of indexes that Elasticsearch rolls over as they age or grow.
For the prefix `shop`:

| Piece | Name | What it is for |
| --- | --- | --- |
| Indexes | `shop_activity_logs-000001`, `-000002`, ... | Hold the documents. A new one starts at each rollover. |
| Write alias | `shop_activity_logs_write` | Points at the one index that takes new documents. Every write goes through it. |
| Read alias | `shop_activity_logs` | Points at every index of the log. Dashboards and searches read through it. |
| Index template | `shop_activity_logs_template` | Gives every index matching `shop_activity_logs-*` its mapping, its settings and the read alias. |
| Lifecycle policy | `shop_elastic_audit_policy` | Shared by every log. Rolls the write alias over, and deletes old indexes. |

`elastic-audit:setup` creates the policy, the template and the first index with its two aliases. From then on,
Elasticsearch creates the next index from the template at each rollover and moves the write alias to it, and nothing
of this package takes part.

## Names

| Name | Default | Setting |
| --- | --- | --- |
| Prefix | `APP_NAME` lowercased, with spaces and dashes as underscores; `app_logs` without a name | `ELASTIC_AUDIT_INDEX_PREFIX` |
| Read alias | `<prefix>_<log>` | `ELASTIC_AUDIT_<LOG>_ALIAS` |
| Index | the read alias | `ELASTIC_AUDIT_<LOG>_INDEX` |
| Write alias | `<index>_write` | `ELASTIC_AUDIT_<LOG>_WRITE_ALIAS` |
| Index template | `<index>_template` | follows the index |
| Lifecycle policy | `<prefix>_elastic_audit_policy` | `ELASTIC_AUDIT_LIFECYCLE_POLICY` |

`<log>` is `activity_logs` or `http_logs`, and `<LOG>` the same in capitals. A name set on the `audit.Log` in code
wins over its variable. Names may hold lowercase letters, digits, dots, dashes and underscores; any other name stops
the application at startup. See [names](configuration.md#names) in the configuration guide for an example.

## Sharing indexes with a Laravel application

With no settings, every name equals the Laravel package's for the same prefix, and the default prefix is what the
Laravel package derives from the same `APP_NAME`. A Go service and a Laravel application with the same prefix then
write into the same indexes, and share one index template per log and one lifecycle policy. Its dashboards show both.

Setup never changes a template or policy that is already there, so the two cannot overwrite each other. If the Go
service's settings would install a different one, setup stops and says what differs: see
[elastic-audit:setup](#elastic-auditsetup). Keep the settings they share equal on both sides: the replicas, the
rollover and the deletion. The two packages name them differently; the configuration guide
[pairs the names](configuration.md#beside-the-laravel-package).

To share the Laravel application's indexes from a service with another `APP_NAME`, give it the Laravel application's
prefix:

```ini
ELASTIC_AUDIT_INDEX_PREFIX=shop
```

## Indexes of its own

To give a Go service indexes of its own that the Laravel dashboards still show, set only the index name:

```ini
ELASTIC_AUDIT_INDEX_PREFIX=shop
ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX=shop_go_activity
```

The service then writes to `shop_go_activity-000001` through `shop_go_activity_write`, with a template of its own,
`shop_go_activity_template`, and the index joins the read alias `shop_activity_logs`. A write alias can hold only one
index to write to, which is why a custom index gets a write alias of its own.

The index may not start with the read alias and a dash, such as `shop_activity_logs-go`: the Laravel package's
template matches every index named so, and would give it the Laravel application's write alias. The application does
not start with such a name.

The Laravel package's prune command deletes through the read alias, so it also prunes these documents by their
`retention_days`.

The lifecycle policy is shared by default even when the index name is your own. To give a service its own retention,
give it its own policy as well:

```ini
ELASTIC_AUDIT_LIFECYCLE_POLICY=shop_go_audit_policy
ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER=90d
```

To keep a service wholly apart, so that no dashboard of the Laravel application shows it, give it a prefix of its own.

## The lifecycle

The policy has two phases:

- **Hot**: the write alias rolls over to a new index when its index is `ELASTIC_AUDIT_ROLLOVER_MAX_AGE` old (`30d`) or
  a primary shard reaches `ELASTIC_AUDIT_ROLLOVER_MAX_SHARD_SIZE` (`50gb`), whichever comes first.
- **Delete**: an index is deleted `ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER` (`360d`) after its rollover. With
  `ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED=false` there is no delete phase, and indexes are kept until you delete them.

Each index has one primary shard and `ELASTIC_AUDIT_REPLICAS` replicas.

The lifecycle deletes whole indexes. A record's `retention_days` deletes nothing by itself: this package has no prune
command, and the number is for the Laravel package's. So a record is kept at least until its index is deleted, however
short its retention, and no longer, however long. With the defaults, that is between 360 and about 390 days after it
was written.

With `ELASTIC_AUDIT_LIFECYCLE_ENABLED=false`, setup installs no policy and the template names none. Then nothing rolls
over: every document of a log goes into its first index, which grows without end until you roll it over or delete it
yourself.

## elastic-audit:setup

```shell
laravel elastic-audit:setup
```

Setup prepares Elasticsearch for every installed log:

1. It installs the lifecycle policy, when the lifecycle is on.
2. For each log, it installs the index template.
3. For each log whose write alias does not exist yet, it creates the first index, `<index>-000001`, with the write
   alias. The template adds the read alias, the mapping and the settings.

It prints a line for each step:

```text
Installed the lifecycle policy shop_elastic_audit_policy.
Installed the index template shop_activity_logs_template.
Created the index shop_activity_logs-000001 behind shop_activity_logs and shop_activity_logs_write.
```

and, when run again:

```text
The lifecycle policy shop_elastic_audit_policy is already in place.
The index template shop_activity_logs_template is already in place.
The write alias shop_activity_logs_write exists, so its indexes were left as they are.
```

It is safe to run on every deploy and beside other applications. It never rolls over, never deletes an index, and
never adds a second index to a write alias that exists, which would leave it with no single index to write to.

A policy or template that exists and differs from this application's is left as it is, and setup fails saying what
differs:

```text
audit: the lifecycle policy shop_elastic_audit_policy exists and differs from this application's: the age at which an index is deleted is "720d" there and "360d" here. Setup left it as it is, because another application may use it. Make this application's settings match it, give this application names of its own, or run elastic-audit:setup --replace to overwrite it for every application that uses it
```

Only the values this application sets are compared. Extra fields in an existing template, such as those the Laravel
package's template adds, are not a difference, and neither are the defaults Elasticsearch adds to a stored policy.

Then either make the settings match, give this application [names of its own](#indexes-of-its-own), or overwrite:

```shell
laravel elastic-audit:setup --replace
```

`--replace` installs this application's policy and templates over what is there, for every application that uses
them. A shorter retention applied that way deletes old indexes. Existing indexes keep the mapping they were created
with; a new template applies from the next rollover.

Setup needs a user or API key that may manage lifecycle policies and index templates, and create indexes and aliases
under the log's names. At run time, the application only creates documents through the write aliases.

`audit.From(ctx).Setup(ctx, replace, report)` runs the same steps from code, for example in a test.

## elastic-audit:health

```shell
laravel elastic-audit:health
```

Health checks, without changing anything, that:

- the cluster answers;
- the lifecycle policy exists, when the lifecycle is on;
- each log's index template exists;
- each log's read alias exists;
- each log's write alias exists and has one index to write to: its only index, or the one marked `is_write_index`;
- that index is behind the read alias, so dashboards show what is written to it;
- that index's mapping has the schema version of the installed log type.

It prints `The audit logs are in place.`, or each problem and how to fix it, and then exits with status 1. Run it after
setup in a deploy, or from a scheduled task, to learn of a problem before the failed jobs pile up.

`audit.From(ctx).Health(ctx)` returns the same problems, one line each, and nothing when all is in place.

## After a mapping change

Each log's mapping has a schema version: 4 for activity logs and 5 for HTTP logs. A release that changes a log's
fields raises its version, and its changelog says so. Indexes keep the mapping they were created with, and the
mapping is strict, so until a new index starts, documents with a new field are refused and their jobs fail.

To move to a new mapping:

1. Install the new template. `elastic-audit:setup` reports that the template differs; when this application owns it,
   run `elastic-audit:setup --replace`. When it shares the template with a Laravel application, upgrade the two
   together, so they install the same template.
2. Roll the write alias over, so a new index starts with the new mapping. With your cluster's credentials:

   ```shell
   curl -X POST "$ELASTICSEARCH_URL/shop_activity_logs_write/_rollover"
   ```

3. Run `elastic-audit:health`. It no longer reports a schema version that differs.

Do it in the deploy that brings the new version. A refused document's job is tried 5 times, waiting 10 seconds, 1
minute, then 5 minutes between tries, so documents written in the minutes before the rollover still arrive. Old
documents stay readable through the read alias.

## Mapped fields

Every log's mapping is strict, so a document with a field outside it is refused. These fields are mapped for every
log; the guides for [activity logs](activity-logs.md#what-a-record-holds) and [HTTP logs](http-logs.md#what-a-record-holds)
list each log's own.

| Field | Mapping |
| --- | --- |
| `@timestamp` | date |
| `event_id` | keyword |
| `schema_version` | short |
| `request_id` | keyword |
| `service.name`, `service.environment` | keyword |
| `execution.type`, `execution.name`, `execution.action` | keyword |
| `trace.id`, `trace.span_id` | keyword |
| `trace.traceparent` | keyword, not indexed |
| `retention_days` | short |
| `success` | boolean |
| `error.class` | keyword |
| `error.message` | text |

The mapping's `_meta.elastic_audit` holds the log's name and schema version, which health reads.
