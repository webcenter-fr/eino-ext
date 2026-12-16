package grafana

import "github.com/webcenter-fr/eino-ext/libs/toolkit/redact"

// redactSensitiveJSON recursively walks v and replaces the values of
// sensitive keys with the shared redaction placeholder. Maps and slices are
// copied; scalars are returned unchanged. See libs/toolkit/redact for the
// shared key vocabulary. Over-redaction is intentional and safe here.
func redactSensitiveJSON(v any) any {
	return redact.JSON(v)
}

// redactedJSONData is a typed convenience wrapper for map[string]any inputs
// (the dataSource.JSONData field). Returns nil for a nil input so the output
// struct's omitempty drops it.
func redactedJSONData(m map[string]any) map[string]any {
	return redact.Map(m)
}
