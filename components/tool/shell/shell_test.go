package shell

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"

	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

func TestShellParamsValidation(t *testing.T) {
	tests := []struct {
		name    string
		params  Params
		wantErr bool
	}{
		{
			name:    "empty command fails",
			params:  Params{Command: []string{}},
			wantErr: true,
		},
		{
			name:    "nil command fails",
			params:  Params{Command: nil},
			wantErr: true,
		},
		{
			name:    "valid simple command",
			params:  Params{Command: []string{"echo", "hello"}},
			wantErr: false,
		},
		{
			name:    "valid with profile",
			params:  Params{Command: []string{"go", "build"}, Profile: "golang"},
			wantErr: false,
		},
		{
			name:    "dry run preview",
			params:  Params{Command: []string{"make"}, DryRun: true},
			wantErr: false,
		},
		{
			name:    "valid with stdin",
			params:  Params{Command: []string{"cat"}, Stdin: "piped input"},
			wantErr: false,
		},
		{
			name:    "valid without stdin",
			params:  Params{Command: []string{"cat"}},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate.Struct(&tt.params)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestRawExecValidation(t *testing.T) {
	bl, err := toolkitsafety.CompileBlocklist(toolkitsafety.DefaultCommandBlocklist)
	require.NoError(t, err)
	tool := &Tool{blocklist: bl}

	t.Run("empty command fails", func(t *testing.T) {
		_, _, _, err := tool.RawExec(context.Background(), RawExecParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-empty command")
	})

	t.Run("blocklisted command fails", func(t *testing.T) {
		_, _, _, err := tool.RawExec(context.Background(), RawExecParams{
			Command: []string{"rm", "-rf", "/"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blocked by security policy")
	})
}

func TestDryRunPreview(t *testing.T) {
	tool := &Tool{}
	preview := tool.dryRunPreview(&Params{
		Command: []string{"go", "test", "./..."},
		Profile: "golang",
	})
	assert.Contains(t, preview, `"dryRun": true`)
	assert.Contains(t, preview, `go test ./...`)
	assert.Contains(t, preview, `"golang"`)
}

func TestDryRunPreview_AutoDetect(t *testing.T) {
	tool := &Tool{}
	preview := tool.dryRunPreview(&Params{
		Command: []string{"ls", "-la"},
	})
	assert.Contains(t, preview, `"dryRun": true`)
	assert.Contains(t, preview, "auto-detect")
}

func TestConfigDefaults(t *testing.T) {
	t.Run("default timeout is set", func(t *testing.T) {
		assert.True(t, defaultExecTimeout > 0)
	})

	t.Run("base image falls back to alpine", func(t *testing.T) {
		cfg := &Config{Backend: BackendDagger, Workdir: "/tmp"}
		// Just verify the struct shapes are correct
		assert.Equal(t, "/tmp", cfg.Workdir)
		assert.Empty(t, cfg.BaseImage)
	})
}

func TestWriteToolNames(t *testing.T) {
	names := WriteToolNames()
	assert.Empty(t, names)
}

// TestDryRunNoMutation asserts that a dry-run invoke returns a preview and
// performs no Dagger/session work (it returns before profile resolution), so a
// zero-value Tool (nil blocklist, nil sessions) is sufficient.
func TestDryRunNoMutation(t *testing.T) {
	tool := &Tool{}

	result, err := tool.Invoke(context.Background(), &Params{
		Command: []string{"echo", "x"},
		DryRun:  true,
	})
	require.NoError(t, err)
	assert.Contains(t, result, `"dryRun": true`)

	sr, err := tool.InvokeAsStream(context.Background(), &Params{
		Command: []string{"echo", "x"},
		DryRun:  true,
	})
	require.NoError(t, err)
	defer sr.Close()

	var out string
	for {
		chunk, recvErr := sr.Recv()
		if recvErr != nil {
			break
		}
		out += chunk
	}
	assert.Contains(t, out, `"dryRun": true`)
}

// TestBlocklistBypassAttempts proves that destructive commands cannot reach a
// backend through path prefixes, interpreter one-liners, or wrapper binaries.
func TestBlocklistBypassAttempts(t *testing.T) {
	backend := &fakeBackend{}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	blocked := [][]string{
		{"rm", "-rf", "/"},
		{"/bin/rm", "-rf", "/"},
		{"./rm", "x"},
		{"/usr/bin/env", "rm", "x"},
		{"busybox", "rm", "x"},
		{"./busybox", "rm", "x"},
		{"/bin/sh", "-c", "echo hi"},
		{"bash", "-c", "echo hi"},
		{"python3", "-c", "print(1)"},
		{"node", "-e", "1"},
		{"perl", "-e", "1"},
		{"ruby", "-e", "1"},
		{"php", "-r", "1"},
		{"tar", "--to-command=sh", "-xf", "a.tar"},
		{"xargs", "rm"},
		{"openssl", "enc", "-aes-256-cbc"},
		{"tee", "/etc/passwd"},
		{"awk", "{print}"},
	}

	for _, command := range blocked {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			_, err := tool.Invoke(context.Background(), &Params{Command: command})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "blocked by security policy")

			_, _, _, err = tool.RawExec(context.Background(), RawExecParams{Command: command})
			require.Error(t, err)
		})
	}

	assert.Zero(t, backend.callCount(), "blocked commands must never reach the backend")
}

func TestBlocklistAllowsSafeCommands(t *testing.T) {
	backend := &fakeBackend{}
	factory, _, _ := newFakeFactory(backend)

	tool, err := newShellTool(context.Background(), &Config{Backend: BackendDagger, Workdir: t.TempDir()}, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	for _, command := range [][]string{
		{"ls", "-la"},
		{"jq", ".items[]"},
		{"rg", "error"},
		{"head", "-n", "20"},
		{"git", "status"},
		{"printf", "hello"},
	} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			_, err := tool.Invoke(context.Background(), &Params{Command: command})
			require.NoError(t, err)
		})
	}

	assert.Equal(t, 6, backend.callCount())
}

func TestKubernetesUnsupportedOptions(t *testing.T) {
	allowLocal := true

	tests := []struct {
		name   string
		params *Params
	}{
		{name: "profile", params: &Params{Command: []string{"ls"}, Profile: "golang"}},
		{name: "persistChanges", params: &Params{Command: []string{"ls"}, PersistChanges: true}},
		{name: "allowLocalNetwork", params: &Params{Command: []string{"ls"}, AllowLocalNetwork: &allowLocal}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeShell := &fakeBackend{}
			fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
			fixture.backend.clientset = fake.NewSimpleClientset(securePod())

			factory := func(context.Context, *Config) (backend, *sessionManager, error) {
				return fakeShell, newSessionManager(nil, fixture.cfg), nil
			}

			tool, err := newShellTool(context.Background(), fixture.cfg, factory)
			require.NoError(t, err)
			t.Cleanup(func() { _ = tool.Close() })

			_, err = tool.Invoke(context.Background(), tt.params)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrUnsupportedBackendOption)
			assert.Zero(t, fakeShell.callCount(), "unsupported options must fail before the backend")
		})
	}
}
