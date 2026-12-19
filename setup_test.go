package audit_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func decode(t *testing.T, body string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("the body %q is not a JSON object: %v", body, err)
	}

	return doc
}

// at returns the value under the keys, or nil when a key is missing.
func at(doc any, keys ...string) any {
	for _, key := range keys {
		object, ok := doc.(map[string]any)
		if !ok {
			return nil
		}
		doc = object[key]
	}

	return doc
}

const (
	policyPath   = "/_ilm/policy/app_logs_elastic_audit_policy"
	templatePath = "/_index_template/app_logs_activity_logs_template"
	// As Elasticsearch returns the policy that setup installs by default.
	storedPolicy = `{"app_logs_elastic_audit_policy":{"version":1,"policy":{"phases":{
		"hot":{"min_age":"0ms","actions":{"rollover":{"max_age":"30d","max_primary_shard_size":"50gb"}}},
		"delete":{"min_age":"360d","actions":{"delete":{"delete_searchable_snapshot":true}}}}}}}`
)

// storedTemplate is the default template as Elasticsearch returns it, with
// the properties the Laravel package's fuller mapping has besides.
func storedTemplate(extra string) string {
	return `{"index_templates":[{"name":"app_logs_activity_logs_template","index_template":{
		"index_patterns":["app_logs_activity_logs-*"],
		"template":{
			"settings":{"index":{"number_of_shards":"1","number_of_replicas":"1",
				"lifecycle":{"name":"app_logs_elastic_audit_policy","rollover_alias":"app_logs_activity_logs_write"}}},
			"mappings":{"dynamic":"strict","_meta":{"elastic_audit":{"subsystem":"activity_logs","schema_version":4}},
				"properties":{` + extra + `
					"@timestamp":{"type":"date"},"event_id":{"type":"keyword"},"schema_version":{"type":"short"},
					"request_id":{"type":"keyword"},
					"service":{"properties":{"name":{"type":"keyword"},"environment":{"type":"keyword"}}},
					"execution":{"properties":{"type":{"type":"keyword"},"name":{"type":"keyword"},"action":{"type":"keyword"}}},
					"trace":{"properties":{"id":{"type":"keyword"},"span_id":{"type":"keyword"},"traceparent":{"type":"keyword","index":false}}},
					"retention_days":{"type":"short"},"success":{"type":"boolean"},
					"error":{"properties":{"class":{"type":"keyword"},"message":{"type":"text"}}}}},
			"aliases":{"app_logs_activity_logs":{}}}}}]}`
}

func TestSetupCreatesThePolicyTemplateAndFirstIndex(t *testing.T) {
	node := &es{answer: replies(nil)}
	client := newApp(t, node, map[string]string{
		"APP_NAME":                          "Shop",
		"ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX": "shop_go_activity",
	})

	client.Command("elastic-audit:setup").AssertSuccessful()

	want := []string{
		"GET /_ilm/policy/shop_elastic_audit_policy",
		"PUT /_ilm/policy/shop_elastic_audit_policy",
		"GET /_index_template/shop_go_activity_template",
		"PUT /_index_template/shop_go_activity_template",
		"HEAD /_alias/shop_go_activity_write",
		"PUT /shop_go_activity-000001",
	}
	if got := node.lines(); !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	sent := node.sent()

	policy := decode(t, sent[1].Body)
	if got := at(policy, "policy", "phases", "hot", "actions", "rollover", "max_age"); got != "30d" {
		t.Errorf("rollover max_age = %v, want 30d", got)
	}
	if got := at(policy, "policy", "phases", "hot", "actions", "rollover", "max_primary_shard_size"); got != "50gb" {
		t.Errorf("rollover max_primary_shard_size = %v, want 50gb", got)
	}
	if got := at(policy, "policy", "phases", "delete", "min_age"); got != "360d" {
		t.Errorf("delete min_age = %v, want 360d", got)
	}

	template := decode(t, sent[3].Body)
	for _, check := range []struct {
		want any
		keys []string
	}{
		{[]any{"shop_go_activity-*"}, []string{"index_patterns"}},
		{map[string]any{}, []string{"template", "aliases", "shop_activity_logs"}},
		{"strict", []string{"template", "mappings", "dynamic"}},
		{"activity_logs", []string{"template", "mappings", "_meta", "elastic_audit", "subsystem"}},
		{4.0, []string{"template", "mappings", "_meta", "elastic_audit", "schema_version"}},
		{"keyword", []string{"template", "mappings", "properties", "action", "type"}},
		{"keyword", []string{"template", "mappings", "properties", "event_id", "type"}},
		{"date", []string{"template", "mappings", "properties", "@timestamp", "type"}},
		{"keyword", []string{"template", "mappings", "properties", "service", "properties", "environment", "type"}},
		{false, []string{"template", "mappings", "properties", "trace", "properties", "traceparent", "index"}},
		{"text", []string{"template", "mappings", "properties", "error", "properties", "message", "type"}},
		{1.0, []string{"template", "settings", "index.number_of_shards"}},
		{1.0, []string{"template", "settings", "index.number_of_replicas"}},
		{"shop_elastic_audit_policy", []string{"template", "settings", "index.lifecycle.name"}},
		{"shop_go_activity_write", []string{"template", "settings", "index.lifecycle.rollover_alias"}},
	} {
		if got := at(template, check.keys...); !reflect.DeepEqual(got, check.want) {
			t.Errorf("template %v = %v, want %v", check.keys, got, check.want)
		}
	}

	index := map[string]any{"aliases": map[string]any{"shop_go_activity_write": map[string]any{}}}
	if got := decode(t, sent[5].Body); !reflect.DeepEqual(got, index) {
		t.Errorf("index body = %v, want %v", got, index)
	}
}

func TestSetupChangesNothingThatIsAlreadyInPlace(t *testing.T) {
	for name, template := range map[string]string{
		"its own template":                 storedTemplate(`"action":{"type":"keyword"},`),
		"the Laravel package's fuller one": storedTemplate(`"action":{"type":"keyword"},"actor":{"properties":{"id":{"type":"keyword"}}},`),
	} {
		t.Run(name, func(t *testing.T) {
			node := &es{answer: replies(map[string][2]any{
				"GET " + policyPath:                         {http.StatusOK, storedPolicy},
				"GET " + templatePath:                       {http.StatusOK, template},
				"HEAD /_alias/app_logs_activity_logs_write": {http.StatusOK, ""},
			})}
			client := newApp(t, node, nil)

			client.Command("elastic-audit:setup").AssertSuccessful()

			want := []string{"GET " + policyPath, "GET " + templatePath, "HEAD /_alias/app_logs_activity_logs_write"}
			if got := node.lines(); !slices.Equal(got, want) {
				t.Errorf("requests = %v, want only reads: %v", got, want)
			}
		})
	}
}

func TestSetupRefusesToOverwriteWhatDiffers(t *testing.T) {
	longer := strings.Replace(storedPolicy, `"360d"`, `"720d"`, 1)
	keeping := strings.Replace(storedPolicy, `"delete":{"min_age":"360d","actions":{"delete":{"delete_searchable_snapshot":true}}}`, `"warm":{"actions":{}}`, 1)
	tests := []struct {
		name    string
		env     map[string]string
		answers map[string][2]any
		want    []string
		last    string
	}{
		{
			name:    "a policy that keeps indexes longer",
			answers: map[string][2]any{"GET " + policyPath: {http.StatusOK, longer}},
			want:    []string{"720d", "360d", "app_logs_elastic_audit_policy", "--replace"},
			last:    "GET " + policyPath,
		},
		{
			name:    "a policy that never deletes",
			answers: map[string][2]any{"GET " + policyPath: {http.StatusOK, keeping}},
			want:    []string{"app_logs_elastic_audit_policy", "--replace"},
			last:    "GET " + policyPath,
		},
		{
			name: "a template without one of this application's fields",
			answers: map[string][2]any{
				"GET " + policyPath:   {http.StatusOK, storedPolicy},
				"GET " + templatePath: {http.StatusOK, storedTemplate("")},
			},
			want: []string{"properties.action", "app_logs_activity_logs_template", "--replace"},
			last: "GET " + templatePath,
		},
		{
			name: "a template with another number of replicas",
			env:  map[string]string{"ELASTIC_AUDIT_REPLICAS": "0"},
			answers: map[string][2]any{
				"GET " + policyPath:   {http.StatusOK, storedPolicy},
				"GET " + templatePath: {http.StatusOK, storedTemplate(`"action":{"type":"keyword"},`)},
			},
			want: []string{"number_of_replicas", "--replace"},
			last: "GET " + templatePath,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			node := &es{answer: replies(test.answers)}
			client := newApp(t, node, test.env)

			result := client.Command("elastic-audit:setup")

			result.AssertFailed()
			for _, want := range test.want {
				result.AssertErrorOutputContains(want)
			}
			lines := node.lines()
			if lines[len(lines)-1] != test.last || slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "PUT ") }) {
				t.Errorf("requests = %v, want setup to stop at %q without writing", lines, test.last)
			}
		})
	}
}

func TestSetupWithReplaceOverwrites(t *testing.T) {
	node := &es{answer: replies(map[string][2]any{
		"GET " + policyPath:                         {http.StatusOK, strings.Replace(storedPolicy, `"360d"`, `"720d"`, 1)},
		"GET " + templatePath:                       {http.StatusOK, storedTemplate("")},
		"HEAD /_alias/app_logs_activity_logs_write": {http.StatusOK, ""},
	})}
	client := newApp(t, node, nil)

	client.Command("elastic-audit:setup --replace").AssertSuccessful()

	want := []string{"PUT " + policyPath, "PUT " + templatePath, "HEAD /_alias/app_logs_activity_logs_write"}
	if got := node.lines(); !slices.Equal(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

func TestSetupLeavesAnExistingWriteAliasAlone(t *testing.T) {
	node := &es{answer: replies(map[string][2]any{"HEAD /_alias/app_logs_activity_logs_write": {http.StatusOK, ""}})}
	client := newApp(t, node, nil)

	client.Command("elastic-audit:setup").AssertSuccessful()

	want := []string{"GET " + policyPath, "PUT " + policyPath, "GET " + templatePath, "PUT " + templatePath, "HEAD /_alias/app_logs_activity_logs_write"}
	if got := node.lines(); !slices.Equal(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

func TestSetupWithoutLifecycle(t *testing.T) {
	node := &es{answer: replies(nil)}
	client := newApp(t, node, map[string]string{"ELASTIC_AUDIT_LIFECYCLE_ENABLED": "false"})

	client.Command("elastic-audit:setup").AssertSuccessful()

	want := []string{"GET " + templatePath, "PUT " + templatePath, "HEAD /_alias/app_logs_activity_logs_write", "PUT /app_logs_activity_logs-000001"}
	if got := node.lines(); !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	settings, _ := at(decode(t, node.sent()[1].Body), "template", "settings").(map[string]any)
	if _, has := settings["index.lifecycle.name"]; has || settings == nil {
		t.Errorf("template settings = %v, want them without a lifecycle policy", settings)
	}
}

func TestSetupReportsAFailure(t *testing.T) {
	node := &es{answer: replies(map[string][2]any{
		"PUT " + templatePath: {http.StatusBadRequest, `{"error":{"reason":"bad template"}}`},
	})}
	client := newApp(t, node, nil)

	result := client.Command("elastic-audit:setup")

	result.AssertFailed()
	result.AssertErrorOutputContains("bad template")
	if got := node.lines(); got[len(got)-1] != "PUT "+templatePath {
		t.Errorf("requests = %v, want setup to stop at the failed template", got)
	}
}
