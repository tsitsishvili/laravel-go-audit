package redact_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/tsitsishvili/laravel-go-audit/redact"
)

type headerGolden struct {
	Names []struct {
		Name      string
		Allow     []string
		Block     []string
		Sensitive map[string]bool
	}
	Values []struct{ Header, In, Out string }
	URLs   []struct{ In, Out string }
}

func TestHeadersAnswerLikeTheLaravelPackage(t *testing.T) {
	var want headerGolden
	golden(t, "headers.json", &want)
	if len(want.Names) != 3 || len(want.Values) < 8 || len(want.URLs) < 7 {
		t.Fatalf("the golden file is short: %d rule sets, %d values, %d URLs", len(want.Names), len(want.Values), len(want.URLs))
	}

	for _, set := range want.Names {
		t.Run(set.Name, func(t *testing.T) {
			redactor := redact.NewHTTP(redact.HTTPRules{Headers: redact.Rules{Allow: set.Allow, Block: set.Block}})
			if len(set.Sensitive) < 400 {
				t.Fatalf("got %d header names, want the whole corpus", len(set.Sensitive))
			}
			for name, sensitive := range set.Sensitive {
				if got := redactor.SensitiveHeader(name); got != sensitive {
					t.Errorf("SensitiveHeader(%q) = %v, the Laravel package says %v", name, got, sensitive)
				}
			}
		})
	}

	redactor := redact.NewHTTP(redact.HTTPRules{})
	for _, value := range want.Values {
		got := redactor.Headers(http.Header{value.Header: {value.In, "plain"}})[value.Header]
		if !reflect.DeepEqual(got, []string{value.Out, "plain"}) {
			t.Errorf("Headers %s: %q became %v, the Laravel package says %q", value.Header, value.In, got, value.Out)
		}
	}
	if got := redactor.Headers(http.Header{"Authorization": {"Bearer t"}, "Accept": {"a", "b"}}); !reflect.DeepEqual(got, map[string]any{"Authorization": redact.Mask, "Accept": []string{"a", "b"}}) {
		t.Errorf("Headers = %v, want the secret masked and the rest as lists", got)
	}
	for _, url := range want.URLs {
		if got := redact.URL(url.In); got != url.Out {
			t.Errorf("URL(%q) = %q, the Laravel package says %q", url.In, got, url.Out)
		}
	}
}

// canonical encodes a decoded JSON value with sorted keys and every number as
// it was written.
func canonical(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(decoded)

	return string(out)
}

func TestPayloadAnswersLikeTheLaravelPackage(t *testing.T) {
	var cases []struct {
		Name             string
		Headers          json.RawMessage // an object, or [] when PHP had none
		Body64           string          `json:"body_b64"`
		Max              int
		Preview          int
		Capture          int
		StoreUndecodable bool `json:"store_undecodable"`
		Key              string
		Exact            bool
		Out              struct {
			Body      json.RawMessage
			HasBody   bool `json:"has_body"`
			Preview   *string
			Hash      *string
			Truncated bool
		}
	}
	golden(t, "payloads.json", &cases)
	if len(cases) < 28 {
		t.Fatalf("got %d payload cases, want the whole corpus", len(cases))
	}
	redactor := redact.NewHTTP(redact.HTTPRules{})

	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			body, err := base64.StdEncoding.DecodeString(c.Body64)
			if err != nil {
				t.Fatal(err)
			}
			named := map[string]string{}
			_ = json.Unmarshal(c.Headers, &named)
			headers := http.Header{}
			for name, value := range named {
				headers[name] = []string{value}
			}

			got := redactor.Payload(headers, body, redact.PayloadOptions{
				MaxBytes: c.Max, PreviewBytes: c.Preview, CaptureMaxBytes: c.Capture,
				StoreUndecodable: c.StoreUndecodable, HashKey: c.Key,
			})

			wantPreview, wantHash := "", ""
			if c.Out.Preview != nil {
				wantPreview = *c.Out.Preview
			}
			if c.Out.Hash != nil {
				wantHash = *c.Out.Hash
			}
			if (got.Body != nil) != c.Out.HasBody || got.Truncated != c.Out.Truncated {
				t.Errorf("body stored: %v, truncated: %v; the Laravel package says %v and %v", got.Body != nil, got.Truncated, c.Out.HasBody, c.Out.Truncated)
			}
			if (got.Preview != "") != (wantPreview != "") || (got.Hash != "") != (wantHash != "") {
				t.Errorf("preview %q and hash %q; the Laravel package has %q and %q", got.Preview, got.Hash, wantPreview, wantHash)
			}
			kind := func(hash string) string { before, _, _ := strings.Cut(hash, ":"); return before }
			if kind(got.Hash) != kind(wantHash) {
				t.Errorf("hash %q, the Laravel package has %q", got.Hash, wantHash)
			}
			// A keyed hash is of the raw body, so it is the same in both.
			if (c.Exact || kind(wantHash) == "hmac-sha256") && (got.Hash != wantHash || got.Preview != wantPreview) {
				t.Errorf("preview and hash\n got %q %s\nwant %q %s", got.Preview, got.Hash, wantPreview, wantHash)
			}
			if c.Out.HasBody && got.Body != nil {
				var want any
				decoder := json.NewDecoder(bytes.NewReader(c.Out.Body))
				decoder.UseNumber()
				if err := decoder.Decode(&want); err != nil {
					t.Fatal(err)
				}
				if canonical(t, got.Body) != canonical(t, want) {
					t.Errorf("body\n got %s\nwant %s", canonical(t, got.Body), canonical(t, want))
				}
			}
			if len(got.Headers) != len(headers) {
				t.Errorf("headers = %v, want one for each of %v", got.Headers, headers)
			}
		})
	}
}

func TestPayloadKeepsLargeNumbersAndNeverTheRawSecret(t *testing.T) {
	redactor := redact.NewHTTP(redact.HTTPRules{Body: redact.Rules{Block: []string{"note"}}})
	body := []byte(`{"id":12345678901234567890,"note":"private","password":"hunter2","price":1.10}`)

	got := redactor.Payload(http.Header{"Content-Type": {"application/json"}}, body, redact.PayloadOptions{
		MaxBytes: 32768, PreviewBytes: 4096, CaptureMaxBytes: 1 << 20,
	})

	stored, _ := json.Marshal(got.Body)
	for _, text := range []string{string(stored), got.Preview} {
		if !strings.Contains(text, "12345678901234567890") || !strings.Contains(text, "1.10") {
			t.Errorf("%s lost the digits of a number", text)
		}
		if strings.Contains(text, "hunter2") || strings.Contains(text, "private") {
			t.Errorf("%s holds a masked value", text)
		}
	}
}

// Go writes a header name with only its first letter and those after a dash
// upper case, so X-SessionId arrives as X-Sessionid. Every name the Laravel
// package masks as written must still be masked that way.
func TestHeadersKeepTheirMaskWhenGoRewritesTheirNames(t *testing.T) {
	var want headerGolden
	golden(t, "headers.json", &want)

	for _, set := range want.Names {
		if len(set.Allow) > 0 {
			continue
		}
		redactor := redact.NewHTTP(redact.HTTPRules{Headers: redact.Rules{Block: set.Block}})
		for name, sensitive := range set.Sensitive {
			canonical := http.CanonicalHeaderKey(name)
			if sensitive && redactor.Headers(http.Header{canonical: {"v"}})[canonical] != redact.Mask {
				t.Errorf("%s: %q arrives as %q and is stored in clear; the Laravel package masks it", set.Name, name, canonical)
			}
		}
	}

	visible := []string{"Content-Type", "Accept", "User-Agent", "X-Request-Id", "Location", "Host", "Traceparent",
		"X-Forwarded-For", "Content-Length", "Www-Authenticate", "Proxy-Authenticate", "X-Ratelimit-Remaining"}
	redactor := redact.NewHTTP(redact.HTTPRules{})
	for _, name := range visible {
		if got := redactor.Headers(http.Header{name: {"v"}})[name]; got == redact.Mask {
			t.Errorf("%s is masked, want it visible", name)
		}
	}
}
