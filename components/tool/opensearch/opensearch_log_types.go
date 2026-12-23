package opensearch

import (
	"context"
	"fmt"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	opensearchv4 "github.com/disaster37/opensearch/v4"
	"github.com/disaster37/opensearch/v4/api"
	"github.com/disaster37/opensearch/v4/querydsl"
	"github.com/disaster37/opensearch/v4/types"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

const (
	defaultLogTypesDatasetField     = "event.dataset"
	defaultLogTypesServiceTypeField = "service.type"
	defaultLogTypesTimeField        = "@timestamp"
	defaultLogTypesSize             = 20
	maxLogTypesSize                 = 100
)

// LogTypesConfig holds the constructor-level configuration of the log types
// discovery tool.
type LogTypesConfig struct {
	// OpenSearch connection configuration (URLs, Username, Password, TLSSkipVerify).
	osclient.Config

	// DefaultIndex is the index or index pattern inspected when the call does
	// not provide `indices` (e.g. "logs-*").
	DefaultIndex string `validate:"required" jsonschema:"description=Default index or index pattern to inspect (e.g. logs-*)"`

	// DatasetField is the ECS field holding the dataset name. Defaults to "event.dataset".
	DatasetField string `validate:"omitempty" jsonschema:"description=Field holding the log dataset name, defaults to event.dataset"`

	// ServiceTypeField is the ECS field holding the service type. Defaults to "service.type".
	ServiceTypeField string `validate:"omitempty" jsonschema:"description=Field holding the service type, defaults to service.type"`

	// TimeField is the timestamp field used for the optional date range. Defaults to "@timestamp".
	TimeField string `validate:"omitempty" jsonschema:"description=Timestamp field for the optional date range, defaults to @timestamp"`

	// DefaultSize is the number of buckets returned per field. Defaults to 20, capped at 100.
	DefaultSize int `validate:"omitempty,min=1,max=100" jsonschema:"description=Number of buckets returned per field, defaults to 20 (capped at 100)"`
}

// applyDefaults applies default values for optional fields.
func (cfg *LogTypesConfig) applyDefaults() {
	if cfg.DatasetField == "" {
		cfg.DatasetField = defaultLogTypesDatasetField
	}
	if cfg.ServiceTypeField == "" {
		cfg.ServiceTypeField = defaultLogTypesServiceTypeField
	}
	if cfg.TimeField == "" {
		cfg.TimeField = defaultLogTypesTimeField
	}
	if cfg.DefaultSize == 0 {
		cfg.DefaultSize = defaultLogTypesSize
	}
}

// LogTypesParams defines the parameters of a single log types invocation.
type LogTypesParams struct {
	// Indices to inspect. Overrides the configured DefaultIndex; wildcards are allowed.
	Indices []string `json:"indices,omitempty" jsonschema:"description=Indices or index patterns to inspect (e.g. logs-*), defaults to the configured index pattern"`

	// From is the start of the optional time window (e.g. "now-1h").
	From string `json:"from,omitempty" jsonschema:"description=Start of the time window (relative like now-1h or absolute RFC3339), omit for no lower bound"`

	// To is the end of the optional time window (e.g. "now").
	To string `json:"to,omitempty" jsonschema:"description=End of the time window (relative like now or absolute RFC3339), omit for no upper bound"`

	// Size is the number of buckets returned per field. Overrides the configured default.
	Size int `json:"size,omitempty" validate:"omitempty,min=1,max=100" jsonschema:"description=Number of buckets returned per field, overrides the configured default (capped at 100)"`

	// QueryString is an optional Lucene pre-filter. Only filterable fields may be used.
	QueryString string `json:"queryString,omitempty" jsonschema:"description=Optional Lucene pre-filter on filterable fields only (e.g. 'log.level:error')"`
}

// applyDefaults applies default values for optional fields.
func (params *LogTypesParams) applyDefaults(cfg *LogTypesConfig) {
	if len(params.Indices) == 0 && cfg.DefaultIndex != "" {
		params.Indices = []string{cfg.DefaultIndex}
	}
	if params.Size == 0 {
		params.Size = cfg.DefaultSize
	}
}

// validate checks the invocation parameters.
func (params *LogTypesParams) validate() error {
	if err := validate.Struct(params); err != nil {
		return err
	}
	return validateIndexPatterns(params.Indices)
}

// LogTypeBucket is one distinct value of a log type field and its document count.
type LogTypeBucket struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// LogTypesWindow is the time window used by the invocation.
type LogTypesWindow struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// LogTypesOutput is the result of a log types discovery invocation.
type LogTypesOutput struct {
	Indices          []string        `json:"indices"`
	TotalHits        int64           `json:"total_hits"`
	DatasetField     string          `json:"dataset_field"`
	Datasets         []LogTypeBucket `json:"datasets"`
	ServiceTypeField string          `json:"service_type_field"`
	ServiceTypes     []LogTypeBucket `json:"service_types"`
	Window           LogTypesWindow  `json:"window"`
}

// logTypesStreamEntry is one streamed bucket, tagged with the field it comes from.
type logTypesStreamEntry struct {
	Field string `json:"field"`
	LogTypeBucket
}

// LogTypesTool discovers the log types (datasets and service types) available
// in an index or index pattern.
type LogTypesTool struct {
	tool.InvokableTool
	tool.StreamableTool
	client opensearchv4.Client
	config LogTypesConfig
}

// NewLogTypesTool creates an OpenSearch log types discovery tool.
func NewLogTypesTool(ctx context.Context, cfg *LogTypesConfig) (*LogTypesTool, error) {
	if cfg == nil {
		cfg = &LogTypesConfig{}
	}
	cfg.applyDefaults()

	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}
	if err := validateIndexPattern(cfg.DefaultIndex); err != nil {
		return nil, errors.Wrap(err, "invalid default index in the configuration")
	}
	if err := validateFieldNames([]string{cfg.DatasetField, cfg.ServiceTypeField, cfg.TimeField}); err != nil {
		return nil, errors.Wrap(err, "invalid field name in the configuration")
	}

	c, err := NewClient(ctx, &cfg.Config)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create OpenSearch client")
	}

	toolInst := &LogTypesTool{
		client: c,
		config: *cfg,
	}

	t, err := utils.InferTool("opensearch_list_log_types", logTypesDescription, toolInst.Invoke)
	if err != nil {
		return nil, err
	}
	toolInst.InvokableTool = t

	streamable, err := utils.InferStreamTool("opensearch_list_log_types", logTypesDescription, toolInst.InvokeAsStream)
	if err != nil {
		return nil, err
	}
	toolInst.StreamableTool = streamable

	return toolInst, nil
}

const logTypesDescription = `
** Log types discovery **
List the log types available in an OpenSearch index or index pattern: the ECS datasets (event.dataset) and service types (service.type), with their document counts, computed with terms aggregations over an optional time window.
Use it to discover which sources exist before filtering on exact values (e.g. event.dataset:"nginx.access"), and to pick the right index or dataset when a search returns too much noise.

** Parameters **
- indices: indices or index patterns (e.g. logs-*), defaults to the configured index pattern.
- from / to: optional time window (relative like now-1h or absolute RFC3339).
- size: number of buckets returned per field (default 20, capped at 100).
- queryString: optional Lucene pre-filter; only use filterable fields (see opensearch_list_fields).

** Output **
JSON object {indices, total_hits, dataset_field, datasets:[{value, count}], service_type_field, service_types:[{value, count}], window}. Streaming mode sends one bucket per line.
`

// Invoke lists the log types and returns them as an indented JSON document.
func (t *LogTypesTool) Invoke(ctx context.Context, params *LogTypesParams) (string, error) {
	if params == nil {
		params = &LogTypesParams{}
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
	if len(output.Datasets) == 0 && len(output.ServiceTypes) == 0 {
		return noResultMessage, nil
	}
	return marshalPrettyJSON(output)
}

// InvokeAsStream lists the log types and streams one bucket per line.
func (t *LogTypesTool) InvokeAsStream(ctx context.Context, params *LogTypesParams) (*schema.StreamReader[string], error) {
	if params == nil {
		params = &LogTypesParams{}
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
		if len(output.Datasets) == 0 && len(output.ServiceTypes) == 0 {
			sw.Send(noResultMessage, nil)
			return
		}

		entries := make([]logTypesStreamEntry, 0, len(output.Datasets)+len(output.ServiceTypes))
		for _, bucket := range output.Datasets {
			entries = append(entries, logTypesStreamEntry{Field: output.DatasetField, LogTypeBucket: bucket})
		}
		for _, bucket := range output.ServiceTypes {
			entries = append(entries, logTypesStreamEntry{Field: output.ServiceTypeField, LogTypeBucket: bucket})
		}
		for _, entry := range entries {
			line, err := marshalCompactJSON(entry)
			if err != nil {
				sw.Send("", err)
				return
			}
			sw.Send(line, nil)
		}
	}()

	return sr, nil
}

// discover runs the terms aggregations and builds the output.
func (t *LogTypesTool) discover(ctx context.Context, params *LogTypesParams) (*LogTypesOutput, error) {
	request := querydsl.NewSearchRequest().
		Query(t.buildQuery(params)).
		Size(0).
		TrackTotalHits("true").
		Aggregation("datasets", querydsl.NewTermsAggregation().WithField(t.config.DatasetField).WithSize(params.Size)).
		Aggregation("service_types", querydsl.NewTermsAggregation().WithField(t.config.ServiceTypeField).WithSize(params.Size))

	body, err := request.Body()
	if err != nil {
		return nil, errors.Wrap(err, "failed to serialize the log types search request")
	}

	res, err := t.client.Search().Search(ctx, &api.SearchRequest{Indices: params.Indices, Body: body})
	if err != nil {
		return nil, t.wrapSearchError(err)
	}

	output := &LogTypesOutput{
		Indices:          params.Indices,
		DatasetField:     t.config.DatasetField,
		ServiceTypeField: t.config.ServiceTypeField,
		Datasets:         []LogTypeBucket{},
		ServiceTypes:     []LogTypeBucket{},
		Window:           LogTypesWindow{From: params.From, To: params.To},
	}
	if res == nil {
		return output, nil
	}
	if res.Hits != nil && res.Hits.TotalHits != nil {
		output.TotalHits = res.Hits.TotalHits.Value
	}
	output.Datasets = extractTermsBuckets(res.Aggregations, "datasets")
	output.ServiceTypes = extractTermsBuckets(res.Aggregations, "service_types")

	return output, nil
}

// buildQuery builds the optional time range and Lucene pre-filter.
func (t *LogTypesTool) buildQuery(params *LogTypesParams) querydsl.Query {
	boolQuery := querydsl.NewBoolQuery()
	hasClause := false

	if params.From != "" || params.To != "" {
		rangeQuery := querydsl.NewRangeQuery(t.config.TimeField)
		if params.From != "" {
			*rangeQuery = rangeQuery.Gte(params.From)
		}
		if params.To != "" {
			*rangeQuery = rangeQuery.Lte(params.To)
		}
		boolQuery.Must(rangeQuery)
		hasClause = true
	}

	if params.QueryString != "" && params.QueryString != "*" {
		boolQuery.Must(querydsl.NewQueryStringQuery(params.QueryString).WithAnalyzeWildcard(true))
		hasClause = true
	}

	if !hasClause {
		return querydsl.NewMatchAllQuery()
	}
	return boolQuery
}

// wrapSearchError turns an aggregation failure on a non-aggregatable field into
// a prescriptive error the LLM can act on.
func (t *LogTypesTool) wrapSearchError(err error) error {
	var osErr *types.OpenSearchError
	if errors.As(err, &osErr) && osErr.Status == 400 {
		reason := osErr.Error()
		lowered := strings.ToLower(reason)
		if strings.Contains(lowered, "fielddata") || strings.Contains(lowered, "aggregat") {
			return errors.Errorf(
				"field %q or %q is not aggregatable: %s. Call opensearch_list_fields and aggregate on a field with aggregatable=true, typically the .keyword sub-field of an analysed text field",
				t.config.DatasetField, t.config.ServiceTypeField, truncateError(reason),
			)
		}
	}
	return errors.Wrapf(err, "failed to aggregate log types on fields %q and %q", t.config.DatasetField, t.config.ServiceTypeField)
}

// extractTermsBuckets converts a named terms aggregation into typed buckets.
func extractTermsBuckets(aggregations querydsl.Aggregations, name string) []LogTypeBucket {
	terms, ok := aggregations.Terms(name)
	if !ok || terms == nil {
		return []LogTypeBucket{}
	}
	buckets := make([]LogTypeBucket, 0, len(terms.Buckets))
	for _, bucket := range terms.Buckets {
		value := ""
		if bucket.KeyAsString != nil {
			value = *bucket.KeyAsString
		} else if bucket.Key != nil {
			value = fmt.Sprint(bucket.Key)
		}
		buckets = append(buckets, LogTypeBucket{Value: value, Count: bucket.DocCount})
	}
	return buckets
}
