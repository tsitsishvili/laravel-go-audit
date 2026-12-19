package activity

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/str"

	"github.com/tsitsishvili/laravel-go-audit/redact"
)

// ModelOption changes how [Model] records a model.
type ModelOption func(m *recorded)

// Only records these columns and no others. A column named here is recorded
// even when its field is tagged json:"-", unless its name is itself one the
// redactor masks. An encrypted column is always masked.
func Only(columns ...string) ModelOption {
	return func(m *recorded) { m.only = columns }
}

// Except leaves these columns out, in place of created_at, updated_at and
// deleted_at. It applies together with [Only].
func Except(columns ...string) ModelOption {
	return func(m *recorded) { m.except = columns }
}

// recorded is how one model type is turned into records.
type recorded struct {
	entity  string
	columns []column
	only    []string
	except  []string
}

type column struct {
	name      string
	index     []int
	hidden    bool
	encrypted bool
}

// Model records every created, updated and deleted M as <entity>.created,
// <entity>.updated and <entity>.deleted, where the entity is M's name in
// snake case. A column is recorded as [REDACTED] when its field, or a struct
// that embeds it, is tagged json:"-", or when it is a crypt.Encrypted.
func Model[M any](options ...ModelOption) Option {
	return func(in *install) {
		t := reflect.TypeFor[M]()
		if t.Kind() != reflect.Struct {
			in.errors = append(in.errors, fmt.Errorf("activity.Model is given %s: give it a model's struct type, such as activity.Model[models.Order]()", t))

			return
		}
		m := &recorded{entity: str.Snake(t.Name()), except: []string{"created_at", "updated_at", "deleted_at"}}
		for _, field := range db.Fields(t) {
			c := column{name: field.Column, index: field.Index}
			// Every field on the way to the column: a tag on an embedded
			// struct hides all the columns inside it.
			for at, i := t, 0; i < len(field.Index); i++ {
				if at.Kind() == reflect.Pointer {
					at = at.Elem()
				}
				structField := at.Field(field.Index[i])
				c.hidden = c.hidden || structField.Tag.Get("json") == "-"
				c.encrypted = c.encrypted || encrypted(structField.Type)
				at = structField.Type
			}
			m.columns = append(m.columns, c)
		}
		for _, option := range options {
			option(m)
		}

		in.listeners = append(in.listeners,
			laravel.Listen(func(ctx context.Context, e model.Created[M]) error {
				m.on(ctx, "created", e.Model, func() map[string]Change {
					return m.all(e.Model, func(value any) Change { return Change{New: value} })
				})

				return nil
			}),
			laravel.Listen(func(ctx context.Context, e model.Updated[M]) error {
				m.on(ctx, "updated", e.Model, func() map[string]Change {
					changes := map[string]Change{}
					for _, change := range e.Changes {
						changes[change.Column] = Change{Old: change.Old, New: change.New}
					}

					return m.filter(changes)
				})

				return nil
			}),
			laravel.Listen(func(ctx context.Context, e model.Deleted[M]) error {
				m.on(ctx, "deleted", e.Model, func() map[string]Change {
					return m.all(e.Model, func(value any) Change { return Change{Old: value} })
				})

				return nil
			}),
		)
	}
}

// on records one model event. It never fails or panics into the model's own
// write: the listener runs inside it.
func (m *recorded) on(ctx context.Context, event string, model any, changes func() map[string]Change) {
	action := m.entity + "." + event
	defer reportPanic(ctx, action)
	if !From(ctx).cfg.Enabled {
		return
	}
	recorded := changes()
	// An update that touched only columns that aren't recorded.
	if event == "updated" && len(recorded) == 0 {
		return
	}
	// Laravel requires every model to have an ID field.
	id := fmt.Sprint(reflect.ValueOf(model).FieldByName("ID").Interface())
	Record(ctx, Event{Action: action, Entity: Entity{Type: m.entity, ID: id}, Changes: recorded})
}

// encrypted reports whether t is a crypt.Encrypted, or a pointer to one.
func encrypted(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t.PkgPath() == "go.laravel.com/crypt" && strings.HasPrefix(t.Name(), "Encrypted[")
}

// all returns a change for every column of the model.
func (m *recorded) all(model any, change func(value any) Change) map[string]Change {
	value := reflect.ValueOf(model)
	changes := map[string]Change{}
	for _, column := range m.columns {
		// A column inside a struct embedded by a nil pointer has no value.
		var held any
		if field, err := value.FieldByIndexErr(column.index); err == nil {
			held = field.Interface()
		}
		changes[column.name] = change(held)
	}

	return m.filter(changes)
}

// filter keeps the columns that are recorded and masks the secret ones.
func (m *recorded) filter(changes map[string]Change) map[string]Change {
	for name := range changes {
		listed := slices.Contains(m.only, name)
		i := slices.IndexFunc(m.columns, func(c column) bool { return c.name == name })
		switch {
		case len(m.only) > 0 && !listed, slices.Contains(m.except, name):
			delete(changes, name)
		// An encrypted value can't be stored, listed in Only or not.
		case i >= 0 && (m.columns[i].encrypted || m.columns[i].hidden && !listed):
			changes[name] = Change{Old: redact.Mask, New: redact.Mask}
		}
	}

	return changes
}
