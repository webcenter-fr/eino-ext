package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/profile"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

func TestSessionKeyDerivation(t *testing.T) {
	withWorkspace := newSessionManager(nil, &Config{
		Workspace: &workspace.Layout{Root: t.TempDir(), SessionKey: "session"},
	})
	key := withWorkspace.keyForSession("abc", "golang", "golang:1.22", "owner", "repo")
	assert.Equal(t, sessionKey{
		session:   "abc",
		profile:   "golang",
		baseImage: "golang:1.22",
		owner:     "owner",
		repo:      "repo",
	}, key)

	// A plain context has no adk run session, so the session component is empty.
	key = withWorkspace.key(context.Background(), "golang", "golang:1.22", "owner", "repo")
	assert.Empty(t, key.session)

	withoutWorkspace := newSessionManager(nil, &Config{Backend: BackendDagger})
	key = withoutWorkspace.key(context.Background(), "golang", "golang:1.22", "", "")
	assert.Equal(t, sessionKey{profile: "golang", baseImage: "golang:1.22"}, key)
}

func TestSessionEvict(t *testing.T) {
	sm := newSessionManager(nil, &Config{Backend: BackendDagger})
	key := sessionKey{profile: "golang", baseImage: "golang:1.22"}
	sm.sessions[key] = &session{lastUsed: time.Now()}

	sm.evict(key)
	_, ok := sm.sessions[key]
	assert.False(t, ok)
}

func TestSessionEvictIdle(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	sm := newSessionManager(nil, &Config{Backend: BackendDagger, SessionIdleTTL: time.Hour})
	sm.now = func() time.Time { return now }

	staleKey := sessionKey{profile: "stale"}
	freshKey := sessionKey{profile: "fresh"}
	sm.sessions[staleKey] = &session{lastUsed: now.Add(-2 * time.Hour)}
	sm.sessions[freshKey] = &session{lastUsed: now.Add(-30 * time.Minute)}

	sm.evictIdle(now)

	_, staleOK := sm.sessions[staleKey]
	_, freshOK := sm.sessions[freshKey]
	assert.False(t, staleOK, "idle session must be evicted")
	assert.True(t, freshOK, "recent session must survive")
}

func TestSessionIdleTTLDefault(t *testing.T) {
	sm := newSessionManager(nil, &Config{Backend: BackendDagger})
	assert.Equal(t, time.Hour, sm.idleTTL)
}

func TestResolveWorkspacePathFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("falls back to workdir", func(t *testing.T) {
		tool := &Tool{cfg: &Config{Backend: BackendDagger, Workdir: "/tmp/project"}}
		path, err := tool.resolveWorkspacePath(ctx, "", "")
		require.NoError(t, err)
		assert.Equal(t, "/tmp/project", path)
	})

	t.Run("owner and repo resolve the session workspace", func(t *testing.T) {
		root := t.TempDir()
		layout := &workspace.Layout{Root: root, SessionKey: "session"}
		tool := &Tool{cfg: &Config{Backend: BackendDagger, Workspace: layout}}
		path, err := tool.resolveWorkspacePath(ctx, "owner", "repo")
		require.NoError(t, err)
		assert.Equal(t, layout.RepoDirFor("", "owner", "repo"), path)
	})

	t.Run("owner without repo fails", func(t *testing.T) {
		tool := &Tool{cfg: &Config{Backend: BackendDagger, Workdir: "/tmp/project"}}
		_, err := tool.resolveWorkspacePath(ctx, "owner", "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "together")
	})

	t.Run("owner/repo without workspace fails", func(t *testing.T) {
		tool := &Tool{cfg: &Config{Backend: BackendDagger, Workdir: "/tmp/project"}}
		_, err := tool.resolveWorkspacePath(ctx, "owner", "repo")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Workspace")
	})
}

func TestPrepareWorkspaceStatAndEvict(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	layout := &workspace.Layout{Root: root, SessionKey: "session"}
	tool := &Tool{
		cfg:      &Config{Backend: BackendDagger, Workspace: layout},
		sessions: newSessionManager(nil, &Config{Backend: BackendDagger, Workspace: layout}),
	}

	key := tool.sessions.key(ctx, "golang", "golang:1.22", "owner", "repo")
	tool.sessions.sessions[key] = &session{lastUsed: time.Now()}

	workspacePath := layout.RepoDirFor("", "owner", "repo")
	err := tool.prepareWorkspace(ctx, key, workspacePath, "owner", "repo")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workspace no longer exists")
	assert.Contains(t, err.Error(), "github_repo_clone")

	_, ok := tool.sessions.sessions[key]
	assert.False(t, ok, "stale cache entry must be evicted")

	// Once the workspace exists, the call succeeds and keeps the cache entry.
	require.NoError(t, os.MkdirAll(workspacePath, 0o755))
	tool.sessions.sessions[key] = &session{lastUsed: time.Now()}
	require.NoError(t, tool.prepareWorkspace(ctx, key, workspacePath, "owner", "repo"))
	_, ok = tool.sessions.sessions[key]
	assert.True(t, ok)
}

func TestBaseWorkdir(t *testing.T) {
	assert.Equal(t, "/tmp/project", (&Tool{cfg: &Config{Backend: BackendDagger, Workdir: "/tmp/project"}}).baseWorkdir())

	root := t.TempDir()
	assert.Equal(t, root, (&Tool{cfg: &Config{Backend: BackendDagger, Workspace: &workspace.Layout{Root: root}}}).baseWorkdir())
	assert.Equal(t, "", (&Tool{cfg: &Config{Backend: BackendDagger}}).baseWorkdir())
}

func TestPrepareWorkspaceCreatesSharedSession(t *testing.T) {
	root := t.TempDir()
	layout := &workspace.Layout{Root: root, SessionKey: "session", FallbackSessionSegment: "default"}
	tool := &Tool{
		cfg:      &Config{Backend: BackendDagger, Workspace: layout},
		sessions: newSessionManager(nil, &Config{Backend: BackendDagger, Workspace: layout}),
	}

	require.NoError(t, tool.prepareWorkspace(context.Background(), sessionKey{}, layout.SessionDirFor(""), "", ""))
	dir, err := os.Stat(layout.SessionDirFor(""))
	require.NoError(t, err, "the shared session directory is created on demand")
	assert.True(t, dir.IsDir())

	// An unwritable root fails and evicts the cached container.
	key := sessionKey{profile: "golang"}
	tool.sessions.sessions[key] = &session{lastUsed: time.Now()}
	blocker := filepath.Join(root, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	blocked := &Tool{
		cfg:      &Config{Backend: BackendDagger, Workspace: &workspace.Layout{Root: filepath.Join(blocker, "nested"), SessionKey: "session"}},
		sessions: newSessionManager(nil, &Config{Backend: BackendDagger}),
	}
	blocked.sessions.sessions[key] = &session{lastUsed: time.Now()}
	err = blocked.prepareWorkspace(context.Background(), key, "", "", "")
	require.Error(t, err)
	_, ok := blocked.sessions.sessions[key]
	assert.False(t, ok, "a failed ensure must evict the cached container")
}

func TestResolveWorkspacePathSharedSession(t *testing.T) {
	root := t.TempDir()
	layout := &workspace.Layout{Root: root, SessionKey: "session", FallbackSessionSegment: "default"}
	tool := &Tool{cfg: &Config{Backend: BackendDagger, Workspace: layout}}

	path, err := tool.resolveWorkspacePath(context.Background(), "", "")
	require.NoError(t, err)
	assert.Equal(t, layout.SessionDirFor(""), path)
	assert.NotEqual(t, root, path, "the shared root must never be mounted")

	alice := layout.SessionDirFor("alice")
	bob := layout.SessionDirFor("bob")
	assert.NotEqual(t, alice, bob)
	assert.NotEqual(t, layout.Root, alice)

	// Cache keys are isolated per session.
	sm := newSessionManager(nil, &Config{Backend: BackendDagger, Workspace: layout})
	aliceKey := sm.keyForSession("alice", "golang", "golang:1.22", "", "")
	bobKey := sm.keyForSession("bob", "golang", "golang:1.22", "", "")
	assert.NotEqual(t, aliceKey, bobKey)
}

func TestProfileDetectionUsesResolvedPath(t *testing.T) {
	goDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module x"), 0o644))
	nodeDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(nodeDir, "package.json"), []byte("{}"), 0o644))

	tool := &Tool{cfg: &Config{Backend: BackendDagger}, resolver: profile.NewResolver()}

	goProfile, goImage, err := tool.resolveProfile(context.Background(), "", goDir)
	require.NoError(t, err)
	assert.Equal(t, "golang", goProfile)
	assert.Equal(t, "golang:1.22", goImage)

	nodeProfile, nodeImage, err := tool.resolveProfile(context.Background(), "", nodeDir)
	require.NoError(t, err)
	assert.Equal(t, "node", nodeProfile)
	assert.Equal(t, "node:20", nodeImage)

	fallbackProfile, fallbackImage, err := tool.resolveProfile(context.Background(), "", t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "default", fallbackProfile)
	assert.Equal(t, "alpine:3.20", fallbackImage)
}

func TestPersistChangesFailsClosedInSharedSession(t *testing.T) {
	layout := &workspace.Layout{Root: t.TempDir(), SessionKey: "session", FallbackSessionSegment: "default"}
	newTool := func() *Tool {
		return &Tool{
			cfg:      &Config{Backend: BackendDagger, Workspace: layout},
			sessions: newSessionManager(nil, &Config{Backend: BackendDagger, Workspace: layout}),
			resolver: profile.NewResolver(),
		}
	}

	invokeTool := newTool()
	_, err := invokeTool.Invoke(context.Background(), &Params{Command: []string{"ls"}, PersistChanges: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "persistChanges")

	rawTool := newTool()
	_, _, _, err = rawTool.RawExec(context.Background(), RawExecParams{Command: []string{"ls"}, PersistChanges: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "persistChanges")

	// GitHub owner/repo persistence is not blocked by the shared-session guard:
	// it reaches the clone-missing check instead.
	repoTool := newTool()
	_, _, _, err = repoTool.RawExec(context.Background(), RawExecParams{
		Command:        []string{"ls"},
		Owner:          "owner",
		Repo:           "repo",
		PersistChanges: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "github_repo_clone")
	assert.NotContains(t, err.Error(), "persistChanges")
}
