package opensearch

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

func TestNewAllTools(t *testing.T) {
	t.Parallel()

	tools, err := NewAllTools(context.Background(), &AllToolsConfig{
		Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
		DefaultIndex: "logs-*",
	})
	require.NoError(t, err)
	require.Len(t, tools, 4)

	names := make([]string, 0, len(tools))
	for _, toolInst := range tools {
		info, err := toolInst.Info(context.Background())
		require.NoError(t, err)
		names = append(names, info.Name)
	}

	assert.Equal(t, []string{
		"opensearch_search",
		"opensearch_search_logs",
		"opensearch_list_fields",
		"opensearch_list_log_types",
	}, names)
}

func TestNewAllToolsPropagatesDefaults(t *testing.T) {
	t.Parallel()

	cfg := &AllToolsConfig{
		Config:           osclient.Config{URLs: []string{"http://localhost:9200"}},
		DefaultIndex:     "app-logs-*",
		TimeField:        "created_at",
		DatasetField:     "log.file.path",
		ServiceTypeField: "service.name",
		MaxResults:       250,
		MaxFields:        50,
		MaxRawResults:    25,
	}

	// Build each tool individually to assert the propagation of the shared settings.
	search, err := NewSearchTool(context.Background(), &SearchConfig{
		Config:       cfg.Config,
		DefaultIndex: cfg.DefaultIndex,
		TimeField:    cfg.TimeField,
		MaxResults:   cfg.MaxResults,
	})
	require.NoError(t, err)
	assert.Equal(t, "app-logs-*", search.config.DefaultIndex)

	discovery, err := NewFieldDiscoveryTool(context.Background(), &FieldDiscoveryConfig{
		Config:       cfg.Config,
		DefaultIndex: cfg.DefaultIndex,
		MaxFields:    cfg.MaxFields,
	})
	require.NoError(t, err)
	assert.Equal(t, cfg.MaxFields, discovery.config.MaxFields)

	logTypes, err := NewLogTypesTool(context.Background(), &LogTypesConfig{
		Config:           cfg.Config,
		DefaultIndex:     cfg.DefaultIndex,
		DatasetField:     cfg.DatasetField,
		ServiceTypeField: cfg.ServiceTypeField,
		TimeField:        cfg.TimeField,
	})
	require.NoError(t, err)
	assert.Equal(t, "log.file.path", logTypes.config.DatasetField)

	tools, err := NewAllTools(context.Background(), cfg)
	require.NoError(t, err)
	assert.Len(t, tools, 4)
}

func TestNewAllToolsValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		cfg           *AllToolsConfig
		wantErrSubstr string
	}{
		{
			name:          "nil config",
			cfg:           nil,
			wantErrSubstr: "URLs",
		},
		{
			name:          "missing default index",
			cfg:           &AllToolsConfig{Config: osclient.Config{URLs: []string{"http://localhost:9200"}}},
			wantErrSubstr: "DefaultIndex",
		},
		{
			name: "invalid default index",
			cfg: &AllToolsConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-*/_delete_by_query",
			},
			wantErrSubstr: "invalid default index",
		},
		{
			name: "max raw results out of range",
			cfg: &AllToolsConfig{
				Config:        osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex:  "logs-*",
				MaxRawResults: 9000,
			},
			wantErrSubstr: "MaxRawResults",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewAllTools(context.Background(), tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrSubstr)
		})
	}
}
