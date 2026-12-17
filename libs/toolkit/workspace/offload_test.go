package workspace

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/adk/middlewares/reduction"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const offloadPathPattern = `Full output saved to: (\S+)`

// echoInvokable returns a fake tool endpoint that always prints output.
func echoInvokable(output string) adk.InvokableToolCallEndpoint {
	return func(context.Context, string, ...tool.Option) (string, error) {
		return output, nil
	}
}

// extractOffloadPath returns the session-relative artifact path from a
// truncation notice.
func extractOffloadPath(t *testing.T, notice string) string {
	t.Helper()
	matches := regexp.MustCompile(offloadPathPattern).FindStringSubmatch(notice)
	require.Len(t, matches, 2, "no offload path in %q", notice)
	return strings.TrimRight(matches[1], ".,;")
}

func newOffloadMiddleware(t *testing.T, store *Store, cfg *OffloadConfig) adk.ChatModelAgentMiddleware {
	t.Helper()
	if cfg == nil {
		cfg = &OffloadConfig{Store: store, MaxInlineBytes: 1024}
	}
	middleware, err := NewOffloadMiddleware(context.Background(), cfg)
	require.NoError(t, err)
	return middleware
}

func TestOffloadMiddlewareValidation(t *testing.T) {
	store, _ := newTestStore(t, "alice", func(c *Config) { c.MaxFileBytes = 2048 })

	_, err := NewOffloadMiddleware(context.Background(), nil)
	require.Error(t, err)

	_, err = NewOffloadMiddleware(context.Background(), &OffloadConfig{})
	require.Error(t, err, "a store is required")

	_, err = NewOffloadMiddleware(context.Background(), &OffloadConfig{Store: store, MaxInlineBytes: 100})
	require.Error(t, err, "below the minimum threshold")

	_, err = NewOffloadMiddleware(context.Background(), &OffloadConfig{Store: store, MaxInlineBytes: 4096})
	require.Error(t, err, "above the store artifact limit")

	_, err = NewOffloadMiddleware(context.Background(), &OffloadConfig{Store: store, ExcludedTools: []string{""}})
	require.Error(t, err, "empty tool names are rejected")
}

func TestOffloadDefaultExcludedTools(t *testing.T) {
	first := DefaultOffloadExcludedTools()
	second := DefaultOffloadExcludedTools()
	assert.Equal(t, []string{"file_read", "file_list", "file_glob", "file_search"}, first)
	first[0] = "mutated"
	assert.Equal(t, "file_read", second[0], "each call returns a fresh slice")
}

func TestOffloadThresholdAndOffload(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{Store: store, MaxInlineBytes: 1024})

	// Below and exactly at the threshold pass through byte-identically.
	for _, size := range []int{0, 512, 1024} {
		output := strings.Repeat("a", size)
		wrapped, err := middleware.WrapInvokableToolCall(ctx, echoInvokable(output), &adk.ToolContext{Name: "small_tool", CallID: "call-1"})
		require.NoError(t, err)
		got, err := wrapped(ctx, `{}`)
		require.NoError(t, err)
		assert.Equal(t, output, got)
	}

	// The session directory is created on demand; globbing a session that was
	// never written to reports ErrNotFound like every other read.
	_, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)
	entries, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "outputs/**"}, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, entries, "no artifact below the threshold")

	// Above the threshold: bounded preview plus a relative path.
	output := strings.Repeat("0123456789", 300)
	wrapped, err := middleware.WrapInvokableToolCall(ctx, echoInvokable(output), &adk.ToolContext{Name: "kubectl_pod_log", CallID: "call-42"})
	require.NoError(t, err)
	got, err := wrapped(ctx, `{}`)
	require.NoError(t, err)

	assert.NotContains(t, got, output)
	assert.Less(t, len(got), len(output))
	assert.Contains(t, got, "Use file_read to view")
	assert.NotContains(t, got, store.baseDir, "no host path may leak into the model context")

	path := extractOffloadPath(t, got)
	assert.True(t, strings.HasPrefix(path, "outputs/trunc/kubectl_pod_log/"), path)
	assert.True(t, strings.HasSuffix(path, ".txt"), path)

	result, err := store.ReadFile(ctx, path, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, output, result.Content, "file_read recovers the exact original bytes")

	// Another session cannot read the artifact.
	bob := sessionContext(t, map[string]any{DefaultSessionKey: "bob"})
	_, err = store.ReadFile(bob, path, 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)

	// The same tool call is deterministic.
	wrapped, err = middleware.WrapInvokableToolCall(ctx, echoInvokable(output), &adk.ToolContext{Name: "kubectl_pod_log", CallID: "call-42"})
	require.NoError(t, err)
	again, err := wrapped(ctx, `{}`)
	require.NoError(t, err)
	assert.Equal(t, path, extractOffloadPath(t, again))
}

func TestOffloadExcludedTools(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{
		Store:          store,
		MaxInlineBytes: 1024,
		ExcludedTools:  []string{"sensitive_tool"},
	})
	big := strings.Repeat("secret", 500)

	for _, name := range append(DefaultOffloadExcludedTools(), "sensitive_tool") {
		wrapped, err := middleware.WrapInvokableToolCall(ctx, echoInvokable(big), &adk.ToolContext{Name: name, CallID: "call-1"})
		require.NoError(t, err)
		got, err := wrapped(ctx, `{}`)
		require.NoError(t, err)
		assert.Equal(t, big, got, "%s must never be offloaded", name)
	}

	// Nothing was ever written, so the session directory does not exist yet;
	// globbing reports ErrNotFound like every other store read.
	_, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "outputs/**"}, 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestOffloadPathSafety(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{Store: store, MaxInlineBytes: 1024})
	big := strings.Repeat("z", 4096)

	names := []struct {
		tool   string
		callID string
	}{
		{tool: "../../etc/passwd", callID: "../x"},
		{tool: "tool\x00name", callID: "call\x1fid"},
		{tool: "", callID: ""},
		{tool: `C:\windows`, callID: `\\share`},
	}
	for _, tt := range names {
		wrapped, err := middleware.WrapInvokableToolCall(ctx, echoInvokable(big), &adk.ToolContext{Name: tt.tool, CallID: tt.callID})
		require.NoError(t, err)
		got, err := wrapped(ctx, `{}`)
		require.NoError(t, err)
		path := extractOffloadPath(t, got)
		assert.True(t, strings.HasPrefix(path, "outputs/trunc/"), path)
		assert.NotContains(t, path, "..")
		assert.NotContains(t, path, `\`)

		result, err := store.ReadFile(ctx, path, 0, 0)
		require.NoError(t, err)
		assert.Equal(t, big, result.Content)
	}
}

func TestOffloadQuotaFailureKeepsNoArtifact(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) {
		c.MaxFileBytes = 4096
		c.MaxSessionBytes = 128
	})
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{Store: store, MaxInlineBytes: 1024})

	big := strings.Repeat("q", 2048)
	wrapped, err := middleware.WrapInvokableToolCall(ctx, echoInvokable(big), &adk.ToolContext{Name: "big_tool", CallID: "call-1"})
	require.NoError(t, err)
	_, err = wrapped(ctx, `{}`)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrQuotaExceeded)

	entries, _, globErr := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "outputs/**"}, 0, 0)
	require.NoError(t, globErr)
	assert.Empty(t, entries, "no partial artifact may remain")

	dir, err := store.SessionDir(ctx)
	require.NoError(t, err)
	if tmp, readErr := os.ReadDir(filepath.Join(dir, ".workspace", "tmp")); readErr == nil {
		assert.Empty(t, tmp)
	}
}

func TestOffloadStreamable(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{Store: store, MaxInlineBytes: 1024})
	output := strings.Repeat("stream", 500)

	endpoint := func(context.Context, string, ...tool.Option) (*schema.StreamReader[string], error) {
		reader, writer := schema.Pipe[string](8)
		go func() {
			defer writer.Close()
			for i := 0; i < len(output); i += 256 {
				end := min(i+256, len(output))
				writer.Send(output[i:end], nil)
			}
		}()
		return reader, nil
	}

	wrapped, err := middleware.WrapStreamableToolCall(ctx, endpoint, &adk.ToolContext{Name: "stream_tool", CallID: "call-1"})
	require.NoError(t, err)
	stream, err := wrapped(ctx, `{}`)
	require.NoError(t, err)

	var got strings.Builder
	for {
		chunk, recvErr := stream.Recv()
		if recvErr == io.EOF {
			break
		}
		require.NoError(t, recvErr)
		got.WriteString(chunk)
	}

	inline := got.String()
	assert.Less(t, len(inline), len(output))
	assert.Contains(t, inline, "Use file_read to view")

	path := extractOffloadPath(t, inline)
	result, err := store.ReadFile(ctx, path, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, output, result.Content)
}

func TestOffloadStreamableSourceError(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{Store: store, MaxInlineBytes: 1024})
	wantErr := io.ErrUnexpectedEOF

	endpoint := func(context.Context, string, ...tool.Option) (*schema.StreamReader[string], error) {
		reader, writer := schema.Pipe[string](1)
		go func() {
			writer.Send("partial", wantErr)
			writer.Close()
		}()
		return reader, nil
	}

	wrapped, err := middleware.WrapStreamableToolCall(ctx, endpoint, &adk.ToolContext{Name: "err_tool", CallID: "call-1"})
	require.NoError(t, err)
	stream, err := wrapped(ctx, `{}`)
	require.NoError(t, err)

	_, recvErr := stream.Recv()
	require.ErrorIs(t, recvErr, wantErr)
}

func TestOffloadEnhancedInvokable(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, &OffloadConfig{Store: store, MaxInlineBytes: 1024})
	output := strings.Repeat("enhanced", 400)

	endpoint := func(context.Context, *schema.ToolArgument, ...tool.Option) (*schema.ToolResult, error) {
		return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: output}}}, nil
	}

	wrapped, err := middleware.WrapEnhancedInvokableToolCall(ctx, endpoint, &adk.ToolContext{Name: "enhanced_tool", CallID: "call-1"})
	require.NoError(t, err)
	result, err := wrapped(ctx, &schema.ToolArgument{Text: `{}`})
	require.NoError(t, err)
	require.NotEmpty(t, result.Parts)

	path := extractOffloadPath(t, result.Parts[0].Text)
	stored, err := store.ReadFile(ctx, path, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, output, stored.Content)
}

func TestOffloadSkipsHistoryClear(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	middleware := newOffloadMiddleware(t, store, nil)

	payload := strings.Repeat("history", 120_000) // ~840kB, well above the clear threshold
	messages := []*schema.Message{
		schema.UserMessage("analyse"),
		schema.AssistantMessage("", []schema.ToolCall{{ID: "call-1", Function: schema.FunctionCall{Name: "some_tool", Arguments: "{}"}}}),
		schema.ToolMessage(payload, "call-1"),
	}
	state := &adk.ChatModelAgentState{Messages: messages}

	_, got, err := middleware.BeforeModelRewriteState(ctx, state, &adk.TypedModelContext[*schema.Message]{})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Len(t, got.Messages, 3)
	assert.Equal(t, payload, got.Messages[2].Content, "contextopt, not reduction, owns history clearing")
}

func TestOffloadFilePathGenerator(t *testing.T) {
	_, err := offloadFilePath(nil)
	require.Error(t, err)
	_, err = offloadFilePath(&reduction.ToolDetail{})
	require.Error(t, err, "the tool call context is required")

	detail := &reduction.ToolDetail{ToolContext: &adk.ToolContext{Name: "a/b", CallID: "c"}}
	path, err := offloadFilePath(detail)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(path, "outputs/trunc/"))
	assert.NotContains(t, path, "..")
	assert.NotContains(t, path, `\\`)

	again, err := offloadFilePath(detail)
	require.NoError(t, err)
	assert.Equal(t, path, again, "the path is deterministic")

	empty, err := offloadFilePath(&reduction.ToolDetail{ToolContext: &adk.ToolContext{Name: "tool"}})
	require.NoError(t, err, "an empty call id is allowed")
	assert.True(t, strings.HasSuffix(empty, ".txt"))
}
