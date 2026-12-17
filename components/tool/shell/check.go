package shell

import (
	"context"
	"time"

	"emperror.dev/errors"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
)

const checkTimeout = 15 * time.Second

// Check performs a health check against shell configurations.
func Check(ctx context.Context, cfg *Config) checkup.Results {
	return checkWithFactory(ctx, cfg, newBackend)
}

// checkWithFactory is the factory-aware health check used by tests.
func checkWithFactory(ctx context.Context, cfg *Config, factory backendFactory) checkup.Results {
	if cfg == nil {
		return errorResults("no shell config provided")
	}

	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return errorResults(err.Error())
	}

	checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	b, _, err := factory(checkCtx, normalized)
	if err != nil {
		return errorResults(err.Error())
	}

	message, probeErr := b.Check(checkCtx)
	closeErr := b.Close()

	if probeErr != nil {
		if closeErr != nil {
			probeErr = errors.Append(probeErr, closeErr)
		}
		return errorResults(probeErr.Error())
	}
	if closeErr != nil {
		return errorResults(closeErr.Error())
	}

	return checkup.Results{{
		Component: "shell_exec",
		Status:    checkup.StatusOK,
		Message:   message,
	}}
}

// errorResults wraps a probe failure as a single error result.
func errorResults(message string) checkup.Results {
	return checkup.Results{{
		Component: "shell_exec",
		Status:    checkup.StatusError,
		Error:     message,
	}}
}
