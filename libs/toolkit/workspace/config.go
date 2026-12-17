package workspace

import (
	"os"
	"time"

	"emperror.dev/errors"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
)

// BaseDirEnv is the environment variable consulted when Config.BaseDir is
// empty. It lets deployments point every Store at a PVC without changing code.
const BaseDirEnv = "EINO_WORKSPACE_BASE_DIR"

// Default limits and lifecycle values applied by NewStore. They bound every
// model-facing read, page, and artifact so a single tool result cannot exhaust
// the context window or the disk.
const (
	DefaultMaxReadBytes             = fileutil.DefaultMaxReadBytes       // 1 MiB
	DefaultMaxFileBytes       int64 = 64 << 20                           // 64 MiB
	DefaultMaxSessionBytes          = int64(256 << 20)                   // 256 MiB
	DefaultMaxFiles                 = 10_000                             // regular files per session
	DefaultMaxPageEntries           = 1_000                              // entries/matches per page
	DefaultMaxResultBytes           = 1 << 20                            // 1 MiB
	DefaultMaxSearchFileBytes       = fileutil.DefaultMaxSearchFileBytes // 10 MiB
	DefaultSessionTTL               = 24 * time.Hour                     // idle session lifetime
	DefaultGCInterval               = time.Hour                          // GC period
)

// Config configures a session-scoped Store.
type Config struct {
	// BaseDir is the absolute workspace base directory. When empty, BaseDirEnv
	// is consulted, then a new owned temporary directory is created.
	BaseDir string `validate:"omitempty" jsonschema:"description=Absolute workspace base directory; env EINO_WORKSPACE_BASE_DIR or a new temp directory when empty"`

	// SessionKey is the adk session-value key carrying the host session id.
	SessionKey string `validate:"omitempty" jsonschema:"description=ADK session-value key; default session_id"`

	// RequireSession fails closed without a host-provided session id.
	RequireSession bool `validate:"omitempty" jsonschema:"description=Fail closed without a host-provided session ID"`

	// FallbackSessionSegment is the optional-session namespace. The default is
	// "default".
	FallbackSessionSegment string `validate:"omitempty,alphanum" jsonschema:"description=Optional-session fallback segment; default default"`

	// MaxReadBytes is the maximum bytes returned by ReadFile before truncation.
	MaxReadBytes int `validate:"omitempty,gte=1" jsonschema:"description=Maximum bytes returned by ReadFile before truncation"`

	// MaxFileBytes is the maximum bytes in one stored artifact.
	MaxFileBytes int64 `validate:"omitempty,gte=1" jsonschema:"description=Maximum bytes in one stored artifact"`

	// MaxSessionBytes is the best-effort byte quota across Store writes in one
	// session.
	MaxSessionBytes int64 `validate:"omitempty,gte=1" jsonschema:"description=Best-effort byte quota across Store writes in one session"`

	// MaxFiles is the best-effort regular-file quota and traversal cap.
	MaxFiles int `validate:"omitempty,gte=1" jsonschema:"description=Best-effort regular-file quota and traversal cap"`

	// MaxPageEntries is the maximum entries/matches returned by one page.
	MaxPageEntries int `validate:"omitempty,gte=1" jsonschema:"description=Maximum entries/matches returned by one page"`

	// MaxResultBytes is the approximate maximum model-facing result payload per
	// page.
	MaxResultBytes int `validate:"omitempty,gte=1" jsonschema:"description=Approximate maximum model-facing result payload per page"`

	// MaxSearchFileBytes is the size above which a regular file is skipped
	// during content search.
	MaxSearchFileBytes int64 `validate:"omitempty,gte=1" jsonschema:"description=Skip regular files larger than this during content search"`

	// SessionTTL is the idle lifetime. Zero disables GC.
	SessionTTL time.Duration `validate:"omitempty,gte=60000000000" jsonschema:"description=Idle TTL; zero disables GC"`

	// GCInterval is the GC period; it defaults to one hour when TTL is enabled.
	GCInterval time.Duration `validate:"omitempty,gte=1000000000" jsonschema:"description=GC period; default 1h when TTL is enabled"`
}

// DefaultConfig returns the production defaults: a required session, the
// "default" fallback segment, a 24h idle TTL, an hourly GC, and every size
// limit. BaseDir is deliberately empty so NewStore resolves the environment or
// an owned temporary directory.
func DefaultConfig() Config {
	return Config{
		SessionKey:             DefaultSessionKey,
		RequireSession:         true,
		FallbackSessionSegment: DefaultSessionSegment,
		MaxReadBytes:           DefaultMaxReadBytes,
		MaxFileBytes:           DefaultMaxFileBytes,
		MaxSessionBytes:        DefaultMaxSessionBytes,
		MaxFiles:               DefaultMaxFiles,
		MaxPageEntries:         DefaultMaxPageEntries,
		MaxResultBytes:         DefaultMaxResultBytes,
		MaxSearchFileBytes:     DefaultMaxSearchFileBytes,
		SessionTTL:             DefaultSessionTTL,
		GCInterval:             DefaultGCInterval,
	}
}

// withDefaults copies cfg (never mutating the caller) and fills zero-valued
// limits, the session key, and the fallback segment. RequireSession and a zero
// SessionTTL are preserved as-is so a caller can opt into the fallback namespace
// or disable GC. GCInterval is only defaulted when GC is enabled.
func withDefaults(cfg *Config) Config {
	out := DefaultConfig()
	if cfg != nil {
		out = *cfg
	}
	if out.SessionKey == "" {
		out.SessionKey = DefaultSessionKey
	}
	if out.FallbackSessionSegment == "" {
		out.FallbackSessionSegment = DefaultSessionSegment
	}
	if out.MaxReadBytes == 0 {
		out.MaxReadBytes = DefaultMaxReadBytes
	}
	if out.MaxFileBytes == 0 {
		out.MaxFileBytes = DefaultMaxFileBytes
	}
	if out.MaxSessionBytes == 0 {
		out.MaxSessionBytes = DefaultMaxSessionBytes
	}
	if out.MaxFiles == 0 {
		out.MaxFiles = DefaultMaxFiles
	}
	if out.MaxPageEntries == 0 {
		out.MaxPageEntries = DefaultMaxPageEntries
	}
	if out.MaxResultBytes == 0 {
		out.MaxResultBytes = DefaultMaxResultBytes
	}
	if out.MaxSearchFileBytes == 0 {
		out.MaxSearchFileBytes = DefaultMaxSearchFileBytes
	}
	if out.SessionTTL > 0 && out.GCInterval == 0 {
		out.GCInterval = DefaultGCInterval
	}
	return out
}

// resolveBaseDir applies the explicit > env > owned-temp precedence. It reports
// whether the store owns the directory (and must therefore remove it on Close).
func resolveBaseDir(cfg Config) (dir string, owned bool, err error) {
	if cfg.BaseDir != "" {
		return cfg.BaseDir, false, nil
	}
	if env := os.Getenv(BaseDirEnv); env != "" {
		return env, false, nil
	}
	dir, err = os.MkdirTemp("", "eino-ext-workspace-")
	if err != nil {
		return "", false, errors.Wrap(err, "failed to create workspace temporary directory")
	}
	return dir, true, nil
}
