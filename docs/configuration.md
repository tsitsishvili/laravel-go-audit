# Configuration

- [Environment variables](#environment-variables)
- [Names](#names)
- [Settings in code](#settings-in-code)
- [Startup checks](#startup-checks)
- [Beside the Laravel package](#beside-the-laravel-package)

The connection to Elasticsearch is set by [`laravel-go-elastic`](https://github.com/tsitsishvili/laravel-go-elastic),
with `ELASTICSEARCH_URL` and its credentials. This page covers the settings of the audit logs.

## Environment variables

The package reads these when the application starts. Laravel Go reads them from the process environment and the
`.env` file, and tests may set them with `laraveltest.Env`. A variable set to an empty value counts as unset.

The names are this package's own. The Laravel package `elastic-audit` reads the same settings under other names, with
the same defaults but one; [beside the Laravel package](#beside-the-laravel-package) pairs them.

### Indexes and the queue

| Variable | Default | Meaning |
| --- | --- | --- |
| `ELASTIC_AUDIT_INDEX_PREFIX` | from `APP_NAME` | Starts every default name. See [names](#names). |
| `ELASTIC_AUDIT_REPLICAS` | `1` | Replicas of each index. Use `0` on a single node. |
| `ELASTIC_AUDIT_QUEUE` | the default queue | The queue that documents wait on, on the default queue connection. |

### The lifecycle

| Variable | Default | Meaning |
| --- | --- | --- |
| `ELASTIC_AUDIT_LIFECYCLE_ENABLED` | `true` | Whether indexes follow the lifecycle policy. |
| `ELASTIC_AUDIT_LIFECYCLE_POLICY` | `<prefix>_elastic_audit_policy` | The policy's name. |
| `ELASTIC_AUDIT_ROLLOVER_MAX_AGE` | `30d` | Start a new index at this age. |
| `ELASTIC_AUDIT_ROLLOVER_MAX_SHARD_SIZE` | `50gb` | Start a new index at this size. |
| `ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED` | `true` | Whether old indexes are deleted. |
| `ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER` | `360d` | Delete an index this long after its rollover. |

Ages and sizes are in Elasticsearch's units, such as `7d`, `12h`, `50gb` or `500mb`, and are passed to the policy as
they are. See [the lifecycle](indexes.md#the-lifecycle).

### Activity logs

| Variable | Default | Meaning |
| --- | --- | --- |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED` | `true` | Off records nothing. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_RETENTION_DAYS` | `360` | Days a record is kept, 1 to 32767. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_RETAIN_FOREVER` | `false` | Keep records until their index is deleted. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_ALIAS` | `<prefix>_activity_logs` | The read alias. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX` | the read alias | The name of the log's indexes. |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_WRITE_ALIAS` | `<index>_write` | The write alias. |

### HTTP logs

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
| `ELASTIC_AUDIT_HTTP_LOGS_ALIAS` | `<prefix>_http_logs` | The read alias. |
| `ELASTIC_AUDIT_HTTP_LOGS_INDEX` | the read alias | The name of the log's indexes. |
| `ELASTIC_AUDIT_HTTP_LOGS_WRITE_ALIAS` | `<index>_write` | The write alias. |

The guides for [activity logs](activity-logs.md#settings) and [HTTP logs](http-logs.md#settings) explain each.

## Names

For a log named `activity_logs`:

| Name | Default | Setting |
| --- | --- | --- |
| Prefix | `APP_NAME` lowercased, with spaces and dashes as underscores; `app_logs` without a name | `ELASTIC_AUDIT_INDEX_PREFIX` |
| Read alias | `<prefix>_activity_logs` | `ELASTIC_AUDIT_ACTIVITY_LOGS_ALIAS` |
| Index | the read alias, so indexes are `<index>-000001`, `-000002`, ... | `ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX` |
| Write alias | `<index>_write` | `ELASTIC_AUDIT_ACTIVITY_LOGS_WRITE_ALIAS` |
| Index template | `<index>_template` | follows the index |
| Lifecycle policy | `<prefix>_elastic_audit_policy` | `ELASTIC_AUDIT_LIFECYCLE_POLICY` |

Every log follows the same pattern, with its own name in place of `activity_logs`: `ELASTIC_AUDIT_<NAME>_ALIAS`,
`_INDEX` and `_WRITE_ALIAS`. `ELASTIC_AUDIT_INDEX_PREFIX` is lowercased when it is read, as the Laravel package does,
so `Shop` is `shop`.

With `APP_NAME="My Shop"`, the defaults are:

| Name | Value |
| --- | --- |
| Prefix | `my_shop` |
| Read aliases | `my_shop_activity_logs`, `my_shop_http_logs` |
| First indexes | `my_shop_activity_logs-000001`, `my_shop_http_logs-000001` |
| Write aliases | `my_shop_activity_logs_write`, `my_shop_http_logs_write` |
| Lifecycle policy | `my_shop_elastic_audit_policy` |

Names may hold lowercase letters, digits, dots, dashes and underscores, start with a letter or a digit, and be at most
248 bytes long. The default prefix is what the Laravel package derives from the same `APP_NAME`. An `APP_NAME` with
other characters, such as a dot, an apostrophe or a non-English letter, stops the application and asks for
`ELASTIC_AUDIT_INDEX_PREFIX`, because the two packages would turn it into different prefixes.

[Indexes, setup and health](indexes.md#names) explains what each name is for, and how to share indexes with a Laravel
application or keep apart from it.

## Settings in code

A function passed to `audit.New` changes the settings after the environment is read. So do the `Configure` options
of each log type, for that log's settings:

```go
audit.New(
	activity.Install(),
	func(cfg *audit.Config) {
		cfg.Prefix = "shop"
		cfg.Replicas = 0
		cfg.Lifecycle.DeleteAfter = "720d"
		for i := range cfg.Logs {
			if cfg.Logs[i].Name == activity.LogName {
				cfg.Logs[i].Index = "shop_go_activity"
			}
		}
	},
)
```

The functions run in the order they are given. A log type adds its log to `cfg.Logs` when it runs, so put a function
that changes a log after the log type. A name set in code wins over its variable; a name left empty is filled in from
its variable or default after every function has run, so `Lifecycle.Policy` and each log's names follow a `Prefix` set
in code.

| `audit.Config` field | Variable |
| --- | --- |
| `Prefix` | `ELASTIC_AUDIT_INDEX_PREFIX` |
| `Replicas` | `ELASTIC_AUDIT_REPLICAS` |
| `Queue` | `ELASTIC_AUDIT_QUEUE` |
| `Lifecycle.Enabled`, `Policy`, `RolloverMaxAge`, `RolloverMaxShardSize`, `DeleteEnabled`, `DeleteAfter` | the [lifecycle variables](#the-lifecycle) |
| `Logs[i].Alias`, `Index`, `WriteAlias` | `ELASTIC_AUDIT_<NAME>_ALIAS`, `_INDEX`, `_WRITE_ALIAS` |

`activity.Configure` and `httplog.Configure` change `activity.Config` and `httplog.Config`, whose fields are named after
their variables. Some settings exist only in code:

| Setting | Where |
| --- | --- |
| Names to mask or to store in clear text | `activity.Config.Redaction`, `httplog.Config.Redaction.Headers` and `.Body`. See [redaction](redaction.md#adding-your-own-names). |
| Payment providers | `httplog.Config.PaymentProviders`. See [payment providers](http-logs.md#payment-providers). |
| Models to record | `activity.Model[M]()`, with `activity.Only` and `activity.Except`. See [recording models](activity-logs.md#recording-models). |

## Startup checks

A setting that can never work stops the application before it serves anything, with an error that names the setting.
The package does not contact Elasticsearch at startup, so an application boots while the cluster is down, and a
missing index shows up in `elastic-audit:health` and in failed jobs, not at startup.

The application does not start when:

- a variable that takes a number or a switch holds something else, such as `ELASTIC_AUDIT_REPLICAS=two`;
- the prefix or a log's alias, index or write alias is not a valid name, or, while the lifecycle is on, the policy
  name is not;
- `APP_NAME` holds characters the two packages turn into different prefixes, and no prefix is set;
- `ELASTIC_AUDIT_REPLICAS` is negative;
- the lifecycle and deletion are on, and code set `Lifecycle.DeleteAfter` empty;
- a log reads and writes through the same alias, or two logs share a name;
- a log's index starts with its read alias and a dash, or with another log's index and a dash, so that another
  template would match it;
- a retention is outside 1 to 32767 days while keeping forever is off;
- the sample rate is outside 0 to 1, a byte limit is negative, or a body mode is neither `metadata` nor `preview`;
- `activity.Model` is given a type that is not a struct.

[Troubleshooting](troubleshooting.md#at-startup) lists each message and what to change.

## Beside the Laravel package

The Laravel package `elastic-audit` (v6.1) reads the same settings under other names. An application of each that
share indexes need these to agree, each in its own `.env`:

| This package | Laravel package | Must agree to share indexes |
| --- | --- | --- |
| `ELASTIC_AUDIT_INDEX_PREFIX` | `LOG_ELASTICSEARCH_INDEX_PREFIX` | yes, or the same `APP_NAME` |
| `ELASTIC_AUDIT_REPLICAS` | `LOG_ELASTICSEARCH_REPLICAS` | yes |
| `ELASTIC_AUDIT_LIFECYCLE_ENABLED` | `LOG_ELASTICSEARCH_LIFECYCLE_ENABLED` | yes |
| `ELASTIC_AUDIT_LIFECYCLE_POLICY` | `LOG_ELASTICSEARCH_LIFECYCLE_POLICY` | yes |
| `ELASTIC_AUDIT_ROLLOVER_MAX_AGE` | `LOG_ELASTICSEARCH_ROLLOVER_MAX_AGE` | yes |
| `ELASTIC_AUDIT_ROLLOVER_MAX_SHARD_SIZE` | `LOG_ELASTICSEARCH_ROLLOVER_MAX_SHARD_SIZE` | yes |
| `ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED` | `LOG_ELASTICSEARCH_LIFECYCLE_DELETE_ENABLED` | yes |
| `ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER` | `LOG_ELASTICSEARCH_LIFECYCLE_DELETE_AFTER` | yes |
| `ELASTIC_AUDIT_<LOG>_ALIAS`, `_INDEX`, `_WRITE_ALIAS` | `index_alias` and `index_alias_write` in `config/activity_logs.php` and `config/http_logs.php` | see [indexes of its own](indexes.md#indexes-of-its-own) |
| `ELASTIC_AUDIT_QUEUE` | `ACTIVITY_LOGS_QUEUE`, `HTTP_LOGS_QUEUE` | no |
| `ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED`, `_RETENTION_DAYS`, `_RETAIN_FOREVER` | `ACTIVITY_LOGS_ENABLED`, `_RETENTION_DAYS`, `_RETAIN_FOREVER` | no |
| `ELASTIC_AUDIT_HTTP_LOGS_ENABLED` | `HTTP_LOGS_ENABLED`, which is off unless set there | no |
| `ELASTIC_AUDIT_HTTP_LOGS_SAMPLE_RATE`, `_RETENTION_DAYS`, `_RETAIN_FOREVER`, `_BODY_PREVIEW_BYTES`, `_BODY_MAX_BYTES`, `_BODY_CAPTURE_MAX_BYTES`, `_UNDECODABLE_BODY_MODE`, `_PAYMENT_BODY_MODE` | `HTTP_LOGS_` and the same name | no |

The settings that must agree shape the policy and the templates the two share. When they differ, setup stops and says
what differs, and changes nothing: see [elastic-audit:setup](indexes.md#elastic-auditsetup). The others decide only
what each application writes.

The connection is set apart on each side: `ELASTICSEARCH_URL` and its credentials here, through
[`laravel-go-elastic`](https://github.com/tsitsishvili/laravel-go-elastic), and `LOG_ELASTICSEARCH_HOST`, `_PORT`,
`_SCHEME` and its credentials in the Laravel package.
