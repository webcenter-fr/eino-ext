package opensearch

import (
	"context"
	_ "embed"
	"fmt"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	opensearchv4 "github.com/disaster37/opensearch/v4"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// fieldDiscoveryGuidance explains to the LLM how to read the `filterable`,
// `indexed` and `aggregatable` flags returned by the tool.
//
//go:embed prompts/fields_guidance.md
var fieldDiscoveryGuidance string

// defaultMaxFields is the default field limit of the discovery tool.
const defaultMaxFields = 1000

// FieldDiscoveryConfig holds the constructor-level configuration of the field
// discovery tool.
type FieldDiscoveryConfig struct {
	// OpenSearch connection configuration (URLs, Username, Password, TLSSkipVerify).
	osclient.Config

	// DefaultIndex is the index or index pattern discovered when the call does
	// not provide `indices` (e.g. "logs-*").
	DefaultIndex string `validate:"required" jsonschema:"description=Default index or index pattern whose fields are discovered (e.g. logs-*)"`

	// MaxFields caps the number of fields returned by one invocation.
	// Defaults to 1000, capped at 5000.
	MaxFields int `validate:"omitempty,min=1,max=5000" jsonschema:"description=Maximum number of fields returned, defaults to 1000 (capped at 5000)"`
}

// applyDefaults applies default values for optional fields.
func (cfg *FieldDiscoveryConfig) applyDefaults() {
	if cfg.MaxFields == 0 {
		cfg.MaxFields = defaultMaxFields
	}
}

// FieldDiscoveryParams defines the parameters of a single field discovery
// invocation.
type FieldDiscoveryParams struct {
	// Indices to inspect. Overrides the configured DefaultIndex; wildcards are allowed.
	Indices []string `json:"indices,omitempty" jsonschema:"description=Indices or index patterns to inspect (e.g. logs-*), defaults to the configured index pattern"`

	// Fields restricts the discovery to a subset of fields. Exact names and
	// wildcard patterns ("event.*") are accepted.
	Fields []string `json:"fields,omitempty" jsonschema:"description=Subset of fields to discover, exact names or wildcard patterns like event.*"`

	// Prefix keeps only the fields starting with this prefix (e.g. "event.").
	Prefix string `json:"prefix,omitempty" jsonschema:"description=Keep only fields starting with this prefix (e.g. event.)"`

	// FilterableOnly keeps only the fields usable in a query string.
	FilterableOnly bool `json:"filterableOnly,omitempty" jsonschema:"description=Return only fields with filterable=true"`
}

// applyDefaults applies default values for optional fields. It never appends
// to the caller's slices so a params value can be reused across invocations.
func (params *FieldDiscoveryParams) applyDefaults(cfg *FieldDiscoveryConfig) {
	if len(params.Indices) == 0 && cfg.DefaultIndex != "" {
		params.Indices = []string{cfg.DefaultIndex}
	}
}

// effectiveFields returns the field patterns to discover: the explicit fields
// plus the prefix pattern when set. It returns a new slice instead of mutating
// the parameters.
func (params *FieldDiscoveryParams) effectiveFields() []string {
	if params.Prefix == "" {
		return params.Fields
	}
	fields := make([]string, 0, len(params.Fields)+1)
	fields = append(fields, params.Fields...)
	return append(fields, params.Prefix+"*")
}

// validate checks the invocation parameters.
func (params *FieldDiscoveryParams) validate() error {
	if err := validate.Struct(params); err != nil {
		return err
	}
	if err := validateIndexPatterns(params.Indices); err != nil {
		return err
	}
	if params.Prefix != "" {
		// The prefix is forwarded to _field_caps as a wildcard pattern, so it
		// must pass the field name validation too.
		if err := validateFieldName(params.Prefix + "*"); err != nil {
			return err
		}
	}
	return validateFieldNames(params.Fields)
}

// FieldDiscoveryOutput is the result of a field discovery invocation.
type FieldDiscoveryOutput struct {
	// Indices actually inspected.
	Indices []string `json:"indices"`
	// Fields discovered, sorted by name.
	Fields []osclient.FieldInfo `json:"fields"`
	// Truncated is true when MaxFields cut the field list.
	Truncated bool `json:"truncated"`
}

// FieldDiscoveryTool lists the fields of an index or index pattern and tells
// for each of them whether it is indexed, filterable and aggregatable.
type FieldDiscoveryTool struct {
	tool.InvokableTool
	tool.StreamableTool
	client opensearchv4.Client
	config FieldDiscoveryConfig
}

// NewFieldDiscoveryTool creates an OpenSearch field discovery tool.
func NewFieldDiscoveryTool(ctx context.Context, cfg *FieldDiscoveryConfig) (*FieldDiscoveryTool, error) {
	if cfg == nil {
		cfg = &FieldDiscoveryConfig{}
	}
	cfg.applyDefaults()

	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}
	if err := validateIndexPattern(cfg.DefaultIndex); err != nil {
		return nil, errors.Wrap(err, "invalid default index in the configuration")
	}

	c, err := NewClient(ctx, &cfg.Config)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create OpenSearch client")
	}

	toolInst := &FieldDiscoveryTool{
		client: c,
		config: *cfg,
	}

	description := fmt.Sprintf("%s\n\n%s", fieldDiscoveryDescription, fieldDiscoveryGuidance)

	t, err := utils.InferTool("opensearch_list_fields", description, toolInst.Invoke)
	if err != nil {
		return nil, err
	}
	toolInst.InvokableTool = t

	streamable, err := utils.InferStreamTool("opensearch_list_fields", description, toolInst.InvokeAsStream)
	if err != nil {
		return nil, err
	}
	toolInst.StreamableTool = streamable

	return toolInst, nil
}

const fieldDiscoveryDescription = `
** Log field discovery **
List the fields of an OpenSearch index or index pattern and, for each field, whether it is indexed, filterable (usable in a Lucene query string and in filters) and aggregatable (usable in aggregations).
Merge of the index mapping (_mapping) and the field capabilities (_field_caps), so non-indexed fields (e.g. event.original, index:false or fields under an enabled:false object) are reported with filterable=false.
Use it before writing a query on an unknown index, and to find the ECS fields (event.dataset, service.name, log.level, ...) and their .keyword sub-fields.

** Parameters **
- indices: indices or index patterns (e.g. logs-*), defaults to the configured index pattern.
- fields: subset of fields, exact names or wildcard patterns (e.g. event.*).
- prefix: keep only the fields starting with this prefix (e.g. event.).
- filterableOnly: return only the fields usable in a query string.

** Output **
JSON object {indices, fields:[{name, type, indexed, filterable, aggregatable, metadata_field, enabled, multi_fields, indices}], truncated}. Streaming mode sends one field per line.
`

// Invoke lists the fields and returns them as an indented JSON document.
func (t *FieldDiscoveryTool) Invoke(ctx context.Context, params *FieldDiscoveryParams) (string, error) {
	if params == nil {
		params = &FieldDiscoveryParams{}
	}
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	params.applyDefaults(&t.config)
	if err := params.validate(); err != nil {
		return "", err
	}

	output, err := t.discover(ctx, params)
	if err != nil {
		return "", err
	}
	if len(output.Fields) == 0 {
		return noResultMessage, nil
	}
	return marshalPrettyJSON(output)
}

// InvokeAsStream lists the fields and streams them one JSON object per line.
func (t *FieldDiscoveryTool) InvokeAsStream(ctx context.Context, params *FieldDiscoveryParams) (*schema.StreamReader[string], error) {
	if params == nil {
		params = &FieldDiscoveryParams{}
	}

	params.applyDefaults(&t.config)
	if err := params.validate(); err != nil {
		return nil, err
	}

	sr, sw := schema.Pipe[string](100)

	go func() {
		defer sw.Close()

		streamCtx, cancel := withDefaultTimeout(ctx)
		defer cancel()

		output, err := t.discover(streamCtx, params)
		if err != nil {
			sw.Send("", err)
			return
		}
		if len(output.Fields) == 0 {
			sw.Send(noResultMessage, nil)
			return
		}
		for _, field := range output.Fields {
			line, err := marshalCompactJSON(field)
			if err != nil {
				sw.Send("", err)
				return
			}
			sw.Send(line, nil)
		}
	}()

	return sr, nil
}

// discover runs the discovery and applies the field limits and filters.
func (t *FieldDiscoveryTool) discover(ctx context.Context, params *FieldDiscoveryParams) (*FieldDiscoveryOutput, error) {
	// Ask for one extra field so truncation can be reported exactly. Without a
	// filter, the discovery itself can stop at the cap. With filterableOnly,
	// the whole schema must be discovered first so the filter runs before the
	// MaxFields truncation: filtering an already truncated list would drop
	// filterable fields silently. The HTTP responses are downloaded in full
	// either way, so this does not change the resource profile.
	limit := t.config.MaxFields + 1
	if params.FilterableOnly {
		limit = 0 // no cap
	}
	fields, err := osclient.DiscoverFields(ctx, t.client, params.Indices, params.effectiveFields(), limit)
	if err != nil {
		return nil, err
	}

	if params.FilterableOnly {
		fields = filterFilterableFields(fields)
	}

	truncated := len(fields) > t.config.MaxFields
	if truncated {
		fields = fields[:t.config.MaxFields]
	}

	return &FieldDiscoveryOutput{
		Indices:   params.Indices,
		Fields:    fields,
		Truncated: truncated,
	}, nil
}

// filterFilterableFields keeps only the fields usable in a query string.
func filterFilterableFields(fields []osclient.FieldInfo) []osclient.FieldInfo {
	out := make([]osclient.FieldInfo, 0, len(fields))
	for _, field := range fields {
		if field.Filterable {
			out = append(out, field)
		}
	}
	return out
}
