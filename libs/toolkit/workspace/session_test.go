package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestADKSessionIsolationAndPersistence(t *testing.T) {
	store, _ := newTestStore(t, "seed", nil)

	var aliceDir, bobDir string
	runWithSession(t, map[string]any{DefaultSessionKey: "tenant:alice"}, func(ctx context.Context) {
		_, err := store.WriteFile(ctx, "notes.md", "alice", false)
		require.NoError(t, err)
		aliceDir, err = store.SessionDir(ctx)
		require.NoError(t, err)
	})
	runWithSession(t, map[string]any{DefaultSessionKey: "tenant:bob"}, func(ctx context.Context) {
		_, err := store.WriteFile(ctx, "notes.md", "bob", false)
		require.NoError(t, err)
		bobDir, err = store.SessionDir(ctx)
		require.NoError(t, err)
	})
	require.NotEqual(t, aliceDir, bobDir, "different sessions own different physical roots")

	// A later run with the same conversation id recovers the artifact, while
	// the sibling session stays isolated.
	runWithSession(t, map[string]any{DefaultSessionKey: "tenant:alice"}, func(ctx context.Context) {
		result, err := store.ReadFile(ctx, "notes.md", 0, 0)
		require.NoError(t, err)
		assert.Equal(t, "alice", result.Content)

		_, err = store.ReadFile(ctx, filepath.Join("..", filepath.Base(bobDir), "notes.md"), 0, 0)
		assert.ErrorIs(t, err, ErrInvalidPath)

		// A nested agent tool inherits the parent run session, so both agents
		// share the workspace.
		child := &sessionAgent{fn: func(childCtx context.Context) {
			_, writeErr := store.WriteFile(childCtx, "analysis.md", "from child", false)
			require.NoError(t, writeErr)
		}}
		invokable, ok := adk.NewAgentTool(ctx, child).(tool.InvokableTool)
		require.True(t, ok)
		_, err = invokable.InvokableRun(ctx, `{"request": "nested analysis"}`)
		require.NoError(t, err)

		result, err = store.ReadFile(ctx, "analysis.md", 0, 0)
		require.NoError(t, err)
		assert.Equal(t, "from child", result.Content)
	})

	result, err := os.ReadFile(filepath.Join(bobDir, "notes.md"))
	require.NoError(t, err)
	assert.Equal(t, "bob", string(result))
}

func TestADKMissingSessionFailsClosed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseDir = t.TempDir()
	store, err := NewStore(context.Background(), &cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()

	var callErr error
	runWithSession(t, nil, func(ctx context.Context) {
		_, callErr = store.WriteFile(ctx, "x.txt", "x", false)
	})
	require.ErrorIs(t, callErr, ErrSessionRequired)

	entries, err := os.ReadDir(store.baseDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "no fallback directory may be created")
}
