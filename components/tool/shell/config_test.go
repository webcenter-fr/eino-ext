package shell

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

func TestResolveBackend(t *testing.T) {
	tests := []struct {
		name     string
		selected Backend
		want     Backend
	}{
		{name: "empty selects the default", selected: "", want: DefaultBackend},
		{name: "explicit dagger", selected: BackendDagger, want: BackendDagger},
		{name: "unknown value is preserved for validation", selected: Backend("bogus"), want: Backend("bogus")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ResolveBackend(tt.selected))
		})
	}

	assert.Equal(t, BackendDagger, DefaultBackend)
}

func TestNormalizeConfigDefaults(t *testing.T) {
	t.Run("nil config applies the defaults", func(t *testing.T) {
		cfg, err := normalizeConfig(nil)
		require.Error(t, err, "a nil config has no workdir and must fail closed")
		assert.Contains(t, err.Error(), "workdir or workspace")

		cfg, err = normalizeConfig(&Config{Workdir: "/srv/project"})
		require.NoError(t, err)
		assert.Equal(t, DefaultBackend, cfg.Backend)
		assert.Equal(t, defaultExecTimeout, cfg.DefaultTimeout)
	})

	t.Run("explicit backend is preserved", func(t *testing.T) {
		cfg, err := normalizeConfig(&Config{Workdir: "/srv/project", Backend: BackendDagger})
		require.NoError(t, err)
		assert.Equal(t, BackendDagger, cfg.Backend)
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
			cfg:     &Config{Workdir: "/srv/project", Backend: Backend("podman")},
			wantErr: "must be one of",
		},
		{
			name:    "missing workdir",
			cfg:     &Config{},
			wantErr: "workdir or workspace",
		},
		{
			name: "unsafe workspace root",
			cfg: &Config{
				Workspace: &workspace.Layout{Root: "/", SessionKey: "session"},
			},
			wantErr: "root",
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
		Workdir:        "/srv/project",
		Workspace:      layout,
		Blocklist:      []string{`\bdd\b`},
		DefaultTimeout: 0,
	}

	normalized, err := normalizeConfig(cfg)
	require.NoError(t, err)

	assert.Empty(t, cfg.Backend, "the caller backend selection must not be rewritten")
	assert.Zero(t, cfg.DefaultTimeout, "the caller timeout must not be rewritten")
	assert.Empty(t, layout.SessionKey, "the caller layout must not be normalized in place")
	assert.Equal(t, DefaultBackend, normalized.Backend)
	assert.Equal(t, defaultExecTimeout, normalized.DefaultTimeout)
	assert.Equal(t, []string{`\bdd\b`}, cfg.Blocklist)
}

func TestNormalizeConfigNormalizesWorkspace(t *testing.T) {
	cfg, err := normalizeConfig(&Config{Workspace: &workspace.Layout{Root: t.TempDir()}})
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
