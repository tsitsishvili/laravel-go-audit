// Package audit names, creates and checks the Elasticsearch indexes of audit
// logs, and queues audit documents for indexing.
package audit

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	laravel "go.laravel.com"
)

// Log is one kind of audit document, such as activity logs. A package that
// provides a log type appends its Log to [Config.Logs].
type Log struct {
	// Name identifies the log in [Audit.Write], in the default alias names and
	// in the setting names: lowercase letters, digits and underscores, such as
	// activity_logs.
	Name string
	// SchemaVersion is written to every document and to the index's mapping.
	SchemaVersion int
	// Properties are the log's own mapping properties. The common fields that
	// the package maps itself are listed in the README.
	Properties map[string]any
	// Alias is the alias that dashboards read through. It is
	// <prefix>_<name> unless ELASTIC_AUDIT_<NAME>_ALIAS or this field sets it.
	Alias string
	// Index names the log's indexes: <index>-000001, <index>-000002, and so
	// on. It is the alias unless ELASTIC_AUDIT_<NAME>_INDEX or this field
	// sets it.
	Index string
	// WriteAlias is the alias that documents are written through. It is
	// <index>_write unless ELASTIC_AUDIT_<NAME>_WRITE_ALIAS or this field
	// sets it.
	WriteAlias string
}

// Lifecycle is the index lifecycle policy that setup installs and that every
// log's indexes follow.
type Lifecycle struct {
	// Enabled is ELASTIC_AUDIT_LIFECYCLE_ENABLED, on unless set.
	Enabled bool
	// Policy is the policy's name, <prefix>_elastic_audit_policy unless
	// ELASTIC_AUDIT_LIFECYCLE_POLICY sets it.
	Policy string
	// RolloverMaxAge and RolloverMaxShardSize start a new index.
	// ELASTIC_AUDIT_ROLLOVER_MAX_AGE (30d) and
	// ELASTIC_AUDIT_ROLLOVER_MAX_SHARD_SIZE (50gb) set them.
	RolloverMaxAge       string
	RolloverMaxShardSize string
	// DeleteEnabled deletes an index DeleteAfter its rollover.
	// ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED (on) and
	// ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER (360d) set them.
	DeleteEnabled bool
	DeleteAfter   string
}

// Config is the package's settings.
type Config struct {
	// Prefix starts every default name. ELASTIC_AUDIT_INDEX_PREFIX sets it.
	// Unless set it comes from APP_NAME as in the Laravel package: lowercase,
	// with spaces and dashes as underscores, or app_logs without a name.
	Prefix string
	// Replicas is each index's number of replicas. ELASTIC_AUDIT_REPLICAS
	// sets it, and it is 1 unless set.
	Replicas int
	// Queue is the queue that documents wait on. ELASTIC_AUDIT_QUEUE sets it,
	// and it is the connection's default queue unless set.
	Queue string
	// Lifecycle is the index lifecycle policy.
	Lifecycle Lifecycle
	// Logs are the installed log types.
	Logs []Log
	// App is the registrar of the application being built. A package that
	// provides a log type reads its settings from it and adds its listeners
	// and services to it.
	App *laravel.Registrar
	// Errors are settings of a log type that can never work. A package that
	// provides a log type appends to it, and the application does not start.
	Errors []error
}

// Package installs an [Audit] in an application.
type Package struct {
	configure []func(cfg *Config)
}

// Audit is an application's audit logs.
type Audit struct {
	cfg         Config
	service     string
	environment string
}

// New returns the package.
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: configure}
}

// Register installs the package in an application. It does not contact
// Elasticsearch.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := Config{
		App: app,
		// Lowercased like the Laravel package does, so one value works in both.
		Prefix:   strings.ToLower(env.String("ELASTIC_AUDIT_INDEX_PREFIX", "")),
		Replicas: env.Int("ELASTIC_AUDIT_REPLICAS", 1),
		Queue:    env.String("ELASTIC_AUDIT_QUEUE", ""),
		Lifecycle: Lifecycle{
			Enabled:              env.Bool("ELASTIC_AUDIT_LIFECYCLE_ENABLED", true),
			Policy:               env.String("ELASTIC_AUDIT_LIFECYCLE_POLICY", ""),
			RolloverMaxAge:       env.String("ELASTIC_AUDIT_ROLLOVER_MAX_AGE", "30d"),
			RolloverMaxShardSize: env.String("ELASTIC_AUDIT_ROLLOVER_MAX_SHARD_SIZE", "50gb"),
			DeleteEnabled:        env.Bool("ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED", true),
			DeleteAfter:          env.String("ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER", "360d"),
		},
	}
	for _, change := range p.configure {
		change(&cfg)
	}

	if cfg.Prefix == "" {
		prefix, err := prefixOf(env.String("APP_NAME", ""))
		if err != nil {
			return fmt.Errorf("audit: %w", err)
		}
		cfg.Prefix = prefix
	}
	if cfg.Lifecycle.Policy == "" {
		cfg.Lifecycle.Policy = cfg.Prefix + "_elastic_audit_policy"
	}
	cfg.Logs = slices.Clone(cfg.Logs)
	for i := range cfg.Logs {
		log := &cfg.Logs[i]
		setting := "ELASTIC_AUDIT_" + strings.ToUpper(log.Name)
		if log.Alias == "" {
			log.Alias = env.String(setting+"_ALIAS", cfg.Prefix+"_"+log.Name)
		}
		if log.Index == "" {
			log.Index = env.String(setting+"_INDEX", log.Alias)
		}
		if log.WriteAlias == "" {
			log.WriteAlias = env.String(setting+"_WRITE_ALIAS", log.Index+"_write")
		}
	}

	if err := errors.Join(cfg.Errors...); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if err := check(cfg); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	app.Services(&Audit{
		cfg:         cfg,
		service:     app.Config().App.Name,
		environment: string(app.Config().App.Env),
	})
	app.Jobs(IndexDocument{})
	app.Commands(&setupCommand{}, healthCommand{})

	return nil
}

var (
	logName    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	sluggable  = regexp.MustCompile(`^[A-Za-z0-9 _-]*$`)
	separators = regexp.MustCompile(`[ _-]+`)
	// Narrower than Elasticsearch allows, so that a name is also safe in a
	// request path.
	nameChars = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// prefixOf turns the application's name into the prefix that the Laravel
// package derives from the same name, so both use the same aliases.
func prefixOf(name string) (string, error) {
	// The Laravel package transliterates and drops other characters in ways
	// this package does not copy, and the two would silently disagree.
	if !sluggable.MatchString(name) {
		return "", fmt.Errorf("APP_NAME %q has characters that the Laravel package turns into a prefix in its own way: set ELASTIC_AUDIT_INDEX_PREFIX to the prefix to use", name)
	}
	if prefix := strings.Trim(separators.ReplaceAllString(strings.ToLower(name), "_"), "_"); prefix != "" {
		return prefix, nil
	}

	return "app_logs", nil
}

// check reports the first setting that can never work.
func check(cfg Config) error {
	if reason := invalid(cfg.Prefix); reason != "" {
		return fmt.Errorf("the prefix %q can't start a name, because %s: set ELASTIC_AUDIT_INDEX_PREFIX", cfg.Prefix, reason)
	}
	if cfg.Replicas < 0 {
		return fmt.Errorf("ELASTIC_AUDIT_REPLICAS is %d: use 0 or more", cfg.Replicas)
	}
	if cfg.Lifecycle.Enabled {
		if reason := invalid(cfg.Lifecycle.Policy); reason != "" {
			return fmt.Errorf("the lifecycle policy name %q is invalid, because %s: set ELASTIC_AUDIT_LIFECYCLE_POLICY", cfg.Lifecycle.Policy, reason)
		}
		if cfg.Lifecycle.DeleteEnabled && cfg.Lifecycle.DeleteAfter == "" {
			return errors.New("ELASTIC_AUDIT_LIFECYCLE_DELETE_AFTER is empty while deletion is on: give it an age such as 360d, or turn ELASTIC_AUDIT_LIFECYCLE_DELETE_ENABLED off")
		}
	}

	owner := map[string]string{}
	for i, log := range cfg.Logs {
		if !logName.MatchString(log.Name) {
			return fmt.Errorf("Config.Logs[%d] has the name %q: use lowercase letters, digits and underscores, starting with a letter, such as activity_logs", i, log.Name)
		}
		setting := "ELASTIC_AUDIT_" + strings.ToUpper(log.Name)
		for _, name := range []struct{ value, setting string }{
			{log.Alias, setting + "_ALIAS"},
			{log.Index, setting + "_INDEX"},
			{log.WriteAlias, setting + "_WRITE_ALIAS"},
		} {
			if reason := invalid(name.value); reason != "" {
				return fmt.Errorf("%s is %q, which can't be a name in Elasticsearch, because %s", name.setting, name.value, reason)
			}
		}
		if log.WriteAlias == log.Alias {
			return fmt.Errorf("the log %s reads and writes through the one alias %q: a write alias holds one index, a read alias all of them, so give %s_WRITE_ALIAS a name of its own", log.Name, log.Alias, setting)
		}
		// The Laravel package's template for this alias takes every index
		// that starts with "<alias>-", and would give it Laravel's write alias.
		if log.Index != log.Alias && strings.HasPrefix(log.Index, log.Alias+"-") {
			return fmt.Errorf("%s_INDEX is %q, which the template of the alias %s would also match: choose a name that doesn't start with %q", setting, log.Index, log.Alias, log.Alias+"-")
		}
		for _, name := range []string{log.Alias, log.Index, log.WriteAlias} {
			if other, taken := owner[name]; taken && other != log.Name {
				return fmt.Errorf("the logs %s and %s both use the name %q: give each log its own alias, index and write alias", other, log.Name, name)
			}
		}
		if _, twice := owner["log:"+log.Name]; twice {
			return fmt.Errorf("the log %s is in Config.Logs more than once", log.Name)
		}
		owner["log:"+log.Name] = log.Name
		for _, name := range []string{log.Alias, log.Index, log.WriteAlias} {
			owner[name] = log.Name
		}
	}
	for _, log := range cfg.Logs {
		for _, other := range cfg.Logs {
			if other.Name != log.Name && strings.HasPrefix(log.Index, other.Index+"-") {
				return fmt.Errorf("the index name %q of the log %s is inside the template pattern %q of the log %s: choose a name that doesn't start with it", log.Index, log.Name, other.Index+"-*", other.Name)
			}
		}
	}

	return nil
}

// invalid says why name can't be an index or alias name, or returns "" when it
// can.
func invalid(name string) string {
	switch {
	case name == "":
		return "it is empty"
	// An index adds "-000001" to the name.
	case len(name) > 248:
		return "it is longer than 248 bytes"
	case name != strings.ToLower(name):
		return "it has an uppercase letter"
	case !nameChars.MatchString(name):
		return "it may hold only lowercase letters, digits, dots, dashes and underscores, and must start with a letter or a digit"
	}

	return ""
}

// From returns the Audit that ctx's application installed.
func From(ctx context.Context) *Audit {
	return laravel.ServicesOf[*Audit](ctx)
}

// Log returns the installed log with that name, with every name resolved.
func (a *Audit) Log(name string) (Log, bool) {
	for _, log := range a.cfg.Logs {
		if log.Name == name {
			return log, true
		}
	}

	return Log{}, false
}
