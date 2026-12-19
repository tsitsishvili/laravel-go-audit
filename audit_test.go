package audit_test

import (
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"

	audit "github.com/tsitsishvili/laravel-go-audit"
)

func names(t *testing.T, env map[string]string, configure ...func(cfg *audit.Config)) [3]string {
	t.Helper()
	client := newApp(t, &es{}, env, configure...)
	log, ok := audit.From(client.Context()).Log("activity_logs")
	if !ok {
		t.Fatal("the activity_logs log is not installed")
	}

	return [3]string{log.Alias, log.Index, log.WriteAlias}
}

func TestNamesDefaultToTheLaravelPackages(t *testing.T) {
	got := names(t, map[string]string{"APP_NAME": "Example App"})

	want := [3]string{"example_app_activity_logs", "example_app_activity_logs", "example_app_activity_logs_write"}
	if got != want {
		t.Errorf("alias, index, write alias = %v, want %v", got, want)
	}
}

func TestACustomIndexGetsItsOwnWriteAlias(t *testing.T) {
	got := names(t, map[string]string{
		"APP_NAME":                          "Example App",
		"ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX": "shop_go_activity",
	})

	want := [3]string{"example_app_activity_logs", "shop_go_activity", "shop_go_activity_write"}
	if got != want {
		t.Errorf("alias, index, write alias = %v, want %v", got, want)
	}
}

func TestEveryNameCanBeSet(t *testing.T) {
	env := map[string]string{
		"ELASTIC_AUDIT_INDEX_PREFIX":              "Shared",
		"ELASTIC_AUDIT_ACTIVITY_LOGS_ALIAS":       "audit_read",
		"ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX":       "audit_go",
		"ELASTIC_AUDIT_ACTIVITY_LOGS_WRITE_ALIAS": "audit_go_in",
	}

	if got, want := names(t, env), [3]string{"audit_read", "audit_go", "audit_go_in"}; got != want {
		t.Errorf("from variables: alias, index, write alias = %v, want %v", got, want)
	}

	inCode := func(cfg *audit.Config) { cfg.Logs[0].Index = "from_code" }
	if got, want := names(t, env, inCode), [3]string{"audit_read", "from_code", "audit_go_in"}; got != want {
		t.Errorf("with the index set in code: alias, index, write alias = %v, want %v", got, want)
	}

	prefixed := names(t, map[string]string{"ELASTIC_AUDIT_INDEX_PREFIX": "Shared"})
	if want := [3]string{"shared_activity_logs", "shared_activity_logs", "shared_activity_logs_write"}; prefixed != want {
		t.Errorf("with a prefix: alias, index, write alias = %v, want %v", prefixed, want)
	}
}

func TestBadNamesStopTheApplication(t *testing.T) {
	second := func(change func(log *audit.Log)) func(cfg *audit.Config) {
		return func(cfg *audit.Config) {
			log := audit.Log{Name: "http_logs", SchemaVersion: 5}
			change(&log)
			cfg.Logs = append(cfg.Logs, log)
		}
	}

	tests := []struct {
		name      string
		env       map[string]string
		configure func(cfg *audit.Config)
		want      string
	}{
		{
			name: "an index with a capital letter",
			env:  map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX": "Shop"},
			want: "ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX",
		},
		{
			name: "an alias with a space",
			env:  map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_ALIAS": "shop logs"},
			want: "ELASTIC_AUDIT_ACTIVITY_LOGS_ALIAS",
		},
		{
			name: "a write alias that starts with a dash",
			env:  map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_WRITE_ALIAS": "-shop"},
			want: "ELASTIC_AUDIT_ACTIVITY_LOGS_WRITE_ALIAS",
		},
		{
			name: "a prefix with a slash",
			env:  map[string]string{"ELASTIC_AUDIT_INDEX_PREFIX": "shop/go"},
			want: "ELASTIC_AUDIT_INDEX_PREFIX",
		},
		{
			name:      "a log without a name",
			configure: func(cfg *audit.Config) { cfg.Logs = append(cfg.Logs, audit.Log{SchemaVersion: 1}) },
			want:      "name",
		},
		{
			name:      "two logs with one name",
			configure: activityLog,
			want:      "activity_logs",
		},
		{
			name: "two logs sharing a write alias",
			configure: second(func(log *audit.Log) {
				log.WriteAlias = "app_logs_activity_logs_write"
			}),
			want: "app_logs_activity_logs_write",
		},
		{
			name: "an index inside another log's template pattern",
			configure: second(func(log *audit.Log) {
				log.Index = "app_logs_activity_logs-http"
			}),
			want: "app_logs_activity_logs-http",
		},
		{
			name: "an index inside its own read alias's pattern",
			env:  map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX": "app_logs_activity_logs-go"},
			want: "app_logs_activity_logs-go",
		},
		{
			name: "an application name the Laravel package would slug differently",
			env:  map[string]string{"APP_NAME": "Shop.API"},
			want: "ELASTIC_AUDIT_INDEX_PREFIX",
		},
		{
			name: "an index with a percent sign",
			env:  map[string]string{"ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX": "shop%41"},
			want: "ELASTIC_AUDIT_ACTIVITY_LOGS_INDEX",
		},
		{
			name: "negative replicas",
			env:  map[string]string{"ELASTIC_AUDIT_REPLICAS": "-1"},
			want: "ELASTIC_AUDIT_REPLICAS",
		},
		{
			name: "deleting without an age",
			configure: func(cfg *audit.Config) {
				cfg.Lifecycle.DeleteAfter = ""
			},
			want: "ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configure := []func(cfg *audit.Config){activityLog}
			if test.configure != nil {
				configure = append(configure, test.configure)
			}

			err := startErr(test.env, configure...)

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want an error containing %q", err, test.want)
			}
		})
	}
}

func TestThePrefixComesFromTheApplicationNameAsInTheLaravelPackage(t *testing.T) {
	for name, want := range map[string]string{
		"Example-App  Two": "example_app_two_activity_logs",
		"- -":              "app_logs_activity_logs",
		"":                 "app_logs_activity_logs",
	} {
		if got := names(t, map[string]string{"APP_NAME": name}); got[0] != want {
			t.Errorf("APP_NAME %q: alias = %q, want %q", name, got[0], want)
		}
	}
}

type plugged struct{ queue string }

func TestALogTypeInstallsItselfThroughTheRegistrar(t *testing.T) {
	plug := func(cfg *audit.Config) {
		cfg.App.Services(&plugged{queue: cfg.App.Env().String("ELASTIC_AUDIT_QUEUE", "")})
	}
	client := newApp(t, &es{}, map[string]string{"ELASTIC_AUDIT_QUEUE": "audit"}, plug)

	if got := laravel.ServicesOf[*plugged](client.Context()); got.queue != "audit" {
		t.Errorf("the plugged service read %q, want audit", got.queue)
	}

	refuse := func(cfg *audit.Config) { cfg.Errors = append(cfg.Errors, errors.New("the plugged setting is wrong")) }
	if err := startErr(nil, activityLog, refuse); err == nil || !strings.Contains(err.Error(), "the plugged setting is wrong") {
		t.Errorf("got %v, want the log type's error to stop the application", err)
	}
}
