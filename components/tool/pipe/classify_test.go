package pipe

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
)

// pipeRecordingAuthorizer records the exact payload it is asked to authorize.
type pipeRecordingAuthorizer struct {
	calls   []json.RawMessage
	toolIDs []string
}

func (a *pipeRecordingAuthorizer) AuthorizeExecute(_ context.Context, toolName string, args json.RawMessage) error {
	a.calls = append(a.calls, args)
	a.toolIDs = append(a.toolIDs, toolName)
	return nil
}

// allSafePipeline is a pipeline of read-only steps: no gate may fire.
func allSafePipeline() *Params {
	return &Params{
		Steps: []Step{
			{Shell: &ShellStep{Command: []string{"ls"}}},
			{Shell: &ShellStep{Command: []string{"grep", "x"}}},
		},
	}
}

// gatedShellPipeline has exactly one gated step, at index 1.
func gatedShellPipeline() *Params {
	return &Params{
		Steps: []Step{
			{Shell: &ShellStep{Command: []string{"ls"}}},
			{Shell: &ShellStep{Command: []string{"find", ".", "-delete"}}},
		},
	}
}

func TestClassifyPipeline(t *testing.T) {
	t.Parallel()

	tools := map[string]tool.InvokableTool{
		"write": &fakeTool{fn: func(context.Context, string) (string, error) { return "", nil }},
		"read":  &fakeTool{fn: func(context.Context, string) (string, error) { return "", nil }},
	}
	pipeTool := newTestTool(&fakeShell{}, tools, &Config{WriteToolNames: []string{"write"}})

	gated, indices := pipeTool.classifyPipeline(allSafePipeline())
	assert.False(t, gated)
	assert.Empty(t, indices)

	gated, indices = pipeTool.classifyPipeline(gatedShellPipeline())
	assert.True(t, gated)
	assert.Equal(t, []int{1}, indices)

	gated, indices = pipeTool.classifyPipeline(&Params{Steps: []Step{
		{Shell: &ShellStep{Command: []string{"grep", "x"}}},
		{Tool: &ToolStep{Name: "write"}},
		{Shell: &ShellStep{Command: []string{"cp", "a", "b"}}},
	}})
	assert.True(t, gated)
	assert.Equal(t, []int{1, 2}, indices)

	// A mixed pipeline of safe shell steps and a read tool step needs no gate.
	gated, indices = pipeTool.classifyPipeline(&Params{Steps: []Step{
		{Shell: &ShellStep{Command: []string{"cat"}}},
		{Tool: &ToolStep{Name: "read"}},
	}})
	assert.False(t, gated)
	assert.Empty(t, indices)
}

func TestPipePipelineGate_AllSafeRunsUngated(t *testing.T) {
	t.Parallel()

	f := &fakeShell{}
	pipeTool := newTestTool(f, nil, nil)

	_, err := pipeTool.Invoke(context.Background(), allSafePipeline())
	require.NoError(t, err)
	assert.Equal(t, 2, f.callCount())

	f2 := &fakeShell{}
	pipeTool = newTestTool(f2, nil, nil)
	sr, err := pipeTool.InvokeAsStream(context.Background(), allSafePipeline())
	require.NoError(t, err)
	defer sr.Close()
	assert.Equal(t, 2, f2.callCount())
}

func TestPipePipelineGate_GatedShellStep(t *testing.T) {
	t.Parallel()

	t.Run("unconfirmed pipeline is rejected", func(t *testing.T) {
		t.Parallel()
		f := &fakeShell{}
		pipeTool := newTestTool(f, nil, nil)

		_, err := pipeTool.Invoke(context.Background(), gatedShellPipeline())
		require.ErrorIs(t, err, toolkitsafety.ErrGateRequired)
		assert.Zero(t, f.callCount())

		_, err = pipeTool.InvokeAsStream(context.Background(), gatedShellPipeline())
		require.ErrorIs(t, err, toolkitsafety.ErrGateRequired)
		assert.Zero(t, f.callCount())
	})

	t.Run("dry-run preview lists the gated step", func(t *testing.T) {
		t.Parallel()
		f := &fakeShell{}
		pipeTool := newTestTool(f, nil, nil)

		params := gatedShellPipeline()
		params.DryRun = true

		out, err := pipeTool.Invoke(context.Background(), params)
		require.NoError(t, err)
		assert.Contains(t, out, `"dryRun": true`)
		assert.Contains(t, out, `"gated": true`)
		assert.Contains(t, out, `"gatedSteps": [1]`)
		assert.Contains(t, out, `"confirmationRequired": true`)
		assert.Zero(t, f.callCount(), "dry-run must never run a step")

		sr, err := pipeTool.InvokeAsStream(context.Background(), params)
		require.NoError(t, err)
		defer sr.Close()
		chunk, err := sr.Recv()
		require.NoError(t, err)
		assert.Contains(t, chunk, `"gatedSteps": [1]`)
		assert.Zero(t, f.callCount())
	})

	t.Run("confirmed without authorizer fails closed", func(t *testing.T) {
		t.Parallel()
		f := &fakeShell{}
		pipeTool := newTestTool(f, nil, nil)

		params := gatedShellPipeline()
		params.Confirmed = true

		_, err := pipeTool.Invoke(context.Background(), params)
		require.ErrorIs(t, err, toolkitsafety.ErrExecutionNotAuthorized)
		assert.Zero(t, f.callCount())
	})

	t.Run("authorized pipeline runs and binds approval to the whole pipeline", func(t *testing.T) {
		t.Parallel()
		f := &fakeShell{}
		auth := &pipeRecordingAuthorizer{}
		pipeTool := newTestTool(f, nil, &Config{ExecutionAuthorizer: auth})

		params := gatedShellPipeline()
		params.Confirmed = true

		_, err := pipeTool.Invoke(context.Background(), params)
		require.NoError(t, err)
		assert.Equal(t, 2, f.callCount())

		require.Len(t, auth.calls, 1)
		assert.Equal(t, "pipe_exec", auth.toolIDs[0])
		payload := string(auth.calls[0])
		assert.Contains(t, payload, "find")
		assert.Contains(t, payload, "-delete")
		assert.Contains(t, payload, `"ls"`, "the whole pipeline, not just the gated step")
	})
}

func TestPipePipelineGate_ContextGrantSkipsAuthorizer(t *testing.T) {
	t.Parallel()

	f := &fakeShell{}
	auth := &pipeRecordingAuthorizer{}
	pipeTool := newTestTool(f, nil, &Config{ExecutionAuthorizer: auth})

	params := gatedShellPipeline()
	params.Confirmed = true
	ctx := toolkitsafety.WithExecutionAuthorized(context.Background(), "pipe_exec")

	_, err := pipeTool.Invoke(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, 2, f.callCount())
	assert.Empty(t, auth.calls, "a middleware grant must short-circuit the authorizer")
}

func TestPipePipelineGate_WriteToolStepSubsumption(t *testing.T) {
	t.Parallel()

	t.Run("pipeline authorization removes the per-step confirmed requirement", func(t *testing.T) {
		t.Parallel()
		auth := &pipeRecordingAuthorizer{}
		var innerAuthorized bool
		pipeTool := newTestTool(&fakeShell{}, map[string]tool.InvokableTool{
			"write": &fakeTool{fn: func(ctx context.Context, args string) (string, error) {
				innerAuthorized = toolkitsafety.ExecutionAuthorizedFor(ctx, "write")
				return "written", nil
			}},
		}, &Config{WriteToolNames: []string{"write"}, ExecutionAuthorizer: auth})

		out, err := pipeTool.Invoke(context.Background(), &Params{
			Confirmed: true,
			Steps:     []Step{{Tool: &ToolStep{Name: "write", Args: map[string]any{"x": "y"}}}},
		})
		require.NoError(t, err)
		assert.Equal(t, "written", out)
		assert.True(t, innerAuthorized)
		assert.Equal(t, []string{"pipe_exec"}, auth.toolIDs)
		assert.Contains(t, string(auth.calls[0]), `"args":{"x":"y"}`, "approval covers the step args")
	})

	t.Run("write tool step without pipeline authorization fails closed", func(t *testing.T) {
		t.Parallel()
		// The pipeline is gated by the write tool step, so without an authorizer
		// the whole pipeline may only dry-run — even when the step itself asks
		// for a dry-run. The gate precedes any step execution.
		var innerAuthorized bool
		pipeTool := newTestTool(&fakeShell{}, map[string]tool.InvokableTool{
			"write": &fakeTool{fn: func(ctx context.Context, args string) (string, error) {
				innerAuthorized = toolkitsafety.ExecutionAuthorizedFor(ctx, "write")
				return "written", nil
			}},
		}, &Config{WriteToolNames: []string{"write"}})

		for _, stepArgs := range []map[string]any{{"confirmed": true}, {"dryRun": true}} {
			_, err := pipeTool.Invoke(context.Background(), &Params{
				Confirmed: true,
				Steps:     []Step{{Tool: &ToolStep{Name: "write", Args: stepArgs}}},
			})
			require.ErrorIs(t, err, toolkitsafety.ErrExecutionNotAuthorized)
		}
		assert.False(t, innerAuthorized)

		// The pipeline-level dry-run is the preview path and never runs a step.
		out, err := pipeTool.Invoke(context.Background(), &Params{
			DryRun: true,
			Steps:  []Step{{Tool: &ToolStep{Name: "write"}}},
		})
		require.NoError(t, err)
		assert.Contains(t, out, `"gated": true`)
		assert.False(t, innerAuthorized)
	})
}

func TestPipeWriteToolNamesStaysEmpty(t *testing.T) {
	t.Parallel()

	assert.Nil(t, WriteToolNames(), "pipe_exec self-gates; it must not be a blanket write tool")
}

func TestPipeParamsConfirmedIsSerialized(t *testing.T) {
	t.Parallel()

	// The confirmed flag must reach the authorizer inside the pipeline JSON.
	params := gatedShellPipeline()
	params.Confirmed = true

	raw, err := json.Marshal(params)
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(raw), `"confirmed":true`))
}
