package file

import (
	"context"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

// Check performs a health check against the configured file tools workdir or
// injected workspace store.
func Check(ctx context.Context, cfg *Config) checkup.Results {
	validated, err := newConfig(ctx, cfg)
	if err != nil {
		return checkup.Results{{
			Component: "file",
			Status:    checkup.StatusError,
			Error:     err.Error(),
		}}
	}

	results := workspace.CheckStore(ctx, validated.store)
	for i := range results {
		results[i].Component = "file"
	}
	return results
}
