package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/contentcomp"
)

// sessionAgent is a fake adk.Agent that runs fn inside a real runner session so
// adk.GetSessionValue works.
type sessionAgent struct {
	fn func(context.Context)
}

func (a *sessionAgent) Name(context.Context) string        { return "session-agent" }
func (a *sessionAgent) Description(context.Context) string { return "test agent" }

func (a *sessionAgent) Run(ctx context.Context, _ *adk.AgentInput, _ ...adk.AgentRunOption) *adk.AsyncIterator[*adk.AgentEvent] {
	iterator, generator := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
	go func() {
		defer generator.Close()
		a.fn(ctx)
		generator.Send(adk.EventFromMessage(schema.AssistantMessage("done", nil), nil, schema.Assistant, ""))
	}()
	return iterator
}

// runWithSession executes fn inside a real adk.Runner session carrying values.
func runWithSession(t *testing.T, values map[string]any, fn func(context.Context)) {
	t.Helper()
	runner := adk.NewRunner(context.Background(), adk.RunnerConfig{Agent: &sessionAgent{fn: fn}})
	iterator := runner.Query(context.Background(), "run", adk.WithSessionValues(values))
	for {
		if _, ok := iterator.Next(); !ok {
			return
		}
	}
}

// sessionContext captures a run context carrying values. Session values live in
// the context, so the captured context stays usable after the run returns.
func sessionContext(t *testing.T, values map[string]any) context.Context {
	t.Helper()
	var captured context.Context
	runWithSession(t, values, func(ctx context.Context) { captured = ctx })
	require.NotNil(t, captured, "no run context captured")
	return captured
}

// newTestStore builds a store over a temporary base directory without GC and
// returns it with a session context for the given session id.
func newTestStore(t *testing.T, sessionID string, mutate func(*Config)) (*Store, context.Context) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.BaseDir = t.TempDir()
	cfg.RequireSession = false
	cfg.SessionTTL = 0
	if mutate != nil {
		mutate(&cfg)
	}
	store, err := NewStore(context.Background(), &cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store, sessionContext(t, map[string]any{DefaultSessionKey: sessionID})
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	assert.Equal(t, DefaultSessionKey, cfg.SessionKey)
	assert.True(t, cfg.RequireSession)
	assert.Equal(t, DefaultSessionSegment, cfg.FallbackSessionSegment)
	assert.Equal(t, DefaultSessionTTL, cfg.SessionTTL)
	assert.Equal(t, DefaultGCInterval, cfg.GCInterval)
	assert.Equal(t, DefaultMaxReadBytes, cfg.MaxReadBytes)
	assert.Equal(t, DefaultMaxFileBytes, cfg.MaxFileBytes)
	assert.Equal(t, DefaultMaxSessionBytes, cfg.MaxSessionBytes)
	assert.Equal(t, DefaultMaxFiles, cfg.MaxFiles)
	assert.Equal(t, DefaultMaxPageEntries, cfg.MaxPageEntries)
	assert.Equal(t, DefaultMaxResultBytes, cfg.MaxResultBytes)
	assert.Equal(t, int64(DefaultMaxSearchFileBytes), cfg.MaxSearchFileBytes)
	assert.Empty(t, cfg.BaseDir)
}

func TestNewStoreAppliesDefaultsWithoutMutatingCaller(t *testing.T) {
	cfg := &Config{}
	store, err := NewStore(context.Background(), cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()

	assert.Zero(t, cfg.MaxReadBytes, "caller config must not be mutated")
	assert.False(t, store.cfg.RequireSession, "an explicit false is preserved")
	assert.Equal(t, DefaultMaxFileBytes, store.cfg.MaxFileBytes)
	assert.True(t, store.ownsTemp)

	baseDir := store.baseDir
	require.NoError(t, store.Close())
	_, statErr := os.Stat(baseDir)
	assert.True(t, os.IsNotExist(statErr), "an owned temp root is removed on Close")
}

func TestNewStoreBaseDirPrecedence(t *testing.T) {
	envDir := t.TempDir()
	t.Setenv(BaseDirEnv, envDir)

	store, err := NewStore(context.Background(), &Config{})
	require.NoError(t, err)
	assert.Equal(t, envDir, store.baseDir)
	assert.False(t, store.ownsTemp)
	require.NoError(t, store.Close())
	_, statErr := os.Stat(envDir)
	assert.NoError(t, statErr, "an env-provided root survives Close")

	explicit := t.TempDir()
	store, err = NewStore(context.Background(), &Config{BaseDir: explicit})
	require.NoError(t, err)
	assert.Equal(t, explicit, store.baseDir)
	require.NoError(t, store.Close())
	_, statErr = os.Stat(explicit)
	assert.NoError(t, statErr, "an explicit root survives Close")

	// Two owned temp stores are distinct.
	t.Setenv(BaseDirEnv, "")
	first, err := NewStore(context.Background(), &Config{})
	require.NoError(t, err)
	second, err := NewStore(context.Background(), &Config{})
	require.NoError(t, err)
	assert.NotEqual(t, first.baseDir, second.baseDir)
	require.NoError(t, first.Close())
	require.NoError(t, second.Close())
}

func TestNewStoreRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "relative base", mutate: func(c *Config) { c.BaseDir = "relative/path" }},
		{name: "system base", mutate: func(c *Config) { c.BaseDir = "/etc" }},
		{name: "negative limit", mutate: func(c *Config) { c.MaxFiles = -1 }},
		{name: "short ttl", mutate: func(c *Config) { c.SessionTTL = time.Second }},
		{name: "short interval", mutate: func(c *Config) { c.GCInterval = time.Millisecond }},
		{name: "slash fallback", mutate: func(c *Config) { c.FallbackSessionSegment = "a/b" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mutate(&cfg)
			store, err := NewStore(context.Background(), &cfg)
			if store != nil {
				_ = store.Close()
			}
			require.Error(t, err)
		})
	}
}

func TestStoreCloseIsIdempotentAndGatesOperations(t *testing.T) {
	store, ctx := newTestStore(t, "session", nil)
	require.NoError(t, store.Close())
	require.NoError(t, store.Close(), "Close must be idempotent")

	_, err := store.SessionDir(ctx)
	assert.ErrorIs(t, err, ErrClosed)
	_, err = store.ReadFile(ctx, "a.txt", 0, 0)
	assert.ErrorIs(t, err, ErrClosed)
	_, err = store.WriteFile(ctx, "a.txt", "x", false)
	assert.ErrorIs(t, err, ErrClosed)
	_, _, err = store.List(ctx, "", 0, 0)
	assert.ErrorIs(t, err, ErrClosed)
}

func TestRequireSessionFailsClosed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseDir = t.TempDir()
	store, err := NewStore(context.Background(), &cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()

	tests := []struct {
		name   string
		values map[string]any
	}{
		{name: "absent", values: nil},
		{name: "empty", values: map[string]any{DefaultSessionKey: ""}},
		{name: "non string", values: map[string]any{DefaultSessionKey: 42}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := sessionContext(t, tt.values)
			_, err := store.WriteFile(ctx, "a.txt", "x", false)
			assert.ErrorIs(t, err, ErrSessionRequired)

			entries, statErr := os.ReadDir(store.baseDir)
			require.NoError(t, statErr)
			assert.Empty(t, entries, "nothing may be created before failing closed")
		})
	}
}

func TestOptionalSessionUsesFallbackSegment(t *testing.T) {
	store, ctx := newTestStore(t, "", nil)
	dir, err := store.SessionDir(ctx)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(store.baseDir, DefaultSessionSegment), dir)

	cfg := DefaultConfig()
	cfg.BaseDir = t.TempDir()
	cfg.RequireSession = false
	cfg.FallbackSessionSegment = "legacy"
	custom, err := NewStore(context.Background(), &cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, custom.Close()) }()
	dir, err = custom.SessionDir(sessionContext(t, nil))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(custom.baseDir, "legacy"), dir)
}

func TestSessionIDsMapToFixedSafeSegments(t *testing.T) {
	store, _ := newTestStore(t, "seed", nil)
	ids := []string{"plain", "a/b", "a\\b", "..", "a/../b", "with\x00nul", "with\x1fcontrol", " été "}
	seen := make(map[string]string)
	for _, id := range ids {
		ctx := sessionContext(t, map[string]any{DefaultSessionKey: id})
		dir, err := store.SessionDir(ctx)
		require.NoError(t, err)
		segment := filepath.Base(dir)
		assert.Len(t, segment, 16)
		assert.NotContains(t, dir, id)
		assert.NotContains(t, segment, "/")
		if prev, ok := seen[segment]; ok {
			t.Fatalf("ids %q and %q mapped to the same segment %q", prev, id, segment)
		}
		seen[segment] = id
	}
}

func TestEnsureSessionDirCreatesPrivateDirectory(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	dir, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)

	fi, err := os.Stat(dir)
	require.NoError(t, err)
	assert.True(t, fi.IsDir())
	if os.Geteuid() != 0 {
		assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	}

	// A second call is idempotent.
	again, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)
	assert.Equal(t, dir, again)

	// A symlinked session path is rejected.
	victimStore, victimCtx := newTestStore(t, "victim", nil)
	victimDir, err := victimStore.EnsureSessionDir(victimCtx)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(victimDir))
	require.NoError(t, os.Symlink(t.TempDir(), victimDir))
	_, err = victimStore.EnsureSessionDir(victimCtx)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalidPath)
}

func TestReadWriteAppendEdit(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)

	written, err := store.WriteFile(ctx, "plans/plan.md", "line1\nline2\n", false)
	require.NoError(t, err)
	assert.Equal(t, len("line1\nline2\n"), written)

	result, err := store.ReadFile(ctx, "plans/plan.md", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "line1\nline2\n", result.Content)
	assert.Equal(t, int64(len(result.Content)), result.Size)
	assert.False(t, result.Truncated)
	assert.Zero(t, result.StartLine)

	result, err = store.ReadFile(ctx, "plans/plan.md", 2, 2)
	require.NoError(t, err)
	assert.Equal(t, "line2", result.Content)
	assert.Equal(t, 2, result.StartLine)
	assert.Equal(t, 2, result.EndLine)

	_, err = store.ReadFile(ctx, "plans/plan.md", 3, 2)
	require.Error(t, err, "startLine > endLine must fail")

	appended, err := store.WriteFile(ctx, "plans/plan.md", "line3\n", true)
	require.NoError(t, err)
	assert.Equal(t, len("line3\n"), appended)

	created, err := store.WriteFile(ctx, "logs/new.log", "first\n", true)
	require.NoError(t, err)
	assert.Equal(t, len("first\n"), created)

	require.NoError(t, store.Edit(ctx, &filesystem.EditRequest{
		FilePath:  "plans/plan.md",
		OldString: "line2",
		NewString: "line-2",
	}))
	result, err = store.ReadFile(ctx, "plans/plan.md", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "line1\nline-2\nline3\n", result.Content)

	// Non-unique literal replacement needs ReplaceAll.
	_, err = store.WriteFile(ctx, "dup.txt", "a a", false)
	require.NoError(t, err)
	err = store.Edit(ctx, &filesystem.EditRequest{FilePath: "dup.txt", OldString: "a", NewString: "b"})
	require.Error(t, err)
	require.NoError(t, store.Edit(ctx, &filesystem.EditRequest{
		FilePath: "dup.txt", OldString: "a", NewString: "b", ReplaceAll: true,
	}))
	result, err = store.ReadFile(ctx, "dup.txt", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "b b", result.Content)
}

func TestEditValidation(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	_, err := store.WriteFile(ctx, "a.txt", "hello", false)
	require.NoError(t, err)

	tests := []struct {
		name    string
		req     *filesystem.EditRequest
		wantErr error
	}{
		{name: "nil request", req: nil},
		{name: "empty old", req: &filesystem.EditRequest{FilePath: "a.txt", NewString: "x"}},
		{name: "same old new", req: &filesystem.EditRequest{FilePath: "a.txt", OldString: "a", NewString: "a"}},
		{name: "missing", req: &filesystem.EditRequest{FilePath: "missing.txt", OldString: "a", NewString: "b"}, wantErr: ErrNotFound},
		{name: "not found literal", req: &filesystem.EditRequest{FilePath: "a.txt", OldString: "zzz", NewString: "b"}, wantErr: ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := store.Edit(ctx, tt.req)
			require.Error(t, err)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func TestWriteFileLimitsAndQuotas(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) {
		c.MaxFileBytes = 16
		c.MaxFiles = 2
		c.MaxSessionBytes = 24
	})

	_, err := store.WriteFile(ctx, "big.txt", strings.Repeat("x", 17), false)
	assert.ErrorIs(t, err, ErrFileTooLarge)

	_, err = store.WriteFile(ctx, "a.txt", strings.Repeat("x", 10), false)
	require.NoError(t, err)
	_, err = store.WriteFile(ctx, "b.txt", strings.Repeat("y", 10), false)
	require.NoError(t, err)

	// Third file exceeds the file-count quota.
	_, err = store.WriteFile(ctx, "c.txt", "z", false)
	assert.ErrorIs(t, err, ErrQuotaExceeded)

	// Byte quota accounts for replacement, so overwriting a file is allowed.
	_, err = store.WriteFile(ctx, "a.txt", strings.Repeat("x", 12), false)
	require.NoError(t, err)

	// A small append stays within the per-file limit and succeeds.
	_, err = store.WriteFile(ctx, "b.txt", "x", true)
	require.NoError(t, err)

	// The next append still fits the per-file limit but exceeds the session
	// byte quota, so it is rejected before writing.
	_, err = store.WriteFile(ctx, "b.txt", "yy", true)
	assert.ErrorIs(t, err, ErrQuotaExceeded)

	// No temporary artifacts leak after failures.
	dir, err := store.SessionDir(ctx)
	require.NoError(t, err)
	entries, readErr := os.ReadDir(filepath.Join(dir, ".workspace", "tmp"))
	if readErr == nil {
		assert.Empty(t, entries)
	}
}

func TestWriteFileAppendEnforcesMaxFileBytes(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) {
		c.MaxFileBytes = 32
		c.MaxSessionBytes = 1 << 20
	})
	_, err := store.WriteFile(ctx, "grow.txt", strings.Repeat("a", 20), false)
	require.NoError(t, err)

	// An append may grow the file exactly to the per-file limit...
	_, err = store.WriteFile(ctx, "grow.txt", strings.Repeat("b", 12), true)
	require.NoError(t, err)
	result, err := store.ReadFile(ctx, "grow.txt", 0, 0)
	require.NoError(t, err)
	assert.Len(t, result.Content, 32)

	// ...but not beyond it: the store must never create an artifact its own
	// backend Read would refuse.
	_, err = store.WriteFile(ctx, "grow.txt", "c", true)
	assert.ErrorIs(t, err, ErrFileTooLarge)

	// The rejected append leaves the file unchanged.
	result, err = store.ReadFile(ctx, "grow.txt", 0, 0)
	require.NoError(t, err)
	assert.Len(t, result.Content, 32)
}

func TestWriteFileOverwriteKeepsOldContentOnValidationFailure(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) { c.MaxFileBytes = 8 })
	_, err := store.WriteFile(ctx, "keep.txt", "original", false)
	require.NoError(t, err)

	_, err = store.WriteFile(ctx, "keep.txt", "way too long content", false)
	require.ErrorIs(t, err, ErrFileTooLarge)
	_, err = store.WriteFile(ctx, "keep.txt", "bad\x00content", false)
	require.ErrorIs(t, err, ErrBinaryContent)

	result, err := store.ReadFile(ctx, "keep.txt", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "original", result.Content)
}

func TestReadFileBoundsAndBinary(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) { c.MaxReadBytes = 8 })

	_, err := store.ReadFile(ctx, "missing.txt", 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)

	_, err = store.WriteFile(ctx, "exact.txt", "12345678", false)
	require.NoError(t, err)
	result, err := store.ReadFile(ctx, "exact.txt", 0, 0)
	require.NoError(t, err)
	assert.False(t, result.Truncated, "a file of exactly MaxReadBytes is returned in full")

	_, err = store.WriteFile(ctx, "long.txt", "0123456789", false)
	require.NoError(t, err)
	result, err = store.ReadFile(ctx, "long.txt", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "01234567", result.Content)
	assert.True(t, result.Truncated)
	assert.Equal(t, int64(10), result.Size)

	dir, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "binary.bin"), []byte{0x00, 0x01}, 0o600))
	_, err = store.ReadFile(ctx, "binary.bin", 0, 0)
	assert.ErrorIs(t, err, ErrBinaryContent)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "adir"), 0o700))
	_, err = store.ReadFile(ctx, "adir", 0, 0)
	assert.ErrorIs(t, err, ErrInvalidPath)
	_, _, err = store.List(ctx, "adir", 0, 0)
	require.NoError(t, err)
}

func TestPathValidationMatrix(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("secret"), 0o600))

	paths := []string{
		"../escape",
		"a/../../escape",
		"/etc/passwd",
		`C:\escape`,
		`\\server\share\file`,
		"a\\b",
		"nul\x00byte",
		".",
		"",
		".git/config",
		"sub/.git/HEAD",
		".workspace/tmp/x",
		"outputs/../.workspace/y",
	}
	for _, p := range paths {
		t.Run(fmt.Sprintf("write %q", p), func(t *testing.T) {
			_, err := store.WriteFile(ctx, p, "content", false)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidPath)
		})
		t.Run(fmt.Sprintf("read %q", p), func(t *testing.T) {
			_, err := store.ReadFile(ctx, p, 0, 0)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidPath)
		})
	}

	assert.FileExists(t, secret)
	content, err := os.ReadFile(secret)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(content))
}

func TestSymlinkEscapesAreRejected(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	dir, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)

	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "linkdir")))

	tests := []struct {
		name string
		op   func() error
	}{
		{name: "read final symlink", op: func() error {
			_, err := store.ReadFile(ctx, "link.txt", 0, 0)
			return err
		}},
		{name: "write final symlink", op: func() error {
			_, err := store.WriteFile(ctx, "link.txt", "pwned", false)
			return err
		}},
		{name: "read through dir symlink", op: func() error {
			_, err := store.ReadFile(ctx, "linkdir/secret.txt", 0, 0)
			return err
		}},
		{name: "write through dir symlink", op: func() error {
			_, err := store.WriteFile(ctx, "linkdir/pwned.txt", "pwned", false)
			return err
		}},
		{name: "append through dir symlink", op: func() error {
			_, err := store.WriteFile(ctx, "linkdir/secret.txt", "pwned", true)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.op()
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidPath)
		})
	}

	content, err := os.ReadFile(filepath.Join(outside, "secret.txt"))
	require.NoError(t, err)
	assert.Equal(t, "secret", string(content))
	_, err = os.Stat(filepath.Join(outside, "pwned.txt"))
	assert.True(t, os.IsNotExist(err))
}

func TestPutGetContentAddressed(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	content := "the quick brown fox"

	ref, err := store.Put(ctx, content)
	require.NoError(t, err)
	assert.Equal(t, contentcomp.ContentKey(content), ref.Key)
	assert.Equal(t, len(content), ref.Size)

	again, err := store.Put(ctx, content)
	require.NoError(t, err)
	assert.Equal(t, ref, again, "Put is idempotent")

	restored, err := store.Get(ctx, ref)
	require.NoError(t, err)
	assert.Equal(t, content, restored)

	// A key-only ref (as reconstructed by contextopt) also resolves.
	restored, err = store.Get(ctx, contentcomp.Ref{Key: ref.Key})
	require.NoError(t, err)
	assert.Equal(t, content, restored)

	_, err = store.Get(ctx, contentcomp.Ref{Key: "sha256:nothex"})
	assert.ErrorIs(t, err, ErrInvalidPath)
	_, err = store.Get(ctx, contentcomp.Ref{Key: contentcomp.ContentKey("absent")})
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = store.Get(ctx, contentcomp.Ref{Key: ref.Key, Size: ref.Size + 1})
	require.Error(t, err)

	// Another session must not resolve the same key.
	other := sessionContext(t, map[string]any{DefaultSessionKey: "bob"})
	_, err = store.Get(other, ref)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestDeleteSessionFor(t *testing.T) {
	store, aliceCtx := newTestStore(t, "alice", nil)
	bobCtx := sessionContext(t, map[string]any{DefaultSessionKey: "bob"})
	_, err := store.WriteFile(aliceCtx, "a.txt", "alice", false)
	require.NoError(t, err)
	_, err = store.WriteFile(bobCtx, "b.txt", "bob", false)
	require.NoError(t, err)

	require.Error(t, store.DeleteSessionFor(context.Background(), ""), "empty ids are rejected")

	require.NoError(t, store.DeleteSessionFor(context.Background(), "alice"))
	_, err = store.ReadFile(aliceCtx, "a.txt", 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)

	result, err := store.ReadFile(bobCtx, "b.txt", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "bob", result.Content)

	entries, err := os.ReadDir(store.baseDir)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

func TestGCAndTouch(t *testing.T) {
	store, aliceCtx := newTestStore(t, "alice", func(c *Config) { c.SessionTTL = time.Hour })
	bobCtx := sessionContext(t, map[string]any{DefaultSessionKey: "bob"})
	_, err := store.WriteFile(aliceCtx, "a.txt", "alice", false)
	require.NoError(t, err)
	_, err = store.WriteFile(bobCtx, "b.txt", "bob", false)
	require.NoError(t, err)

	aliceDir, err := store.SessionDir(aliceCtx)
	require.NoError(t, err)
	bobDir, err := store.SessionDir(bobCtx)
	require.NoError(t, err)

	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(aliceDir, old, old))
	require.NoError(t, os.Chtimes(bobDir, old, old))

	// A read touches the session so GC keeps it.
	_, err = store.ReadFile(bobCtx, "b.txt", 0, 0)
	require.NoError(t, err)
	store.sweepStale()

	_, err = os.Stat(aliceDir)
	assert.True(t, os.IsNotExist(err), "stale session removed")
	_, err = os.Stat(bobDir)
	assert.NoError(t, err, "fresh session retained")

	// A read-only touch of a missing session directory is a no-op.
	require.NoError(t, store.DeleteSessionFor(context.Background(), "bob"))
	_, err = store.ReadFile(bobCtx, "b.txt", 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestGCPolicies(t *testing.T) {
	noTTL, _ := newTestStore(t, "alice", nil)
	noTTL.StartGC(context.Background())
	noTTL.StartGCWithInterval(context.Background(), -time.Second)
	assert.Nil(t, noTTL.gcCancel, "zero TTL must not start GC")

	withTTL, _ := newTestStore(t, "alice", nil)
	withTTL.cfg.SessionTTL = time.Hour
	withTTL.StartGCWithInterval(context.Background(), 0)
	assert.Nil(t, withTTL.gcCancel, "non-positive intervals are a no-op")

	withTTL.StartGCWithInterval(context.Background(), 10*time.Millisecond)
	require.NotNil(t, withTTL.gcCancel)
	require.NoError(t, withTTL.Close())
}

func TestConcurrentAccess(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)

	const writers = 8
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("file-%d.txt", i)
			for j := 0; j < 20; j++ {
				if _, err := store.WriteFile(ctx, name, fmt.Sprintf("v%d", j), false); err != nil {
					t.Errorf("write %s: %v", name, err)
					return
				}
				if _, err := store.ReadFile(ctx, name, 0, 0); err != nil {
					t.Errorf("read %s: %v", name, err)
					return
				}
			}
		}(i)
	}

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := store.WriteFile(ctx, "shared.log", "line\n", true); err != nil {
					t.Errorf("append: %v", err)
					return
				}
				if _, _, err := store.List(ctx, "", 0, 0); err != nil {
					t.Errorf("list: %v", err)
					return
				}
				if _, err := store.Put(ctx, "shared-content"); err != nil {
					t.Errorf("put: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	result, err := store.ReadFile(ctx, "shared.log", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, writers*20, strings.Count(result.Content, "line\n"))

	store.mu.Lock()
	assert.Empty(t, store.locks, "ref-counted locks must not leak")
	store.mu.Unlock()
}

func TestCloseWhileOperating(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				_, err := store.WriteFile(ctx, fmt.Sprintf("f-%d-%d.txt", i, j), "x", false)
				if err != nil {
					assert.ErrorIs(t, err, ErrClosed)
					return
				}
			}
		}(i)
	}

	time.Sleep(5 * time.Millisecond)
	require.NoError(t, store.Close())
	wg.Wait()
}

func TestCheckStoreAndCheck(t *testing.T) {
	store, _ := newTestStore(t, "alice", nil)
	results := CheckStore(context.Background(), store)
	require.True(t, results.OK(), results.JSON(""))

	entries, err := os.ReadDir(store.baseDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "the checkup probe is removed")

	assert.False(t, CheckStore(context.Background(), nil).OK())
	assert.False(t, Check(context.Background(), nil).OK())

	assert.True(t, Check(context.Background(), store.Layout()).OK())
	noSessionCtx := sessionContext(t, nil)
	required := &Layout{Root: store.baseDir, SessionKey: DefaultSessionKey, RequireSession: true}
	assert.False(t, Check(noSessionCtx, required).OK())
}

func TestLayoutCopyIsIndependent(t *testing.T) {
	store, _ := newTestStore(t, "alice", nil)
	layout := store.Layout()
	layout.Root = "/changed"
	assert.Equal(t, store.baseDir, store.Layout().Root)
}

func TestPutRejectsNonUTF8Content(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)

	_, err := store.Put(ctx, "nul\x00byte")
	assert.ErrorIs(t, err, ErrBinaryContent)
	_, err = store.Put(ctx, "invalid\xff\xfe")
	assert.ErrorIs(t, err, ErrBinaryContent)

	// Put and Get must agree on what is storable: rejecting at write time
	// keeps every accepted ref reversible instead of stranding an original
	// that Get would refuse to return.
	entries, readErr := os.ReadDir(filepath.Join(mustSessionDir(t, store, ctx), "content", "sha256"))
	if readErr == nil {
		assert.Empty(t, entries)
	} else {
		assert.True(t, os.IsNotExist(readErr), "unexpected error: %v", readErr)
	}
}

func TestStartGCAfterCloseIsRefused(t *testing.T) {
	store, _ := newTestStore(t, "alice", func(c *Config) { c.SessionTTL = time.Hour })
	require.NoError(t, store.Close())

	// A closed store must not accept new background work: the goroutine would
	// outlive Close and sweep a base directory the store may no longer own.
	store.StartGC(context.Background())
	store.StartGCWithInterval(context.Background(), time.Second)
	assert.Nil(t, store.gcCancel)
}

// mustSessionDir returns the current session directory, creating it first so
// callers can inspect the on-disk layout.
func mustSessionDir(t *testing.T, store *Store, ctx context.Context) string {
	t.Helper()
	dir, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)
	return dir
}
