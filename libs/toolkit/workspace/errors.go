package workspace

import "emperror.dev/errors"

// Sentinel errors returned by Store operations. Callers compare them with
// errors.Is; the concrete errors wrap them with operation and path context and
// never include file content.
var (
	// ErrSessionRequired is returned when no host-provided session id is
	// present and the layout requires one.
	ErrSessionRequired = errors.New("workspace: session required")
	// ErrInvalidPath is returned for absolute, traversing, reserved, or
	// otherwise malformed tool-facing paths.
	ErrInvalidPath = errors.New("workspace: invalid path")
	// ErrNotFound is returned when the requested artifact does not exist.
	ErrNotFound = errors.New("workspace: not found")
	// ErrFileTooLarge is returned when an artifact exceeds MaxFileBytes.
	ErrFileTooLarge = errors.New("workspace: file too large")
	// ErrQuotaExceeded is returned when a write would exceed the session byte
	// or file-count quota.
	ErrQuotaExceeded = errors.New("workspace: session quota exceeded")
	// ErrBinaryContent is returned when content is not valid UTF-8 text.
	ErrBinaryContent = errors.New("workspace: binary content is not supported")
	// ErrResultTooLarge is returned by the unpaged backend methods instead of
	// silently truncating a result beyond the page limits.
	ErrResultTooLarge = errors.New("workspace: result exceeds unpaged backend limit")
	// ErrClosed is returned by any operation after Close.
	ErrClosed = errors.New("workspace: store is closed")
)
