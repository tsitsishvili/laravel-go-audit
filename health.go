package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/console"
)

// Health returns what is wrong with the audit logs in Elasticsearch, one line
// for each problem, and nothing when all is in place.
func (a *Audit) Health(ctx context.Context) []string {
	status, answer, err := call(ctx, http.MethodGet, "/", nil)
	switch {
	case err != nil:
		return []string{err.Error()}
	case status != http.StatusOK:
		return []string{refused(http.MethodGet, "/", status, answer).Error()}
	}

	var problems []string
	// read fetches path. It returns whether path is absent, and its answer
	// when it is there. Any other outcome is added to problems.
	read := func(method, path string) (absent bool, answer []byte) {
		status, answer, err := call(ctx, method, path, nil)
		switch {
		case err != nil:
			problems = append(problems, err.Error())
		case status == http.StatusNotFound:
			return true, nil
		case status != http.StatusOK:
			problems = append(problems, refused(method, path, status, answer).Error())
		default:
			return false, answer
		}

		return false, nil
	}

	if policy := a.cfg.Lifecycle.Policy; a.cfg.Lifecycle.Enabled {
		if absent, _ := read(http.MethodGet, "/_ilm/policy/"+policy); absent {
			problems = append(problems, "The lifecycle policy "+policy+" is missing: run elastic-audit:setup.")
		}
	}

	for _, log := range a.cfg.Logs {
		template := log.Index + "_template"
		if absent, _ := read(http.MethodHead, "/_index_template/"+template); absent {
			problems = append(problems, fmt.Sprintf("The index template %s of the log %s is missing, so its next index would have no mapping and no read alias: run elastic-audit:setup.", template, log.Name))
		}

		absent, readable := read(http.MethodGet, "/_alias/"+log.Alias)
		if absent {
			problems = append(problems, fmt.Sprintf("The read alias %s of the log %s is missing: run elastic-audit:setup.", log.Alias, log.Name))
		}

		absent, answer := read(http.MethodGet, "/_alias/"+log.WriteAlias)
		if absent {
			problems = append(problems, fmt.Sprintf("The write alias %s of the log %s is missing: run elastic-audit:setup.", log.WriteAlias, log.Name))
		}
		if answer == nil {
			continue
		}
		index, behind := writeIndex(answer, log.WriteAlias)
		if index == "" {
			problems = append(problems, fmt.Sprintf(
				"The write alias %s of the log %s is on %d indexes (%s) with no single one to write to, so Elasticsearch refuses every write through it: leave it on one index, or mark one with is_write_index.",
				log.WriteAlias, log.Name, len(behind), strings.Join(behind, ", "),
			))

			continue
		}

		var readers map[string]json.RawMessage
		if readable != nil && json.Unmarshal(readable, &readers) == nil {
			if _, shown := readers[index]; !shown {
				problems = append(problems, fmt.Sprintf(
					"The index %s that the log %s writes to is not behind the read alias %s, so dashboards don't show its documents: add the alias to the index.",
					index, log.Name, log.Alias,
				))
			}
		}

		if absent, answer := read(http.MethodGet, "/"+index+"/_mapping"); !absent && answer != nil {
			var mapping map[string]struct {
				Mappings struct {
					Meta struct {
						Audit struct {
							SchemaVersion int `json:"schema_version"`
						} `json:"elastic_audit"`
					} `json:"_meta"`
				} `json:"mappings"`
			}
			if json.Unmarshal(answer, &mapping) != nil {
				continue
			}
			if version := mapping[index].Mappings.Meta.Audit.SchemaVersion; version != log.SchemaVersion {
				problems = append(problems, fmt.Sprintf(
					"The index %s of the log %s has schema version %d, and the installed log type writes version %d: roll the write alias over to a new index.",
					index, log.Name, version, log.SchemaVersion,
				))
			}
		}
	}

	return problems
}

// writeIndex returns the one index that alias writes to, from the answer of
// GET _alias/<alias>: the only index flagged is_write_index, or the only
// index behind the alias. It returns "" and every index behind the alias when
// there is no single one.
func writeIndex(answer []byte, alias string) (string, []string) {
	var indexes map[string]struct {
		Aliases map[string]struct {
			IsWriteIndex *bool `json:"is_write_index"`
		} `json:"aliases"`
	}
	if json.Unmarshal(answer, &indexes) != nil {
		return "", nil
	}

	var behind, flagged []string
	for index, entry := range indexes {
		behind = append(behind, index)
		if flag := entry.Aliases[alias].IsWriteIndex; flag != nil && *flag {
			flagged = append(flagged, index)
		}
	}
	slices.Sort(behind)
	switch {
	case len(flagged) == 1:
		return flagged[0], behind
	case len(flagged) == 0 && len(behind) == 1:
		if flag := indexes[behind[0]].Aliases[alias].IsWriteIndex; flag == nil {
			return behind[0], behind
		}
	}

	return "", behind
}

type healthCommand struct{}

func (healthCommand) Name() string { return "elastic-audit:health" }

func (healthCommand) Description() string {
	return "Check the lifecycle policy, aliases and indexes of the audit logs"
}

func (healthCommand) Run(ctx context.Context, c *console.Console) error {
	problems := From(ctx).Health(ctx)
	if len(problems) == 0 {
		c.Success("The audit logs are in place.")

		return nil
	}
	for _, problem := range problems {
		c.Error(problem)
	}

	return &console.ExitError{Code: 1}
}
