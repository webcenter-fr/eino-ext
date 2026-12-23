package safety

import (
	"context"
	"encoding/json"
	"testing"

	"emperror.dev/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewWriteToolSet(t *testing.T) {
	set := NewWriteToolSet([]string{"a", "b", "a"})
	assert.Len(t, set, 2)
	assert.True(t, set["a"])
	assert.True(t, set["b"])
	assert.False(t, set["c"])

	assert.Empty(t, NewWriteToolSet(nil))
	assert.Empty(t, NewWriteToolSet([]string{}))
}

func TestDryRunGuidance(t *testing.T) {
	// The guidance text is a contract shared with the MCP server adapter in
	// webcenter-fr/go-mcp-platform: it instructs the LLM to show the preview
	// and ask for confirmation before re-calling with confirmed=true.
	assert.Equal(t,
		"\n\nDRY-RUN RESULT: This is a preview of what would happen. Show this to the user and ask for confirmation before re-calling with confirmed=true.",
		DryRunGuidance)
	assert.Contains(t, DryRunGuidance, "DRY-RUN RESULT")
	assert.Contains(t, DryRunGuidance, "confirmed=true")
}

// recordingAuthorizer records the tool names and args it is asked to
// authorize, so tests can prove approval is bound to an exact payload.
type recordingAuthorizer struct {
	calls   []json.RawMessage
	names   []string
	approve func(toolName string, args json.RawMessage) error
}

func (r *recordingAuthorizer) AuthorizeExecute(_ context.Context, toolName string, args json.RawMessage) error {
	r.calls = append(r.calls, args)
	r.names = append(r.names, toolName)
	if r.approve != nil {
		return r.approve(toolName, args)
	}
	return nil
}

func TestGateExecution_DryRunAlwaysAllowed(t *testing.T) {
	t.Parallel()

	auth := &recordingAuthorizer{}
	ctx, err := GateExecution(context.Background(), "shell_exec", GateParams{DryRun: true}, nil, auth)
	require.NoError(t, err)
	assert.NotNil(t, ctx)
	assert.Empty(t, auth.calls, "dry-run must not call the authorizer")

	// Dry-run is allowed even without an authorizer.
	_, err = GateExecution(context.Background(), "shell_exec", GateParams{DryRun: true}, nil, nil)
	require.NoError(t, err)
}

func TestGateExecution_RequiresConfirmation(t *testing.T) {
	t.Parallel()

	auth := &recordingAuthorizer{}
	_, err := GateExecution(context.Background(), "shell_exec", GateParams{}, nil, auth)
	require.ErrorIs(t, err, ErrGateRequired)
	assert.Empty(t, auth.calls)
}

func TestGateExecution_FailsClosedWithoutAuthorizer(t *testing.T) {
	t.Parallel()

	_, err := GateExecution(context.Background(), "shell_exec", GateParams{Confirmed: true}, json.RawMessage(`{}`), nil)
	require.ErrorIs(t, err, ErrExecutionNotAuthorized)
}

func TestGateExecution_HonorsContextGrant(t *testing.T) {
	t.Parallel()

	auth := &recordingAuthorizer{}
	ctx := WithExecutionAuthorized(context.Background(), "shell_exec")

	_, err := GateExecution(ctx, "shell_exec", GateParams{Confirmed: true}, json.RawMessage(`{}`), auth)
	require.NoError(t, err)
	assert.Empty(t, auth.calls, "a ctx grant short-circuits the authorizer")

	// The grant is per tool name: another tool still needs authorization.
	_, err = GateExecution(ctx, "pipe_exec", GateParams{Confirmed: true}, json.RawMessage(`{}`), nil)
	require.ErrorIs(t, err, ErrExecutionNotAuthorized)
}

func TestGateExecution_DeniedByAuthorizer(t *testing.T) {
	t.Parallel()

	auth := &recordingAuthorizer{approve: func(string, json.RawMessage) error {
		return errors.New("not approved")
	}}
	_, err := GateExecution(context.Background(), "shell_exec", GateParams{Confirmed: true}, json.RawMessage(`{}`), auth)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrGateRequired)
	assert.Contains(t, err.Error(), "shell_exec")
	assert.Contains(t, err.Error(), "not approved")
}

func TestGateExecution_ApprovalBoundToArgs(t *testing.T) {
	t.Parallel()

	// The authorizer approves only the exact argv it was told about, proving
	// that an approval for one payload does not authorize a different one.
	approved := json.RawMessage(`{"command":["ls"]}`)
	auth := &recordingAuthorizer{approve: func(_ string, args json.RawMessage) error {
		if string(args) != string(approved) {
			return errors.New("payload not approved")
		}
		return nil
	}}

	ctx, err := GateExecution(context.Background(), "shell_exec", GateParams{Confirmed: true}, approved, auth)
	require.NoError(t, err)
	require.Len(t, auth.calls, 1)
	assert.Equal(t, string(approved), string(auth.calls[0]))
	assert.True(t, ExecutionAuthorizedFor(ctx, "shell_exec"), "successful authorization grants the tool name")

	_, err = GateExecution(context.Background(), "shell_exec", GateParams{Confirmed: true},
		json.RawMessage(`{"command":["rm","-rf","/"]}`), auth)
	require.Error(t, err)
	require.Len(t, auth.calls, 2)
	assert.Equal(t, `{"command":["rm","-rf","/"]}`, string(auth.calls[1]))
}

func TestShouldGateWithAuthorization_DelegatesToGateExecution(t *testing.T) {
	t.Parallel()

	writeTools := NewWriteToolSet([]string{"github_commit_push"})

	// Read-only tool: no gate even when unconfirmed.
	require.NoError(t, ShouldGateWithAuthorization(
		context.Background(), "github_file_write", writeTools, GateParams{}, nil, nil))

	// Write tool: same rules as GateExecution.
	require.ErrorIs(t, ShouldGateWithAuthorization(
		context.Background(), "github_commit_push", writeTools, GateParams{}, nil, nil), ErrGateRequired)
	require.NoError(t, ShouldGateWithAuthorization(
		context.Background(), "github_commit_push", writeTools, GateParams{DryRun: true}, nil, nil))
	require.ErrorIs(t, ShouldGateWithAuthorization(
		context.Background(), "github_commit_push", writeTools, GateParams{Confirmed: true}, nil, nil),
		ErrExecutionNotAuthorized)

	auth := &recordingAuthorizer{}
	require.NoError(t, ShouldGateWithAuthorization(
		context.Background(), "github_commit_push", writeTools, GateParams{Confirmed: true}, json.RawMessage(`{}`), auth))
	require.Len(t, auth.calls, 1)
}
