# Testing

- [Choosing an approach](#choosing-an-approach)
- [Keep tests away from a real cluster](#keep-tests-away-from-a-real-cluster)
- [Check what is recorded](#check-what-is-recorded)
- [Check a recorded call](#check-a-recorded-call)
- [Check what reaches Elasticsearch](#check-what-reaches-elasticsearch)
- [Test against a real cluster](#test-against-a-real-cluster)

## Choosing an approach

Laravel Go runs every job on the `sync` connection in tests, so an audit record is written to Elasticsearch while the
test runs, unless the test says otherwise. Choose what your tests do with it:

| Approach | Use it for |
| --- | --- |
| [Turn the logs off](#keep-tests-away-from-a-real-cluster) | Every test that does not check its records. |
| [Fake the queue](#check-what-is-recorded) | Checking what a handler, job or model recorded, field by field. No Elasticsearch. |
| [Fake the node](#check-what-reaches-elasticsearch) | Checking the requests sent to Elasticsearch, such as the write alias. |
| [A real cluster](#test-against-a-real-cluster) | Checking that setup, the mapping and the health check work on your cluster. |

## Keep tests away from a real cluster

`laraveltest.New` reads your `.env`, so a test that records something would write it to the cluster `.env` names. In
`tests/tests.go`, turn both logs off and point Elasticsearch somewhere that refuses connections. Each test that checks
its records turns its log back on:

```go
func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			// ...
			"ELASTICSEARCH_URL":                   "http://127.0.0.1:1",
			"ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED": "false",
			"ELASTIC_AUDIT_HTTP_LOGS_ENABLED":     "false",
		}),
	}, with...)

	return laraveltest.New(t, bootstrap.Options(), with...)
}
```

A later `laraveltest.Env` wins over an earlier one. With the logs off, `activity.Record` and the model events record
nothing, and `httplog.Via` makes its calls without recording them.

With a log left on and nothing faked, each record fails to reach port 1 and is reported, so the test's output shows
`connection refused`, and `AssertNothingReported` fails.

## Check what is recorded

Fake the queue for the audit job only, with `queuetest.Only(audit.IndexDocument{})`. The fake keeps each document
instead of writing it, and other jobs run as usual. A helper decodes the documents of one log:

```go
// auditRecords returns the documents of one log that the test queued.
func auditRecords(t *testing.T, queued *queuetest.Fake, log string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, job := range queued.Pushed[audit.IndexDocument]() {
		if job.Job.Log != log {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal(job.Job.Document, &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}

	return records
}
```

Then check the records after the request:

```go
func TestPayingAnOrderIsRecorded(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_ENABLED": "true"}))
	queued := queuetest.New(client, queuetest.Only(audit.IndexDocument{}))

	client.Post("/orders/1001/pay", nil).AssertRedirect("/orders/1001")

	records := auditRecords(t, queued, activity.LogName)
	if len(records) != 1 || records[0]["action"] != "order.paid" {
		t.Fatalf("activity records = %v, want one order.paid", records)
	}
	if status := records[0]["changes"].(map[string]any)["status"]; status == nil {
		t.Errorf("the record holds no change of status: %v", records[0]["changes"])
	}
}
```

The documents are what Elasticsearch would receive: masked, with every field the record has, the core's included.
JSON numbers decode as `float64`, so compare a number with `1001.0`, or decode into a struct of your own.

The fake holds a job dispatched inside a transaction until the transaction commits, as the queue does. Code you call
directly takes `client.Context()`, as the [Laravel Go testing guide](https://laravel.com/go/docs/testing) explains:

```go
activity.Record(client.Context(), activity.Event{Action: "report.generated"})
queued.AssertPushedTimes[audit.IndexDocument](1)
```

To check that nothing was recorded, use `queued.AssertNotPushed[audit.IndexDocument]()`.

## Check a recorded call

Fake the provider with `httpclienttest` as usual. A call made through `httplog.Via` gets the fake's answer, and its
record holds it:

```go
func TestChargingAnOrderIsRecorded(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"ELASTIC_AUDIT_HTTP_LOGS_ENABLED": "true"}))
	httpclienttest.New(client).Respond("api.stripe.com/*", httpclienttest.JSON(map[string]string{"id": "pi_1"}))
	queued := queuetest.New(client, queuetest.Only(audit.IndexDocument{}))

	client.Post("/orders/1001/charge", nil).AssertOK()

	records := auditRecords(t, queued, httplog.LogName)
	if len(records) != 1 || records[0]["provider"] != "stripe" || records[0]["success"] != true {
		t.Fatalf("HTTP records = %v, want one successful stripe call", records)
	}
}
```

A webhook test posts to the route with `client.Post`, and `httplog.Incoming` records it as it would a real one.

## Check what reaches Elasticsearch

To see the requests themselves, start a fake node with `httptest` and point `ELASTICSEARCH_URL` at it, as the
[`laravel-go-elastic` testing guide](https://github.com/tsitsishvili/laravel-go-elastic/blob/main/docs/testing.md#fake-the-node)
shows. On the `sync` connection the document arrives before the call that wrote it returns, as
`PUT /<write alias>/_create/<event id>?require_alias=true`. Answer it with `201` and `{}`, and with the header
`X-Elastic-Product: Elasticsearch`, which the client requires.

This package's own tests work this way, with a stub transport in place of a server: see
[`activity/activity_test.go`](../activity/activity_test.go).

## Test against a real cluster

Run setup and the health check against a real cluster to check that your settings work there, for example the
replicas or the names you share with a Laravel application. Skip such a test unless a variable names a cluster, and
give it a prefix of its own, so it never touches real indexes:

```go
func TestTheAuditLogsCanBeSetUp(t *testing.T) {
	url := os.Getenv("ELASTICSEARCH_TEST_URL")
	if url == "" {
		t.Skip("set ELASTICSEARCH_TEST_URL to run against a real cluster")
	}
	prefix := fmt.Sprintf("test_%d", time.Now().UnixNano())
	client := tests.New(t, laraveltest.Env(map[string]string{
		"ELASTICSEARCH_URL":          url,
		"ELASTIC_AUDIT_INDEX_PREFIX": prefix,
		"ELASTIC_AUDIT_REPLICAS":     "0",
	}))
	ctx := client.Context()
	// Deferred, not t.Cleanup: the client's context ends with the test.
	defer deleteAll(ctx, prefix)

	client.Command("elastic-audit:setup").AssertSuccessful()
	client.Command("elastic-audit:health").AssertSuccessful()
}
```

`deleteAll` deletes the test's indexes, its templates and its policy with `elastic.From(ctx).Client()`: the indexes
`<prefix>_*`, the templates `<prefix>_*_template` and the policy `<prefix>_elastic_audit_policy`. Never point these
tests at a cluster that holds records you care about.

[`live_test.go`](../live_test.go) is a full example: it runs setup twice, writes a document, finds it through the read
alias, checks that a second application can't change the shared policy, and removes what it created.
