package workspace

import (
	"context"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"emperror.dev/errors"

	"github.com/webcenter-fr/eino-ext/libs/contentcomp"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
)

// contentKeyPattern matches the deterministic keys produced by
// contentcomp.ContentKey: "sha256:" followed by 64 lowercase hex characters.
var contentKeyPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var _ contentcomp.Store = (*Store)(nil)

// Put stores content under its content-addressed key in
// content/sha256/<hex> inside the current session. It is idempotent and atomic.
// The store is UTF-8 text only: content Get would refuse is rejected here, so a
// reversible prune can never strand an unrestorable original.
func (s *Store) Put(ctx context.Context, content string) (contentcomp.Ref, error) {
	key := contentcomp.ContentKey(content)
	ref := contentcomp.Ref{Key: key, Size: len(content)}
	if !contentKeyPattern.MatchString(key) {
		return contentcomp.Ref{}, errors.Wrapf(ErrInvalidPath, "malformed content key %q", key)
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return contentcomp.Ref{}, errors.Wrapf(ErrBinaryContent, "content is %d bytes of non-UTF-8 or NUL-containing text", len(content))
	}

	if err := s.begin(); err != nil {
		return contentcomp.Ref{}, err
	}
	defer s.end()

	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return contentcomp.Ref{}, err
	}

	lock := s.acquireLock(segment, true)
	defer s.releaseLock(segment, lock, true)

	root, err := openRoot(dir, true)
	if err != nil {
		return contentcomp.Ref{}, err
	}
	defer func() { _ = root.Close() }()

	rel := contentRefPath(key)
	if fi, statErr := root.Lstat(rel); statErr == nil && fi.Mode().IsRegular() {
		return ref, nil
	}

	if int64(len(content)) > s.cfg.MaxFileBytes {
		return contentcomp.Ref{}, errors.Wrapf(ErrFileTooLarge, "content is %d bytes, maximum %d", len(content), s.cfg.MaxFileBytes)
	}
	if _, err := s.writeLocked(ctx, root, dir, rel, content, false, int64(len(content))); err != nil {
		return contentcomp.Ref{}, err
	}
	return ref, nil
}

// Get returns the exact content stored under ref. It rejects malformed keys and
// verifies Ref.Size only when it is positive, because contextopt reconstructs
// refs from the key alone.
func (s *Store) Get(ctx context.Context, ref contentcomp.Ref) (string, error) {
	if !contentKeyPattern.MatchString(ref.Key) {
		return "", errors.Wrapf(ErrInvalidPath, "malformed content key %q", ref.Key)
	}
	if err := s.begin(); err != nil {
		return "", err
	}
	defer s.end()

	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return "", err
	}

	lock := s.acquireLock(segment, false)
	defer s.releaseLock(segment, lock, false)

	root, err := openRoot(dir, false)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()

	content, err := s.readFullArtifact(root, contentRefPath(ref.Key))
	if err != nil {
		return "", err
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return "", err
	}
	if ref.Size > 0 && len(content) != ref.Size {
		return "", errors.Errorf("content %q is %d bytes but the reference records %d; the artifact may be corrupted", ref.Key, len(content), ref.Size)
	}
	return content, nil
}

// contentRefPath maps a validated key to its session-relative artifact path.
func contentRefPath(key string) string {
	return path.Join("content", "sha256", fileutil.SanitizePathSegment(key[len("sha256:"):], "content"))
}
