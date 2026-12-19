# Redaction

- [What is masked, and where](#what-is-masked-and-where)
- [How a name is matched](#how-a-name-is-matched)
- [Adding your own names](#adding-your-own-names)
- [Error messages](#error-messages)
- [Headers](#headers)
- [Bodies](#bodies)
- [What redaction can't catch](#what-redaction-cant-catch)
- [Using the package directly](#using-the-package-directly)
- [Agreement with the Laravel package](#agreement-with-the-laravel-package)

Package `redact` decides what of a value may be stored. It masks values by the name of their field, with the names
and rules of the Laravel package `elastic-audit`, so a document masks the same values whichever of the two wrote it.
A masked value is replaced by `[REDACTED]` (`redact.Mask`).

## What is masked, and where

Everything is masked before it is queued, so the queue never holds a value that the log would hide.

| Log | Masked |
| --- | --- |
| [Activity logs](activity-logs.md#redaction) | `Changes`, `Metadata`, and the message of `Err`. Model columns tagged `json:"-"` and `crypt.Encrypted` columns, whatever their name. |
| [HTTP logs](http-logs.md#what-is-stored-of-headers-and-bodies) | Request and response headers and bodies, the URL, and the error message. |

A log type of your own gets no redaction from `audit.Write`: mask its fields with this package first.

## How a name is matched

A name is compared in lower snake case: `accessToken`, `access-token`, `access.token`, `access token` and
`access_token` are one name, and an acronym is split from the word after it, so `DBPassword` is `db_password`. A value
is masked, at any depth of maps and lists, when its name:

- holds a secret word as a whole word, in any position, also plural or numbered: `password`, `new_password`,
  `passwords`, `password2`. The words are `password`, `passwd`, `passphrase`, `passcode`, `secret`, `signature`,
  `hmac`, `authorization`, `credential`, and personal and card data: `email`, `phone`, `telephone`, `msisdn`,
  `mobile_no`, `mobile_number`, `iban`, `pan`, `cvv`, `cvc`, `otp`, `card_number`, `cardnumber`, `card_no`,
  `card_num`, `cc_number`, `credit_card`, `creditcard`, `card_expiry`, `security_code`, `card_code`, `sms_code`,
  `verification_code`, `personal_number`, `personal_no`, `personal_id`, `national_id`, `passport_number`,
  `passport_no`, `pin_code`, `pin_number`, `pin_block`, `pin_hash`, `cardholder` and `card_holder`;
- is, as a whole, one of the names too ambiguous to match as a word, with or without its underscores and with an
  optional number: `username`, `login`, `pwd`, `api_key`, `private_key`, `public_key`, `key`, `card`, `bin`, `expiry`,
  `expiry_date`, `exp_date`, `exp_month`, `exp_year`, `id_number`, `tax_id`, `phone_number`, `mobile`, `recipient`,
  `account_number`, `bank_account`, `birth_date`, `date_of_birth`, `session_id`, `cookie`, `hash`, `checksum` and
  `sign`. So `key` and `card` are masked, and `key_id` and `card_brand` are not;
- ends in `token` or `pin`: `access_token`, `remember_token`, `new_pin`, but not `token_type` or `pin_until`;
- holds a secret word written without separators: `csrfmiddlewaretoken`, `userpasswordhash`, `mysecretvalue`, but not
  `passwordless` or `secretary`.

A masked map or list is replaced whole: under `card`, the number, the expiry and the brand all go.

The lists live in [`redact/redact.go`](../redact/redact.go). They are the Laravel package's; a change to them belongs
there first.

## Adding your own names

Each log type takes rules where you install it. `Block` adds words, matched as a whole word in any position, also
plural or numbered, like the built-in ones. `Allow` names fields that are never masked:

```go
activity.Install(activity.Configure(func(cfg *activity.Config) {
	cfg.Redaction.Block = []string{"internal_note"}
	cfg.Redaction.Allow = []string{"contact_email"} // stored in clear text
}))
```

```go
httplog.Install(httplog.Configure(func(cfg *httplog.Config) {
	cfg.Redaction.Headers.Block = []string{"X-Tenant"}
	cfg.Redaction.Body.Block = []string{"internal_note"}
}))
```

Names in both lists are matched in lower snake case too, so `internalNote` blocks `internal_note`. An `Allow` entry
must name the whole field: `contact_email` stores `contactEmail` in clear text, and still masks `billing_email`.

An HTTP log has two sets of rules, one for headers and one for bodies. A name allowed in a body is still masked as a
header, and the other way round.

Every `Allow` entry stores a value that the built-in rules would hide. Treat it like a password written in clear text.

## Error messages

An error message is free text, so it can't be masked by name. `Message` removes the parts that are shaped like a
credential, and leaves ordinary prose:

- the credentials, query and fragment of each URL, absolute or relative: `https://user:pass@api.example.com/v1?token=abc`
  becomes `https://api.example.com/v1?[REDACTED]`;
- the value after `Authorization:` or `Proxy-Authorization:`, and a `Bearer` token anywhere;
- the value of an assignment such as `password=hunter2`, `api_key: 'sk_123'` or `token = "abc"`, for the names
  `password`, `passwd`, `passphrase`, `passcode`, `secret`, `api_key`, `token`, `access_token`, `refresh_token`,
  `credential`, `cookie`, `signature` and `hmac`;
- the value of a JSON pair with one of those names, or `pan`, `cvv`, `cvc`, `card_number`, `card_holder` or `iban`.

The result is cut to 2048 bytes, without splitting a character. A secret written into prose without a name, such as
`login failed for ana@example.com`, is kept.

## Headers

A header is masked by its name, with rules of its own, matched in lower snake case as field names are. A header name
is masked when it:

- holds a header word as a whole word, also plural or numbered: `authorization`, `auth`, `authentication`, `cookie`,
  `session`, `signature`, `hmac`, `secret`, `password`, `passcode`, `credential` or `apikey`. So `Authorization`,
  `Set-Cookie`, `X-Auth-Token` and `X-Hub-Signature-256` are masked;
- ends in `key` or `auth`: `X-Api-Key`, `Idempotency-Key`, `OAuth`, but not `X-Monkey`, `Turkey` or `Hockey`;
- holds a secret word written without separators, as a field name does: `X-CSRFToken`, `X-Secretkey`;
- is `Sign` or `X-Sign`.

The field names that hold personal data, such as `email` or `phone`, are not header words: a header named
`X-Customer-Email` is kept. Block such a name in `Redaction.Headers` if your provider sends one. `WWW-Authenticate` and
`Proxy-Authenticate`, which hold no secret, are kept.

Go rewrites header names into its canonical form: `X-SessionId` arrives as `X-Sessionid`, which hides where the word
`session` starts. So a header is also masked when one of the header words appears anywhere in its name, written
without separators. This masks a few more names than the Laravel package does, never fewer.

The values of headers that are kept are stored as they are, except:

- `Location`, `Content-Location`, `Referer` and `Referrer`, whose URL loses its query, fragment and credentials;
- `Link` and `Refresh`, which are cleaned as [error messages](#error-messages) are.

A kept header is stored as the list of its values; a masked one as `[REDACTED]` in place of the list.

## Bodies

A body is decoded so its fields can be masked by name. What is stored follows from what it is:

1. **Empty, binary, or too large.** A body that is empty, holds a NUL byte, is not valid UTF-8, or is larger than
   `BODY_CAPTURE_MAX_BYTES` is not stored, decoded or hashed. Only the headers are.
2. **JSON.** A body that is a JSON object or list is decoded, whatever its content type says. Numbers keep the digits
   they were sent with.
3. **A form.** A body sent as `application/x-www-form-urlencoded` is decoded as PHP's `parse_str` decodes it,
   malformed names included, so `card[number]=4111` nests and the whole `card` is masked. A form of more than 1000
   pairs, or nested deeper than 64 levels, is not decoded, as PHP would not decode it.
4. **Anything else**, such as XML, text, or a JSON string or number, can't be masked by field name. Only a keyed hash
   of it is stored, unless `UNDECODABLE_BODY_MODE=preview` stores it as it is.

A decoded body is masked and encoded as JSON again. From that masked text the log stores:

| Field | Holds |
| --- | --- |
| `body` | the masked body, when its text is at most `BODY_MAX_BYTES` long |
| `body_preview` | the first `BODY_PREVIEW_BYTES` of the text, without splitting a character |
| `body_hash` | `sha256:` and the hash of the text |
| `body_truncated` | whether the text was longer than `BODY_MAX_BYTES`; then `body` is left out |

The preview and the hash are made from the masked text, so neither holds a masked value. A body stored with
`UNDECODABLE_BODY_MODE=preview` gets a preview, a `sha256` hash and `body_truncated` of its own text, unmasked, and no
`body`, because it isn't JSON.

The hash of a body that is not stored is `hmac-sha256:`, keyed with a key derived from `APP_KEY` as in the Laravel
package, so equal bodies can be matched without storing either. Without `APP_KEY` there is no hash, because an
unkeyed hash of a short secret, such as a PIN, can be guessed by trying every value.

A `multipart/form-data` request body, such as an upload, is never read or stored.

## What redaction can't catch

Redaction works by field name, so it stores as they are:

- a secret inside free text, such as a note that holds a card number;
- a secret under a name that does not look sensitive, such as `reference` or `data`;
- personal data the lists don't name, such as an address or a name.

Add such names with `Block`, keep the values out of `Metadata`, or leave the field out of the record. Every `preview`
mode and every `Allow` entry stores what redaction would hide.

## Using the package directly

The package works without an application, for example to mask the fields of a log type of your own:

```go
r := redact.New(redact.Rules{})

stored := r.Fields(map[string]any{
	"status":        "paid",
	"customerEmail": "ana@example.com",
	"card":          map[string]any{"number": "4111111111111111", "brand": "visa"},
	"items":         []any{map[string]any{"sku": "A-1", "access_token": "t0k3n"}},
})
// {"card":"[REDACTED]","customerEmail":"[REDACTED]","items":[{"access_token":"[REDACTED]","sku":"A-1"}],"status":"paid"}
```

`Fields` walks `map[string]any` and `[]any` only. Values of other types, such as a struct, are kept as they are, so
encode a struct to JSON and decode it into a map first.

| Function | Does |
| --- | --- |
| `redact.New(rules).Sensitive(name)` | Reports whether a value under `name` is masked. |
| `redact.New(rules).Fields(fields)` | Returns a copy of `fields` with sensitive values masked. |
| `redact.New(rules).Message(text)` | Cleans an [error message](#error-messages). |
| `redact.URL(raw)` | Returns a URL without its query, fragment and credentials. |
| `redact.NewHTTP(rules).Headers(headers)` | Returns the headers for storing. |
| `redact.NewHTTP(rules).Payload(headers, body, options)` | Returns what is stored of a message: headers, body, preview, hash. |

The examples in [`redact/example_test.go`](../redact/example_test.go) run with the tests and check their output.

## Agreement with the Laravel package

The tests compare this package's answers with the Laravel package's on 382 field names under four rule sets, 29 error
messages, 432 header names under three rule sets, 8 header values, 7 URLs and 37 bodies.
[`redact/testdata/golden.php`](../redact/testdata/golden.php) writes those answers by running the Laravel package's
own redactor; [CONTRIBUTING.md](../CONTRIBUTING.md#the-laravel-packages-answers) says how to run it.

A wider comparison, of 246,000 names and 57,000 messages, found the two agree except where Go's letter-case rules are
broader than PHP's, as for `PİN` and `paſſword`. There this package masks more.

The two also differ where Go keeps less of a body than PHP does, as [the HTTP log guide](http-logs.md#beside-the-laravel-package)
lists: the order of JSON keys, and the digits of numbers.
