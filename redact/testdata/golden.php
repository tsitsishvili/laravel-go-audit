<?php
// Writes the answers of the Laravel package's own redactor, for the Go port to match.
// Usage, with PHP 8.4 or newer, from the root of this repository:
//
//	php redact/testdata/golden.php redact/testdata [path to the elastic-audit checkout]
//
// The three classes are required directly: they need nothing else, and this
// spares installing the package's Composer dependencies.
$root = $argv[2] ?? dirname(__DIR__, 3).'/elastic-audit';
$src  = "$root/src";
require "$src/DataTransferObjects/RedactionRules.php";
require "$src/DataTransferObjects/RedactedHttpPayload.php";
require "$src/Services/Redactors/SensitiveDataRedactor.php";

use Tsitsishvili\ElasticAudit\DataTransferObjects\RedactionRules;
use Tsitsishvili\ElasticAudit\Services\Redactors\SensitiveDataRedactor;

$out  = $argv[1];
$test = file_get_contents("$root/tests/Unit/SensitiveDataRedactorTest.php");
preg_match_all("/'([A-Za-z][A-Za-z0-9_.\\- \\[\\]]{0,47})'/", $test, $found);
$extra = ['passwordless', 'secretary', 'secretKey', 'userPasswordHash', 'token_type', 'pin_until', 'DBPassword',
    'X-CSRFToken', 'cvv2', 'phone1', 'tokens', 'apiKeys', 'monkey', 'key_id', 'card_brand', 'hash_algorithm',
    'company_name', 'phonetic', 'japan', 'name', 'id', 'status', 'amount', 'created_at', 'Email', 'E-Mail',
    'customer.email', 'billing address', 'otp_code', 'newPin', 'pinType', 'sessionId', 'Cookie', 'sign', 'signature',
    'signed_at', 'design', 'authorization_code', 'authorized', 'credentials', 'secrets', 'passcodes2', 'TOKEN',
    'accessTOKEN', 'mobileNo', 'IBAN', 'ibanNumber', 'pan', 'panel', 'company_pan', 'expiry', 'exp', 'login',
    'last_login', 'username', 'user', 'recipient', 'recipients', 'bin', 'binary', 'key', 'keys', 'publicKey',
    'private-key', 'api.key', 'tax_id', 'taxId', 'birthDate', 'date_of_birth', 'dob', 'hmac', 'hmacSha256',
    'checksum', 'hash', 'password_hash', 'hashed_password', 'remember_token', 'two_factor_secret',
    'two_factor_recovery_codes', 'stripe_id', 'card_last_four', 'pm_type', 'note', 'notes', 'description',
    'internal_note', 'tenantCode', 'tenant_code', 'reference', 'remark', 'old', 'new', 'action', 'title', 'price',
    'customerEmailAddress', 'emails', 'emailed_at', 'phoneNumber2', 'pin', 'pins', 'spin', 'pinned', 'token2',
    'csrfmiddlewaretoken', 'tokenizer', 'secretariat', 'mysecretvalue', 'passwordlessLogin', 'HMACKey', 'APIKey',
    'apiKey', 'api_keys', 'turkey', 'donkey', 'cardNumber', 'card', 'cards', 'card1', 'exp_month', 'accountNumber',
    'bankAccount', 'session_id', 'sessionID', 'user_name', 'userName', 'Mobile', 'telephone', 'msisdn',
    // A vertical tab is white space to PHP's \\s.
    "email\v", "a\vpan", "api\vkey"];
$keys = array_values(array_unique(array_merge($found[1], $extra)));
sort($keys);

$sets = [
    'default' => [[], []],
    'allow'   => [['email', 'accessToken', 'session-id', 'refresh_token', 'card'], []],
    'block'   => [[], ['internal_note', 'tenantCode', 'reference']],
    'both'    => [['password', 'tenant_code'], ['password', 'tenant_code', 'remark']],
];
$answers = [];
foreach ($sets as $name => [$allow, $block]) {
    $redactor  = new SensitiveDataRedactor(body: new RedactionRules(allow: $allow, block: $block));
    $sensitive = [];
    foreach ($keys as $key) {
        $sensitive[$key] = $redactor->redactBody([$key => 'x'])[$key] === '[REDACTED]';
    }
    $answers[] = ['name' => $name, 'allow' => $allow, 'block' => $block, 'sensitive' => $sensitive];
}
file_put_contents("$out/keys.json", json_encode($answers, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES)."\n");

$messages = [
    '',
    'Connection failed',
    'Request to https://api.example.com/v1/pay?token=abc123&x=1 failed',
    'cURL error 28: https://user:pass@api.example.com/path timed out.',
    'See https://example.com/docs#section, then retry',
    'GET /orders?status=paid returned 500',
    'Retry? Maybe later.',
    'What? No. status?code=5',
    'Authorization: Bearer abc.def.ghi rejected',
    'proxy-authorization=Basic dXNlcjpwYXNz failed',
    'invalid password=hunter2, try again',
    "api_key: 'sk_live_123' is invalid",
    'token=abc; secret = "s3cr3t"; ok',
    'Provider said {"error":"bad","password":"hunter2","cvv":123,"token":null,"amount":5}',
    'Bearer eyJhbGciOi.payload.sig expired',
    'access-token=xyz refresh_token: abc credential=foo cookie=sid signature=ab12 hmac=ff',
    '//cdn.example.com/a.js?v=1 blocked',
    'ftp://anon:secret@files.example.com/x',
    'Error (https://x.test/a?b=c).',
    'password is wrong',
    'PASSWORD=Abc SECRET: zzz',
    '{"card_number":"4111 1111 1111 1111","card-holder":"A B","iban":"GE00","pan": 4111}',
    'two urls http://a.test/x?y=1 and https://u:p@b.test/#frag end',
    'apikey=1 api-key=2 accessToken=3 passcode: 4444',
    "password\v=\vnull.",
    "{\"password\":\v123}",
    "https://user:pa\vss@host.test/x",
    str_repeat('ქართული ', 300).' password=abc',
    str_repeat('a', 2047).'ქ',
];
$sanitizer = new SensitiveDataRedactor;
$pairs     = [];
foreach ($messages as $message) {
    $pairs[] = ['in' => $message, 'out' => $sanitizer->sanitizeErrorMessage($message)];
}
file_put_contents("$out/messages.json", json_encode($pairs, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)."\n");
// Header names, under three rule sets.
$headerNames = array_values(array_unique(array_merge($keys, [
    'Authorization', 'authorization', 'Proxy-Authorization', 'Cookie', 'Set-Cookie', 'X-Api-Key', 'X-API-KEY',
    'Api-Key', 'apikey', 'X-Auth-Token', 'X-CSRF-Token', 'X-XSRF-TOKEN', 'X-Signature', 'X-Hub-Signature-256',
    'Stripe-Signature', 'X-Amz-Security-Token', 'X-Secret', 'Content-Type', 'Content-Length', 'Accept', 'User-Agent',
    'X-Request-Id', 'X-Monkey', 'Idempotency-Key', 'X-Idempotency-Key', 'X-Session-Id', 'Session', 'php-auth-user',
    'php-auth-pw', 'php-auth-digest', 'Authentication', 'WWW-Authenticate', 'X-Password', 'X-Passwordless', 'Sign',
    'X-Sign', 'X-Signed', 'Signature', 'Key', 'X-Key', 'Turkey', 'X-Don-Key', 'Hockey', 'Jockey', 'X-Monkey-Key',
    'Location', 'Referer', 'Link', 'Refresh', 'X-Forwarded-For', 'Host', 'traceparent', 'X-Tenant',
    'X-Shopify-Hmac-Sha256', 'X-Token', 'Token', 'X-Tokens', 'X-Access-Token-Type', 'Auth', 'X-Auth', 'OAuth',
    'X-OAuth-Scopes', 'Authorizations', 'X-Credential', 'X-Credentials', 'x-secretkey', 'keys', 'X-Keys2', 'X-Auths3',
    'internalHeader', 'X-Monkeys', 'X-Hockeys2', 'Donkey', 'X-Apikeys', 'X-Sign2', 'X-Session', 'Sessions',
])));
sort($headerNames);
$headerSets = [];
foreach (['default' => [[], []], 'allow' => [['X-Api-Key', 'session', 'x_sign'], []], 'block' => [[], ['X-Tenant', 'internalHeader']]] as $name => [$allow, $block]) {
    $redactor  = new SensitiveDataRedactor(headers: new RedactionRules(allow: $allow, block: $block));
    $sensitive = [];
    foreach ($headerNames as $header) {
        $sensitive[$header] = $redactor->redactHeaders([$header => 'v'])[$header] === '[REDACTED]';
    }
    $headerSets[] = ['name' => $name, 'allow' => $allow, 'block' => $block, 'sensitive' => $sensitive];
}

// Header values and URLs.
$values = [];
foreach ([
    ['Location', 'https://u:p@x.test/a?b=c#d'], ['Referer', 'https://x.test/path?token=1'],
    ['Content-Location', '/items/5?secret=1'], ['Referrer', 'http://x.test/#frag'],
    ['Link', '<https://api.test/items?page=2&token=abc>; rel="next"'], ['Refresh', '5; url=https://x.test/a?b=1'],
    ['X-Plain', 'https://x.test/a?b=1'], ['Location', 'not a url'],
] as [$header, $value]) {
    $values[] = ['header' => $header, 'in' => $value, 'out' => $sanitizer->redactHeaders([$header => $value])[$header]];
}
$urls = [];
foreach (['https://u:p@x.test/a?b=c#d', 'http://x.test', '//cdn.test/x?y', '/relative?q=1', 'x.test/a#b', 'ftp://anon@h/f', ''] as $url) {
    $urls[] = ['in' => $url, 'out' => $sanitizer->sanitizeUrl($url)];
}
file_put_contents("$out/headers.json", json_encode(['names' => $headerSets, 'values' => $values, 'urls' => $urls], JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES)."\n");

// Payloads. "exact" marks a case whose preview and hash must match byte for
// byte: its keys are already sorted and it holds no number PHP rewrites.
$json = ['Content-Type' => 'application/json'];
$form = ['Content-Type' => 'application/x-www-form-urlencoded; charset=UTF-8'];
$cases = [
    ['name' => 'json object', 'headers' => $json, 'exact' => true,
        'body' => '{"amount":5,"card":{"cvv":"123","number":"4111"},"customer":{"email":"a@b.c","name":"Ada"},"note":"ok","password":"x"}'],
    ['name' => 'json unicode and slashes', 'headers' => $json, 'exact' => true, 'body' => '{"path":"a/b","text":"ქართული <b>&</b>"}'],
    ['name' => 'json list', 'headers' => $json, 'exact' => true, 'body' => '[{"password":"x"},{"ok":1}]'],
    ['name' => 'json unsorted keys', 'headers' => $json, 'body' => '{"zeta":1,"alpha":{"token":"t","b":2}}'],
    ['name' => 'json string', 'headers' => $json, 'body' => '"just a string"'],
    ['name' => 'json number', 'headers' => $json, 'body' => '123'],
    ['name' => 'json null', 'headers' => $json, 'body' => 'null'],
    ['name' => 'json with trailing text', 'headers' => $json, 'body' => '{"a":1} trailing'],
    ['name' => 'json without a content type', 'headers' => [], 'exact' => true, 'body' => '{"token":"t"}'],
    ['name' => 'form with brackets', 'headers' => $form,
        'body' => 'email=a%40b.c&name=Ada+L&card[number]=4111&card[cvv]=123&tags[]=a&tags[]=b&plain=1&meta[owner][email]=x%40y.z&meta[owner][id]=7'],
    ['name' => 'form repeated and encoded', 'headers' => $form, 'body' => 'a=1&a=2&q=a+b%20c&empty=&user.name=x&&'],
    ['name' => 'form scalar then array', 'headers' => $form, 'body' => 'a=1&a[b]=2&c[d]=3&c=4'],
    ['name' => 'form indexed', 'headers' => $form, 'body' => 'items[0][sku]=A&items[0][token]=t&items[1][sku]=B'],
    ['name' => 'form pair without equals', 'headers' => $form, 'body' => 'flag&a=1'],
    // Keys as parse_str reads them, including malformed ones.
    ['name' => 'form unclosed after a closed bracket', 'headers' => $form, 'body' => 'card[0][05=X&pin[05][-1][1e3=Y&ok=1'],
    ['name' => 'form unclosed at the first level', 'headers' => $form, 'body' => 'a[email[=X&b[c+d.e=Y&f.g+h=Z&i[j[k=W'],
    ['name' => 'form nul in a key', 'headers' => $form, 'body' => 'mobile%00=X&a%00b[c]=Y&ok=1'],
    ['name' => 'form stray percent', 'headers' => $form, 'body' => 'note=50%&email=a%zz&q=%4&ok=%41'],
    ['name' => 'form keys starting with a bracket', 'headers' => $form, 'body' => '[x]=1&[]=2&a=3'],
    ['name' => 'form spaced and odd brackets', 'headers' => $form, 'body' => 'a[+]=1&a[+]=2&b[+x]=3&c[b[d]=4&e[f]g[h]=5&+email=6&i[j]]=7&k[]+[l]=8'],
    ['name' => 'form numeric keys', 'headers' => $form, 'body' => 'a[05]=x&a[]=y&a[-3]=z&a[]=w&b[2]=p&b[]=q&c[]=r&c[1]=s&c[0]=t'],
    ['name' => 'form largest index', 'headers' => $form, 'body' => 'a[9223372036854775807]=x&a[]=y&b[9223372036854775807]=1&b[][c]=2&c[9223372036854775808]=z&c[]=w'],
    ['name' => 'form collisions', 'headers' => $form, 'body' => 'a[b]=1&a=2&a[c]=3&d=1&d[]=2&d[]=3&e[f][g]=1&e[f]=2'],
    ['name' => 'form odd key', 'headers' => $form, 'body' => 'we ird=1'],
    ['name' => 'xml under form', 'headers' => $form, 'body' => '<a>1</a>'],
    ['name' => 'json under form', 'headers' => $form, 'exact' => true, 'body' => '{"secret":"s","value":1}'],
    ['name' => 'xml hash only', 'headers' => ['Content-Type' => 'application/xml'], 'body' => '<card><number>4111</number></card>'],
    ['name' => 'xml without a key', 'headers' => ['Content-Type' => 'application/xml'], 'body' => '<a/>', 'key' => null],
    ['name' => 'text preview mode', 'headers' => ['Content-Type' => 'text/plain'], 'body' => 'hello ქართული world', 'mode' => 'preview', 'exact' => true],
    ['name' => 'binary', 'headers' => $json, 'body' => "{\"a\":\"\0\"}"],
    ['name' => 'invalid utf-8', 'headers' => $json, 'body' => "{\"a\":\"\xff\"}"],
    ['name' => 'empty', 'headers' => $json, 'body' => ''],
    ['name' => 'over the capture limit', 'headers' => $json, 'body' => '{"a":"'.str_repeat('x', 60).'"}', 'capture' => 50],
    ['name' => 'truncated json', 'headers' => $json, 'exact' => true, 'body' => '{"a":"'.str_repeat('ქ', 30).'","b":"tail"}', 'max' => 40, 'preview' => 20],
    ['name' => 'at the limit', 'headers' => $json, 'exact' => true, 'body' => '{"a":"12345"}', 'max' => 13, 'preview' => 13],
    ['name' => 'one over the limit', 'headers' => $json, 'exact' => true, 'body' => '{"a":"123456"}', 'max' => 13, 'preview' => 5],
    ['name' => 'sensitive headers', 'headers' => ['Authorization' => 'Bearer t', 'Content-Type' => 'application/json'], 'exact' => true, 'body' => '{"a":1}'],
];
$payloads = [];
foreach ($cases as $case) {
    $key      = array_key_exists('key', $case) ? $case['key'] : 'derived-key';
    $redactor = new SensitiveDataRedactor(
        undecodableBodyMode: $case['mode'] ?? 'metadata',
        captureMaxBytes: $case['capture'] ?? 1048576,
        bodyHashKey: $key,
    );
    $max     = $case['max'] ?? 32768;
    $preview = $case['preview'] ?? 4096;
    $result  = $redactor->buildPayload($case['headers'], $case['body'], $max, $preview);
    $payloads[] = [
        'name' => $case['name'], 'headers' => $case['headers'], 'body_b64' => base64_encode($case['body']),
        'max' => $max, 'preview' => $preview, 'capture' => $case['capture'] ?? 1048576,
        'store_undecodable' => ($case['mode'] ?? 'metadata') === 'preview', 'key' => $key ?? '',
        'exact' => $case['exact'] ?? false,
        'out' => ['body' => $result->body, 'has_body' => $result->body !== null, 'preview' => $result->bodyPreview,
            'hash' => $result->bodyHash, 'truncated' => $result->bodyTruncated],
    ];
}
file_put_contents("$out/payloads.json", json_encode($payloads, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)."\n");
echo count($keys).' keys, '.count($pairs).' messages, '.count($headerNames).' headers, '.count($payloads)." payloads\n";
