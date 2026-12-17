package shell

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBackend records execution requests and returns scripted results.
type fakeBackend struct {
	mu       sync.Mutex
	execs    []execRequest
	execFn   func(execRequest) (execResult, error)
	checkMsg string
	checkErr error
	closeErr error
	closes   int
}

func (f *fakeBackend) Exec(_ context.Context, req execRequest) (execResult, error) {
	f.mu.Lock()
	f.execs = append(f.execs, req)
	f.mu.Unlock()
	if f.execFn != nil {
		return f.execFn(req)
	}
	return execResult{}, nil
}

func (f *fakeBackend) Check(context.Context) (string, error) {
	return f.checkMsg, f.checkErr
}

func (f *fakeBackend) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return f.closeErr
}

func (f *fakeBackend) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.execs)
}

// newFakeFactory returns a backend factory that records the config it receives.
func newFakeFactory(b backend) (factory backendFactory, seen func() *Config, calls func() int) {
	var (
		mu     sync.Mutex
		count  int
		record *Config
	)
	factory = func(_ context.Context, cfg *Config) (backend, *sessionManager, error) {
		mu.Lock()
		defer mu.Unlock()
		count++
		record = cfg
		return b, newSessionManager(nil, cfg), nil
	}
	seen = func() *Config {
		mu.Lock()
		defer mu.Unlock()
		return record
	}
	calls = func() int {
		mu.Lock()
		defer mu.Unlock()
		return count
	}
	return factory, seen, calls
}

func TestNewShellTool_UsesSelectedBackend(t *testing.T) {
	backend := &fakeBackend{}
	factory, seen, calls := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Workdir: t.TempDir(), Backend: BackendDagger}, factory)
	require.NoError(t, err)
	require.NotNil(t, tool)
	t.Cleanup(func() { _ = tool.Close() })

	assert.Equal(t, 1, calls())
	require.NotNil(t, seen())
	assert.Equal(t, BackendDagger, seen().Backend, "the factory must receive a normalized config")

	info, err := tool.Info(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "shell_exec", info.Name)
}

func TestNewShellTool_FactoryErrorDoesNotFallBack(t *testing.T) {
	factory := func(context.Context, *Config) (backend, *sessionManager, error) {
		return nil, nil, assert.AnError
	}

	_, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.Error(t, err)
	assert.ErrorIs(t, err, assert.AnError)
}

func TestNewShellTool_InvalidConfigSkipsFactory(t *testing.T) {
	factory, _, calls := newFakeFactory(&fakeBackend{})

	_, err := newShellTool(context.Background(), &Config{}, factory)
	require.Error(t, err)
	assert.Zero(t, calls(), "an invalid config must not construct a backend")
}

func TestInvokeAndStreamThroughBackend(t *testing.T) {
	backend := &fakeBackend{execFn: func(execRequest) (execResult, error) {
		return execResult{
			Stdout:   []byte("alpha\nbeta\n"),
			Stderr:   []byte("warning\n"),
			ExitCode: 3,
		}, nil
	}}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	out, err := tool.Invoke(context.Background(), &Params{Command: []string{"run"}})
	require.NoError(t, err)
	assert.Equal(t, "alpha\nbeta\n[stderr]\nwarning\n[exit code: 3]", out)

	sr, err := tool.InvokeAsStream(context.Background(), &Params{Command: []string{"run"}})
	require.NoError(t, err)
	defer sr.Close()

	var chunks []string
	for {
		chunk, recvErr := sr.Recv()
		if recvErr != nil {
			break
		}
		chunks = append(chunks, chunk)
	}
	assert.Equal(t, []string{"alpha", "beta", "[stderr]", "warning", "[exit code: 3]"}, chunks)
	assert.Equal(t, out, strings.Join(chunks, "\n"), "buffered stream replay must match Invoke")
	assert.Equal(t, 2, backend.callCount(), "one exec per invocation")
}

func TestInvokeAppliesConfiguredOutputLimits(t *testing.T) {
	var builder strings.Builder
	for i := 0; i < 40; i++ {
		builder.WriteString("line of output\n")
	}
	backend := &fakeBackend{execFn: func(execRequest) (execResult, error) {
		return execResult{Stdout: []byte(builder.String())}, nil
	}}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{
		Backend:        BackendDagger,
		Workdir:        t.TempDir(),
		MaxOutputLines: 10,
	}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	out, err := tool.Invoke(context.Background(), &Params{Command: []string{"run"}})
	require.NoError(t, err)
	assert.Contains(t, out, "[stdout truncated: showing 10 of 40 lines")
}

func TestInvokeRejectsBeforeBackend(t *testing.T) {
	backend := &fakeBackend{}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	tests := []struct {
		name   string
		params *Params
	}{
		{name: "empty argv[0]", params: &Params{Command: []string{"  "}}},
		{name: "invalid filter", params: &Params{Command: []string{"echo"}, FilterPattern: "("}},
		{name: "malformed timeout", params: &Params{Command: []string{"echo"}, Timeout: "soon"}},
		{name: "zero timeout", params: &Params{Command: []string{"echo"}, Timeout: "0s"}},
		{name: "blocklisted command", params: &Params{Command: []string{"/bin/rm", "-rf", "/"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tool.Invoke(context.Background(), tt.params)
			require.Error(t, err)
		})
	}

	assert.Zero(t, backend.callCount(), "rejected calls must not reach the backend")
}

func TestDryRunMakesNoBackendCall(t *testing.T) {
	backend := &fakeBackend{}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	out, err := tool.Invoke(context.Background(), &Params{Command: []string{"make"}, DryRun: true})
	require.NoError(t, err)
	assert.Contains(t, out, `"dryRun": true`)
	assert.Zero(t, backend.callCount())
}

func TestNewAllToolsWithSafety(t *testing.T) {
	factory, _, _ := newFakeFactory(&fakeBackend{})

	tools, mw, err := newAllToolsWithSafety(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, nil, factory)
	require.NoError(t, err)
	require.Len(t, tools, 1)
	require.NotNil(t, mw)

	assert.Empty(t, WriteToolNames())
}

func TestNewShellToolsForProfiles_Dagger(t *testing.T) {
	workdir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workdir, "go.mod"), []byte("module x"), 0o644))

	backend := &fakeBackend{}
	factory, _, calls := newFakeFactory(backend)

	tools, err := newShellToolsForProfiles(context.Background(), &Config{Workdir: workdir, Backend: BackendDagger}, factory)
	require.NoError(t, err)
	require.Contains(t, tools, "golang")
	assert.GreaterOrEqual(t, calls(), 1)
	for name, tool := range tools {
		t.Cleanup(func() { _ = tool.Close() })
		assert.NotEmpty(t, name)
	}
}

func TestNewShellToolsForProfiles_NilConfig(t *testing.T) {
	_, err := newShellToolsForProfiles(context.Background(), nil, newBackend)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config is nil")
}

func TestToolInterfaces(t *testing.T) {
	var _ io.Closer = (*Tool)(nil)

	// pipe consumes this exact method set through its shellExecutor interface.
	var _ interface {
		RawExec(ctx context.Context, params RawExecParams) (stdout, stderr string, exitCode int, err error)
	} = (*Tool)(nil)

}

func TestToolClose(t *testing.T) {
	t.Run("zero value is safe", func(t *testing.T) {
		var tool Tool
		assert.NoError(t, tool.Close())
	})

	t.Run("close is idempotent and sticky", func(t *testing.T) {
		backend := &fakeBackend{closeErr: assert.AnError}
		factory, _, _ := newFakeFactory(backend)

		tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
		require.NoError(t, err)

		assert.ErrorIs(t, tool.Close(), assert.AnError)
		assert.ErrorIs(t, tool.Close(), assert.AnError, "repeated Close returns the stored error")
		assert.Equal(t, 1, backend.closes, "Close must reach the backend exactly once")
	})

	t.Run("calls after close fail with ErrToolClosed", func(t *testing.T) {
		backend := &fakeBackend{}
		factory, _, _ := newFakeFactory(backend)

		tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
		require.NoError(t, err)
		require.NoError(t, tool.Close())

		_, err = tool.Invoke(context.Background(), &Params{Command: []string{"echo"}})
		assert.ErrorIs(t, err, ErrToolClosed)

		_, _, _, err = tool.RawExec(context.Background(), RawExecParams{Command: []string{"echo"}})
		assert.ErrorIs(t, err, ErrToolClosed)
		assert.Zero(t, backend.callCount())
	})
}

func TestNewShellTool_DefaultBackendIsKubernetes(t *testing.T) {
	setInClusterTarget(t)

	backend := &fakeBackend{}
	factory, seen, calls := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	assert.Equal(t, 1, calls())
	require.NotNil(t, seen())
	assert.Equal(t, BackendKubernetes, seen().Backend)
	assert.Equal(t, defaultKubernetesWorkdir, seen().Workdir)
	assert.Equal(t, defaultKubernetesMaxOutputBytes, seen().MaxOutputBytes)

	info, err := tool.Info(context.Background())
	require.NoError(t, err)
	assert.Contains(t, info.Desc, "Kubernetes sidecar container")
	assert.Contains(t, info.Desc, "read-only by design")
}

func TestNewShellTool_DaggerDescriptionIsBackendSpecific(t *testing.T) {
	backend := &fakeBackend{}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	info, err := tool.Info(context.Background())
	require.NoError(t, err)
	assert.Contains(t, info.Desc, "Dagger container snapshots")
	assert.NotContains(t, info.Desc, "Kubernetes sidecar container")
}

func TestNewShellTool_FailsClosedWithoutTarget(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("POD_NAME", "")
	t.Setenv("HOSTNAME", "")

	backend := &fakeBackend{}
	factory, _, calls := newFakeFactory(backend)

	_, err := newShellTool(context.Background(), &Config{}, factory)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BackendDagger")
	assert.Zero(t, calls(), "no backend may be constructed without a target")
}

func TestNewShellToolsForProfiles_KubernetesSingleton(t *testing.T) {
	setInClusterTarget(t)

	workdir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workdir, "go.mod"), []byte("module x"), 0o644))

	factory, seen, calls := newFakeFactory(&fakeBackend{})

	tools, err := newShellToolsForProfiles(context.Background(), &Config{Workdir: workdir}, factory)
	require.NoError(t, err)
	require.Contains(t, tools, "default")
	assert.Len(t, tools, 1, "a fixed sidecar image has no per-profile variants")
	assert.Equal(t, 1, calls())
	assert.Equal(t, BackendKubernetes, seen().Backend)
	assert.NotContains(t, tools, "golang", "profile detection must not run on Kubernetes")
	for _, tool := range tools {
		t.Cleanup(func() { _ = tool.Close() })
	}
}
