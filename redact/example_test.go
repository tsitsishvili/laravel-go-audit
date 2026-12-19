package redact_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/tsitsishvili/laravel-go-audit/redact"
)

// Fields masks a value whose field is named like a secret or personal data,
// at any depth. A masked object, such as card, is replaced whole.
func ExampleRedactor_Fields() {
	r := redact.New(redact.Rules{})

	stored := r.Fields(map[string]any{
		"status":        "paid",
		"customerEmail": "ana@example.com",
		"card":          map[string]any{"number": "4111111111111111", "brand": "visa"},
		"items":         []any{map[string]any{"sku": "A-1", "access_token": "t0k3n"}},
	})

	out, _ := json.Marshal(stored)
	fmt.Println(string(out))
	// Output:
	// {"card":"[REDACTED]","customerEmail":"[REDACTED]","items":[{"access_token":"[REDACTED]","sku":"A-1"}],"status":"paid"}
}

// Allow and Block change the built-in names. A name is compared in lower
// snake case, so contactEmail is contact_email, and a blocked word also
// matches its plural.
func ExampleRules() {
	r := redact.New(redact.Rules{
		Allow: []string{"contact_email"},
		Block: []string{"internal_note"},
	})

	for _, name := range []string{"contactEmail", "billing_email", "internalNotes", "status"} {
		fmt.Println(name, r.Sensitive(name))
	}
	// Output:
	// contactEmail false
	// billing_email true
	// internalNotes true
	// status false
}

// Message removes the credentials and query of each URL, and values shaped
// like a credential. The rest of the message is kept.
func ExampleRedactor_Message() {
	r := redact.New(redact.Rules{})

	fmt.Println(r.Message("POST https://user:pass@api.example.com/v1/pay?token=abc failed: password=hunter2"))
	// Output:
	// POST https://api.example.com/v1/pay?[REDACTED] failed: password=[REDACTED]
}

func ExampleURL() {
	fmt.Println(redact.URL("https://user:secret@api.example.com/v1/pay?token=abc#done"))
	// Output:
	// https://api.example.com/v1/pay
}

// A sensitive header's value is replaced by the mask. URLs in Location and
// Referer lose their query.
func ExampleHTTP_Headers() {
	h := redact.NewHTTP(redact.HTTPRules{})

	stored := h.Headers(http.Header{
		"Authorization": {"Bearer abc"},
		"Content-Type":  {"application/json"},
		"X-Api-Key":     {"k-123"},
		"Location":      {"https://shop.example/return?session=1"},
	})

	out, _ := json.Marshal(stored)
	fmt.Println(string(out))
	// Output:
	// {"Authorization":"[REDACTED]","Content-Type":["application/json"],"Location":["https://shop.example/return"],"X-Api-Key":"[REDACTED]"}
}

// A JSON or form body is decoded and masked by field name. The preview and the
// hash are made from the masked text.
func ExampleHTTP_Payload() {
	h := redact.NewHTTP(redact.HTTPRules{})
	limits := redact.PayloadOptions{MaxBytes: 32768, PreviewBytes: 4096, CaptureMaxBytes: 1048576, HashKey: "derived-key"}

	charge := h.Payload(
		http.Header{"Content-Type": {"application/json"}},
		[]byte(`{"amount":5,"card":{"number":"4111"},"email":"ana@example.com"}`),
		limits,
	)
	fmt.Println(charge.Preview)
	fmt.Println(strings.HasPrefix(charge.Hash, "sha256:"))

	// XML can't be masked by field name: only a keyed hash of it is kept.
	xml := h.Payload(http.Header{"Content-Type": {"application/xml"}}, []byte("<pin>1234</pin>"), limits)
	fmt.Println(xml.Body == nil, xml.Preview == "", strings.HasPrefix(xml.Hash, "hmac-sha256:"))
	// Output:
	// {"amount":5,"card":"[REDACTED]","email":"[REDACTED]"}
	// true
	// true true true
}
