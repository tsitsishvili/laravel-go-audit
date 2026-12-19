package redact_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"unicode/utf8"

	"github.com/tsitsishvili/laravel-go-audit/redact"
)

func golden(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

// keys.json and messages.json hold the answers of the Laravel package's own
// redactor. The script that writes them is described in the README.
func TestSensitiveAnswersLikeTheLaravelPackage(t *testing.T) {
	var sets []struct {
		Name      string
		Allow     []string
		Block     []string
		Sensitive map[string]bool
	}
	golden(t, "keys.json", &sets)
	if len(sets) != 4 {
		t.Fatalf("got %d rule sets, want 4", len(sets))
	}

	for _, set := range sets {
		t.Run(set.Name, func(t *testing.T) {
			redactor := redact.New(redact.Rules{Allow: set.Allow, Block: set.Block})
			if len(set.Sensitive) < 300 {
				t.Fatalf("got %d keys, want the whole corpus", len(set.Sensitive))
			}
			for key, want := range set.Sensitive {
				if got := redactor.Sensitive(key); got != want {
					t.Errorf("Sensitive(%q) = %v, the Laravel package says %v", key, got, want)
				}
			}
		})
	}
}

func TestMessageAnswersLikeTheLaravelPackage(t *testing.T) {
	var messages []struct{ In, Out string }
	golden(t, "messages.json", &messages)
	if len(messages) < 20 {
		t.Fatalf("got %d messages, want the whole corpus", len(messages))
	}
	redactor := redact.New(redact.Rules{})

	for _, message := range messages {
		got := redactor.Message(message.In)
		if got != message.Out {
			t.Errorf("Message(%.80q)\n got %.200q\nwant %.200q", message.In, got, message.Out)
		}
		if !utf8.ValidString(got) {
			t.Errorf("Message(%.80q) is not valid UTF-8", message.In)
		}
	}
}

func TestFieldsMasksAtAnyDepth(t *testing.T) {
	fields := map[string]any{
		"status":   "paid",
		"password": "hunter2",
		"customer": map[string]any{"name": "Ada", "email": "ada@example.com"},
		"items": []any{
			map[string]any{"sku": "A1", "apiKey": "k"},
			[]any{map[string]any{"token": "t"}},
			"plain",
		},
		"card": map[string]any{"number": "4111", "brand": "visa"},
		"note": nil,
	}
	before, _ := json.Marshal(fields)

	got := redact.New(redact.Rules{}).Fields(fields)

	want := map[string]any{
		"status":   "paid",
		"password": redact.Mask,
		"customer": map[string]any{"name": "Ada", "email": redact.Mask},
		"items": []any{
			map[string]any{"sku": "A1", "apiKey": redact.Mask},
			[]any{map[string]any{"token": redact.Mask}},
			"plain",
		},
		"card": redact.Mask,
		"note": nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Fields = %v, want %v", got, want)
	}
	if after, _ := json.Marshal(fields); string(after) != string(before) {
		t.Errorf("Fields changed its argument: %s", after)
	}
	if redact.New(redact.Rules{}).Fields(nil) != nil {
		t.Error("Fields(nil) is not nil")
	}
}
