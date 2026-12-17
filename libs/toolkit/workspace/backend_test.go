package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedFiles writes relPath -> content into the store session.
func seedFiles(t *testing.T, store *Store, ctx context.Context, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		_, err := store.WriteFile(ctx, rel, content, false)
		require.NoError(t, err)
	}
}

func TestList(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	seedFiles(t, store, ctx, map[string]string{
		"b.txt":         "b",
		"a.txt":         "a",
		"sub/c.txt":     "c",
		"sub/deep/d.go": "package d\n",
	})

	entries, hasMore, err := store.List(ctx, "", 0, 0)
	require.NoError(t, err)
	require.False(t, hasMore)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Path)
	}
	assert.Equal(t, []string{"a.txt", "b.txt", "sub"}, names)

	entries, hasMore, err = store.List(ctx, "sub", 0, 0)
	require.NoError(t, err)
	require.False(t, hasMore)
	require.Len(t, entries, 2)
	assert.Equal(t, "sub/c.txt", entries[0].Path)
	assert.False(t, entries[0].IsDir)
	assert.Equal(t, int64(1), entries[0].Size)
	assert.NotEmpty(t, entries[0].ModifiedAt)
	assert.Equal(t, "sub/deep", entries[1].Path)
	assert.True(t, entries[1].IsDir)

	// Paging.
	page, hasMore, err := store.List(ctx, "", 1, 1)
	require.NoError(t, err)
	require.True(t, hasMore)
	require.Len(t, page, 1)
	assert.Equal(t, "b.txt", page[0].Path)

	page, hasMore, err = store.List(ctx, "", 2, 1)
	require.NoError(t, err)
	require.False(t, hasMore)
	require.Len(t, page, 1)
	assert.Equal(t, "sub", page[0].Path)

	page, hasMore, err = store.List(ctx, "", 10, 5)
	require.NoError(t, err)
	assert.False(t, hasMore)
	assert.Empty(t, page)

	_, _, err = store.List(ctx, "", -1, 0)
	require.Error(t, err)

	_, _, err = store.List(ctx, "missing", 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)

	_, _, err = store.List(ctx, "a.txt", 0, 0)
	assert.ErrorIs(t, err, ErrInvalidPath)

	// The internal namespace is hidden.
	_, err = store.WriteFile(ctx, "outputs/trunc/x.txt", "x", false)
	require.NoError(t, err)
	entries, _, err = store.List(ctx, "", 0, 0)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.NotEqual(t, ".workspace", entry.Path)
	}
}

func TestGlob(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	seedFiles(t, store, ctx, map[string]string{
		"a.txt":          "a",
		"b.md":           "b",
		"sub/c.txt":      "c",
		"sub/deep/d.txt": "d",
		"sub/deep/e.go":  "e",
	})

	tests := []struct {
		name    string
		req     *filesystem.GlobInfoRequest
		want    []string
		offset  int
		limit   int
		hasMore bool
	}{
		{name: "recursive txt", req: &filesystem.GlobInfoRequest{Pattern: "**/*.txt"}, want: []string{"a.txt", "sub/c.txt", "sub/deep/d.txt"}},
		{name: "top level", req: &filesystem.GlobInfoRequest{Pattern: "*.md"}, want: []string{"b.md"}},
		{name: "brace", req: &filesystem.GlobInfoRequest{Pattern: "*.{md,txt}"}, want: []string{"a.txt", "b.md"}},
		{name: "char class", req: &filesystem.GlobInfoRequest{Pattern: "[ab].*"}, want: []string{"a.txt", "b.md"}},
		{name: "rooted", req: &filesystem.GlobInfoRequest{Pattern: "**/*.txt", Path: "sub/deep"}, want: []string{"sub/deep/d.txt"}},
		{name: "no match", req: &filesystem.GlobInfoRequest{Pattern: "**/*.rs"}, want: nil},
		{name: "paged", req: &filesystem.GlobInfoRequest{Pattern: "**/*.txt"}, want: []string{"a.txt", "sub/c.txt"}, limit: 2, hasMore: true},
		{name: "offset", req: &filesystem.GlobInfoRequest{Pattern: "**/*.txt"}, want: []string{"sub/deep/d.txt"}, offset: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries, hasMore, err := store.Glob(ctx, tt.req, tt.offset, tt.limit)
			require.NoError(t, err)
			assert.Equal(t, tt.hasMore, hasMore)
			var got []string
			for _, entry := range entries {
				got = append(got, entry.Path)
			}
			assert.Equal(t, tt.want, got)
		})
	}

	_, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "["}, 0, 0)
	assert.Error(t, err)
	_, _, err = store.Glob(ctx, nil, 0, 0)
	assert.Error(t, err)
	_, _, err = store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "**"}, -1, 0)
	assert.Error(t, err)
	_, _, err = store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "**", Path: "../escape"}, 0, 0)
	assert.ErrorIs(t, err, ErrInvalidPath)
}

func TestSearch(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	seedFiles(t, store, ctx, map[string]string{
		"logs/app.log": "start\nError: boom\nok\nWarn: hmm\nError: again\nend\n",
		"logs/db.log":  "Error: db down\n",
		"src/main.go":  "package main\n// TODO fix\nfunc main() {}\n",
	})

	matches, hasMore, truncated, skipped, err := store.Search(ctx, &filesystem.GrepRequest{Pattern: "Error"}, 0, 0)
	require.NoError(t, err)
	assert.False(t, hasMore)
	assert.False(t, truncated)
	assert.Zero(t, skipped)
	require.Len(t, matches, 3)
	assert.Equal(t, "logs/app.log", matches[0].Path)
	assert.Equal(t, 2, matches[0].Line)
	assert.Equal(t, "Error: boom", matches[0].Content)
	assert.Equal(t, "logs/db.log", matches[2].Path)

	// Case-insensitive.
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "error", CaseInsensitive: true}, 0, 0)
	require.NoError(t, err)
	assert.Len(t, matches, 3)

	// Glob filter (basename pattern).
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "Error", Glob: "*.go"}, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, matches)

	// File type filter.
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "TODO", FileType: ".go"}, 0, 0)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "src/main.go", matches[0].Path)

	// Path scope.
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "Error", Path: "logs/db.log"}, 0, 0)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "logs/db.log", matches[0].Path)

	// Context lines are attached to each match.
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "Error", Path: "logs/app.log", AfterLines: 1}, 0, 0)
	require.NoError(t, err)
	require.Len(t, matches, 2)
	assert.Equal(t, "Error: boom\nok", matches[0].Content)
	assert.Equal(t, 2, matches[0].Line)
	assert.Equal(t, "Error: again\nend", matches[1].Content)
	assert.Equal(t, 5, matches[1].Line)

	// Overlapping context blocks are merged into one match.
	seedFiles(t, store, ctx, map[string]string{"logs/overlap.log": "a\nhit\nhit\nb\n"})
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{
		Pattern: "hit", Path: "logs/overlap.log", BeforeLines: 1, AfterLines: 1,
	}, 0, 0)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "a\nhit\nhit\nb", matches[0].Content)
	assert.Equal(t, 2, matches[0].Line)

	// Multiline.
	seedFiles(t, store, ctx, map[string]string{"config.yaml": "key:\n  nested: value\n"})
	matches, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "key:\n  nested", EnableMultiline: true}, 0, 0)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, 1, matches[0].Line)

	// Invalid pattern and nil request.
	_, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "("}, 0, 0)
	require.Error(t, err)
	_, _, _, _, err = store.Search(ctx, nil, 0, 0)
	require.Error(t, err)
}

func TestSearchBoundsAndSkips(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) {
		c.MaxPageEntries = 2
		c.MaxSearchFileBytes = 128
		c.MaxResultBytes = 64
	})
	seedFiles(t, store, ctx, map[string]string{
		"a.log":    "hit\nhit\nhit\n",
		"b.log":    "hit\n",
		"big.log":  strings.Repeat("hit\n", 50),
		"long.log": strings.Repeat("x", 60) + "\n",
	})
	dir, err := store.SessionDir(ctx)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "binary.log"), []byte{0x00, 0x01, 0x02}, 0o600))

	// Page limit and hasMore.
	matches, hasMore, _, _, err := store.Search(ctx, &filesystem.GrepRequest{Pattern: "hit"}, 0, 0)
	require.NoError(t, err)
	assert.Len(t, matches, 2)
	assert.True(t, hasMore)

	// Offset beyond the page size still returns entries.
	matches, hasMore, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "hit"}, 1, 1)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.True(t, hasMore)

	// Oversized regular files are skipped and counted; binary files are skipped
	// silently.
	matches, _, _, skipped, err := store.Search(ctx, &filesystem.GrepRequest{Pattern: "nomatch"}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, matches)
	assert.Equal(t, 1, skipped, "only the regular oversized file is counted")

	// A long single line is clipped on a UTF-8 boundary and deferred.
	clipped, hasMore, truncated, _, err := store.Search(ctx, &filesystem.GrepRequest{Pattern: "x{5}", Path: "long.log"}, 0, 10)
	require.NoError(t, err)
	require.True(t, truncated)
	assert.True(t, hasMore)
	require.Len(t, clipped, 1)
	assert.Less(t, len(clipped[0].Content), 60)
	assert.True(t, strings.HasSuffix(clipped[0].Content, "x"))

	// Cancellation surfaces.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, _, _, err = store.Search(cancelled, &filesystem.GrepRequest{Pattern: "hit"}, 0, 0)
	assert.Error(t, err)
}

func TestBackendReadAndCaps(t *testing.T) {
	store, ctx := newTestStore(t, "alice", func(c *Config) {
		c.MaxPageEntries = 1
		c.MaxFileBytes = 32
	})
	seedFiles(t, store, ctx, map[string]string{
		"lines.txt": "l1\nl2\nl3\nl4\n",
		"a.txt":     "a",
		"b.txt":     "b",
	})

	content, err := store.Read(ctx, &filesystem.ReadRequest{FilePath: "lines.txt"})
	require.NoError(t, err)
	assert.Equal(t, "l1\nl2\nl3\nl4\n", content.Content)

	content, err = store.Read(ctx, &filesystem.ReadRequest{FilePath: "lines.txt", Offset: 2, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, "l2\nl3", content.Content)

	content, err = store.Read(ctx, &filesystem.ReadRequest{FilePath: "lines.txt", Offset: 10})
	require.NoError(t, err)
	assert.Empty(t, content.Content)

	_, err = store.Read(ctx, nil)
	require.Error(t, err)
	_, err = store.Read(ctx, &filesystem.ReadRequest{FilePath: "lines.txt", Offset: -1})
	require.Error(t, err)

	// A file larger than MaxFileBytes is not silently truncated.
	_, err = store.WriteFile(ctx, "big.txt", strings.Repeat("y", 40), true)
	assert.ErrorIs(t, err, ErrFileTooLarge)

	// Unpaged backend methods refuse to truncate.
	_, err = store.LsInfo(ctx, &filesystem.LsInfoRequest{Path: ""})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrResultTooLarge)

	_, err = store.GlobInfo(ctx, &filesystem.GlobInfoRequest{Pattern: "*.txt"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrResultTooLarge)

	_, err = store.GrepRaw(ctx, &filesystem.GrepRequest{Pattern: "l"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrResultTooLarge)

	// Request-style backend wrappers.
	require.NoError(t, store.Write(ctx, &filesystem.WriteRequest{FilePath: "written.txt", Content: "hello"}))
	require.Error(t, store.Write(ctx, nil))
	content, err = store.Read(ctx, &filesystem.ReadRequest{FilePath: "written.txt"})
	require.NoError(t, err)
	assert.Equal(t, "hello", content.Content)
}

func TestBackendSingleEntryNoHostPath(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	seedFiles(t, store, ctx, map[string]string{"outputs/trunc/tool/abc.txt": "payload"})

	entries, err := store.LsInfo(ctx, &filesystem.LsInfoRequest{Path: ""})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "outputs", entries[0].Path)
	assert.NotContains(t, entries[0].Path, store.baseDir)
}

func TestGlobSkipsSymlinks(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	dir, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")))

	entries, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "**/*.txt"}, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, entries)

	_, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "x"}, 0, 0)
	require.NoError(t, err)
}

func TestGlobSearchMissingRootIsNotFound(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)

	_, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "**", Path: "missing"}, 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)

	_, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "x", Path: "missing"}, 0, 0)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestGlobRejectsOverflowingOffset(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	_, err := store.WriteFile(ctx, "a.txt", "a", false)
	require.NoError(t, err)

	// A near-MaxInt offset must fail loudly instead of overflowing the walk
	// budget and paging over empty results forever.
	_, _, err = store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "*.txt"}, maxInt()-1, 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too large")
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

// TestGlobSearchStayConfinedUnderSymlinkSwap covers the plan's security matrix:
// a same-session actor swaps a directory between a real directory and a symlink
// to an outside target while file_glob and file_search walk the tree. The walk
// descends through os.Root, so neither metadata nor content from outside the
// session may ever surface, no matter who wins the race.
func TestGlobSearchStayConfinedUnderSymlinkSwap(t *testing.T) {
	store, ctx := newTestStore(t, "alice", nil)
	dir, err := store.EnsureSessionDir(ctx)
	require.NoError(t, err)

	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "outside-secret.txt"), []byte("TOPSECRET"), 0o600))

	// A symlinked walk root is never followed.
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "leak")))
	entries, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "**/*"}, 0, 0)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.NotContains(t, entry.Path, "outside-secret")
	}
	_, _, _, _, err = store.Search(ctx, &filesystem.GrepRequest{Pattern: "TOPSECRET"}, 0, 0)
	require.NoError(t, err)

	// Hammer the TOCTOU window: alternate plans between the real directory
	// and a symlink to the outside directory while walking.
	plans := filepath.Join(dir, "plans")
	aside := filepath.Join(dir, "plans-aside")
	require.NoError(t, os.MkdirAll(plans, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(plans, "plan.md"), []byte("harmless"), 0o600))

	stop := make(chan struct{})
	var swapper sync.WaitGroup
	swapper.Add(1)
	go func() {
		defer swapper.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			fi, statErr := os.Lstat(plans)
			if statErr != nil {
				continue
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(plans)
				_ = os.Rename(aside, plans)
			} else {
				_ = os.Rename(plans, aside)
				_ = os.Symlink(outside, plans)
			}
		}
	}()

	deadline := time.Now().Add(400 * time.Millisecond)
	for i := 0; i < 200 && time.Now().Before(deadline); i++ {
		entries, _, err := store.Glob(ctx, &filesystem.GlobInfoRequest{Pattern: "**/*"}, 0, 0)
		require.NoError(t, err)
		for _, entry := range entries {
			assert.NotContains(t, entry.Path, "outside-secret", "the glob walk must not leave the session")
		}

		matches, _, _, _, err := store.Search(ctx, &filesystem.GrepRequest{Pattern: "TOPSECRET|harmless"}, 0, 0)
		require.NoError(t, err)
		for _, match := range matches {
			assert.NotContains(t, match.Path, "outside-secret", "the search walk must not leave the session")
			assert.NotContains(t, match.Content, "TOPSECRET", "content outside the session must never be read")
		}
	}
	close(stop)
	swapper.Wait()

	content, err := os.ReadFile(filepath.Join(outside, "outside-secret.txt"))
	require.NoError(t, err)
	assert.Equal(t, "TOPSECRET", string(content))
}
