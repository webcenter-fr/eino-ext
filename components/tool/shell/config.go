// Package shell provides an eino tool that executes shell commands in an
// isolated backend. The Kubernetes backend runs commands in one pre-deployed
// sidecar container through pods/exec; the Dagger backend runs them in OCI
// container snapshots selected by project profile. Both keep the command out of
// the agent process and filesystem.
//
// The tool implements both tool.InvokableTool and tool.StreamableTool.
package shell

import (
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/dagger"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/egress"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/profile"
	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

const (
	// defaultExecTimeout bounds one command when neither the call nor the
	// config sets a timeout.
	defaultExecTimeout = 5 * time.Minute
	// defaultKubernetesMaxOutputBytes and defaultKubernetesMaxOutputLines bound
	// what the model sees per stream on the Kubernetes backend.
	defaultKubernetesMaxOutputBytes = 64 * 1024
	defaultKubernetesMaxOutputLines = 500
	// defaultKubernetesMaxCaptureBytes bounds the retained bytes per stream
	// while the rest of the output keeps draining.
	defaultKubernetesMaxCaptureBytes = 1 << 20
	// defaultKubernetesMaxConcurrentExec bounds concurrent execs per Tool.
	defaultKubernetesMaxConcurrentExec = 4
	// defaultKubernetesContainer and defaultAgentContainer are the container
	// names assumed when the environment does not override them.
	defaultKubernetesContainer = "shell"
	defaultAgentContainer      = "agent"
	// defaultKubernetesWorkdir is the shared volume mount point used when no
	// workdir or workspace is configured on Kubernetes.
	defaultKubernetesWorkdir = "/workspace"
)

// Backend identifies the execution environment used by shell_exec.
type Backend string

const (
	// BackendDagger executes commands in Dagger container snapshots.
	BackendDagger Backend = "dagger"
	// BackendKubernetes executes commands in one pre-deployed Kubernetes
	// sidecar container through pods/exec.
	BackendKubernetes Backend = "kubernetes"

	// DefaultBackend is used when Config.Backend is empty. It is the
	// Kubernetes sidecar: the tool fails closed off-cluster instead of silently
	// selecting another backend, and Dagger is an explicit opt-in.
	DefaultBackend Backend = BackendKubernetes
)

// Config holds configuration for shell tool instances and profiles.
type Config struct {
	BaseImage      string                         `validate:"omitempty,excluded_if=Backend kubernetes" jsonschema:"description=Default OCI base image when no profile matches (Dagger only)"`
	Profiles       map[string]profile.Profile     `validate:"omitempty,excluded_if=Backend kubernetes" jsonschema:"description=Profile overrides keyed by profile name (Dagger only)"`
	Workdir        string                         `validate:"required_without=Workspace" jsonschema:"description=Workspace directory shared with the selected backend; defaults to /workspace on Kubernetes and is required on Dagger without Workspace"`
	Workspace      *workspace.Layout              `validate:"omitempty" jsonschema:"description=Session workspace layout shared with the file and GitHub tools"`
	NetworkPolicy  *egress.Policy                 `validate:"omitempty,excluded_if=Backend kubernetes" jsonschema:"description=Dagger HTTP egress proxy policy (soft control: raw TCP tools bypass it; Dagger only)"`
	CacheKey       string                         `validate:"omitempty,excluded_if=Backend kubernetes" jsonschema:"description=Dagger cache volume key prefix (Dagger only)"`
	RegistryAuth   map[string]dagger.RegistryAuth `validate:"omitempty,excluded_if=Backend kubernetes" jsonschema:"description=Dagger registry auth credentials keyed by hostname (Dagger only)"`
	Blocklist      []string                       `validate:"omitempty" jsonschema:"description=Additional command blocklist patterns appended to the defaults"`
	DefaultTimeout time.Duration                  `validate:"omitempty,gt=0" jsonschema:"description=Default timeout for command execution"`
	SessionIdleTTL time.Duration                  `validate:"omitempty,gte=0,excluded_if=Backend kubernetes" jsonschema:"description=Idle TTL for cached Dagger session containers (default 1h; Dagger only)"`

	Backend        Backend           `json:"backend,omitempty" validate:"omitempty,oneof=dagger kubernetes" jsonschema:"description=Execution backend: kubernetes (default) or dagger (explicit opt-in)"`
	Kubernetes     *KubernetesConfig `json:"kubernetes,omitempty" validate:"required_if=Backend kubernetes,excluded_if=Backend dagger" jsonschema:"description=Kubernetes sidecar target and execution limits; required for the Kubernetes backend and forbidden for Dagger"`
	MaxOutputBytes int               `json:"maxOutputBytes,omitempty" validate:"omitempty,gte=1024,lte=10485760" jsonschema:"description=Maximum bytes per stream presented to the LLM; zero preserves unlimited output"`
	MaxOutputLines int               `json:"maxOutputLines,omitempty" validate:"omitempty,gte=10,lte=10000" jsonschema:"description=Maximum lines per stream presented to the LLM; zero preserves unlimited output"`

	// ExecutionAuthorizer authorizes real execution of every command the
	// classifier marks gated. It is not serialized: hosts set it in code.
	ExecutionAuthorizer toolkitsafety.ExecutionAuthorizer `json:"-" validate:"-" jsonschema:"-"`
}

// KubernetesConfig identifies one administrator-owned agent/sidecar pair. The
// model can never choose the Pod, namespace, container, or identity.
//
// Namespace and PodName default from POD_NAMESPACE and POD_NAME/HOSTNAME.
// Container defaults from SHELL_CONTAINER_NAME or "shell"; AgentContainer
// defaults from AGENT_CONTAINER_NAME or "agent".
type KubernetesConfig struct {
	Namespace          string `json:"namespace,omitempty" validate:"required,hostname_rfc1123,max=63" jsonschema:"description=Namespace of the agent Pod; no LLM override"`
	PodName            string `json:"podName,omitempty" validate:"required,max=253" jsonschema:"description=Name of the agent Pod; no LLM override"`
	Container          string `json:"container,omitempty" validate:"required,hostname_rfc1123,max=63" jsonschema:"description=Name of the shell sidecar container (default shell)"`
	AgentContainer     string `json:"agentContainer,omitempty" validate:"required,hostname_rfc1123,max=63,nefield=Container" jsonschema:"description=Name of the agent container sharing the workspace mount (default agent; must differ from container)"`
	MaxConcurrentExecs int    `json:"maxConcurrentExecs,omitempty" validate:"omitempty,gte=1,lte=32" jsonschema:"description=Maximum concurrent exec calls per Tool (default 4)"`
	MaxCaptureBytes    int    `json:"maxCaptureBytes,omitempty" validate:"omitempty,gte=65536,lte=10485760" jsonschema:"description=Maximum captured bytes per stdout/stderr stream (default 1048576; RawExec fails rather than silently truncating)"`

	// RESTConfig authenticates the API and the remotecommand streams. A nil
	// value uses the in-cluster configuration.
	RESTConfig *rest.Config `json:"-" validate:"-" jsonschema:"-"`
	// Clientset optionally supplies a prebuilt client for a custom transport or
	// for tests. A RESTConfig is still required for remotecommand.
	Clientset kubernetes.Interface `json:"-" validate:"-" jsonschema:"-"`
}

// envOr returns the environment value for key, or fallback when it is unset or
// empty.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// Params defines the parameters for shell command execution.
type Params struct {
	Command           []string `json:"command" validate:"required,min=1" jsonschema:"(required) The command to execute as an array of strings"`
	Stdin             string   `json:"stdin,omitempty" validate:"omitempty" jsonschema:"(optional) Text to pipe to the command's standard input (stdin)"`
	Profile           string   `json:"profile,omitempty" validate:"omitempty" jsonschema:"(optional) Profile name to override the default container image (Dagger only)"`
	Owner             string   `json:"owner,omitempty" validate:"omitempty" jsonschema:"(optional) Repository owner; resolves the session workspace when set with repo"`
	Repo              string   `json:"repo,omitempty" validate:"omitempty" jsonschema:"(optional) Repository name; resolves the session workspace when set with owner"`
	PersistChanges    bool     `json:"persistChanges,omitempty" jsonschema:"(optional) Dagger only: if true, export container /workspace changes back to the host (excluding .git). Unsupported on Kubernetes, where volume writes are live."`
	DryRun            bool     `json:"dryRun,omitempty" jsonschema:"(optional) If true, preview the command without executing"`
	Confirmed         bool     `json:"confirmed,omitempty" jsonschema:"(optional) Required (with host authorization) to execute a command classified as gated; safe read-only commands ignore it"`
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
