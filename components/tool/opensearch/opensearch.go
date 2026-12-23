package opensearch

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"emperror.dev/errors"
	opensearchv4 "github.com/disaster37/opensearch/v4"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

// NewClient creates a new OpenSearch v4 client from the shared connection
// configuration used across every eino-ext OpenSearch-backed component.
func NewClient(ctx context.Context, cfg *osclient.Config) (opensearchv4.Client, error) {
	if cfg == nil || len(cfg.URLs) == 0 {
		return nil, errors.New("at least one OpenSearch URL is required")
	}
	return osclient.New(ctx, *cfg, 0)
}

// withDefaultTimeout bounds ctx with defaultOpensearchTimeout unless the caller
// already set a deadline. The returned cancel function must always be called.
func withDefaultTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultOpensearchTimeout)
}

// marshalPrettyJSON renders v as indented JSON for an LLM-facing tool output.
func marshalPrettyJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", errors.Wrap(err, "failed to marshal output to JSON")
	}
	return string(b), nil
}

// marshalCompactJSON renders v as single-line JSON, used by the one-record-
// per-line streaming outputs.
func marshalCompactJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", errors.Wrap(err, "failed to marshal output to JSON")
	}
	return string(b), nil
}

// noResultMessage is returned by the tools when a query matched nothing.
const noResultMessage = "No result found"

// truncateError caps an upstream error message so it stays readable in a tool error.
func truncateError(message string) string {
	const maxLength = 300
	if len(message) <= maxLength {
		return message
	}
	truncated := message[:maxLength]
	// Back off to the last complete rune so the message stays valid UTF-8.
	for len(truncated) > 0 && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + "..."
}
