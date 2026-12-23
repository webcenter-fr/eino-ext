# Toolkit redact

Generic, best-effort secret redaction shared by tool components.

```go
import "github.com/webcenter-fr/eino-ext/libs/toolkit/redact"

out := redact.Map(resourceProfile)                    // key-based JSON redaction
safe := redact.Literals(errBody, []string{token})     // remove configured values
text := redact.Text("jdbc:mysql://u:p@db/app?password=x")
```

## API

- `Placeholder` — the `<redacted>` replacement string.
- `IsSensitiveKey(key)` — reports whether a key names a secret. Matching is
  case-insensitive and ignores separators (`api_key`, `api-key` and
  `X-Api-Key` all match `apikey`).
- `JSON(v)` — deep-copies a decoded JSON value, replacing the entire value of
  every sensitive key.
- `Map(v)` — typed wrapper for `map[string]any`; returns `nil` for `nil`.
- `Literals(s, secrets)` — replaces every non-empty configured secret, longest
  first, so a shorter secret cannot partially rewrite a longer one.
- `Text(s)` — removes URL userinfo and redacts values after common credential
  key names (`password`, `token`, `secret`, `accessKey`, `authorization`, ...)
  in query, JDBC and semicolon-delimited text, plus `Bearer`/`Basic` values.

## Recognized keys

Exact normalized keys: `auth`, `pass`, `pwd`.

Substrings after removing case and separators: `password`, `secret`, `token`,
`privatekey`, `apikey`, `accesskey`, `httpheader`, `credential`,
`authorization`, `bearer`.

Benign keys such as `authMode`, `oauthPassThru`, `timeField`, `database` and
`region` are preserved.

## Limitations

- `Text` is heuristic. Free-form content can carry secrets under names or
  formats no generic pattern recognizes (for example a plan literal or an
  unusual vendor query parameter). Prefer not returning free-form remote text
  at all, and cap what you do return.
- `JSON` only understands `map[string]any`, `[]any` and scalars. Typed structs
  must be marshaled first.
- Redaction over-redacts by design. A `<redacted>` placeholder is always
  preferable to leaking a credential.

## Credential literals

```go
secrets := redact.CredentialLiterals(username, password, bearerToken)
body = redact.Literals(body, secrets)     // longest literal first
```

`CredentialLiterals` derives every surface form an error body, a redirect URL or
a log line can leak: the raw values, `Bearer <token>`, `base64(user:password)`
and `Basic <base64>`. `Literals` replaces them with `Placeholder` starting with
the longest match, so a secret that contains another secret is never partially
left behind.

Use it on **untrusted text before truncation** — a proxy or a malicious endpoint
can echo the credentials it received, and truncating first would emit a
partially redacted secret. See `components/tool/grafana` and
`components/model/copilot` for the reference call sites.
