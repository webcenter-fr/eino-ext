package shell

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/dagger"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/egress"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/profile"
	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

// setInClusterTarget sets the environment variables a sidecar Pod provides.
func setInClusterTarget(t *testing.T) {
	t.Helper()
	t.Setenv("POD_NAMESPACE", "agents")
	t.Setenv("POD_NAME", "agent-0")
	t.Setenv("SHELL_CONTAINER_NAME", "")
	t.Setenv("AGENT_CONTAINER_NAME", "")
}

func TestResolveBackend(t *testing.T) {
	tests := []struct {
		name     string
		selected Backend
		want     Backend
	}{
		{name: "empty selects the default", selected: "", want: DefaultBackend},
		{name: "explicit dagger", selected: BackendDagger, want: BackendDagger},
		{name: "explicit kubernetes", selected: BackendKubernetes, want: BackendKubernetes},
		{name: "unknown value is preserved for validation", selected: Backend("bogus"), want: Backend("bogus")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ResolveBackend(tt.selected))
		})
	}

	assert.Equal(t, BackendKubernetes, DefaultBackend, "Kubernetes is the default backend")
}

func TestNormalizeConfigKubernetesDefaults(t *testing.T) {
	setInClusterTarget(t)

	cfg, err := normalizeConfig(&Config{})
	require.NoError(t, err)

	assert.Equal(t, BackendKubernetes, cfg.Backend)
	assert.Equal(t, defaultKubernetesWorkdir, cfg.Workdir)
	assert.Equal(t, defaultExecTimeout, cfg.DefaultTimeout)
	assert.Equal(t, defaultKubernetesMaxOutputBytes, cfg.MaxOutputBytes)
	assert.Equal(t, defaultKubernetesMaxOutputLines, cfg.MaxOutputLines)
	require.NotNil(t, cfg.Kubernetes)
	assert.Equal(t, "agents", cfg.Kubernetes.Namespace)
	assert.Equal(t, "agent-0", cfg.Kubernetes.PodName)
	assert.Equal(t, defaultKubernetesContainer, cfg.Kubernetes.Container)
	assert.Equal(t, defaultAgentContainer, cfg.Kubernetes.AgentContainer)
	assert.Equal(t, defaultKubernetesMaxConcurrentExec, cfg.Kubernetes.MaxConcurrentExecs)
	assert.Equal(t, defaultKubernetesMaxCaptureBytes, cfg.Kubernetes.MaxCaptureBytes)
}

func TestNormalizeConfigKubernetesContainerOverrides(t *testing.T) {
	setInClusterTarget(t)
	t.Setenv("SHELL_CONTAINER_NAME", "tools")
	t.Setenv("AGENT_CONTAINER_NAME", "orchestrator")

	cfg, err := normalizeConfig(&Config{})
	require.NoError(t, err)
	assert.Equal(t, "tools", cfg.Kubernetes.Container)
	assert.Equal(t, "orchestrator", cfg.Kubernetes.AgentContainer)
}

func TestNormalizeConfigKubernetesPodNameFallsBackToHostname(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "agents")
	t.Setenv("POD_NAME", "")
	t.Setenv("HOSTNAME", "agent-from-hostname")

	cfg, err := normalizeConfig(&Config{})
	require.NoError(t, err)
	assert.Equal(t, "agent-from-hostname", cfg.Kubernetes.PodName)
}

func TestNormalizeConfigKubernetesRequiresTarget(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("POD_NAME", "")
	t.Setenv("HOSTNAME", "")

	_, err := normalizeConfig(&Config{})
	require.Error(t, err, "the default backend must fail closed without a target")
	assert.Contains(t, err.Error(), "POD_NAMESPACE")
	assert.Contains(t, err.Error(), "BackendDagger")
}

func TestNormalizeConfigKubernetesTargetValidation(t *testing.T) {
	setInClusterTarget(t)

	t.Run("pod name must be a DNS subdomain", func(t *testing.T) {
		for _, podName := range []string{"../other/pods/victim", "Agent-0", "agent 0", "agent_0"} {
			_, err := normalizeConfig(&Config{
				Workdir:    "/workspace",
				Kubernetes: &KubernetesConfig{Namespace: "agents", PodName: podName},
			})
			require.Error(t, err, "pod name %q must be rejected at construction", podName)
			assert.Contains(t, err.Error(), "valid pod name")
		}
	})

	t.Run("dotted statefulset-style pod name is accepted", func(t *testing.T) {
		cfg, err := normalizeConfig(&Config{
			Workdir:    "/workspace",
			Kubernetes: &KubernetesConfig{Namespace: "agents", PodName: "web-0.web.agents.svc.cluster.local"},
		})
		require.NoError(t, err)
		assert.Equal(t, "web-0.web.agents.svc.cluster.local", cfg.Kubernetes.PodName)
	})

	t.Run("workdir must match the workspace root", func(t *testing.T) {
		_, err := normalizeConfig(&Config{
			Workdir:    "/mnt/ws",
			Workspace:  &workspace.Layout{Root: "/workspace"},
			Kubernetes: &KubernetesConfig{Namespace: "agents", PodName: "agent-0"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be the same shared mount path")
		assert.Contains(t, err.Error(), "/mnt/ws")
		assert.Contains(t, err.Error(), "/workspace")
	})

	t.Run("workdir equal to the workspace root is accepted", func(t *testing.T) {
		_, err := normalizeConfig(&Config{
			Workdir:    "/workspace",
			Workspace:  &workspace.Layout{Root: "/workspace"},
			Kubernetes: &KubernetesConfig{Namespace: "agents", PodName: "agent-0"},
		})
		require.NoError(t, err)
	})
}

func TestNormalizeConfigKubernetesRejectsDaggerOnlyFields(t *testing.T) {
	setInClusterTarget(t)

	tests := []struct {
		name string
		cfg  *Config
	}{
		{name: "base image", cfg: &Config{BaseImage: "golang:1.22"}},
		{name: "profiles", cfg: &Config{Profiles: map[string]profile.Profile{"golang": {Name: "golang", BaseImage: "golang:1.22"}}}},
		{name: "network policy", cfg: &Config{NetworkPolicy: &egress.Policy{}}},
		{name: "cache key", cfg: &Config{CacheKey: "cache"}},
		{name: "registry auth", cfg: &Config{RegistryAuth: map[string]dagger.RegistryAuth{"ghcr.io": {Username: "u", Password: "p"}}}},
		{name: "session idle TTL", cfg: &Config{SessionIdleTTL: time.Hour}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizeConfig(tt.cfg)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrUnsupportedBackendOption)
			assert.Contains(t, err.Error(), "BackendDagger")
		})
	}
}

func TestNormalizeConfigDagger(t *testing.T) {
	t.Run("workdir is still required", func(t *testing.T) {
		_, err := normalizeConfig(&Config{Backend: BackendDagger})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "workdir or workspace")
	})

	t.Run("kubernetes sub-config is rejected", func(t *testing.T) {
		_, err := normalizeConfig(&Config{
			Backend:    BackendDagger,
			Workdir:    "/srv/project",
			Kubernetes: &KubernetesConfig{Namespace: "agents", PodName: "agent-0"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "excluded_if=Backend dagger")
	})

	t.Run("legacy defaults are preserved", func(t *testing.T) {
		cfg, err := normalizeConfig(&Config{Backend: BackendDagger, Workdir: "/srv/project"})
		require.NoError(t, err)
		assert.Equal(t, BackendDagger, cfg.Backend)
		assert.Equal(t, defaultExecTimeout, cfg.DefaultTimeout)
		assert.Zero(t, cfg.MaxOutputBytes, "Dagger keeps unlimited output by default")
		assert.Zero(t, cfg.MaxOutputLines)
		assert.Nil(t, cfg.Kubernetes)
	})
}

func TestNormalizeConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		cfg     *Config
		wantErr string
	}{
		{
			name:    "unknown backend",
			cfg:     &Config{Backend: Backend("podman"), Workdir: "/srv/project"},
			wantErr: "must be one of",
		},
		{
			name:    "same agent and shell container",
			cfg:     &Config{Backend: BackendKubernetes, Workdir: "/workspace", Kubernetes: &KubernetesConfig{Namespace: "agents", PodName: "agent-0", Container: "shell", AgentContainer: "shell"}},
			wantErr: "must differ from",
		},
		{
			name:    "invalid namespace",
			cfg:     &Config{Backend: BackendKubernetes, Workdir: "/workspace", Kubernetes: &KubernetesConfig{Namespace: "Not A Namespace", PodName: "agent-0"}},
			wantErr: "namespace",
		},
		{
			name:    "unsafe workspace root",
			cfg:     &Config{Backend: BackendDagger, Workspace: &workspace.Layout{Root: "/", SessionKey: "session"}},
			wantErr: "root",
		},
		{
			name:    "output limit below the floor",
			cfg:     &Config{Backend: BackendDagger, Workdir: "/srv/project", MaxOutputBytes: 10},
			wantErr: "maxOutputBytes",
		},
		{
			name:    "negative default timeout",
			cfg:     &Config{Backend: BackendDagger, Workdir: "/srv/project", DefaultTimeout: -time.Second},
			wantErr: "DefaultTimeout",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizeConfig(tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestNormalizeConfigDoesNotMutateCaller(t *testing.T) {
	layout := &workspace.Layout{Root: t.TempDir()}
	cfg := &Config{
		Backend:   BackendDagger,
		Workdir:   "/srv/project",
		Workspace: layout,
		Blocklist: []string{`\bdd\b`},
	}

	normalized, err := normalizeConfig(cfg)
	require.NoError(t, err)

	assert.Empty(t, cfg.DefaultTimeout, "the caller timeout must not be rewritten")
	assert.Empty(t, layout.SessionKey, "the caller layout must not be normalized in place")
	assert.NotEmpty(t, normalized.DefaultTimeout)
	assert.Equal(t, []string{`\bdd\b`}, cfg.Blocklist)
}

func TestNormalizeConfigNormalizesWorkspace(t *testing.T) {
	cfg, err := normalizeConfig(&Config{Backend: BackendDagger, Workspace: &workspace.Layout{Root: t.TempDir()}})
	require.NoError(t, err)
	require.NotNil(t, cfg.Workspace)
	assert.NotEmpty(t, cfg.Workspace.SessionKey)
	assert.NotEmpty(t, cfg.Workspace.FallbackSessionSegment)
}

func TestCompileBlocklistExtendsDefaults(t *testing.T) {
	bl, err := compileBlocklist(&Config{Blocklist: []string{`\bkillall\b`}})
	require.NoError(t, err)
	assert.Greater(t, len(bl), len(toolkitsafety.DefaultCommandBlocklist), "custom patterns must extend, never replace, the defaults")

	_, err = compileBlocklist(&Config{Blocklist: []string{"("}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocklist")
}

func TestParseTimeout(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    time.Duration
		wantErr bool
	}{
		{name: "empty uses the default", value: "", want: 0},
		{name: "valid duration", value: "30s", want: 30 * time.Second},
		{name: "malformed", value: "soon", wantErr: true},
		{name: "zero is rejected", value: "0s", wantErr: true},
		{name: "negative is rejected", value: "-1m", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTimeout(tt.value)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
