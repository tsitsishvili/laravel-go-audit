package audit_test

import (
	"net/http"
	"strings"
	"testing"

	audit "github.com/tsitsishvili/laravel-go-audit"
)

// healthy answers as a cluster does after elastic-audit:setup with the
// default names. broken replaces the answer of one "METHOD /path".
func healthy(broken map[string][2]any) func(method, path string) (int, string) {
	answers := map[string][2]any{
		"GET /": {http.StatusOK, "{}"},
		"GET /_ilm/policy/app_logs_elastic_audit_policy":        {http.StatusOK, "{}"},
		"GET /_alias/app_logs_activity_logs":                    {http.StatusOK, `{"app_logs_activity_logs-000001":{"aliases":{"app_logs_activity_logs":{}}}}`},
		"HEAD /_index_template/app_logs_activity_logs_template": {http.StatusOK, ""},
		"GET /_alias/app_logs_activity_logs_write":              {http.StatusOK, `{"app_logs_activity_logs-000001":{"aliases":{"app_logs_activity_logs_write":{}}}}`},
		"GET /app_logs_activity_logs-000001/_mapping":           {http.StatusOK, `{"app_logs_activity_logs-000001":{"mappings":{"_meta":{"elastic_audit":{"schema_version":4}}}}}`},
	}
	for line, answer := range broken {
		answers[line] = answer
	}

	return func(method, path string) (int, string) {
		answer, ok := answers[method+" "+path]
		if !ok {
			return http.StatusNotFound, `{"error":{"reason":"the test did not expect this request"}}`
		}

		return answer[0].(int), answer[1].(string)
	}
}

func TestHealthIsQuietWhenEverythingIsInPlace(t *testing.T) {
	client := newApp(t, &es{answer: healthy(nil)}, nil)

	if problems := audit.From(client.Context()).Health(client.Context()); len(problems) != 0 {
		t.Errorf("problems = %q, want none", problems)
	}
	client.Command("elastic-audit:health").AssertSuccessful()
}

func TestHealthNamesEachProblem(t *testing.T) {
	missing := [2]any{http.StatusNotFound, `{"error":{"reason":"missing"}}`}
	tests := []struct {
		name   string
		broken map[string][2]any
		want   string
	}{
		{
			name:   "the cluster refuses",
			broken: map[string][2]any{"GET /": {http.StatusUnauthorized, `{"error":{"reason":"missing authentication credentials"}}`}},
			want:   "missing authentication credentials",
		},
		{
			name:   "the lifecycle policy is missing",
			broken: map[string][2]any{"GET /_ilm/policy/app_logs_elastic_audit_policy": missing},
			want:   "lifecycle policy app_logs_elastic_audit_policy is missing",
		},
		{
			name:   "the read alias is missing",
			broken: map[string][2]any{"GET /_alias/app_logs_activity_logs": missing},
			want:   "read alias app_logs_activity_logs",
		},
		{
			name: "the index is not behind the read alias",
			broken: map[string][2]any{"GET /_alias/app_logs_activity_logs": {http.StatusOK,
				`{"another-000001":{"aliases":{"app_logs_activity_logs":{}}}}`}},
			want: "is not behind the read alias",
		},
		{
			name:   "the index template is missing",
			broken: map[string][2]any{"HEAD /_index_template/app_logs_activity_logs_template": {http.StatusNotFound, ""}},
			want:   "index template app_logs_activity_logs_template",
		},
		{
			name:   "the write alias may not be read",
			broken: map[string][2]any{"GET /_alias/app_logs_activity_logs_write": {http.StatusForbidden, `{"error":{"reason":"action is unauthorized"}}`}},
			want:   "action is unauthorized",
		},
		{
			name:   "the write alias is missing",
			broken: map[string][2]any{"GET /_alias/app_logs_activity_logs_write": missing},
			want:   "write alias app_logs_activity_logs_write",
		},
		{
			name: "the write alias is on two indexes",
			broken: map[string][2]any{"GET /_alias/app_logs_activity_logs_write": {http.StatusOK,
				`{"a-000001":{"aliases":{"app_logs_activity_logs_write":{}}},"b-000001":{"aliases":{"app_logs_activity_logs_write":{}}}}`}},
			want: "2 indexes",
		},
		{
			name: "the index has another schema version",
			broken: map[string][2]any{"GET /app_logs_activity_logs-000001/_mapping": {http.StatusOK,
				`{"app_logs_activity_logs-000001":{"mappings":{"_meta":{"elastic_audit":{"schema_version":3}}}}}`}},
			want: "schema version 3",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newApp(t, &es{answer: healthy(test.broken)}, nil)

			problems := audit.From(client.Context()).Health(client.Context())

			if len(problems) != 1 || !strings.Contains(problems[0], test.want) {
				t.Fatalf("problems = %q, want one containing %q", problems, test.want)
			}
			result := client.Command("elastic-audit:health")
			result.AssertFailed()
			result.AssertErrorOutputContains(test.want)
		})
	}
}

func TestHealthFollowsAnExplicitWriteIndex(t *testing.T) {
	client := newApp(t, &es{answer: healthy(map[string][2]any{
		"GET /_alias/app_logs_activity_logs_write": {http.StatusOK,
			`{"old-000001":{"aliases":{"app_logs_activity_logs_write":{"is_write_index":false}}},"app_logs_activity_logs-000001":{"aliases":{"app_logs_activity_logs_write":{"is_write_index":true}}}}`},
	})}, nil)

	if problems := audit.From(client.Context()).Health(client.Context()); len(problems) != 0 {
		t.Errorf("problems = %q, want none", problems)
	}
}
