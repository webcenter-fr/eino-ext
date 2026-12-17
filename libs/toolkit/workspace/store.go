package workspace

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/google/uuid"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// reservedSegments are namespace directories the Store owns internally and
// never exposes to tools.
var reservedSegments = map[string]bool{
	".git":       true,
	".workspace": true,
}

// tempSegment is the internal directory holding atomic-write temporaries.
var tempSegment = path.Join(".workspace", "tmp")

// refLock is a ref-counted per-session lock. The read/write mutex is only held
// for the duration of an operation; the entry is dropped when the last
// reference is released so the map cannot grow without bound.
type refLock struct {
	mu   sync.RWMutex
	refs int
}

// Store is a secure, session-scoped filesystem store implementing
// adk/filesystem.Backend and contentcomp.Store. Every tool-facing path is
// relative to the current session directory; session identity always comes from
// the host ADK session values, never from model parameters.
type Store struct {
	cfg      Config
	layout   *Layout
	baseDir  string
	ownsTemp bool

	// opMu is held for reading for the whole duration of an operation and for
	// writing by Close, so Close waits for in-flight work and later operations
	// observe ErrClosed.
	opMu   sync.RWMutex
	closed bool

	mu       sync.Mutex
	locks    map[string]*refLock
	gcCancel context.CancelFunc
	gcDone   chan struct{}

	closeOnce sync.Once
	closeErr  error
}

var (
	_ filesystem.Backend = (*Store)(nil)
)

// NewStore validates cfg, applies defaults, resolves the base directory
// (explicit > EINO_WORKSPACE_BASE_DIR > owned temporary directory), and creates
// it with mode 0700. The caller owns the returned Store and must Close it.
func NewStore(ctx context.Context, cfg *Config) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved := withDefaults(cfg)
	if err := validate.Struct(&resolved); err != nil {
		return nil, errors.Wrap(err, "invalid workspace configuration")
	}

	baseDir, owned, err := resolveBaseDir(resolved)
	if err != nil {
		return nil, err
	}
	if err := fileutil.ValidateRootDir(baseDir); err != nil {
		if owned {
			_ = os.RemoveAll(baseDir)
		}
		return nil, errors.Wrap(err, "workspace base directory")
	}
	if err := ensureDir(baseDir); err != nil {
		if owned {
			_ = os.RemoveAll(baseDir)
		}
		return nil, errors.Wrap(err, "workspace base directory")
	}

	layout := &Layout{
		Root:                   baseDir,
		SessionKey:             resolved.SessionKey,
		RequireSession:         resolved.RequireSession,
		FallbackSessionSegment: resolved.FallbackSessionSegment,
	}

	return &Store{
		cfg:      resolved,
		layout:   layout,
		baseDir:  baseDir,
		ownsTemp: owned,
		locks:    make(map[string]*refLock),
	}, nil
}

// Layout returns a copy of the session layout, suitable for
// shell.Config.Workspace. It exposes no mutable Store state.
func (s *Store) Layout() *Layout {
	if s == nil || s.layout == nil {
		return nil
	}
	layout := *s.layout
	return &layout
}

// SessionDir returns the current session directory without creating it.
func (s *Store) SessionDir(ctx context.Context) (string, error) {
	if err := s.begin(); err != nil {
		return "", err
	}
	defer s.end()

	_, dir, err := s.resolveSession(ctx)
	return dir, err
}

// EnsureSessionDir returns the current session directory, creating it (and
// missing parents) with mode 0700 when needed.
func (s *Store) EnsureSessionDir(ctx context.Context) (string, error) {
	if err := s.begin(); err != nil {
		return "", err
	}
	defer s.end()

	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return "", err
	}

	lock := s.acquireLock(segment, true)
	defer s.releaseLock(segment, lock, true)

	if err := ensureDir(dir); err != nil {
		return "", errors.Wrap(err, "workspace session directory")
	}
	return dir, nil
}

// maxFileBytes returns the configured single-artifact limit.
func (s *Store) maxFileBytes() int64 {
	if s == nil {
		return DefaultMaxFileBytes
	}
	return s.cfg.MaxFileBytes
}

// begin acquires the operation gate. It fails with ErrClosed after Close.
func (s *Store) begin() error {
	s.opMu.RLock()
	if s.closed {
		s.opMu.RUnlock()
		return ErrClosed
	}
	return nil
}

// end releases the operation gate.
func (s *Store) end() {
	s.opMu.RUnlock()
}

// Close stops any GC goroutine, refuses new operations, waits for in-flight
// work, and removes the base directory only when the Store created it.
// It is idempotent.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		cancel := s.gcCancel
		done := s.gcDone
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			<-done
		}

		s.opMu.Lock()
		s.closed = true
		s.opMu.Unlock()

		if s.ownsTemp {
			s.closeErr = os.RemoveAll(s.baseDir)
		}
	})
	return s.closeErr
}

// resolveSession maps the host-provided session id to its namespace directory.
func (s *Store) resolveSession(ctx context.Context) (segment, dir string, err error) {
	session := fileutil.SessionFromContext(ctx, s.layout.SessionKey)
	if session == "" && s.layout.RequireSession {
		return "", "", errors.Wrapf(ErrSessionRequired, "no ADK session value %q in the invocation context", s.layout.SessionKey)
	}
	segment = s.layout.SessionSegmentFor(session)
	if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, `/\`) || strings.ContainsRune(segment, 0) {
		return "", "", errors.Wrapf(ErrInvalidPath, "invalid session segment %q", segment)
	}
	return segment, filepath.Join(s.baseDir, segment), nil
}

// acquireLock returns the ref-counted lock for segment and holds it (shared
// unless write is true).
func (s *Store) acquireLock(segment string, write bool) *refLock {
	s.mu.Lock()
	lock := s.locks[segment]
	if lock == nil {
		lock = &refLock{}
		s.locks[segment] = lock
	}
	lock.refs++
	s.mu.Unlock()

	if write {
		lock.mu.Lock()
	} else {
		lock.mu.RLock()
	}
	return lock
}

// releaseLock releases a lock obtained from acquireLock and drops the map entry
// when it is no longer referenced.
func (s *Store) releaseLock(segment string, lock *refLock, write bool) {
	if write {
		lock.mu.Unlock()
	} else {
		lock.mu.RUnlock()
	}

	s.mu.Lock()
	lock.refs--
	if lock.refs <= 0 {
		delete(s.locks, segment)
	}
	s.mu.Unlock()
}

// openRoot opens the session directory as an os.Root. When create is false a
// missing session directory is reported as ErrNotFound.
func openRoot(dir string, create bool) (*os.Root, error) {
	if create {
		if err := ensureDir(dir); err != nil {
			return nil, errors.Wrap(err, "workspace session directory")
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errors.Wrapf(ErrNotFound, "session directory %q", dir)
		}
		return nil, errors.Wrapf(err, "failed to open session directory %q", dir)
	}
	return root, nil
}

// normalizeRelPath validates a tool-facing relative path and returns its
// cleaned, slash-separated form. It rejects absolute and Windows paths,
// backslashes, NUL bytes, ".." segments, and the reserved .git/.workspace
// namespaces. An empty path is accepted only when allowEmpty is true, and then
// denotes the session root.
func normalizeRelPath(rel string, allowEmpty bool) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", errors.Wrap(ErrInvalidPath, "path contains a NUL byte")
	}
	if strings.Contains(rel, `\`) {
		return "", errors.Wrapf(ErrInvalidPath, "path %q must use forward slashes", rel)
	}
	if isWindowsPath(rel) {
		return "", errors.Wrapf(ErrInvalidPath, "path %q must be relative to the session", rel)
	}
	if path.IsAbs(rel) {
		return "", errors.Wrapf(ErrInvalidPath, "path %q must be relative to the session", rel)
	}
	for _, segment := range strings.Split(rel, "/") {
		switch {
		case segment == "..":
			return "", errors.Wrapf(ErrInvalidPath, "path %q contains directory traversal", rel)
		case reservedSegments[segment]:
			return "", errors.Wrapf(ErrInvalidPath, "path %q targets the reserved %q namespace", rel, segment)
		}
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == "" {
		if allowEmpty {
			return "", nil
		}
		return "", errors.Wrapf(ErrInvalidPath, "path %q must name a file", rel)
	}
	return cleaned, nil
}

// isWindowsPath reports whether rel looks like a Windows volume or UNC path.
func isWindowsPath(rel string) bool {
	if len(rel) >= 2 && rel[1] == ':' {
		return true
	}
	return strings.HasPrefix(rel, "//")
}

// lstatComponents verifies every component of rel inside root is a real,
// non-symlink entry and that every non-final component is a directory. It
// returns the metadata of the final component.
func lstatComponents(root *os.Root, rel string) (os.FileInfo, error) {
	parts := strings.Split(rel, "/")
	current := ""
	for i, part := range parts {
		current = path.Join(current, part)
		fi, err := root.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, errors.Wrapf(ErrNotFound, "path %q", current)
			}
			return nil, errors.Wrapf(err, "failed to stat path %q", current)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, errors.Wrapf(ErrInvalidPath, "path component %q is a symlink", current)
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return nil, errors.Wrapf(ErrInvalidPath, "path component %q is not a directory", current)
		}
		if i == len(parts)-1 {
			return fi, nil
		}
	}
	return nil, errors.Wrapf(ErrInvalidPath, "path %q is empty", rel)
}

// ensureParents creates the parent directories of rel with mode 0700, rejecting
// symlinked components on the way.
func ensureParents(root *os.Root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	if err := checkParentComponents(root, dir); err != nil {
		return err
	}
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return errors.Wrapf(err, "failed to create parent directory %q", dir)
	}
	return checkParentComponents(root, dir)
}

// checkParentComponents rejects symlinked components and non-directories among
// the already-existing components of dir.
func checkParentComponents(root *os.Root, dir string) error {
	current := ""
	for _, part := range strings.Split(dir, "/") {
		current = path.Join(current, part)
		fi, err := root.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return errors.Wrapf(err, "failed to stat path %q", current)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return errors.Wrapf(ErrInvalidPath, "path component %q is a symlink", current)
		}
		if !fi.IsDir() {
			return errors.Wrapf(ErrInvalidPath, "path component %q is not a directory", current)
		}
	}
	return nil
}

// ReadResult is the bounded, model-facing result of a read.
type ReadResult struct {
	// Content is the returned text after the optional line range.
	Content string
	// Bytes is len(Content).
	Bytes int
	// Size is the original artifact size.
	Size int64
	// Truncated reports that the read stopped at MaxReadBytes.
	Truncated bool
	// StartLine and EndLine are the applied 1-indexed bounds when a line range
	// was requested, and 0 otherwise.
	StartLine int
	EndLine   int
}

// ReadFile reads a text artifact, capping the returned bytes at MaxReadBytes and
// applying an optional 1-indexed inclusive line range.
func (s *Store) ReadFile(ctx context.Context, relPath string, startLine, endLine int) (*ReadResult, error) {
	if startLine > 0 && endLine > 0 && startLine > endLine {
		return nil, errors.Errorf("startLine (%d) must be <= endLine (%d)", startLine, endLine)
	}
	if err := s.begin(); err != nil {
		return nil, err
	}
	defer s.end()

	rel, err := normalizeRelPath(relPath, false)
	if err != nil {
		return nil, err
	}
	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return nil, err
	}

	lock := s.acquireLock(segment, false)
	defer s.releaseLock(segment, lock, false)

	root, err := openRoot(dir, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	result, err := readArtifact(root, rel, s.cfg.MaxReadBytes)
	if err != nil {
		return nil, err
	}
	if startLine > 0 || endLine > 0 {
		content, actualStart, actualEnd := fileutil.ApplyLineRange(result.Content, startLine, endLine)
		result.Content = content
		result.Bytes = len(content)
		result.StartLine = actualStart
		result.EndLine = actualEnd
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return nil, err
	}
	return result, nil
}

// readArtifact reads a regular text artifact from root, bounded by maxRead.
func readArtifact(root *os.Root, rel string, maxRead int) (*ReadResult, error) {
	fi, err := lstatComponents(root, rel)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.Wrapf(ErrInvalidPath, "path %q is not a regular file", rel)
	}

	f, err := root.Open(rel)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to open %q", rel)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, int64(maxRead)))
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read %q", rel)
	}
	if fileutil.IsBinary(data) || !utf8.Valid(data) {
		return nil, errors.Wrapf(ErrBinaryContent, "path %q", rel)
	}

	result := &ReadResult{
		Content:   string(data),
		Bytes:     len(data),
		Size:      fi.Size(),
		Truncated: fi.Size() > int64(maxRead),
	}
	return result, nil
}

// WriteFile creates, overwrites, or appends a UTF-8 text artifact. Overwrites are
// atomic (temporary file + fsync + rename); appends are a single O_APPEND write.
// It returns the number of bytes newly written.
func (s *Store) WriteFile(ctx context.Context, relPath, content string, appendMode bool) (int, error) {
	if err := s.begin(); err != nil {
		return 0, err
	}
	defer s.end()

	return s.writeFile(ctx, relPath, content, appendMode)
}

// writeFile is the ungated write path shared by WriteFile and Edit.
func (s *Store) writeFile(ctx context.Context, relPath, content string, appendMode bool) (int, error) {
	rel, err := normalizeRelPath(relPath, false)
	if err != nil {
		return 0, err
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return 0, errors.Wrapf(ErrBinaryContent, "content for %q", rel)
	}
	size := int64(len(content))
	if size > s.cfg.MaxFileBytes {
		return 0, errors.Wrapf(ErrFileTooLarge, "content for %q is %d bytes, maximum %d", rel, size, s.cfg.MaxFileBytes)
	}

	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return 0, err
	}

	lock := s.acquireLock(segment, true)
	defer s.releaseLock(segment, lock, true)

	root, err := openRoot(dir, true)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()

	return s.writeLocked(ctx, root, dir, rel, content, appendMode, size)
}

// writeLocked enforces the quota, writes the artifact, and refreshes the session
// mtime. The caller must hold the session write lock and the open root.
func (s *Store) writeLocked(ctx context.Context, root *os.Root, dir, rel, content string, appendMode bool, size int64) (int, error) {
	if err := s.checkQuota(ctx, root, rel, appendMode, size); err != nil {
		return 0, err
	}
	written, err := writeArtifact(root, rel, content, appendMode)
	if err != nil {
		return 0, err
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return 0, err
	}
	return written, nil
}

// checkQuota enforces the best-effort session byte and file-count quotas before
// a mutation, accounting for replacement of the existing target. An append
// must also keep the resulting file within MaxFileBytes: otherwise the store
// could grow a single artifact past its own per-file limit and produce a file
// its backend Read refuses.
func (s *Store) checkQuota(ctx context.Context, root *os.Root, rel string, appendMode bool, size int64) error {
	files, bytes, err := sessionUsage(ctx, root)
	if err != nil {
		return err
	}

	var existing int64
	exists := false
	if fi, statErr := lstatComponents(root, rel); statErr == nil {
		exists = true
		if fi.Mode().IsRegular() {
			existing = fi.Size()
		}
	} else if !errors.Is(statErr, ErrNotFound) {
		// A symlinked or non-directory component fails with ErrInvalidPath
		// before any mutation, matching the write path's own rejection.
		return statErr
	}

	if appendMode && exists && existing > s.cfg.MaxFileBytes-size {
		return errors.Wrapf(ErrFileTooLarge, "append would grow %q to %d bytes, maximum %d", rel, existing+size, s.cfg.MaxFileBytes)
	}

	delta := size
	if !appendMode {
		delta = size - existing
	}
	if bytes+delta > s.cfg.MaxSessionBytes {
		return errors.Wrapf(ErrQuotaExceeded, "session would use %d bytes, maximum %d", bytes+delta, s.cfg.MaxSessionBytes)
	}
	if !exists && files+1 > s.cfg.MaxFiles {
		return errors.Wrapf(ErrQuotaExceeded, "session would hold %d files, maximum %d", files+1, s.cfg.MaxFiles)
	}
	return nil
}

// sessionUsage counts regular files and their total size in the session
// directory, ignoring the reserved internal namespaces and symlinks. The walk
// goes through the opened session root, so quota accounting is confined to the
// session even when directories are swapped concurrently.
func sessionUsage(ctx context.Context, root *os.Root) (files int, bytes int64, err error) {
	visit := func(rel string, d os.DirEntry) error {
		if d.IsDir() {
			if reservedSegments[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		files++
		bytes += info.Size()
		return nil
	}
	if err := walkRootChildren(ctx, root, "", visit); err != nil {
		return 0, 0, errors.Wrap(err, "failed to measure session usage")
	}
	return files, bytes, nil
}

// writeArtifact writes content to rel inside root. Overwrites are atomic;
// append is a single O_APPEND write.
func writeArtifact(root *os.Root, rel, content string, appendMode bool) (int, error) {
	if err := ensureParents(root, rel); err != nil {
		return 0, err
	}
	if fi, err := root.Lstat(rel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return 0, errors.Wrapf(ErrInvalidPath, "path %q is a symlink", rel)
		}
		if fi.IsDir() {
			return 0, errors.Wrapf(ErrInvalidPath, "path %q is a directory", rel)
		}
	} else if !os.IsNotExist(err) {
		return 0, errors.Wrapf(err, "failed to stat %q", rel)
	}

	if appendMode {
		return appendArtifact(root, rel, content)
	}
	return replaceArtifact(root, rel, content)
}

// appendArtifact appends content with one O_APPEND write and an fsync.
func appendArtifact(root *os.Root, rel, content string) (int, error) {
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to open %q for writing", rel)
	}
	written, writeErr := f.WriteString(content)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		return written, errors.Wrapf(writeErr, "failed to append to %q", rel)
	}
	if syncErr != nil {
		return written, errors.Wrapf(syncErr, "failed to sync %q", rel)
	}
	if closeErr != nil {
		return written, errors.Wrapf(closeErr, "failed to close %q", rel)
	}
	return written, nil
}

// replaceArtifact atomically replaces rel with a synced temporary file.
func replaceArtifact(root *os.Root, rel, content string) (int, error) {
	if err := root.MkdirAll(tempSegment, 0o700); err != nil {
		return 0, errors.Wrap(err, "failed to create the workspace temporary directory")
	}
	tmp := path.Join(tempSegment, uuid.NewString()+".tmp")

	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to create temporary file for %q", rel)
	}

	removeTemp := true
	defer func() {
		if removeTemp {
			_ = root.Remove(tmp)
		}
	}()

	written, writeErr := f.WriteString(content)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		return written, errors.Wrapf(writeErr, "failed to write temporary file for %q", rel)
	}
	if closeErr != nil {
		return written, errors.Wrapf(closeErr, "failed to close temporary file for %q", rel)
	}
	if err := root.Rename(tmp, rel); err != nil {
		return written, errors.Wrapf(err, "failed to replace %q", rel)
	}
	removeTemp = false
	return written, nil
}

// Edit replaces literal occurrences of req.OldString in the target file,
// following the upstream filesystem.Backend semantics, then atomically rewrites
// it.
func (s *Store) Edit(ctx context.Context, req *filesystem.EditRequest) error {
	if req == nil {
		return errors.New("edit request must not be nil")
	}
	if req.OldString == "" {
		return errors.New("edit: OldString must not be empty")
	}
	if req.OldString == req.NewString {
		return errors.New("edit: OldString and NewString must differ")
	}
	if err := s.begin(); err != nil {
		return err
	}
	defer s.end()

	rel, err := normalizeRelPath(req.FilePath, false)
	if err != nil {
		return err
	}
	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return err
	}

	lock := s.acquireLock(segment, true)
	defer s.releaseLock(segment, lock, true)

	root, err := openRoot(dir, false)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	current, err := s.readFullArtifact(root, rel)
	if err != nil {
		return err
	}

	count := strings.Count(current, req.OldString)
	switch {
	case count == 0:
		return errors.Wrapf(ErrNotFound, "OldString not found in %q", rel)
	case count > 1 && !req.ReplaceAll:
		return errors.Errorf("%q contains %d occurrences of OldString; pass ReplaceAll to replace every occurrence", rel, count)
	}

	var updated string
	if req.ReplaceAll {
		updated = strings.ReplaceAll(current, req.OldString, req.NewString)
	} else {
		updated = strings.Replace(current, req.OldString, req.NewString, 1)
	}
	if !utf8.ValidString(updated) {
		return errors.Wrapf(ErrBinaryContent, "edited content for %q", rel)
	}
	if int64(len(updated)) > s.cfg.MaxFileBytes {
		return errors.Wrapf(ErrFileTooLarge, "edited %q is %d bytes, maximum %d", rel, len(updated), s.cfg.MaxFileBytes)
	}

	_, err = s.writeLocked(ctx, root, dir, rel, updated, false, int64(len(updated)))
	return err
}

// readFullArtifact reads a whole regular text artifact, bounded by MaxFileBytes.
func (s *Store) readFullArtifact(root *os.Root, rel string) (string, error) {
	fi, err := lstatComponents(root, rel)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", errors.Wrapf(ErrInvalidPath, "path %q is not a regular file", rel)
	}
	if fi.Size() > s.cfg.MaxFileBytes {
		return "", errors.Wrapf(ErrFileTooLarge, "path %q is %d bytes, maximum %d", rel, fi.Size(), s.cfg.MaxFileBytes)
	}
	data, err := root.ReadFile(rel)
	if err != nil {
		return "", errors.Wrapf(err, "failed to read %q", rel)
	}
	if fileutil.IsBinary(data) || !utf8.Valid(data) {
		return "", errors.Wrapf(ErrBinaryContent, "path %q", rel)
	}
	return string(data), nil
}

// DeleteSessionFor removes the namespace directory of sessionID. The id must be
// non-empty and is hashed, so the fallback namespace and BaseDir itself can
// never be deleted. Only the direct child under BaseDir is removed.
func (s *Store) DeleteSessionFor(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return errors.Wrap(ErrInvalidPath, "DeleteSessionFor requires a non-empty session id")
	}
	if err := s.begin(); err != nil {
		return err
	}
	defer s.end()

	segment := fileutil.SessionDirName(sessionID)
	dir := filepath.Join(s.baseDir, segment)
	if !fileutil.IsWithinPath(s.baseDir, dir) || dir == filepath.Clean(s.baseDir) {
		return errors.Wrapf(ErrInvalidPath, "session directory %q escapes the workspace base", dir)
	}

	lock := s.acquireLock(segment, true)
	defer s.releaseLock(segment, lock, true)

	if _, err := os.Lstat(dir); err != nil {
		if os.IsNotExist(err) {
			return errors.Wrapf(ErrNotFound, "session directory for %q", sessionID)
		}
		return errors.Wrapf(err, "failed to stat session directory for %q", sessionID)
	}
	if err := os.RemoveAll(dir); err != nil {
		return errors.Wrapf(err, "failed to remove session directory for %q", sessionID)
	}
	return nil
}

// StartGC starts the store GC with the configured TTL and interval. It is a
// no-op when SessionTTL is zero.
func (s *Store) StartGC(ctx context.Context) {
	s.StartGCWithInterval(ctx, s.cfg.GCInterval)
}

// StartGCWithInterval starts the store GC every interval. A non-positive TTL or
// interval is a no-op. A closed store refuses new background work, since the
// goroutine would outlive Close and sweep a base directory the store no longer
// owns. The goroutine stops on caller cancellation or Close.
func (s *Store) StartGCWithInterval(ctx context.Context, interval time.Duration) {
	if s.cfg.SessionTTL <= 0 || interval <= 0 {
		return
	}
	if err := s.begin(); err != nil {
		return
	}
	defer s.end()

	s.mu.Lock()
	if s.gcCancel != nil {
		s.mu.Unlock()
		return
	}
	gcCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.gcCancel = cancel
	s.gcDone = done
	s.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-gcCtx.Done():
				return
			case <-ticker.C:
				s.sweepStale()
			}
		}
	}()
}

// sweepStale removes session directories idle for longer than SessionTTL under
// their per-session write lock.
func (s *Store) sweepStale() {
	if s.cfg.SessionTTL <= 0 {
		return
	}
	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-s.cfg.SessionTTL)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		segment := entry.Name()
		dir := filepath.Join(s.baseDir, segment)
		if isStale(dir, cutoff) {
			lock := s.acquireLock(segment, true)
			if isStale(dir, cutoff) {
				_ = os.RemoveAll(dir)
			}
			s.releaseLock(segment, lock, true)
		}
	}
}

// isStale reports whether dir is a real directory older than cutoff.
func isStale(dir string, cutoff time.Time) bool {
	fi, err := os.Lstat(dir)
	if err != nil {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return false
	}
	return !fi.ModTime().After(cutoff)
}
