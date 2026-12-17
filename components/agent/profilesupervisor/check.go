package profilesupervisor

import (
	"context"

	"github.com/webcenter-fr/eino-ext/components/tool/shell"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
)

// Check performs a health check against the profile supervisor configuration.
//
// The supervisor builds Dagger-backed per-profile tools, so its health check
// pins shell.BackendDagger instead of following the shell default backend.
func Check(ctx context.Context, cfg *SupervisorConfig) checkup.Results {
	return checkWithShell(ctx, cfg, shell.Check)
}

// checkWithShell is the checker-aware variant used by tests.
func checkWithShell(
	ctx context.Context,
	cfg *SupervisorConfig,
	checkShell func(context.Context, *shell.Config) checkup.Results,
) checkup.Results {
	if cfg == nil {
		return checkup.Results{{
			Component: "profile_supervisor",
			Status:    checkup.StatusError,
			Error:     "no supervisor config provided",
		}}
	}

	if cfg.Workdir == "" {
		return checkup.Results{{
			Component: "profile_supervisor",
			Status:    checkup.StatusError,
			Error:     "workdir is required",
		}}
	}

	if cfg.Model == nil {
		return checkup.Results{{
			Component: "profile_supervisor",
			Status:    checkup.StatusError,
			Error:     "model is required",
		}}
	}

	shellCfg := &shell.Config{
		Backend:       shell.BackendDagger,
		Workdir:       cfg.Workdir,
		NetworkPolicy: cfg.NetworkPolicy,
	}

	return checkShell(ctx, shellCfg)
}
