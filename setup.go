package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/console"

	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

// Setup prepares Elasticsearch for every installed log: the lifecycle policy,
// each log's index template, and each log's first index with its aliases.
//
// It is safe to run again and beside other applications. A policy or template
// that exists and differs from this application's is left as it is and
// reported as an error, unless replace is true. A log whose write alias exists
// keeps its indexes as they are. report receives one line for each step.
func (a *Audit) Setup(ctx context.Context, replace bool, report func(line string)) error {
	if report == nil {
		report = func(string) {}
	}

	lifecycle := a.cfg.Lifecycle
	if lifecycle.Enabled {
		err := install(ctx, replace, "/_ilm/policy/"+lifecycle.Policy, "the lifecycle policy "+lifecycle.Policy, a.policy(), a.policyDiffers, report)
		if err != nil {
			return err
		}
	}

	for _, log := range a.cfg.Logs {
		template := a.template(log)
		differs := func(stored []byte) string { return templateDiffers(stored, template) }
		name := log.Index + "_template"
		if err := install(ctx, replace, "/_index_template/"+name, "the index template "+name, template, differs, report); err != nil {
			return err
		}

		status, body, err := call(ctx, http.MethodHead, "/_alias/"+log.WriteAlias, nil)
		switch {
		case err != nil:
			return err
		case status == http.StatusOK:
			// Another index on this alias would leave it without one index to
			// write to, for this application and any other that uses it.
			report("The write alias " + log.WriteAlias + " exists, so its indexes were left as they are.")

			continue
		case status != http.StatusNotFound:
			return refused(http.MethodHead, "/_alias/"+log.WriteAlias, status, body)
		}

		// The template gives the index its mapping, settings and read alias.
		first := log.Index + "-000001"
		if err := put(ctx, "/"+first, map[string]any{
			"aliases": map[string]any{log.WriteAlias: map[string]any{}},
		}); err != nil {
			return err
		}
		report("Created the index " + first + " behind " + log.Alias + " and " + log.WriteAlias + ".")
	}

	return nil
}

// install puts body at path. Unless replace is set, it first reads what is
// there: something equal is left alone, and something that differs is an
// error, because another application may own it. differs describes how the
// stored value differs from this application's, or returns "".
func install(ctx context.Context, replace bool, path, what string, body any, differs func(stored []byte) string, report func(line string)) error {
	if !replace {
		status, stored, err := call(ctx, http.MethodGet, path, nil)
		switch {
		case err != nil:
			return err
		case status == http.StatusOK:
			if difference := differs(stored); difference != "" {
				return fmt.Errorf(
					"audit: %s exists and differs from this application's: %s. Setup left it as it is, because another application may use it. Make this application's settings match it, give this application names of its own, or run elastic-audit:setup --replace to overwrite it for every application that uses it",
					what, difference,
				)
			}
			report(strings.ToUpper(what[:1]) + what[1:] + " is already in place.")

			return nil
		case status != http.StatusNotFound:
			return refused(http.MethodGet, path, status, stored)
		}
	}
	if err := put(ctx, path, body); err != nil {
		return err
	}
	report("Installed " + what + ".")

	return nil
}

// policyDiffers compares the policy Elasticsearch stores with this
// application's lifecycle settings. Elasticsearch adds defaults of its own to
// a stored policy, so only the values this package sets are compared.
func (a *Audit) policyDiffers(stored []byte) string {
	var policies map[string]struct {
		Policy struct {
			Phases struct {
				Hot struct {
					Actions struct {
						Rollover map[string]any `json:"rollover"`
					} `json:"actions"`
				} `json:"hot"`
				Delete *struct {
					MinAge string `json:"min_age"`
				} `json:"delete"`
			} `json:"phases"`
		} `json:"policy"`
	}
	if err := json.Unmarshal(stored, &policies); err != nil {
		return "it can't be read: " + err.Error()
	}

	lifecycle := a.cfg.Lifecycle
	there := policies[lifecycle.Policy].Policy.Phases
	text := func(value any) string {
		if value == nil {
			return ""
		}

		return fmt.Sprint(value)
	}
	deleteThere, deleteHere := "never", "never"
	if there.Delete != nil {
		deleteThere = there.Delete.MinAge
	}
	if lifecycle.DeleteEnabled {
		deleteHere = lifecycle.DeleteAfter
	}
	for _, value := range []struct{ name, there, here string }{
		{"the rollover age", text(there.Hot.Actions.Rollover["max_age"]), lifecycle.RolloverMaxAge},
		{"the rollover shard size", text(there.Hot.Actions.Rollover["max_primary_shard_size"]), lifecycle.RolloverMaxShardSize},
		{"the age at which an index is deleted", deleteThere, deleteHere},
	} {
		if value.there != value.here {
			return fmt.Sprintf("%s is %q there and %q here", value.name, value.there, value.here)
		}
	}

	return ""
}

// templateDiffers reports the first value of this application's template that
// the stored one lacks or has differently. What the stored template has
// besides, such as another package's fields, is not a difference.
func templateDiffers(stored []byte, template map[string]any) string {
	var found struct {
		Templates []struct {
			Template any `json:"index_template"`
		} `json:"index_templates"`
	}
	if err := json.Unmarshal(stored, &found); err != nil || len(found.Templates) == 0 {
		return "it can't be read"
	}
	// Through JSON, so both sides hold the same Go types.
	raw, err := json.Marshal(template)
	if err != nil {
		return "this application's template can't be encoded: " + err.Error()
	}
	var own any
	if err := json.Unmarshal(raw, &own); err != nil {
		return err.Error()
	}

	there, here := map[string]string{}, map[string]string{}
	flatten("", found.Templates[0].Template, there)
	flatten("", own, here)
	for _, key := range slices.Sorted(maps.Keys(here)) {
		value, ok := there[key]
		switch {
		// An empty object here, such as an alias, may hold settings there.
		case !ok && here[key] == "{}" && hasPrefix(there, key+"."):
		case !ok:
			return key + " is missing there"
		case value != here[key]:
			return fmt.Sprintf("%s is %q there and %q here", key, value, here[key])
		}
	}

	return ""
}

// flatten writes every leaf of value into out under its dotted path, as
// text, so that "index.number_of_shards": 1 equals index: {number_of_shards:
// "1"}, which is how Elasticsearch returns settings.
func flatten(path string, value any, out map[string]string) {
	join := func(key string) string {
		if path == "" {
			return key
		}

		return path + "." + key
	}
	switch value := value.(type) {
	case map[string]any:
		if len(value) == 0 {
			out[path] = "{}"
		}
		for key, inner := range value {
			flatten(join(key), inner, out)
		}
	case []any:
		for i, inner := range value {
			flatten(join(fmt.Sprint(i)), inner, out)
		}
	default:
		out[path] = fmt.Sprint(value)
	}
}

func hasPrefix(values map[string]string, prefix string) bool {
	for key := range values {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}

	return false
}

func (a *Audit) policy() map[string]any {
	lifecycle := a.cfg.Lifecycle
	rollover := map[string]any{}
	if lifecycle.RolloverMaxAge != "" {
		rollover["max_age"] = lifecycle.RolloverMaxAge
	}
	if lifecycle.RolloverMaxShardSize != "" {
		rollover["max_primary_shard_size"] = lifecycle.RolloverMaxShardSize
	}
	phases := map[string]any{
		"hot": map[string]any{"actions": map[string]any{"rollover": rollover}},
	}
	if lifecycle.DeleteEnabled {
		phases["delete"] = map[string]any{
			"min_age": lifecycle.DeleteAfter,
			"actions": map[string]any{"delete": map[string]any{}},
		}
	}

	return map[string]any{"policy": map[string]any{"phases": phases}}
}

func (a *Audit) template(log Log) map[string]any {
	settings := map[string]any{
		"index.number_of_shards":   1,
		"index.number_of_replicas": a.cfg.Replicas,
	}
	if a.cfg.Lifecycle.Enabled {
		settings["index.lifecycle.name"] = a.cfg.Lifecycle.Policy
		settings["index.lifecycle.rollover_alias"] = log.WriteAlias
	}
	properties := common()
	maps.Copy(properties, log.Properties)

	return map[string]any{
		"index_patterns": []string{log.Index + "-*"},
		"template": map[string]any{
			"settings": settings,
			"mappings": map[string]any{
				"dynamic": "strict",
				"_meta": map[string]any{"elastic_audit": map[string]any{
					"subsystem":      log.Name,
					"schema_version": log.SchemaVersion,
				}},
				"properties": properties,
			},
			"aliases": map[string]any{log.Alias: map[string]any{}},
		},
	}
}

// common returns the mapping of the fields every log has. They equal the
// Laravel package's, so its dashboards read these documents too.
func common() map[string]any {
	keyword := map[string]any{"type": "keyword"}
	object := func(properties map[string]any) map[string]any {
		return map[string]any{"properties": properties}
	}

	return map[string]any{
		"@timestamp":     map[string]any{"type": "date"},
		"event_id":       keyword,
		"schema_version": map[string]any{"type": "short"},
		"request_id":     keyword,
		"service":        object(map[string]any{"name": keyword, "environment": keyword}),
		"execution":      object(map[string]any{"type": keyword, "name": keyword, "action": keyword}),
		"trace": object(map[string]any{
			"id":          keyword,
			"span_id":     keyword,
			"traceparent": map[string]any{"type": "keyword", "index": false},
		}),
		"retention_days": map[string]any{"type": "short"},
		"success":        map[string]any{"type": "boolean"},
		"error":          object(map[string]any{"class": keyword, "message": map[string]any{"type": "text"}}),
	}
}

// call sends one request to Elasticsearch and returns its status and body.
func call(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, payload)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := elastic.From(ctx).Client().Perform(req)
	if err != nil {
		return 0, nil, fmt.Errorf("audit: Elasticsearch could not be reached for %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)

	return res.StatusCode, answer, err
}

// put sends body to path and reports any answer but success as an error.
func put(ctx context.Context, path string, body any) error {
	status, answer, err := call(ctx, http.MethodPut, path, body)
	if err != nil {
		return err
	}
	if status >= http.StatusMultipleChoices {
		return refused(http.MethodPut, path, status, answer)
	}

	return nil
}

// refused describes an answer that was not a success, with Elasticsearch's
// own reason when it gave one.
func refused(method, path string, status int, answer []byte) error {
	var failure struct {
		Error struct {
			Reason string `json:"reason"`
		} `json:"error"`
	}
	reason := string(answer)
	if json.Unmarshal(answer, &failure) == nil && failure.Error.Reason != "" {
		reason = failure.Error.Reason
	}
	if len(reason) > 500 {
		reason = reason[:500] + "..."
	}

	return fmt.Errorf("audit: Elasticsearch answered %d to %s %s: %s", status, method, path, reason)
}

type setupCommand struct {
	replace bool
}

func (*setupCommand) Name() string { return "elastic-audit:setup" }

func (*setupCommand) Description() string {
	return "Create the lifecycle policy, index templates, first indexes and aliases of the audit logs"
}

func (s *setupCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&s.replace, "replace", false, "Overwrite a lifecycle policy or index template that exists and differs, for every application that uses it")
}

func (s *setupCommand) Run(ctx context.Context, c *console.Console) error {
	return From(ctx).Setup(ctx, s.replace, c.Success)
}
