package audit_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	laravel "go.laravel.com"

	audit "github.com/tsitsishvili/laravel-go-audit"
	"github.com/tsitsishvili/laravel-go-audit/activity"
	"github.com/tsitsishvili/laravel-go-audit/httplog"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// The examples compile with the tests but do not run: each needs an
// application, which a handler, job or command receives in its context.

// List the package in the application's options, which bootstrap/app.go
// returns, after laravel-go-elastic and with the log types to install.
func ExampleNew() {
	_ = laravel.Options{
		Packages: []laravel.Package{
			elastic.New(),
			audit.New(
				activity.Install(),
				httplog.Install(),
			),
		},
	}
}

// A function passed to New changes the settings after the environment is
// read. Put it after the log types, so that their logs are in cfg.Logs. A
// name set in code wins over its variable.
func Example_settingsInCode() {
	_ = laravel.Options{
		Packages: []laravel.Package{
			elastic.New(),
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
			),
		},
	}
}

// A log type of your own is a function that adds its Log to the
// configuration. Its fields join the ones every log has, and the mapping is
// strict, so a field it does not map is refused.
func Example_logType() {
	deployments := func(cfg *audit.Config) {
		cfg.Logs = append(cfg.Logs, audit.Log{
			Name:          "deployments",
			SchemaVersion: 1,
			Properties: map[string]any{
				"version":     map[string]any{"type": "keyword"},
				"environment": map[string]any{"type": "keyword"},
			},
		})
	}

	_ = laravel.Options{
		Packages: []laravel.Package{elastic.New(), audit.New(deployments)},
	}
}

// Write queues one document. It adds the fields every log has, such as
// @timestamp and event_id; execution is merged with the core's. Report a
// failure and carry on: a failed audit write should not fail the work being
// audited.
func ExampleAudit_Write() {
	recordDeployment := func(ctx context.Context, version string) {
		err := audit.From(ctx).Write(ctx, "deployments", map[string]any{
			"version":     version,
			"environment": "production",
			"success":     true,
			"execution":   map[string]any{"type": "command", "name": "deploy"},
		})
		if err != nil {
			laravel.Report(ctx, err)
		}
	}

	_ = recordDeployment
}

// Setup is what elastic-audit:setup runs. It reports one line for each step.
func ExampleAudit_Setup() {
	prepare := func(ctx context.Context) error {
		return audit.From(ctx).Setup(ctx, false, func(line string) {
			fmt.Println(line)
		})
	}

	_ = prepare
}

// Health is what elastic-audit:health runs, for example from a scheduled
// task that reports a problem.
func ExampleAudit_Health() {
	check := func(ctx context.Context) error {
		if problems := audit.From(ctx).Health(ctx); len(problems) > 0 {
			return errors.New(strings.Join(problems, "\n"))
		}

		return nil
	}

	_ = check
}
