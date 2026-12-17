// Package shell provides an eino tool that executes shell commands in an
// isolated backend. The Dagger engine backend runs commands in OCI container
// snapshots selected by project profile. It gives LLM agents a sandboxed shell
// without touching the host filesystem or the agent process environment.
//
// The tool implements both tool.InvokableTool and tool.StreamableTool.
package shell

import (
	"regexp"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/tool"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/dagger"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/egress"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/profile"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

// Backend identifies the execution environment used by shell_exec.
type Backend string

const (
	// BackendDagger executes commands in Dagger container snapshots.
	BackendDagger Backend = "dagger"

	// DefaultBackend is used when Config.Backend is empty.
	DefaultBackend Backend = BackendDagger
)

// Config holds configuration for shell tool instances and profiles.
type Config struct {
	BaseImage      string                         `validate:"omitempty" jsonschema:"description=Default OCI base image when no profile matches (Dagger only)"`
	Profiles       map[string]profile.Profile     `validate:"omitempty" jsonschema:"description=Profile overrides keyed by profile name (Dagger only)"`
	Workdir        string                         `validate:"required_without=Workspace" jsonschema:"description=Project workdir mounted into sandbox containers (fallback when no workspace owner/repo is given)"`
	Workspace      *workspace.Layout              `validate:"omitempty" jsonschema:"description=Session workspace layout shared with the GitHub clone tools"`
	NetworkPolicy  *egress.Policy                 `validate:"omitempty" jsonschema:"description=Dagger HTTP egress proxy policy (soft control: raw TCP tools bypass it)"`
	CacheKey       string                         `validate:"omitempty" jsonschema:"description=Dagger cache volume key prefix for shared installs"`
	RegistryAuth   map[string]dagger.RegistryAuth `validate:"omitempty" jsonschema:"description=Dagger registry auth credentials keyed by hostname"`
	Blocklist      []string                       `validate:"omitempty" jsonschema:"description=Additional command blocklist patterns appended to the defaults"`
	DefaultTimeout time.Duration                  `validate:"omitempty" jsonschema:"description=Default timeout for command execution"`
	SessionIdleTTL time.Duration                  `validate:"omitempty,gte=0" jsonschema:"description=Idle TTL for cached Dagger session containers (default 1h)"`

	Backend        Backend `json:"backend,omitempty" validate:"omitempty,oneof=dagger" jsonschema:"description=Execution backend: dagger"`
	MaxOutputBytes int     `json:"maxOutputBytes,omitempty" validate:"omitempty,gte=1024,lte=10485760" jsonschema:"description=Maximum bytes per stream presented to the LLM; zero preserves unlimited output"`
	MaxOutputLines int     `json:"maxOutputLines,omitempty" validate:"omitempty,gte=10,lte=10000" jsonschema:"description=Maximum lines per stream presented to the LLM; zero preserves unlimited output"`
}

// Params defines the parameters for shell command execution.
type Params struct {
	Command           []string `json:"command" validate:"required,min=1" jsonschema:"(required) The command to execute as an array of strings"`
	Stdin             string   `json:"stdin,omitempty" validate:"omitempty" jsonschema:"(optional) Text to pipe to the command's standard input (stdin)"`
	Profile           string   `json:"profile,omitempty" validate:"omitempty" jsonschema:"(optional) Profile name to override default container image"`
	Owner             string   `json:"owner,omitempty" validate:"omitempty" jsonschema:"(optional) Repository owner; resolves the session workspace when set with repo"`
	Repo              string   `json:"repo,omitempty" validate:"omitempty" jsonschema:"(optional) Repository name; resolves the session workspace when set with owner"`
	PersistChanges    bool     `json:"persistChanges,omitempty" jsonschema:"(optional) If true, export container /workspace changes back to the host (excluding .git). Default false: the exec is throwaway."`
	DryRun            bool     `json:"dryRun,omitempty" jsonschema:"(optional) If true, preview the command without executing"`
	FilterPattern     string   `json:"filterPattern,omitempty" validate:"omitempty" jsonschema:"(optional) A Go RE2 regex applied on each stdout line. RE2 does NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or backreferences — such patterns return an error. Example: 'error|panic'. Invalid regex returns an error."`
	Timeout           string   `json:"timeout,omitempty" validate:"omitempty,duration" jsonschema:"(optional) Timeout duration string (e.g. '30s', '5m')"`
	AllowLocalNetwork *bool    `json:"allowLocalNetwork,omitempty" jsonschema:"(optional) Override to allow local network access for this call (Dagger only)"`
}

// RawExecParams is a trusted, gate-free shell execution request used by the
// pipe tool (and future compositors). It applies the blocklist and resolves the
// profile, but skips dry-run and output filtering — the composing caller owns
// those. It is NOT intended for direct end-user invocation.
type RawExecParams struct {
	Command        []string      // required, non-empty
	Profile        string        // optional; "" means auto-detect
	Stdin          string        // optional text piped to the command
	Timeout        time.Duration // <= 0 falls back to Config.DefaultTimeout / defaultExecTimeout
	Owner          string        // optional; resolves the session workspace when set with Repo
	Repo           string        // optional; resolves the session workspace when set with Owner
	PersistChanges bool          // optional; export container changes back to the host
}

// execRequest is the backend-neutral execution request built by runInWorkspace.
type execRequest struct {
	// Key identifies the cached sandbox session and its workspace bookkeeping.
	Key sessionKey
	// WorkspacePath is the workspace directory mounted into the sandbox; it is
	// also the working directory of the executed command.
	WorkspacePath string
	// Command is the validated, non-blocklisted argv to execute.
	Command []string
	// Stdin is piped to the command's standard input.
	Stdin string
	// PersistChanges exports sandbox changes back to the host (Dagger only).
	PersistChanges bool
	// CaptureLimit bounds the retained bytes per stream; zero means the
	// backend legacy (unbounded) behavior.
	CaptureLimit int
}

// execResult is the backend-neutral command outcome. Non-zero exit codes are
// data, not errors. The Truncated/Total metadata describes capture limits.
type execResult struct {
	Stdout          []byte
	Stderr          []byte
	ExitCode        int
	StdoutTruncated bool
	StderrTruncated bool
	StdoutTotal     int64
	StderrTotal     int64
}

// Tool is an eino tool for executing shell commands.
type Tool struct {
	invokable  tool.InvokableTool
	streamable tool.StreamableTool
	backend    backend
	cfg        *Config
	blocklist  []*regexp.Regexp
	resolver   *profile.Resolver
	sessions   *sessionManager

	lifecycleMu sync.RWMutex
	closed      bool
	closeErr    error
}
