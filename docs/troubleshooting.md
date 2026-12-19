# Troubleshooting

- [At startup](#at-startup)
- [From elastic-audit:setup](#from-elastic-auditsetup)
- [From elastic-audit:health](#from-elastic-audithealth)
- [From the queue](#from-the-queue)
- [In the error reports](#in-the-error-reports)
- [A panic from From or Record](#a-panic-from-from-or-record)
- [Nothing shows up in the dashboards](#nothing-shows-up-in-the-dashboards)

## At startup

A setting that can never work stops the application before it serves anything. Laravel Go prefixes the package's
errors with `laravel: the package *audit.Package: audit:`, left out below. Errors of the log types follow one another,
one for each setting.

| Message | Cause and fix |
| --- | --- |
| `APP_NAME "Shop.ge" has characters that the Laravel package turns into a prefix in its own way: set ELASTIC_AUDIT_INDEX_PREFIX to the prefix to use` | The default prefix comes from `APP_NAME`, and the two packages would derive different prefixes from a dot, an apostrophe or a non-English letter. Set `ELASTIC_AUDIT_INDEX_PREFIX`, to the Laravel application's prefix if you share its indexes. |
| `the prefix "Shop" can't start a name, because it has an uppercase letter: set ELASTIC_AUDIT_INDEX_PREFIX` | Code set `cfg.Prefix` to a name Elasticsearch refuses. The variable is lowercased when it is read; a prefix set in code is not. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_ALIAS is "shop logs", which can't be a name in Elasticsearch, because it may hold only lowercase letters, digits, dots, dashes and underscores, and must start with a letter or a digit` | Use such a name. The same check applies to `_INDEX`, `_WRITE_ALIAS` and every log. |
| `the lifecycle policy name "..." is invalid, because ...: set ELASTIC_AUDIT_LIFECYCLE_POLICY` | As above, for the policy. |
| `ELASTIC_AUDIT_REPLICAS is -1: use 0 or more` | Use `0` on a single node, `1` or more on a cluster. |
| `ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER is empty while deletion is on: ...` | Code set `cfg.Lifecycle.DeleteAfter` to `""`. Give it an age such as `360d`, or turn deletion off. |
| `the log activity_logs reads and writes through the one alias "shop_activity_logs": ...` | The write alias equals the read alias. A write alias holds one index and a read alias all of them, so give `ELASTIC_AUDIT_ACTIVITY_LOGS_WRITE_ALIAS` a name of its own, or leave it unset. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX is "shop_activity_logs-go", which the template of the alias shop_activity_logs would also match: choose a name that doesn't start with "shop_activity_logs-"` | The Laravel package's template would claim such an index. Choose a name such as `shop_go_activity`. See [indexes of its own](indexes.md#indexes-of-its-own). |
| `the logs activity_logs and http_logs both use the name "...": give each log its own alias, index and write alias` | Two logs were given the same name by their variables or in code. |
| `the index name "..." of the log http_logs is inside the template pattern "...-*" of the log activity_logs: choose a name that doesn't start with it` | One log's template would match the other's indexes. |
| `the log deployments is in Config.Logs more than once` | A log type of your own adds its log twice. |
| `Config.Logs[2] has the name "Deployments": use lowercase letters, digits and underscores, starting with a letter, such as activity_logs` | A log type of your own has a bad `Name`. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS is 0: use 1 to 32767, or turn ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER on` | The retention must fit the `short` field it is stored in. The same holds for HTTP logs. |
| `activity.Model is given *models.Order: give it a model's struct type, such as activity.Model[models.Order]()` | Pass the struct type, not a pointer. |
| `ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE is 2: use a number from 0 to 1` | `0.25` records a quarter of the calls. |
| `ELASTIC_AUDIT_HTTP_LOGS_BODY_MAX_BYTES is -1: use 0 or more` | The same holds for the preview and capture limits. |
| `ELASTIC_AUDIT_HTTP_LOGS_PAYMENT_BODY_MODE is "full": use metadata or preview` | The same holds for `UNDECODABLE_BODY_MODE`. |

Passing `activity.Install` or `httplog.Install` to `audit.New` twice stops the application with Laravel Go's own
message, `laravel: the package *audit.Package: registers *activity.Activity in Services more than once: register each
service type once`. Pass each once, with every model in the one `activity.Install`.

A value that is not a number or a switch at all is reported by Laravel Go's settings reader, without the prefix:

```text
config: ELASTIC_AUDIT_REPLICAS is set to "two", which isn't a whole number
config: ELASTIC_AUDIT_LIFECYCLE_ENABLED is set to "maybe", which isn't true or false
config: ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE is set to "half", which isn't a number from 0 to 1
```

The package does not contact Elasticsearch at startup. A cluster that is down shows up in the commands and the queue.

## From elastic-audit:setup

Setup stops at the first problem. Messages start with `audit:`.

| Message | Cause and fix |
| --- | --- |
| `the lifecycle policy shop_elastic_audit_policy exists and differs from this application's: the age at which an index is deleted is "720d" there and "360d" here. ...` | Another application, or an earlier deploy, installed the policy with other settings. Make `ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED`, `ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER`, `ELASTIC_AUDIT_ROLLOVER_MAX_AGE` and `ELASTIC_AUDIT_ROLLOVER_MAX_SHARD_SIZE` match it, give this application [a policy of its own](indexes.md#indexes-of-its-own), or overwrite it for every application with `--replace`. |
| `the index template shop_activity_logs_template exists and differs from this application's: template.settings.index.number_of_replicas is "1" there and "0" here. ...` | Most often the replicas, which must match between applications that share a template. A field of the mapping that differs or `is missing there` means the template is from another version of the log; see [after a mapping change](indexes.md#after-a-mapping-change). |
| `Elasticsearch could not be reached for GET /_ilm/policy/...: ...` | The cluster is down or `ELASTICSEARCH_URL` is wrong. See the [`laravel-go-elastic` troubleshooting guide](https://github.com/tsitsishvili/laravel-go-elastic/blob/main/docs/troubleshooting.md#at-run-time). |
| `Elasticsearch answered 403 to GET /_ilm/policy/...: action [cluster:admin/ilm/get] is unauthorized for user [...]` | The user or API key lacks a privilege. Elasticsearch's reason names the privileges that grant the action. Setup needs to manage lifecycle policies and index templates, and to create indexes and aliases. |
| `Elasticsearch answered 400 to PUT /shop_activity_logs-000001: index [shop_activity_logs-000001/...] already exists` | The first index exists, but the write alias does not, for example after the alias was removed by hand. Put the write alias back on the index that should take new documents, then run setup again. |
| `Elasticsearch answered 400 to PUT /shop_activity_logs-000001: ... an index or data stream exists with the same name as the alias` | An index is named like the read alias, `shop_activity_logs`, for example from documents written to it directly. Move its documents into the log with `_reindex`, delete it, and run setup again. |

## From elastic-audit:health

Health prints each problem and exits with status 1.

| Problem | Fix |
| --- | --- |
| `The lifecycle policy ... is missing: run elastic-audit:setup.` | Run setup. |
| `The index template ... of the log ... is missing, so its next index would have no mapping and no read alias: run elastic-audit:setup.` | Run setup before the next rollover, or the new index takes documents that no dashboard shows. |
| `The read alias ... of the log ... is missing: run elastic-audit:setup.` | Run setup. If the write alias exists, setup leaves its indexes alone: add the read alias to them by hand. |
| `The write alias ... of the log ... is missing: run elastic-audit:setup.` | Run setup. Until then every write of the log fails. |
| `The write alias ... is on 2 indexes (...) with no single one to write to, so Elasticsearch refuses every write through it: leave it on one index, or mark one with is_write_index.` | Someone added the alias to a second index. Remove it from every index but the newest, or set `is_write_index: true` on the newest. |
| `The index ... that the log ... writes to is not behind the read alias ..., so dashboards don't show its documents: add the alias to the index.` | The index was created without the template, or the template was missing at rollover. Add the read alias to it. |
| `The index ... of the log ... has schema version 4, and the installed log type writes version 5: roll the write alias over to a new index.` | The log's fields changed. Follow [after a mapping change](indexes.md#after-a-mapping-change). |
| `audit: Elasticsearch could not be reached for GET /: ...` | The cluster is down or unreachable. The other checks are skipped. |

## From the queue

A document that can't be written fails its `audit.IndexDocument` job. The queue tries it 5 times, waiting 10 seconds,
1 minute, then 5 minutes, and then moves it to the failed jobs table with the error. The worker logs each failure.

| Error | Cause and fix |
| --- | --- |
| `audit: the write alias shop_activity_logs_write of the log activity_logs does not exist: run elastic-audit:setup` | Setup has not run on this cluster, or the alias was removed. Run setup, then retry the failed jobs. |
| `audit: Elasticsearch answered 400 to PUT /..._write/_create/...: [1:2] mapping set to strict, dynamic introduction of [field] within [_doc] is not allowed` | The document has a field the index does not map: a log type of your own wrote a field outside its `Properties`, or a new version's documents reached an index with the old mapping. See [after a mapping change](indexes.md#after-a-mapping-change). |
| `audit: Elasticsearch answered 400 to PUT /..._write/_create/...: failed to parse field [...] of type [...]` | A field has a value of the wrong type for its mapping, such as text in `retention_days`. |
| `audit: Elasticsearch answered 400 to PUT /..._write/_create/...: no write index is defined for alias [...]` | The write alias is on several indexes. Run `elastic-audit:health`. |
| `audit: Elasticsearch answered 403 to PUT /..._write/_create/...: ...` | The application's user or API key may not create documents in the log's indexes. |
| `audit: Elasticsearch answered 429 ...` | The cluster is overloaded. The queue tries again. |
| `audit: the log "deployments" of a queued document is no longer installed` | The job was queued by a version of the application that installed that log type, and the worker runs one that doesn't. Install it again, or delete the failed jobs. |

On the `sync` connection the same errors come back from `Write`, and from `activity.Record` and `httplog` into the
error reports.

## In the error reports

`activity.Record`, model events, `httplog.Via` and `httplog.Incoming` never fail the work they record. A record that
can't be written goes to Laravel's error reporting instead, and so to your logs:

| Report | Cause and fix |
| --- | --- |
| `activity: the record "" was not written: it has no action` | Set `Event.Action`. |
| `activity: the record "order.paid" was not written: it sets both RetentionDays and Forever` | Set one of them. |
| `activity: the record "order.paid" was not written: its RetentionDays is 40000: use 1 to 32767` | Use a number that fits, or `Forever`. |
| `activity: the record "order.paid" was not written: its changes can't be stored as JSON: ...`, or `its metadata can't be stored as JSON: ...` | A value in `Changes` or `Metadata` can't be encoded as JSON, such as a channel or a function. |
| `activity: the record "order.paid" was not written: panic: ...` | Building the record panicked, for example in a value's `MarshalJSON` or `Error` method. |
| `activity: the record "order.paid" was not written: audit: the activity_logs document was not queued or written: ...` | The queue refused the job, or, on the `sync` connection, Elasticsearch refused the document; the rest says why. |
| `httplog: the stripe  record was not written: it has no Provider or no Event` | The provider or the event, here the event, is empty. Set both in `httplog.Call` or `httplog.Incoming`. |
| `httplog: the stripe payment_charge record was not written: ...` | As for activity records. |

In tests, check for them with `client.AssertReported`.

## A panic from From or Record

```text
laravel: the application has no services of type *activity.Activity: build them in laravel.Options.Services, or install the package that registers them in laravel.Options.Packages
```

The application does not install what the call needs:

| Type in the message | Add |
| --- | --- |
| `*audit.Audit` | `audit.New(...)` to `Packages` in `bootstrap/app.go`. |
| `*activity.Activity` | `activity.Install()` to `audit.New`. |
| `*httplog.HTTPLog` | `httplog.Install()` to `audit.New`. |
| `*elastic.Connection` | `elastic.New()` to `Packages`. |

A panic that names `laravel.ServicesOf` instead means the context carries no application, such as
`context.Background()` or `t.Context()`. Pass the request in a handler, the `ctx` a job or command receives, or
`client.Context()` in a test.

## Nothing shows up in the dashboards

Check, in order:

1. **The log is on.** `ELASTIC_AUDIT_*_ENABLED` is not `false`, and for HTTP logs the sample rate is not `0`.
2. **A worker runs.** Documents wait in the queue until a worker takes them. With `ELASTIC_AUDIT_QUEUE` set, the
   worker must listen on that queue: `laravel queue:work --queue=audit,default`.
3. **No jobs failed.** Look in the failed jobs table and the worker's log, and see [from the queue](#from-the-queue).
4. **The error reports are quiet.** See [in the error reports](#in-the-error-reports).
5. **The indexes are in place.** Run `laravel elastic-audit:health`.
6. **The names match.** A Laravel application's dashboards read its own read aliases. Compare its prefix with this
   application's: they differ when the two `APP_NAME`s differ and neither side sets its prefix, which is
   `ELASTIC_AUDIT_INDEX_PREFIX` here and `LOG_ELASTICSEARCH_INDEX_PREFIX` in the Laravel package.
7. **The filters match.** A Go service writes `execution.type` `http` or `unknown`, and its own `service.name`.

A document becomes visible to search about a second after it is written.
