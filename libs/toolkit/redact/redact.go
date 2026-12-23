// Package redact provides generic, best-effort secret redaction for structured
// JSON payloads and free-form text.
//
// Key-based redaction (IsSensitiveKey, JSON, Map) is authoritative for known
// secret-bearing keys: the whole value is replaced, whatever its type. Text
// redaction (Text) is a best-effort scrub for URL userinfo and common
// password/token/secret key-value patterns found in JDBC URLs, query strings
// and semicolon-delimited properties. Literals removes configured secret values
// wherever they appear verbatim.
//
// Over-redaction is intentional: a "<redacted>" placeholder is always
// preferable to leaking a credential. Callers remain responsible for capping
// output sizes and for not returning unbounded remote payloads.
package redact

import (
	"encoding/base64"
	"regexp"
	"sort"
	"strings"
)

// Placeholder replaces every redacted value.
const Placeholder = "<redacted>"

// sensitiveKeyFragments are matched against a key normalized to lowercase
// alphanumerics only (case and separators removed). They cover password,
// basicAuthPassword, secret/clientSecret/secretAccessKey, token variants,
// privateKey, apiKey/api_key/api-key/X-Api-Key, accessKey/accessKeyId,
// httpHeaderValue/customHttpHeaders, credential, authorization and bearer.
// Benign keys such as timeField, database, region, maxLines, timeInterval,
// authMode and oauthPassThru match none of them and are preserved.
var sensitiveKeyFragments = []string{
	"password", "secret", "token", "privatekey", "apikey",
	"accesskey", "httpheader", "credential", "authorization", "bearer",
}

// sensitiveKeyExact are exact normalized key names treated as secret. Kept
// small and precise to avoid over-redaction: only the standalone "auth" key
// matches, not "authMode".
var sensitiveKeyExact = map[string]bool{
	"auth": true,
	"pass": true,
	"pwd":  true,
}

// normalizeKey lowercases key and drops every character that is not a letter
// or digit, so api_key, api-key and X-Api-Key normalize to the same fragment.
func normalizeKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		}
	}
	return b.String()
}

// IsSensitiveKey reports whether a JSON key names a secret. Matching is
// case-insensitive and ignores separators.
func IsSensitiveKey(key string) bool {
	normalized := normalizeKey(key)
	if normalized == "" {
		return false
	}
	if sensitiveKeyExact[normalized] {
		return true
	}
	for _, fragment := range sensitiveKeyFragments {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}

// JSON returns a deep copy of v with the values of sensitive keys replaced by
// Placeholder. Maps and slices are copied; scalars are returned unchanged. A
// nil map yields an empty non-nil map; use Map to preserve nilness.
func JSON(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			if IsSensitiveKey(key) {
				out[key] = Placeholder
				continue
			}
			out[key] = JSON(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = JSON(item)
		}
		return out
	default:
		return v
	}
}

// Map is a typed convenience wrapper around JSON for map[string]any inputs. It
// returns nil for a nil input so callers can keep omitempty behavior.
func Map(v map[string]any) map[string]any {
	if v == nil {
		return nil
	}
	redacted, _ := JSON(v).(map[string]any)
	return redacted
}

// CredentialLiterals returns every literal form of the given credentials that
// must be scrubbed from free-form text: the raw bearer token, "Bearer <token>",
// the raw password, the raw username, and — when username or password is set —
// the base64("user:pass") form and the "Basic <encoded>" header form.
//
// The result is intended to be passed to Literals before truncating an error
// body: it covers the forms in which a server or proxy that echoes request
// headers would render them (CWE-532 / CWE-200).
func CredentialLiterals(username, password, bearerToken string) []string {
	secrets := make([]string, 0, 6)
	if bearerToken != "" {
		secrets = append(secrets, bearerToken, "Bearer "+bearerToken)
	}
	if password != "" {
		secrets = append(secrets, password)
	}
	if username != "" {
		secrets = append(secrets, username)
	}
	if username != "" || password != "" {
		encoded := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		secrets = append(secrets, encoded, "Basic "+encoded)
	}
	return secrets
}

// Literals replaces every non-empty secret in s with Placeholder. Secrets are
// deduplicated and applied longest first so a shorter secret cannot partially
// replace a longer one, which keeps the output deterministic.
func Literals(s string, secrets []string) string {
	if s == "" || len(secrets) == 0 {
		return s
	}

	unique := make(map[string]struct{}, len(secrets))
	ordered := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if strings.TrimSpace(secret) == "" {
			continue
		}
		if _, ok := unique[secret]; ok {
			continue
		}
		unique[secret] = struct{}{}
		ordered = append(ordered, secret)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if len(ordered[i]) != len(ordered[j]) {
			return len(ordered[i]) > len(ordered[j])
		}
		return ordered[i] < ordered[j]
	})

	for _, secret := range ordered {
		s = strings.ReplaceAll(s, secret, Placeholder)
	}
	return s
}

var (
	// urlUserInfo matches the userinfo part of a URL: scheme://user:pass@host.
	urlUserInfo = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://)([^/@\s]+)@`)
	// sensitivePair matches key=value, key: value, and JDBC/query/semicolon
	// separated forms for common credential key names.
	sensitivePair = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret[._-]?key|access[._-]?key|private[._-]?key|api[._-]?key|secret|token|credential|credentials|authorization|bearer)(\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s;&,}"']+)`)
	// authScheme matches HTTP credential schemes followed by their token value.
	authScheme = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)([a-z0-9._~+/=\-]+)`)
)

// Text removes URL userinfo and redacts values of common credential keys in
// free-form text. It does not redact arbitrary values: it is a complement to
// key-based redaction, not a replacement for it.
func Text(s string) string {
	if s == "" {
		return s
	}
	s = urlUserInfo.ReplaceAllString(s, "${1}"+Placeholder+"@")
	s = authScheme.ReplaceAllString(s, Placeholder)
	s = sensitivePair.ReplaceAllString(s, "${1}${2}"+Placeholder)
	return s
}
