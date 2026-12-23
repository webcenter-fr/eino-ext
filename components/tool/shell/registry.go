package shell

import (
	"context"
	_ "embed"
	"io"
	"os"
	"regexp"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	safetymw "github.com/webcenter-fr/eino-ext/components/middleware/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/profile"
	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

//go:embed prompts/shell_description.md
var shellDescription string

//go:embed prompts/shell_dagger.md
var shellDaggerDescription string

//go:embed prompts/shell_kubernetes.md
var shellKubernetesDescription string

var (
	_ tool.InvokableTool  = (*Tool)(nil)
	_ tool.StreamableTool = (*Tool)(nil)
	_ io.Closer           = (*Tool)(nil)
)

// ResolveBackend returns the effective backend for a configured selection. An
// empty selection resolves to DefaultBackend; any other value is returned
// unchanged so validation rejects unknown backends with an actionable message.
func ResolveBackend(selected Backend) Backend {
	if selected == "" {
		return DefaultBackend
	}
	return selected
}

// normalizeConfig resolves the effective backend, applies backend-specific
// defaults, and validates the result. It never mutates the caller's config: the
// returned value is always a copy.
func normalizeConfig(cfg *Config) (*Config, error) {
	normalized := &Config{}
	if cfg != nil {
		*normalized = *cfg
	}
	normalized.Backend = ResolveBackend(normalized.Backend)

	if normalized.DefaultTimeout == 0 {
		normalized.DefaultTimeout = defaultExecTimeout
	}
	if normalized.Workspace != nil {
		layout, err := workspace.NewLayout(normalized.Workspace)
		if err != nil {
			return nil, err
		}
		normalized.Workspace = layout
	}

	if normalized.Backend == BackendKubernetes {
		applyKubernetesDefaults(normalized)
		if err := validateKubernetesTarget(normalized); err != nil {
			return nil, err
		}
		if err := rejectDaggerOnlyOptions(normalized); err != nil {
			return nil, err
		}
	}

	if normalized.Workdir == "" && normalized.Workspace == nil {
		return nil, errors.New("workdir or workspace is required: set Config.Workdir to the shared workspace directory or Config.Workspace to share the session workspace")
	}

	if err := validate.Struct(normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

// applyKubernetesDefaults expands the target sub-config, applies its defaults,
// and defaults the workspace to the shared volume mount point.
func applyKubernetesDefaults(cfg *Config) {
	if cfg.Kubernetes == nil {
		cfg.Kubernetes = &KubernetesConfig{}
	} else {
		target := *cfg.Kubernetes
		cfg.Kubernetes = &target
	}

	target := cfg.Kubernetes
	if target.Namespace == "" {
		target.Namespace = os.Getenv("POD_NAMESPACE")
	}
	if target.PodName == "" {
		target.PodName = envOr("POD_NAME", os.Getenv("HOSTNAME"))
	}
	if target.Container == "" {
		target.Container = envOr("SHELL_CONTAINER_NAME", defaultKubernetesContainer)
	}
	if target.AgentContainer == "" {
		target.AgentContainer = envOr("AGENT_CONTAINER_NAME", defaultAgentContainer)
	}
	if target.MaxConcurrentExecs == 0 {
		target.MaxConcurrentExecs = defaultKubernetesMaxConcurrentExec
	}
	if target.MaxCaptureBytes == 0 {
		target.MaxCaptureBytes = defaultKubernetesMaxCaptureBytes
	}

	if cfg.MaxOutputBytes == 0 {
		cfg.MaxOutputBytes = defaultKubernetesMaxOutputBytes
	}
	if cfg.MaxOutputLines == 0 {
		cfg.MaxOutputLines = defaultKubernetesMaxOutputLines
	}

	if cfg.Workdir == "" && cfg.Workspace == nil {
		cfg.Workdir = defaultKubernetesWorkdir
	}
}

// rejectDaggerOnlyOptions fails with an actionable message when a Dagger-only
// setting is present on the Kubernetes backend, instead of silently ignoring it.
func rejectDaggerOnlyOptions(cfg *Config) error {
	var offending []string
	if cfg.BaseImage != "" {
		offending = append(offending, "BaseImage")
	}
	if len(cfg.Profiles) > 0 {
		offending = append(offending, "Profiles")
	}
	if cfg.NetworkPolicy != nil {
		offending = append(offending, "NetworkPolicy")
	}
	if cfg.CacheKey != "" {
		offending = append(offending, "CacheKey")
	}
	if len(cfg.RegistryAuth) > 0 {
		offending = append(offending, "RegistryAuth")
	}
	if cfg.SessionIdleTTL != 0 {
		offending = append(offending, "SessionIdleTTL")
	}
	if len(offending) == 0 {
		return nil
	}

	return errors.Append(
		ErrUnsupportedBackendOption,
		errors.Errorf(
			"%s cannot be used with the Kubernetes sidecar backend, which runs a fixed image owned by the platform: remove %s or select BackendDagger explicitly",
			strings.Join(offending, ", "), pluralize("it", "them", len(offending)),
		),
	)
}

// pluralize picks a pronoun for a count.
func pluralize(singular, plural string, count int) string {
	if count == 1 {
		return singular
	}
	return plural
}

// validateKubernetesTarget reports actionable errors for a missing or unsafe
// Kubernetes target before any client is created.
func validateKubernetesTarget(cfg *Config) error {
	target := cfg.Kubernetes
	if target == nil {
		return errors.New("the Kubernetes shell backend requires Config.Kubernetes")
	}
	if target.AgentContainer == target.Container {
		return errors.Errorf("Config.Kubernetes.AgentContainer (%q) must differ from Container: the agent and the shell sidecar are separate containers sharing the workspace volume", target.AgentContainer)
	}
	if target.Namespace == "" || target.PodName == "" {
		return errors.New("no Kubernetes sidecar target is configured: set Config.Kubernetes.Namespace and PodName, the POD_NAMESPACE and POD_NAME (or HOSTNAME) environment variables, or select BackendDagger explicitly with Workdir")
	}
	// The pod name becomes a path segment of the pods/exec URL. client-go
	// rejects path-unsafe names late, at request time; validating the DNS
	// subdomain shape here turns that into an actionable construction error.
	if !isDNSSubdomain(target.PodName) {
		return errors.Errorf("Config.Kubernetes.PodName %q is not a valid pod name: use a DNS subdomain (lowercase alphanumeric segments of at most 63 characters separated by dots, at most 253 characters in total)", target.PodName)
	}

	// On Kubernetes there is exactly one shared mount root: the session
	// directories resolved from Workspace.Root must stay inside the root the
	// Pod mounts, so a contradictory pair fails here instead of failing every
	// exec with an obscure path-escape error.
	if cfg.Workspace != nil && cfg.Workdir != "" && cfg.Workdir != cfg.Workspace.Root {
		return errors.Errorf("Config.Workdir %q and Config.Workspace.Root %q must be the same shared mount path on Kubernetes: mount that volume read-write at that exact path in both the agent and the shell containers", cfg.Workdir, cfg.Workspace.Root)
	}

	root := cfg.Workdir
	if root == "" && cfg.Workspace != nil {
		root = cfg.Workspace.Root
	}
	if err := fileutil.ValidateRootDir(root); err != nil {
		return errors.Wrap(err, "invalid Kubernetes workspace root")
	}
	return nil
}

// dnsSubdomainPattern matches a Kubernetes DNS subdomain: dot-separated DNS
// labels, which is the syntax valid for Pod names.
var dnsSubdomainPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$`)

// isDNSSubdomain reports whether name is a valid DNS subdomain (a valid Pod
// name): at most 253 characters, dot-separated lowercase DNS labels.
func isDNSSubdomain(name string) bool {
	return len(name) <= 253 && dnsSubdomainPattern.MatchString(name)
}

// descriptionFor returns the embedded tool description: the backend-neutral
// base plus the section describing the selected backend's semantics.
func descriptionFor(b Backend) string {
	if b == BackendDagger {
		return shellDescription + shellDaggerDescription
	}
	return shellDescription + shellKubernetesDescription
}

// compileBlocklist compiles the default blocklist extended with the configured
// patterns. Custom patterns never replace the defaults.
func compileBlocklist(cfg *Config) ([]*regexp.Regexp, error) {
	patterns := make([]string, 0, len(toolkitsafety.DefaultCommandBlocklist)+len(cfg.Blocklist))
	patterns = append(patterns, toolkitsafety.DefaultCommandBlocklist...)
	patterns = append(patterns, cfg.Blocklist...)

	bl, err := toolkitsafety.CompileBlocklist(patterns)
	if err != nil {
		return nil, errors.Wrap(err, "invalid shell command blocklist")
	}
	return bl, nil
}

// NewShellTool creates a new Tool from the given configuration.
func NewShellTool(ctx context.Context, cfg *Config) (*Tool, error) {
	return newShellTool(ctx, cfg, newBackend)
}

// newShellTool is the factory-aware constructor used by tests.
func newShellTool(ctx context.Context, cfg *Config, factory backendFactory) (*Tool, error) {
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	bl, err := compileBlocklist(normalized)
	if err != nil {
		return nil, err
	}

	b, sessions, err := factory(ctx, normalized)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, errors.New("shell backend factory returned no backend")
	}
	if sessions == nil {
		sessions = newSessionManager(nil, normalized)
	}

	st := &Tool{
		backend:   b,
		cfg:       normalized,
		blocklist: bl,
		resolver:  profile.NewResolver(),
		sessions:  sessions,
	}

	description := descriptionFor(normalized.Backend)
	invokable, err := utils.InferTool("shell_exec", description, st.Invoke)
	if err != nil {
		_ = b.Close()
		return nil, errors.Wrap(err, "failed to create invokable tool")
	}
	st.invokable = invokable

	streamable, err := utils.InferStreamTool("shell_exec", description, st.InvokeAsStream)
	if err != nil {
		_ = b.Close()
		return nil, errors.Wrap(err, "failed to create streamable tool")
	}
	st.streamable = streamable

	return st, nil
}

// NewShellToolsForProfiles creates Tools for each configured profile.
func NewShellToolsForProfiles(ctx context.Context, cfg *Config) (map[string]*Tool, error) {
	return newShellToolsForProfiles(ctx, cfg, newBackend)
}

// newShellToolsForProfiles is the factory-aware profile constructor used by
// tests.
func newShellToolsForProfiles(ctx context.Context, cfg *Config, factory backendFactory) (map[string]*Tool, error) {
	if cfg == nil {
		return nil, errors.New("config is nil")
	}

	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	if ResolveBackend(normalized.Backend) != BackendDagger {
		t, err := newShellTool(ctx, normalized, factory)
		if err != nil {
			return nil, err
		}
		return map[string]*Tool{"default": t}, nil
	}

	workdir := normalized.Workdir
	if workdir == "" && normalized.Workspace != nil {
		workdir = normalized.Workspace.Root
	}
	profiles, err := profile.NewResolver().Resolve(ctx, workdir)
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve profiles")
	}

	tools := make(map[string]*Tool, len(profiles))
	for _, p := range profiles {
		profileCfg := *normalized
		profileCfg.BaseImage = p.BaseImage
		t, err := newShellTool(ctx, &profileCfg, factory)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create shell tool for profile %q", p.Name)
		}
		tools[p.Name] = t
	}

	return tools, nil
}

// WriteToolNames returns the tool names of all shell write tools.
//
// It returns nil on purpose: shell_exec is a *conditionally gated* tool, not a
// blanket write tool. It is therefore not gated by the safety middleware, but
// its Invoke/InvokeAsStream enforce the dry-run/confirmed + ExecutionAuthorizer
// gate internally (safety.GateExecution) for every command the classifier
// (safety.ClassifyCommand) marks gated. Safe read-only commands (ls, cat, grep,
// find without -delete, sed without -i, ...) run without any gate. See
// Config.ExecutionAuthorizer and NewAllToolsWithSafety.
//
// The regex command blocklist remains enforced on every execution as
// defense-in-depth; it is not the authorization boundary.
func WriteToolNames() []string {
	return nil
}

// withExecutionAuthorizer forwards the safety middleware's ExecutionAuthorizer
// onto the shell config when the caller did not set one, without mutating the
// caller's config.
func withExecutionAuthorizer(cfg *Config, safetyCfg *safetymw.Config) *Config {
	if cfg == nil || safetyCfg == nil || safetyCfg.ExecutionAuthorizer == nil || cfg.ExecutionAuthorizer != nil {
		return cfg
	}
	forwarded := *cfg
	forwarded.ExecutionAuthorizer = safetyCfg.ExecutionAuthorizer
	return &forwarded
}

// NewAllToolsWithSafety creates all shell tools with a pre-configured safety middleware.
func NewAllToolsWithSafety(ctx context.Context, cfg *Config, safetyCfg *safetymw.Config) ([]tool.InvokableTool, *safetymw.Middleware, error) {
	return newAllToolsWithSafety(ctx, cfg, safetyCfg, newBackend)
}

// newAllToolsWithSafety is the factory-aware variant used by tests.
func newAllToolsWithSafety(ctx context.Context, cfg *Config, safetyCfg *safetymw.Config, factory backendFactory) ([]tool.InvokableTool, *safetymw.Middleware, error) {
	shellTool, err := newShellTool(ctx, withExecutionAuthorizer(cfg, safetyCfg), factory)
	if err != nil {
		return nil, nil, err
	}

	tools := []tool.InvokableTool{shellTool}

	if safetyCfg == nil {
		safetyCfg = &safetymw.Config{}
	}
	if len(safetyCfg.WriteToolNames) == 0 {
		safetyCfg.WriteToolNames = WriteToolNames()
	}

	mw, err := safetymw.New(safetyCfg)
	if err != nil {
		return nil, nil, err
	}

	return tools, mw, nil
}
