package sparkhistory

import (
	"unicode/utf8"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/redact"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/strutil"
)

// sanitizePlanText redacts obvious URL/userinfo/query secrets in a plan view,
// then caps it rune-aware and reports the original rune count.
func sanitizePlanText(plan string, maxCharacters int) (text string, originalCharacters int, truncated bool) {
	originalCharacters = utf8.RuneCountInString(plan)
	redacted := redact.Text(plan)
	if maxCharacters <= 0 || originalCharacters <= maxCharacters {
		return redacted, originalCharacters, false
	}
	return strutil.Truncate(redacted, maxCharacters, "\n...(truncated)"), originalCharacters, true
}

// sanitizeProperty redacts a sensitive configuration key or a secret value and
// caps the value. Paths that are not secrets are preserved.
func sanitizeProperty(pair sparkhistoryclient.PropertyPair, maxCharacters int) Property {
	if redact.IsSensitiveKey(pair.Name) {
		return Property{Name: pair.Name, Value: redact.Placeholder}
	}
	return Property{Name: pair.Name, Value: sanitizeText(pair.Value, maxCharacters)}
}

// sanitizeResourceProfile recursively redacts executor and task resource maps.
func sanitizeResourceProfile(profile sparkhistoryclient.ResourceProfileInfo) ResourceProfile {
	return ResourceProfile{
		ID:                profile.ID,
		ExecutorResources: redact.Map(profile.ExecutorResources),
		TaskResources:     redact.Map(profile.TaskResources),
	}
}
