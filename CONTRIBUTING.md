# Contributing

This package is the Go side of the Laravel package [`elastic-audit`](https://github.com/tsitsishvili/elastic-audit):
it writes the same documents into the same indexes, so that one set of dashboards shows both. Most decisions here
follow from that. A change that makes a document, a name or a masked value differ from the Laravel package's needs a
reason, a test, and a line in the documentation that says how they differ.

The connection itself belongs to [`laravel-go-elastic`](https://github.com/tsitsishvili/laravel-go-elastic). Code that
configures the client, its credentials or its retries goes there.

## Setup

Go 1.27 is all you need, and it does not have to be installed on your machine: every command below runs in Docker.

`go.mod` points `github.com/tsitsishvili/laravel-go-elastic` at the sibling checkout with a `replace`, so clone both
side by side:

```text
packages/
├── laravel-go-elastic/
└── laravel-go-audit/
```

and mount the sibling where the `replace` points:

```shell
docker run --rm -v "$PWD":/src -w /src -v "$PWD/../laravel-go-elastic":/laravel-go-elastic:ro -v lge-gomod:/go/pkg/mod -v lge-gocache:/root/.cache/go-build golang:1.27 go test -race -p 1 ./...
```

The two named volumes keep downloaded modules and the build cache between runs, and are shared with
`laravel-go-elastic`. `-p 1` is required in Docker: without it the build is killed for memory while compiling the
official client's typed API. With Go installed locally, `go test -race ./...` is enough.

## Tests

The tests run without a network. They build an application with `laraveltest` on the `sync` queue, and give
`laravel-go-elastic` a stub transport that records what it was sent, so a document reaches the stub before the call
that wrote it returns.

The live tests talk to a real cluster and are skipped unless `ELASTICSEARCH_TEST_URL` is set. They run setup, writes
and the health check under a prefix of their own, `lga_test_<time>`, and delete what they created. Against the
cluster of the sibling projects' Docker Compose file:

```shell
docker run --rm -v "$PWD":/src -w /src -v "$PWD/../laravel-go-elastic":/laravel-go-elastic:ro -v lge-gomod:/go/pkg/mod -v lge-gocache:/root/.cache/go-build --network packages_default -e ELASTICSEARCH_TEST_URL=http://elasticsearch:9200 golang:1.27 go test -race -p 1 ./...
```

Against a cluster published on your machine's port 9200, use `-e ELASTICSEARCH_TEST_URL=http://host.docker.internal:9200`
instead of the network. When nothing runs locally, start a single node:

```shell
docker run --rm -p 9200:9200 -e discovery.type=single-node -e xpack.security.enabled=false docker.elastic.co/elasticsearch/elasticsearch:9.5.2
```

### Beside a Laravel application

`TestWritesBesideALaravelApplication`, in `activity` and in `httplog`, is for checking by hand that a Laravel
application with `elastic-audit` shows what this package writes. It takes its settings from the `ELASTIC_AUDIT_*`
variables of the process and deletes nothing. Give it the Laravel application's prefix, which is its `APP_NAME` in
lower snake case unless `LOG_ELASTICSEARCH_INDEX_PREFIX` sets it there. Give it the Laravel side's replicas and
lifecycle settings too, or setup refuses, as it should; `docs/configuration.md` pairs the names. Then set
`ELASTIC_AUDIT_TEST_BESIDE=written`:

```shell
docker run --rm -v "$PWD":/src -w /src -v "$PWD/../laravel-go-elastic":/laravel-go-elastic:ro -v lge-gomod:/go/pkg/mod -v lge-gocache:/root/.cache/go-build --network packages_default -e ELASTICSEARCH_TEST_URL=http://elasticsearch:9200 -e ELASTIC_AUDIT_TEST_BESIDE=written -e ELASTIC_AUDIT_INDEX_PREFIX=your_laravel_prefix -e ELASTIC_AUDIT_REPLICAS=0 golang:1.27 go test -p 1 -run TestWritesBesideALaravelApplication -v ./...
```

Then look for the records in the Laravel application's dashboard. To check that setup refuses to overwrite a policy
the Laravel side installed with other settings, give a setting that differs, such as
`-e ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER=30d`, set `ELASTIC_AUDIT_TEST_BESIDE=refused`, and run only `./activity`.

### The Laravel package's answers

The `redact` tests compare this package with the Laravel package on field names, error messages, header names,
header values, URLs and bodies. The answers live in `redact/testdata/*.json`, and `redact/testdata/golden.php` writes
them by running the Laravel package's own redactor. Run it after the Laravel package changes its rules, or after you
add a case:

```shell
php redact/testdata/golden.php redact/testdata ../elastic-audit
```

It needs PHP 8.4 or newer and an `elastic-audit` checkout, and nothing else: it requires the three classes it uses
directly. Commit the JSON it writes with the change that needs it. Never edit the JSON by hand: a test that disagrees
with the Laravel package is a finding, not a fixture to adjust.

## Before you open a pull request

Run the same checks as a release:

```shell
docker run --rm -v "$PWD":/src -w /src -v "$PWD/../laravel-go-elastic":/laravel-go-elastic:ro -v lge-gomod:/go/pkg/mod -v lge-gocache:/root/.cache/go-build golang:1.27 sh -c 'test -z "$(gofmt -l .)" && go vet -p 1 ./... && go mod tidy -diff && go test -race -p 1 ./...'
```

It fails when a file is not formatted, `go vet` finds a problem, `go.mod` or `go.sum` is not tidy, or a test fails.
`gofmt -l .` lists the files to format, and `gofmt -w .` formats them.

## Guidelines

- **Documents match the Laravel package.** Field names, mappings, alias names, the default prefix and the masked
  values are the Laravel package's. A test checks each log's mapping against it (`TestTheMappingIsTheLaravelPackages`).
  Where Go can't match, such as the order of JSON keys, document the difference.
- **Mask before queueing.** A log type masks every value it takes from the application before it calls
  `audit.Write`. The queue stores the document as plain JSON.
- **Recording never fails the recorded work.** `activity.Record`, model events, `httplog.Via` and `httplog.Incoming`
  report a failure, or a panic while a record is built, with `laravel.Report`, and carry on. `Via` returns exactly
  what the client returned.
- **Bad settings stop the application at startup.** Check a setting where it is read and return an error that names
  the variable and says what to do. A log type appends to `Config.Errors`.
- **Startup never contacts Elasticsearch.** An application must boot while the cluster is down.
- **Setup never destroys.** It does not delete, roll over, or change what exists, unless `--replace` says so, because
  other applications may use the same names. A queued write never creates an index (`require_alias=true`).
- **A new setting** gets an `ELASTIC_AUDIT_*` variable, a field on the `Config` it belongs to, the Laravel package's
  default when it has the same setting, a startup check if a value can be wrong, and rows in
  [docs/configuration.md](docs/configuration.md): one with the variable, and one that pairs it with the Laravel
  package's name.
- **A mapping change** raises the log's `SchemaVersion`, and the changelog says how to move to it (see
  [docs/indexes.md](docs/indexes.md#after-a-mapping-change)).
- **Tests use the exported API.** They live in the `_test` packages and build an application with `laraveltest`, as
  an application would. Name a test after the behavior it checks, as a sentence:
  `TestAFaultWhileLoggingNeverReachesTheCaller`.
- **Tests stay off the network.** Use the stub transport. Only a live test may need a cluster, and it must skip
  without `ELASTICSEARCH_TEST_URL`.
- **Comments say why.** The code says what.

## Documentation

Update the documentation in the same pull request as the change:

- the README when installation changes;
- the guide under [`docs/`](docs) that covers the behavior, and [docs/troubleshooting.md](docs/troubleshooting.md)
  when an error message changes;
- the `example_test.go` of the package when a usage snippet changes. The guides copy most of their snippets from the
  examples, which compile with the tests, so an example that no longer compiles fails the build. The `redact` examples also run
  and check their output;
- [`CHANGELOG.md`](CHANGELOG.md), under `[Unreleased]`, for every change a user could notice, a change to a stored
  document included.

## Commits

Keep each commit to one change, with a message in the
[Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) style used across these packages:

```text
feat(httplog): record the provider's request id
fix(redact): mask a header named X-Session-Token
docs: explain rolling over after a mapping change
test(activity): check that a deleted model keeps its old values
```

The person who makes a commit is its author. If you use an AI assistant, don't add `Co-Authored-By` trailers, session
links or "Generated with" footers for it.

## Versions

Releases are Git tags in the form `vMAJOR.MINOR.PATCH`, which Go reads as module versions.

While Laravel Go is in beta, the package stays at `v0`. A minor release (`v0.2.0`) may break the API, a default, or
the fields of a document; a patch release (`v0.1.1`) only fixes bugs. List every breaking change under **Breaking** in
the changelog, with what to change. A fix that masks more than before is a patch; one that masks less is not.

From `v1.0.0`, a breaking change needs a new major version, and Go requires the module path to change with it
(`github.com/tsitsishvili/laravel-go-audit/v2`).

A Laravel Go, `laravel-go-elastic` or `go-elasticsearch` update is a change of its own: update `go.mod`, run
`go mod tidy` and every test, the live ones included, and note it in the changelog.

## Releasing

1. Release `laravel-go-elastic` first if this release needs a change in it.
2. In `go.mod`, require the released `laravel-go-elastic` version and remove the `replace`, which only works in this
   checkout: an application that requires this module would not find `laravel-go-elastic v0.0.0`. Run
   `go mod tidy`. Without the sibling mounted, the Docker commands above no longer need
   `-v "$PWD/../laravel-go-elastic":/laravel-go-elastic:ro`.
3. Run the checks above, and the live tests against Elasticsearch 9.
4. Check a record beside a Laravel application with the latest `elastic-audit`, as
   [above](#beside-a-laravel-application).
5. In `CHANGELOG.md`, rename `[Unreleased]` to the version and date, and start a new empty `[Unreleased]`.
6. Commit: `release v0.1.0`.
7. Tag and push: `git tag v0.1.0`, then `git push origin main v0.1.0`.

## Pull request checklist

- The change does one thing.
- Tests were added or changed for any behavior that changed.
- The checks above pass.
- The documentation and the changelog are updated.
- Documents, names and masked values still match the Laravel package's, or the difference is documented.
- No secrets, real cluster URLs, real documents or `.env` files are included, in code, tests or docs.
