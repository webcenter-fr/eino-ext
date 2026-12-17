package shell

import (
	"context"
	"testing"

	"emperror.dev/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
)

func TestCheck_NilConfig(t *testing.T) {
	results := Check(context.Background(), nil)
	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusError, results[0].Status)
	assert.Contains(t, results[0].Error, "no shell config")
}

func TestCheck_EmptyWorkdir(t *testing.T) {
	cfg := &Config{Backend: BackendDagger}
	results := Check(context.Background(), cfg)
	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusError, results[0].Status)
	assert.Contains(t, results[0].Error, "workdir")
}

func TestCheckWithFactory(t *testing.T) {
	workdir := t.TempDir()

	t.Run("healthy backend", func(t *testing.T) {
		backend := &fakeBackend{checkMsg: "probe ok"}
		factory, _, _ := newFakeFactory(backend)

		results := checkWithFactory(context.Background(), &Config{Backend: BackendDagger, Workdir: workdir}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusOK, results[0].Status)
		assert.Contains(t, results[0].Message, "probe ok")
		assert.Equal(t, 1, backend.closes, "Check must always close the backend")
	})

	t.Run("probe error", func(t *testing.T) {
		backend := &fakeBackend{checkErr: assert.AnError}
		factory, _, _ := newFakeFactory(backend)

		results := checkWithFactory(context.Background(), &Config{Backend: BackendDagger, Workdir: workdir}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusError, results[0].Status)
		assert.Contains(t, results[0].Error, assert.AnError.Error())
		assert.Equal(t, 1, backend.closes)
	})

	t.Run("close error", func(t *testing.T) {
		backend := &fakeBackend{checkMsg: "probe ok", closeErr: assert.AnError}
		factory, _, _ := newFakeFactory(backend)

		results := checkWithFactory(context.Background(), &Config{Backend: BackendDagger, Workdir: workdir}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusError, results[0].Status)
		assert.Contains(t, results[0].Error, assert.AnError.Error())
	})

	t.Run("probe and close error are combined", func(t *testing.T) {
		backend := &fakeBackend{checkErr: errors.New("probe failed"), closeErr: errors.New("close failed")}
		factory, _, _ := newFakeFactory(backend)

		results := checkWithFactory(context.Background(), &Config{Backend: BackendDagger, Workdir: workdir}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusError, results[0].Status)
		assert.Contains(t, results[0].Error, "probe failed")
		assert.Contains(t, results[0].Error, "close failed")
	})

	t.Run("factory error", func(t *testing.T) {
		factory := func(context.Context, *Config) (backend, *sessionManager, error) {
			return nil, nil, assert.AnError
		}

		results := checkWithFactory(context.Background(), &Config{Backend: BackendDagger, Workdir: workdir}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusError, results[0].Status)
	})

	t.Run("invalid config skips the factory", func(t *testing.T) {
		factory, _, calls := newFakeFactory(&fakeBackend{})

		results := checkWithFactory(context.Background(), &Config{}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusError, results[0].Status)
		assert.Zero(t, calls())
	})
}

func TestCheck_DefaultBackendRequiresKubernetesTarget(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("POD_NAME", "")
	t.Setenv("HOSTNAME", "")

	results := Check(context.Background(), &Config{})
	require.Len(t, results, 1)
	assert.Equal(t, checkup.StatusError, results[0].Status)
	assert.Contains(t, results[0].Error, "POD_NAMESPACE")
	assert.Contains(t, results[0].Error, "BackendDagger")
}

func TestCheckWithFactory_KubernetesBackend(t *testing.T) {
	setInClusterTarget(t)

	t.Run("healthy sidecar", func(t *testing.T) {
		backend := &fakeBackend{checkMsg: "sidecar ok"}
		factory, seen, _ := newFakeFactory(backend)

		results := checkWithFactory(context.Background(), &Config{}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusOK, results[0].Status)
		assert.Contains(t, results[0].Message, "sidecar ok")
		assert.Equal(t, BackendKubernetes, seen().Backend)
		assert.Equal(t, 1, backend.closes, "Check must always close the backend")
	})

	t.Run("sidecar error", func(t *testing.T) {
		backend := &fakeBackend{checkErr: errors.Append(ErrSidecarSecurity, errors.New("shell container must drop ALL capabilities"))}
		factory, _, _ := newFakeFactory(backend)

		results := checkWithFactory(context.Background(), &Config{}, factory)
		require.Len(t, results, 1)
		assert.Equal(t, checkup.StatusError, results[0].Status)
		assert.Contains(t, results[0].Error, "security contract")
	})
}
