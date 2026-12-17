package profilesupervisor

import (
	"context"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/components/tool/shell"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/profile"
)

// stubModel satisfies model.BaseChatModel; NewChatModelAgent only needs a
// non-nil model at construction time.
type stubModel struct{}

func (stubModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return schema.AssistantMessage("ok", nil), nil
}

func (stubModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("ok", nil)}), nil
}

// stubTool satisfies tool.BaseTool and records its name.
type stubTool struct {
	name string
}

func (s *stubTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: s.name}, nil
}

func TestNewProfileSupervisor_NilConfig(t *testing.T) {
	_, err := NewProfileSupervisor(context.Background(), nil)
	assert.Error(t, err)
}

func TestNewProfileSupervisor_EmptyWorkdir(t *testing.T) {
	cfg := &SupervisorConfig{Workdir: t.TempDir()}
	_, err := NewProfileSupervisor(context.Background(), cfg)
	assert.Error(t, err)
	require.Contains(t, err.Error(), "Model")
}

// TestNewProfileSupervisor_PinsDaggerPerProfile proves the supervisor keeps
// selecting Dagger images after the shell default backend changed: it must
// create one tool per profile, each with BackendDagger and its own image.
func TestNewProfileSupervisor_PinsDaggerPerProfile(t *testing.T) {
	workdir := t.TempDir()

	var (
		mu      sync.Mutex
		configs []*shell.Config
	)
	factory := func(_ context.Context, cfg *shell.Config) (tool.BaseTool, error) {
		mu.Lock()
		defer mu.Unlock()
		configs = append(configs, cfg)
		return &stubTool{name: "shell_" + cfg.BaseImage}, nil
	}

	agent, err := newProfileSupervisor(context.Background(), &SupervisorConfig{
		Model:   stubModel{},
		Workdir: workdir,
		Profiles: []profile.Profile{
			{Name: "golang", BaseImage: "golang:1.22"},
			{Name: "node", BaseImage: "node:20"},
		},
	}, factory)
	require.NoError(t, err)
	require.NotNil(t, agent)

	require.Len(t, configs, 2, "one shell tool per profile")
	images := make([]string, 0, len(configs))
	for _, cfg := range configs {
		assert.Equal(t, shell.BackendDagger, cfg.Backend, "the supervisor must pin Dagger explicitly")
		assert.Equal(t, workdir, cfg.Workdir)
		images = append(images, cfg.BaseImage)
	}
	assert.ElementsMatch(t, []string{"golang:1.22", "node:20"}, images)
}

func TestNewProfileSupervisor_WrapsFactoryErrors(t *testing.T) {
	factory := func(context.Context, *shell.Config) (tool.BaseTool, error) {
		return nil, assert.AnError
	}

	_, err := newProfileSupervisor(context.Background(), &SupervisorConfig{
		Model:    stubModel{},
		Workdir:  t.TempDir(),
		Profiles: []profile.Profile{{Name: "golang", BaseImage: "golang:1.22"}},
	}, factory)
	require.Error(t, err)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Contains(t, err.Error(), "golang")
}
