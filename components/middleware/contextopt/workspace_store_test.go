package contextopt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/contentcomp"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

// runInSession executes fn inside a real adk runner session carrying sessionID.
func runInSession(t *testing.T, sessionID string, fn func(context.Context)) context.Context {
	t.Helper()

	agent := &sessionAgent{fn: fn}
	runner := adk.NewRunner(context.Background(), adk.RunnerConfig{Agent: agent})
	iterator := runner.Query(context.Background(), "run", adk.WithSessionValues(map[string]any{
		workspace.DefaultSessionKey: sessionID,
	}))
	for {
		if _, ok := iterator.Next(); !ok {
			break
		}
	}
	require.NotNil(t, agent.ctx, "no run context captured")
	return agent.ctx
}

// sessionAgent captures the run context and executes fn inside it.
type sessionAgent struct {
	ctx context.Context
	fn  func(context.Context)
}

func (a *sessionAgent) Name(context.Context) string        { return "session-agent" }
func (a *sessionAgent) Description(context.Context) string { return "test agent" }

func (a *sessionAgent) Run(ctx context.Context, _ *adk.AgentInput, _ ...adk.AgentRunOption) *adk.AsyncIterator[*adk.AgentEvent] {
	iterator, generator := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
	a.ctx = ctx
	go func() {
		defer generator.Close()
		a.fn(ctx)
	}()
	return iterator
}

func newWorkspaceStore(t *testing.T) *workspace.Store {
	t.Helper()
	cfg := workspace.DefaultConfig()
	cfg.BaseDir = t.TempDir()
	cfg.RequireSession = false
	store, err := workspace.NewStore(context.Background(), &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store
}

func TestReversiblePruneWithWorkspaceStore(t *testing.T) {
	store := newWorkspaceStore(t)

	var optimizer *Optimizer
	var pruned []*schema.Message
	big := strings.Repeat("original tool output ", 500)

	runInSession(t, "tenant:alice", func(runCtx context.Context) {
		var err error
		optimizer, err = NewOptimizer(&Config{
			PruneToolOutputs:   true,
			PruneProtectTokens: 10,
			PruneMinimum:       10,
			Backend:            store,
		})
		require.NoError(t, err)

		msgs := []*schema.Message{
			schema.UserMessage("q1"),
			toolMsg("t1", big),
			schema.UserMessage("q2"),
			schema.UserMessage("q3"),
		}
		pruned, err = optimizer.pruneToolOutputs(runCtx, msgs)
		require.NoError(t, err)
	})

	require.Len(t, pruned, 4)
	assert.NotEqual(t, big, pruned[1].Content, "the tool output must be pruned")

	// The original is stored content-addressed in the same session.
	dir, err := store.SessionDir(runInSession(t, "tenant:alice", func(context.Context) {}))
	require.NoError(t, err)
	entries, err := os.ReadDir(filepath.Join(dir, "content", "sha256"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Len(t, entries[0].Name(), 64)

	// RestorePruned returns the exact original bytes when called in the same
	// session.
	runInSession(t, "tenant:alice", func(runCtx context.Context) {
		restored, restoreErr := optimizer.RestorePruned(runCtx, pruned[1])
		require.NoError(t, restoreErr)
		assert.Equal(t, big, restored)
	})

	// Another session of the same store cannot resolve the original.
	runInSession(t, "tenant:bob", func(runCtx context.Context) {
		_, getErr := store.Get(runCtx, contentRefOf(t, pruned[1]))
		assert.ErrorIs(t, getErr, workspace.ErrNotFound)
	})
}

// contentRefOf reads the content reference recorded on a pruned message.
func contentRefOf(t *testing.T, msg *schema.Message) contentcomp.Ref {
	t.Helper()
	require.NotNil(t, msg.Extra)
	key, ok := msg.Extra[PruneRefKey].(string)
	require.True(t, ok, "prune ref missing")
	return contentcomp.Ref{Key: key}
}
