package profilesupervisor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/components/tool/shell"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
)

func TestCheck_NilConfig(t *testing.T) {
	results := Check(context.Background(), nil)
	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusError, results[0].Status)
}

func TestCheck_EmptyWorkdir(t *testing.T) {
	cfg := &SupervisorConfig{}
	results := Check(context.Background(), cfg)
	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusError, results[0].Status)
	assert.Contains(t, results[0].Error, "workdir")
}

func TestCheck_NoModel(t *testing.T) {
	cfg := &SupervisorConfig{
		Workdir: "/tmp",
	}
	results := Check(context.Background(), cfg)
	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusError, results[0].Status)
	assert.Contains(t, results[0].Error, "model")
}

// TestCheckWithShell_PinsDagger proves the supervisor health check keeps
// probing Dagger after the shell default backend changed.
func TestCheckWithShell_PinsDagger(t *testing.T) {
	var captured *shell.Config

	results := checkWithShell(context.Background(), &SupervisorConfig{
		Workdir: "/tmp/project",
		Model:   stubModel{},
	}, func(_ context.Context, cfg *shell.Config) checkup.Results {
		captured = cfg
		return checkup.Results{{Component: "shell_exec", Status: checkup.StatusOK, Message: "ok"}}
	})

	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusOK, results[0].Status)
	require.NotNil(t, captured)
	assert.Equal(t, shell.BackendDagger, captured.Backend, "the health check must pin Dagger explicitly")
	assert.Equal(t, "/tmp/project", captured.Workdir)
}
