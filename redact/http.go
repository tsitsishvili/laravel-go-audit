package redact

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HTTPRules are the rules for headers and for bodies. The two are separate:
// a name allowed in a body is still masked as a header.
type HTTPRules struct {
	Headers Rules
	Body    Rules
}

// HTTP redacts the headers and body of an HTTP message.
type HTTP struct {
	// Body masks the fields of a decoded body.
	Body *Redactor

	headerAllow    map[string]bool
	headerAnywhere *regexp.Regexp
	// joinedWords are the header words without separators, for names whose
	// word boundaries Go has rewritten.
	joinedWords []string
}

// Header words matched as whole words in any position of a name.
var headerWords = []string{
	"authorization", "auth", "cookie", "signature", "hmac", "secret", "password", "passcode", "credential", "apikey",
	"authentication", "session",
}

// A header whose last word is key, such as X-Api-Key.
var headerTrailing = regexp.MustCompile(`(?:^|_)(?:key)s?\d*$`)

// maxFormPairs is PHP's default max_input_vars, past which the Laravel
// package does not decode a form.
const maxFormPairs = 1000

var formPair = regexp.MustCompile(`^[\w.\-\[\]%+]+=`)

// NewHTTP returns an HTTP redactor with the built-in names and rules.
func NewHTTP(rules HTTPRules) *HTTP {
	allow := map[string]bool{}
	for _, name := range rules.Headers.Allow {
		allow[normalize(name)] = true
		allow[joined(name)] = true
	}
	quoted := make([]string, 0, len(headerWords)+len(rules.Headers.Block))
	var joinedWords []string
	for _, word := range headerWords {
		quoted = append(quoted, regexp.QuoteMeta(word))
		joinedWords = append(joinedWords, word)
	}
	for _, name := range rules.Headers.Block {
		quoted = append(quoted, regexp.QuoteMeta(normalize(name)))
		joinedWords = append(joinedWords, joined(name))
	}

	return &HTTP{
		Body:           New(rules.Body),
		headerAllow:    allow,
		headerAnywhere: regexp.MustCompile(`(?:^|_)(?:` + strings.Join(quoted, "|") + `)s?\d*(?:_|$)`),
		joinedWords:    joinedWords,
	}
}

// joined returns a name in lower case without separators.
func joined(name string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(name))
}

// sensitiveRewritten reports whether a header name, as Go writes it, may hide
// a secret word. Go keeps only the first letter of each part of a name upper
// case, so X-SessionId arrives as X-Sessionid and session is no longer a word
// of its own. A header word anywhere in the name therefore counts, short of
// the two standard challenge headers, which hold no secret.
func (h *HTTP) sensitiveRewritten(name string) bool {
	name = joined(name)
	if name == "wwwauthenticate" || name == "proxyauthenticate" {
		return false
	}
	for _, word := range h.joinedWords {
		switch word {
		// Not in passwordless or secretary.
		case "password":
			if containsUnlessFollowedBy(name, word, "less") {
				return true
			}
		case "secret":
			if containsUnlessFollowedBy(name, word, "ar") {
				return true
			}
		default:
			if strings.Contains(name, word) {
				return true
			}
		}
	}

	return false
}

// SensitiveHeader reports whether a header's value is masked.
func (h *HTTP) SensitiveHeader(name string) bool {
	name = normalize(name)
	if h.headerAllow[name] {
		return false
	}

	return name == "sign" || name == "x_sign" ||
		h.headerAnywhere.MatchString(name) ||
		headerTrailing.MatchString(name) ||
		secretRunTogether(name) ||
		endsInAuthOrKey(name)
}

// endsInAuthOrKey reports whether a name written without separators ends in
// auth or key, plural or numbered, such as xapikey or oauth2. Names that end
// in monkey, donkey, turkey, hockey and jockey are not keys.
func endsInAuthOrKey(name string) bool {
	name = strings.TrimRight(name, "0123456789")
	for _, name := range []string{name, strings.TrimSuffix(name, "s")} {
		if strings.HasSuffix(name, "auth") {
			return true
		}
		if before, isKey := strings.CutSuffix(name, "key"); isKey {
			if !slices.ContainsFunc([]string{"mon", "don", "tur", "hoc", "joc"}, func(animal string) bool {
				return strings.HasSuffix(before, animal)
			}) {
				return true
			}
		}
	}

	return false
}

// Headers returns the headers for storing. A sensitive header's value is
// [Mask]; any other is the list of its values. Headers that hold a URL, such
// as Location and Referer, lose its query, fragment and credentials.
//
// The names are those of an [http.Header], which Go has rewritten, so a name
// is masked when it holds a header word anywhere: more names than
// [HTTP.SensitiveHeader] masks as written.
func (h *HTTP) Headers(headers http.Header) map[string]any {
	out := make(map[string]any, len(headers))
	for name, values := range headers {
		allowed := h.headerAllow[normalize(name)] || h.headerAllow[joined(name)]
		if !allowed && (h.SensitiveHeader(name) || h.sensitiveRewritten(name)) {
			out[name] = Mask

			continue
		}
		clean := func(value string) string { return value }
		switch normalize(name) {
		case "location", "content_location", "referer", "referrer":
			clean = URL
		case "link", "refresh":
			clean = h.Body.Message
		}
		stored := make([]string, len(values))
		for i, value := range values {
			stored[i] = clean(value)
		}
		out[name] = stored
	}

	return out
}

// URL returns raw without its query, fragment and credentials.
func URL(raw string) string {
	raw, _, _ = strings.Cut(raw, "#")
	raw, _, _ = strings.Cut(raw, "?")

	return userinfo.ReplaceAllString(raw, "${1}")
}

// PayloadOptions are the limits of a stored body.
type PayloadOptions struct {
	// MaxBytes is the largest masked body stored whole. A larger one is cut,
	// and then only its preview and hash are kept.
	MaxBytes int
	// PreviewBytes is the length of the stored preview.
	PreviewBytes int
	// CaptureMaxBytes is the largest body looked at. A larger one is not
	// decoded, masked or hashed.
	CaptureMaxBytes int
	// StoreUndecodable stores a body that is neither JSON nor a form, such as
	// XML or text, as it is. Such a body can't be masked by field name, so
	// this stores any secret in it.
	StoreUndecodable bool
	// HashKey keys the hash of a body that is not stored. Without it there is
	// no hash: an unkeyed hash of a short secret can be guessed.
	HashKey string
}

// Payload is what is stored of an HTTP message.
type Payload struct {
	// Headers are the masked headers.
	Headers map[string]any
	// Body is the decoded, masked body, or nil when it is not stored.
	Body any
	// Preview is the start of the masked body as text.
	Preview string
	// Hash identifies the body: "sha256:" of the masked text, or
	// "hmac-sha256:" of the raw body when it is not stored.
	Hash string
	// Truncated reports whether the masked body was longer than MaxBytes.
	Truncated bool
}

// Payload returns what is stored of a message. Preview and hash are made from
// the masked body, so neither holds a masked value.
func (h *HTTP) Payload(headers http.Header, body []byte, options PayloadOptions) Payload {
	payload := Payload{Headers: h.Headers(headers)}
	// Nothing to store, too large to look at, or binary.
	if len(body) == 0 || len(body) > options.CaptureMaxBytes || bytes.IndexByte(body, 0) >= 0 || !utf8.Valid(body) {
		return payload
	}

	text := string(body)
	if decoded, ok := decode(headers, body); ok {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		// As the Laravel package writes it: <, > and & are not escaped.
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(h.Body.value(decoded)); err != nil {
			return payload
		}
		text = strings.TrimSuffix(encoded.String(), "\n")
	} else if !options.StoreUndecodable {
		if options.HashKey != "" {
			mac := hmac.New(sha256.New, []byte(options.HashKey))
			mac.Write(body)
			payload.Hash = "hmac-sha256:" + hex.EncodeToString(mac.Sum(nil))
		}

		return payload
	}

	sum := sha256.Sum256([]byte(text))
	payload.Hash = "sha256:" + hex.EncodeToString(sum[:])
	payload.Preview = cut(text, options.PreviewBytes)
	payload.Truncated = len(text) > options.MaxBytes
	// A cut body is no longer JSON, so only its preview and hash remain.
	if stored, ok := decodeJSON([]byte(cut(text, options.MaxBytes))); ok {
		payload.Body = stored
	}

	return payload
}

// cut returns text capped at limit bytes without splitting a character.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}

	return text[:max(limit, 0)]
}

// decode returns a body as the maps and lists its fields can be masked in.
// A body that is neither a JSON object or list nor a form is not decoded.
func decode(headers http.Header, body []byte) (any, bool) {
	if decoded, ok := decodeJSON(body); ok {
		return decoded, true
	}
	// The content type is only a claim, so JSON was tried first.
	for name, values := range headers {
		if strings.EqualFold(name, "Content-Type") {
			if strings.Contains(strings.ToLower(strings.Join(values, ";")), "application/x-www-form-urlencoded") {
				return decodeForm(string(body))
			}

			break
		}
	}

	return nil, false
}

// decodeJSON decodes a JSON object or list, keeping every number's digits.
func decodeJSON(body []byte) (any, bool) {
	if !json.Valid(body) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var decoded any
	if decoder.Decode(&decoded) != nil {
		return nil, false
	}
	switch decoded.(type) {
	case map[string]any, []any:
		return decoded, true
	}

	return nil, false
}

// maxFormDepth is PHP's default max_input_nesting_level.
const maxFormDepth = 64

// decodeForm decodes a form body the way PHP's parse_str does, because the
// Laravel package's rules rely on it: card[number]=4111 becomes a card object,
// which is masked whole. A body that does not look like a form, or that nests
// deeper than PHP allows, is not decoded.
func decodeForm(body string) (any, bool) {
	pairs := strings.Split(body, "&")
	if len(pairs) > maxFormPairs {
		return nil, false
	}
	root := &formNode{children: map[string]*formNode{}}
	for _, pair := range pairs {
		if pair == "" {
			continue
		}
		if !formPair.MatchString(pair) {
			return nil, false
		}
		rawKey, rawValue, _ := strings.Cut(pair, "=")
		path, ok := formPath(phpURLDecode(rawKey))
		switch {
		case !ok:
			return nil, false
		// A name PHP drops, such as one that starts with a bracket.
		case path == nil:
			continue
		}
		root.set(path, phpURLDecode(rawValue))
	}

	return root.value(), true
}

// phpURLDecode decodes as PHP's urldecode does: + is a space, and a % that is
// not followed by two hex digits stays as it is.
func phpURLDecode(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '+':
			out.WriteByte(' ')
		case s[i] == '%' && i+2 < len(s):
			if b, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(b))
				i += 2

				continue
			}
			out.WriteByte('%')
		default:
			out.WriteByte(s[i])
		}
	}

	return out.String()
}

// formKey is one part of a form field's name: a key, or [] which appends.
type formKey struct {
	name   string
	append bool
}

// formPath reads a decoded field name as PHP's php_register_variable_ex
// does. It returns no path for a name PHP drops, and false for one nested
// deeper than PHP allows.
func formPath(name string) ([]formKey, bool) {
	// PHP reads the name as a C string, which ends at its first NUL.
	name, _, _ = strings.Cut(name, "\x00")
	name = strings.TrimLeft(name, " ")
	base, rest, bracketed := strings.Cut(name, "[")
	base = strings.NewReplacer(" ", "_", ".", "_").Replace(base)
	if base == "" {
		return nil, true
	}
	path := []formKey{{name: base}}
	for depth := 1; bracketed; depth++ {
		if depth > maxFormDepth {
			return nil, false
		}
		// One space after the bracket is skipped: a[ ] appends.
		probe := strings.TrimPrefix(rest, " ")
		var after string
		if strings.HasPrefix(probe, "]") {
			path = append(path, formKey{append: true})
			after = probe[1:]
		} else {
			end := strings.IndexByte(probe, ']')
			if end < 0 {
				// An unclosed bracket is part of the name at the first
				// level, and dropped with what follows it deeper down.
				if len(path) == 1 {
					path[0].name = base + "_" + strings.NewReplacer(" ", "_", ".", "_", "[", "_").Replace(rest)
				}

				return path, true
			}
			end += len(rest) - len(probe)
			path = append(path, formKey{name: rest[:end]})
			after = rest[end+1:]
		}
		// Anything after a ] other than [ ends the name.
		rest, bracketed = strings.CutPrefix(after, "[")
	}

	return path, true
}

// formNode is a value in a decoded form: a string, or an array whose keys
// keep the order they were first set in.
type formNode struct {
	text     string
	keys     []string
	children map[string]*formNode // nil for a string
	next     int
	numbered bool // whether next is set
}

// set stores value under path, as PHP does: a string on the way is replaced by
// an array, and the last part replaces whatever is there.
func (n *formNode) set(path []formKey, value string) {
	for i, part := range path {
		name := part.name
		if part.append {
			name = strconv.Itoa(0)
			if n.numbered {
				name = strconv.Itoa(n.next)
			}
			// PHP's next index stops at the largest integer, so an append
			// there finds it taken, and the value is dropped.
			if _, taken := n.children[name]; taken {
				return
			}
		}
		if number, ok := phpIntKey(name); ok && (!n.numbered || number >= n.next) {
			n.next, n.numbered = number, true
			if number < math.MaxInt {
				n.next++
			}
		}
		child, ok := n.children[name]
		if !ok {
			child = &formNode{}
			n.children[name] = child
			n.keys = append(n.keys, name)
		}
		if i == len(path)-1 {
			*child = formNode{text: value}

			return
		}
		if child.children == nil {
			*child = formNode{children: map[string]*formNode{}}
		}
		n = child
	}
}

// phpIntKey reports whether PHP stores key as an integer, as it does "5" and
// "-3" but not "05" or "+5".
func phpIntKey(key string) (int, bool) {
	number, err := strconv.Atoi(key)

	return number, err == nil && strconv.Itoa(number) == key
}

// value returns the node as a string, a list when its keys are 0, 1, 2 and so
// on in order, or a map.
func (n *formNode) value() any {
	if n.children == nil {
		return n.text
	}
	list := make([]any, 0, len(n.keys))
	fields := make(map[string]any, len(n.keys))
	isList := true
	for i, key := range n.keys {
		value := n.children[key].value()
		isList = isList && key == strconv.Itoa(i)
		list = append(list, value)
		fields[key] = value
	}
	if isList {
		return list
	}

	return fields
}
