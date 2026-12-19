// Package redact masks values by the name of their field, and removes
// credentials from error messages. Its names and rules are those of the
// Laravel package elastic-audit, and its tests hold that package's answers.
package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Mask replaces a value that is not stored.
const Mask = "[REDACTED]"

// messageMaxBytes caps a cleaned error message.
const messageMaxBytes = 2048

// Rules add to the built-in names. A name is compared after it is turned into
// lower snake case, so accessToken, access-token and access_token are one name.
type Rules struct {
	// Allow names fields that are never masked. Every entry stores a value in
	// clear text that the built-in rules would hide.
	Allow []string
	// Block names more words to mask, matched as a whole word in any position.
	Block []string
}

// Redactor masks values by the name of their field.
type Redactor struct {
	allow    map[string]bool
	anywhere *regexp.Regexp
}

// Secret words matched as whole words in any position of a name.
var words = []string{
	"password", "passwd", "passphrase", "passcode", "secret", "signature", "hmac", "authorization", "credential",
	// Personal and card data.
	"email", "phone", "msisdn", "iban", "pan", "cvv", "cvc", "otp", "card_number", "card_no", "card_num",
	"cc_number", "credit_card", "security_code", "card_code", "sms_code", "verification_code", "personal_number",
	"personal_no", "personal_id", "national_id", "passport_number", "passport_no", "pin_code", "pin_number",
	"pin_block", "pin_hash", "cardholder", "card_holder", "cardnumber", "creditcard", "card_expiry", "telephone",
	"mobile_no", "mobile_number",
}

// Names too ambiguous to match as a word: "key" would catch key_id, "card"
// would catch card_brand. They are masked only as the whole name.
var exact = func() map[string]bool {
	keys := map[string]bool{}
	for _, key := range []string{
		"username", "user_name", "login", "pwd", "api_key", "apikey", "private_key", "public_key", "key",
		"card", "card_number", "card_holder", "bin", "expiry", "expiry_date", "exp_date", "exp_month", "exp_year",
		"personal_id", "national_id", "id_number", "passport_number", "tax_id", "phone_number", "mobile",
		"mobile_number", "recipient", "account_number", "bank_account", "birth_date", "date_of_birth", "session_id",
		"cookie", "hash", "checksum", "sign",
	} {
		keys[key] = true
		// Also as written without separators, such as cardnumber.
		keys[strings.ReplaceAll(key, "_", "")] = true
	}

	return keys
}()

var (
	// Masked only as the last word: access_token and new_pin, but not
	// token_type or pin_until.
	trailing = regexp.MustCompile(`(?:^|_)(?:token|pin)s?\d*$`)
	// Secret words inside a name written without separators, such as
	// csrfmiddlewaretoken or userpasswordhash.
	runTogether = regexp.MustCompile(`tokens?\d*$|passwd|passphrase|passcode|signature|hmac|credential|authorization`)

	// White space is spelled out in every pattern of this file: PHP's \\s
	// includes the vertical tab and Go's does not.
	acronym    = regexp.MustCompile(`([A-Z])([A-Z][a-z]{2})`)
	camel      = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	separators = regexp.MustCompile(`[-.\t\n\v\f\r ]+`)
)

// New returns a Redactor with the built-in names and rules.
func New(rules Rules) *Redactor {
	allow := map[string]bool{}
	for _, name := range rules.Allow {
		allow[normalize(name)] = true
	}
	quoted := make([]string, 0, len(words)+len(rules.Block))
	for _, word := range words {
		quoted = append(quoted, regexp.QuoteMeta(word))
	}
	for _, name := range rules.Block {
		quoted = append(quoted, regexp.QuoteMeta(normalize(name)))
	}

	return &Redactor{
		allow: allow,
		// A whole word, plural or numbered, such as passwords or password2.
		anywhere: regexp.MustCompile(`(?:^|_)(?:` + strings.Join(quoted, "|") + `)s?\d*(?:_|$)`),
	}
}

// Sensitive reports whether a value under key is masked.
func (r *Redactor) Sensitive(key string) bool {
	name := normalize(key)
	switch {
	case r.allow[name]:
		return false
	// A digit suffix, as in cvv2 or phone1, names the same secret.
	case exact[strings.TrimRight(name, "0123456789")]:
		return true
	}

	return r.anywhere.MatchString(name) || trailing.MatchString(name) || secretRunTogether(name)
}

// secretRunTogether reports whether a normalized name holds a secret word
// without separators around it, such as csrfmiddlewaretoken.
func secretRunTogether(name string) bool {
	return runTogether.MatchString(name) ||
		// Not in passwordless or secretary.
		containsUnlessFollowedBy(name, "password", "less") ||
		containsUnlessFollowedBy(name, "secret", "ar")
}

// Fields returns a copy of fields in which every value under a sensitive key
// is replaced by [Mask], at any depth of map[string]any and []any. Values of
// other types are kept as they are, so decode a struct to those types first.
func (r *Redactor) Fields(fields map[string]any) map[string]any {
	if fields == nil {
		return nil
	}
	out := make(map[string]any, len(fields))
	for key, value := range fields {
		if r.Sensitive(key) {
			out[key] = Mask

			continue
		}
		out[key] = r.value(value)
	}

	return out
}

func (r *Redactor) value(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return r.Fields(value)
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = r.value(item)
		}

		return out
	}

	return value
}

var (
	urls        = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*:)?//[^\t\n\v\f\r '"<>]+`)
	userinfo    = regexp.MustCompile(`(?i)^((?:[a-z][a-z0-9+.-]*:)?//)[^/@\t\n\v\f\r ]+@`)
	pathQuery   = regexp.MustCompile(`([\w/])\?[^\t\n\v\f\r '"<>]+`)
	authHeader  = regexp.MustCompile(`(?i)\b(authorization|proxy[-_ ]authorization)([\t\n\v\f\r ]*[:=][\t\n\v\f\r ]*)(?:(?:bearer|basic)[\t\n\v\f\r ]+)?[^\t\n\v\f\r ,;]+`)
	assignment  = regexp.MustCompile(`(?i)\b(password|passwd|passphrase|passcode|secret|api[_-]?key|token|access[_-]?token|refresh[_-]?token|credential|cookie|signature|hmac)([\t\n\v\f\r ]*[:=][\t\n\v\f\r ]*)(?:"[^"]*"|'[^']*'|[^\t\n\v\f\r ,;]+)`)
	jsonPair    = regexp.MustCompile(`(?i)("(?:password|passwd|passphrase|passcode|secret|api[_-]?key|token|access[_-]?token|refresh[_-]?token|credential|cookie|signature|hmac|pan|cvv|cvc|card[_-]?number|card[_-]?holder|iban)"[\t\n\v\f\r ]*:[\t\n\v\f\r ]*)(?:"[^"]*"|-?\d+(?:\.\d+)?|true|false|null)`)
	bearerToken = regexp.MustCompile(`(?i)\b(Bearer)([\t\n\v\f\r ]+)[A-Za-z0-9._~+/=:-]+`)
)

// Message removes from an error message the credentials and query of each
// URL, and values that are shaped like a credential, such as token=abc or
// "password": "abc". It caps the result at 2048 bytes without splitting a
// character. Ordinary prose is left as it is.
func (r *Redactor) Message(text string) string {
	text = urls.ReplaceAllStringFunc(text, func(matched string) string {
		url := strings.TrimRight(matched, ".,;!)]}")
		suffix := matched[len(url):]
		marker := ""
		switch {
		case strings.Contains(url, "?"):
			marker = "?" + Mask
		case strings.Contains(url, "#"):
			marker = "#" + Mask
		}
		url, _, _ = strings.Cut(url, "#")
		url, _, _ = strings.Cut(url, "?")

		return userinfo.ReplaceAllString(url, "${1}") + marker + suffix
	})
	// The query of a relative URL or path, but not prose such as "Retry?".
	text = pathQuery.ReplaceAllString(text, "${1}?"+Mask)
	text = authHeader.ReplaceAllString(text, "${1}${2}"+Mask)
	text = assignment.ReplaceAllString(text, "${1}${2}"+Mask)
	text = jsonPair.ReplaceAllString(text, `${1}"`+Mask+`"`)
	text = bearerToken.ReplaceAllString(text, "${1}${2}"+Mask)

	if len(text) > messageMaxBytes {
		text = text[:messageMaxBytes]
		// Drop the bytes of a character that the cut split.
		for len(text) > 0 {
			if r, size := utf8.DecodeLastRuneInString(text); r != utf8.RuneError || size != 1 {
				break
			}
			text = text[:len(text)-1]
		}
	}

	return text
}

// normalize turns a name into lower snake case, so that accessToken,
// access-token, access.token and access_token compare equal. An acronym is
// split from the word after it: DBPassword becomes db_password.
func normalize(name string) string {
	name = acronym.ReplaceAllString(name, "${1}_${2}")
	name = camel.ReplaceAllString(name, "${1}_${2}")

	return strings.ToLower(separators.ReplaceAllString(name, "_"))
}

// containsUnlessFollowedBy reports whether s holds word somewhere it is not
// followed by suffix. Go's regexp has no lookahead to say this.
func containsUnlessFollowedBy(s, word, suffix string) bool {
	for {
		i := strings.Index(s, word)
		if i < 0 {
			return false
		}
		s = s[i+len(word):]
		if !strings.HasPrefix(s, suffix) {
			return true
		}
	}
}
