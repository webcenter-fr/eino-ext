package shell

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"emperror.dev/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	safetymw "github.com/webcenter-fr/eino-ext/components/middleware/safety"
	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
)

// gateRecordingAuthorizer records every authorization request so tests can
// prove that approval is bound to the exact argv the model produced.
type gateRecordingAuthorizer struct {
	calls   []json.RawMessage
	toolIDs []string
	approve func(toolName string, args json.RawMessage) error
}

func (a *gateRecordingAuthorizer) AuthorizeExecute(_ context.Context, toolName string, args json.RawMessage) error {
	a.calls = append(a.calls, args)
	a.toolIDs = append(a.toolIDs, toolName)
	if a.approve != nil {
		return a.approve(toolName, args)
	}
	return nil
}

// newGateTestTool builds a shell tool on the fake Dagger backend.
func newGateTestTool(t *testing.T, cfg *Config) (*Tool, *fakeBackend) {
	t.Helper()

	backend := &fakeBackend{execFn: func(execRequest) (execResult, error) {
		return execResult{Stdout: []byte("ok\n")}, nil
	}}
	factory, _, _ := newFakeFactory(backend)
	if cfg == nil {
		cfg = &Config{}
	}
	cfg.Backend = BackendDagger
	if cfg.Workdir == "" {
		cfg.Workdir = t.TempDir()
	}

	tool, err := newShellTool(context.Background(), cfg, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	return tool, backend
}

// collectStream drains a streaming invocation into one string.
func collectStream(tool *Tool, ctx context.Context, params *Params) (string, error) {
	sr, err := tool.InvokeAsStream(ctx, params)
	if err != nil {
		return "", err
	}
	defer sr.Close()

	var sb strings.Builder
	for {
		chunk, recvErr := sr.Recv()
		if recvErr != nil {
			break
		}
		sb.WriteString(chunk)
	}
	return sb.String(), nil
}

// TestConditionalGate_SafeCommandsRunWithoutGate pins the SEC-003 contract: a
// read-only command needs neither dry-run, confirmation, nor an authorizer.
func TestConditionalGate_SafeCommandsRunWithoutGate(t *testing.T) {
	t.Parallel()

	tool, backend := newGateTestTool(t, nil)

	for _, argv := range [][]string{
		{"ls", "-la"},
		{"cat", "README.md"},
		{"grep", "-rn", "needle", "."},
		{"tree", "."},
		{"find", ".", "-name", "*.go"},
		{"sed", "s/a/b/", "file.txt"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			out, err := tool.Invoke(context.Background(), &Params{Command: argv})
			require.NoError(t, err)
			assert.Contains(t, out, "ok")
		})
	}

	assert.Equal(t, 6, backend.callCount(), "every safe command reaches the backend with no gate")
}

// TestConditionalGate_GatedCommands pins the gate for commands that write
// files, execute other programs, or use the network.
func TestConditionalGate_GatedCommands(t *testing.T) {
	t.Parallel()

	// None of these match the regex blocklist: they must be stopped by the
	// classifier gate alone (blocklisted commands are rejected earlier, see
	// TestConditionalGate_BlocklistStillAppliesToSafeCommands).
	gatedCommands := [][]string{
		{"find", ".", "-delete"},
		{"sed", "-i", "s/a/b/", "f"},
		{"touch", "f"},
		{"cp", "a", "b"},
		{"curl", "http://evil.example"},
		{"git", "push"},
		// Argument-rule bypass vectors: these "read-only-looking" commands
		// write a file or execute a program through an argument the
		// classifier must gate (see TestClassifyCommandArgRuleBypassVectors).
		{"sed", "s/a/b/wfile", "f"},
		{"sed", "/x/e whoami", "f"},
		{"sort", "-o", "out", "in"},
		{"tar", "-czf", "out.tgz", "."},
		{"git", "branch", "new-branch"},
	}

	t.Run("unconfirmed call is rejected with ErrGateRequired", func(t *testing.T) {
		for _, argv := range gatedCommands {
			t.Run(strings.Join(argv, " "), func(t *testing.T) {
				tool, backend := newGateTestTool(t, nil)

				_, err := tool.Invoke(context.Background(), &Params{Command: argv})
				require.ErrorIs(t, err, toolkitsafety.ErrGateRequired)

				_, err = tool.InvokeAsStream(context.Background(), &Params{Command: argv})
				require.ErrorIs(t, err, toolkitsafety.ErrGateRequired)

				assert.Zero(t, backend.callCount(), "a gated command without confirmation must not reach the backend")
			})
		}
	})

	t.Run("confirmed call without authorizer fails closed", func(t *testing.T) {
		tool, backend := newGateTestTool(t, nil)

		_, err := tool.Invoke(context.Background(), &Params{Command: []string{"find", ".", "-delete"}, Confirmed: true})
		require.ErrorIs(t, err, toolkitsafety.ErrExecutionNotAuthorized)

		_, err = tool.InvokeAsStream(context.Background(), &Params{Command: []string{"find", ".", "-delete"}, Confirmed: true})
		require.ErrorIs(t, err, toolkitsafety.ErrExecutionNotAuthorized)

		assert.Zero(t, backend.callCount())
	})

	t.Run("dry-run previews without touching the backend", func(t *testing.T) {
		tool, backend := newGateTestTool(t, nil)

		out, err := tool.Invoke(context.Background(), &Params{
			Command: []string{"find", ".", "-delete"},
			DryRun:  true,
		})
		require.NoError(t, err)
		assert.Contains(t, out, `"dryRun": true`)
		assert.Contains(t, out, `"class": "gated"`)
		assert.Contains(t, out, `"confirmationRequired": true`)

		sr, err := tool.InvokeAsStream(context.Background(), &Params{
			Command: []string{"find", ".", "-delete"},
			DryRun:  true,
		})
		require.NoError(t, err)
		defer sr.Close()
		chunk, err := sr.Recv()
		require.NoError(t, err)
		assert.Contains(t, chunk, `"class": "gated"`)

		assert.Zero(t, backend.callCount(), "dry-run must never touch the backend")
	})

	t.Run("safe dry-run preview reports the safe class", func(t *testing.T) {
		tool, _ := newGateTestTool(t, nil)

		out, err := tool.Invoke(context.Background(), &Params{Command: []string{"ls"}, DryRun: true})
		require.NoError(t, err)
		assert.Contains(t, out, `"class": "safe"`)
		assert.NotContains(t, out, "confirmationRequired")
	})
}

// TestConditionalGate_AuthorizerBindsApprovalToArgv proves that the authorizer
// sees the exact argv and that approving one payload does not authorize another.
func TestConditionalGate_AuthorizerBindsApprovalToArgv(t *testing.T) {
	t.Parallel()

	auth := &gateRecordingAuthorizer{approve: func(_ string, args json.RawMessage) error {
		if !strings.Contains(string(args), `"find"`) {
			return errors.New("payload not approved")
		}
		return nil
	}}

	tool, backend := newGateTestTool(t, &Config{ExecutionAuthorizer: auth})

	out, err := tool.Invoke(context.Background(), &Params{
		Command:   []string{"find", ".", "-delete"},
		Confirmed: true,
	})
	require.NoError(t, err)
	assert.Contains(t, out, "ok")
	assert.Equal(t, 1, backend.callCount())

	require.Len(t, auth.calls, 1)
	assert.Equal(t, "shell_exec", auth.toolIDs[0])
	assert.Contains(t, string(auth.calls[0]), `"find"`)
	assert.Contains(t, string(auth.calls[0]), `-delete`)

	_, err = tool.Invoke(context.Background(), &Params{
		Command:   []string{"touch", "f"},
		Confirmed: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not authorized")
	require.Len(t, auth.calls, 2)
	assert.Contains(t, string(auth.calls[1]), `"touch"`)

	assert.Equal(t, 1, backend.callCount(), "only the approved payload executed")
}

// TestConditionalGate_ContextGrantSkipsAuthorizer covers the middleware path:
// when the host already marked shell_exec with safety.WithExecutionAuthorized,
// confirmation alone executes the command.
func TestConditionalGate_ContextGrantSkipsAuthorizer(t *testing.T) {
	t.Parallel()

	auth := &gateRecordingAuthorizer{}
	tool, backend := newGateTestTool(t, &Config{ExecutionAuthorizer: auth})

	ctx := toolkitsafety.WithExecutionAuthorized(context.Background(), "shell_exec")

	out, err := tool.Invoke(ctx, &Params{Command: []string{"find", ".", "-delete"}, Confirmed: true})
	require.NoError(t, err)
	assert.Contains(t, out, "ok")
	assert.Empty(t, auth.calls, "a context grant must short-circuit the authorizer")

	out, err = collectStream(tool, ctx, &Params{Command: []string{"touch", "f"}, Confirmed: true})
	require.NoError(t, err)
	assert.Contains(t, out, "ok")

	assert.Empty(t, auth.calls)
	assert.Equal(t, 2, backend.callCount())
}

// TestConditionalGate_BlocklistStillAppliesToSafeCommands is the
// defense-in-depth test: the regex blocklist is enforced even for an argv the
// classifier calls safe.
func TestConditionalGate_BlocklistStillAppliesToSafeCommands(t *testing.T) {
	t.Parallel()

	tool, backend := newGateTestTool(t, nil)

	// "cat" is allowlisted, but "tee" in its arguments still matches the
	// blocklist, so the call is rejected before the backend.
	require.Equal(t, toolkitsafety.CommandSafe, toolkitsafety.ClassifyCommand([]string{"cat", "tee"}))

	_, err := tool.Invoke(context.Background(), &Params{Command: []string{"cat", "tee"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocked by security policy")

	_, err = tool.InvokeAsStream(context.Background(), &Params{Command: []string{"cat", "tee"}})
	require.Error(t, err)

	assert.Zero(t, backend.callCount())
}

// TestWriteToolNamesStaysEmpty pins the conditional-gating contract: shell_exec
// is not blanket-gated by the middleware because it self-gates.
func TestWriteToolNamesStaysEmpty(t *testing.T) {
	t.Parallel()

	assert.Nil(t, WriteToolNames(), "shell_exec self-gates; it must not be a blanket write tool")
	assert.Empty(t, toolkitsafety.NewWriteToolSet(WriteToolNames()))
}

// TestNewAllToolsWithSafetyForwardsAuthorizer covers the host wiring path.
func TestNewAllToolsWithSafetyForwardsAuthorizer(t *testing.T) {
	t.Parallel()

	auth := &gateRecordingAuthorizer{}
	factory, seen, _ := newFakeFactory(&fakeBackend{})

	cfg := &Config{Backend: BackendDagger, Workdir: t.TempDir()}
	tools, _, err := newAllToolsWithSafety(context.Background(), cfg, &safetymw.Config{ExecutionAuthorizer: auth}, factory)
	require.NoError(t, err)
	require.Len(t, tools, 1)

	require.NotNil(t, seen())
	assert.Same(t, auth, seen().ExecutionAuthorizer, "the middleware authorizer must reach the shell config")
	assert.Nil(t, cfg.ExecutionAuthorizer, "the caller's config must not be mutated")
}
