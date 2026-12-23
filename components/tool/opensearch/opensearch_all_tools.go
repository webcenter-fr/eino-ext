package opensearch

import (
	"context"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// AllToolsConfig holds the shared configuration used to build every OpenSearch
// log tool at once. The optional fields are propagated to each tool; leaving them
// empty applies the default of the corresponding tool.
type AllToolsConfig struct {
	// OpenSearch connection configuration (URLs, Username, Password, TLSSkipVerify).
	osclient.Config

	// DefaultIndex is the index or index pattern searched by every tool
	// (e.g. "logs-*"). It can be overridden per call with the `indices` parameter.
	DefaultIndex string `validate:"required" jsonschema:"description=Default index or index pattern used by every tool (e.g. logs-*) and overridable per call"`

	// TimeField is the timestamp field used for the date range filters.
	// Defaults to "@timestamp".
	TimeField string `validate:"omitempty" jsonschema:"description=Timestamp field for the date range filters, defaults to @timestamp"`

	// DatasetField is the ECS dataset field. Defaults to "event.dataset".
	DatasetField string `validate:"omitempty" jsonschema:"description=Field holding the log dataset name, defaults to event.dataset"`

	// ServiceTypeField is the ECS service type field. Defaults to "service.type".
	ServiceTypeField string `validate:"omitempty" jsonschema:"description=Field holding the service type, defaults to service.type"`

	// MaxResults is the default maximum number of results of the generic search.
	// Defaults to 100, capped at 10000.
	MaxResults int `validate:"omitempty,min=1,max=10000" jsonschema:"description=Default maximum number of search results, defaults to 100 (capped at 10000)"`

	// MaxFields caps the number of fields returned by the field discovery.
	// Defaults to 1000, capped at 5000.
	MaxFields int `validate:"omitempty,min=1,max=5000" jsonschema:"description=Maximum number of fields returned by the field discovery, defaults to 1000 (capped at 5000)"`

	// MaxRawResults caps the number of raw hits fetched before de-duplication.
	// Defaults to 500, capped at 5000.
	MaxRawResults int `validate:"omitempty,min=1,max=5000" jsonschema:"description=Maximum number of raw hits fetched before de-duplication, defaults to 500 (capped at 5000)"`

	// ResultParser optionally formats the hits of the generic search tool.
	ResultParser SearchResultParser `validate:"-" jsonschema:"-"`
}

// NewAllTools creates the OpenSearch log tool set: the generic search tool
// (opensearch_search), the noise-reducing log search tool
// (opensearch_search_logs), the field discovery tool (opensearch_list_fields) and
// the log types discovery tool (opensearch_list_log_types).
func NewAllTools(ctx context.Context, cfg *AllToolsConfig) ([]tool.InvokableTool, error) {
	if cfg == nil {
		cfg = &AllToolsConfig{}
	}

	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}
	if err := validateIndexPattern(cfg.DefaultIndex); err != nil {
		return nil, errors.Wrap(err, "invalid default index in the configuration")
	}

	connection := cfg.Config

	search, err := NewSearchTool(ctx, &SearchConfig{
		Config:       connection,
		DefaultIndex: cfg.DefaultIndex,
		TimeField:    cfg.TimeField,
		MaxResults:   cfg.MaxResults,
		ResultParser: cfg.ResultParser,
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the opensearch_search tool")
	}

	logsSearch, err := NewLogsSearchTool(ctx, &LogsSearchConfig{
		SearchConfig: SearchConfig{
			Config:       connection,
			DefaultIndex: cfg.DefaultIndex,
			TimeField:    cfg.TimeField,
			MaxResults:   cfg.MaxResults,
			ResultParser: cfg.ResultParser,
		},
		MaxRawResults: cfg.MaxRawResults,
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the opensearch_search_logs tool")
	}

	fieldDiscovery, err := NewFieldDiscoveryTool(ctx, &FieldDiscoveryConfig{
		Config:       connection,
		DefaultIndex: cfg.DefaultIndex,
		MaxFields:    cfg.MaxFields,
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the opensearch_list_fields tool")
	}

	logTypes, err := NewLogTypesTool(ctx, &LogTypesConfig{
		Config:           connection,
		DefaultIndex:     cfg.DefaultIndex,
		DatasetField:     cfg.DatasetField,
		ServiceTypeField: cfg.ServiceTypeField,
		TimeField:        cfg.TimeField,
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the opensearch_list_log_types tool")
	}

	// Each tool embeds both tool.InvokableTool and tool.StreamableTool; return the
	// invokable faces.
	return []tool.InvokableTool{
		search.InvokableTool,
		logsSearch.InvokableTool,
		fieldDiscovery.InvokableTool,
		logTypes.InvokableTool,
	}, nil
}
