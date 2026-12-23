package opensearch

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/disaster37/opensearch/v4/querydsl"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// logsSearchGuidance holds the pre-filtering rules given to the LLM.
//
//go:embed prompts/logs_search_guidance.md
var logsSearchGuidance string

const (
	defaultMaxRawResults      = 500
	defaultMaxSamplesPerGroup = 3
	defaultLogsMessageField   = "message"
	fallbackLogsMessageField  = "event.original"

	signalStrong = "strong"
	signalWeak   = "weak"
	signalInfo   = "info"
)

// defaultLogsSignalFields are the fields inspected to extract the log level.
var defaultLogsSignalFields = []string{"log.level", "level", "event.severity"}

// logsStatusCodeFields are the fields inspected to extract an HTTP status code.
var logsStatusCodeFields = []string{"http.response.status_code", "http.status_code", "status_code", "status"}

// Normalization patterns applied to log messages before grouping them.
var (
	// isoTimestampRegexp matches RFC3339 / ISO8601 timestamps.
	isoTimestampRegexp = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	// uuidRegexp matches UUIDs.
	uuidRegexp = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
	// hexRegexp matches long hexadecimal identifiers (request IDs, hashes…).
	hexRegexp = regexp.MustCompile(`\b(?:0x)?[0-9a-fA-F]{16,}\b`)
	// ipRegexp matches IPv4 addresses.
	ipRegexp = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	// epochRegexp matches epoch timestamps in seconds, milliseconds or microseconds.
	epochRegexp = regexp.MustCompile(`\b\d{10,13}\b`)
	// numberRegexp matches any remaining number (pids, ports, durations…).
	numberRegexp = regexp.MustCompile(`\b\d+(?:\.\d+)?`)
	// strongSignalRegexp matches the message keywords that reveal an incident.
	strongSignalRegexp = regexp.MustCompile(`(?i)(exception|stack ?trace|panic|fatal|out of memory|segfault|oom|killed process)`)
)

// strongSignalLevels are the log levels that denote an error.
var strongSignalLevels = map[string]struct{}{
	"error": {}, "fatal": {}, "critical": {}, "panic": {}, "err": {},
}

// weakSignalLevels are the log levels that denote debug noise.
var weakSignalLevels = map[string]struct{}{
	"debug": {}, "trace": {}, "verbose": {},
}

// LogsSearchConfig holds the constructor-level configuration of the noise
// reducing log search tool.
type LogsSearchConfig struct {
	// SearchConfig carries the connection settings, the default index pattern,
	// the time/sort defaults and the optional ResultParser.
	SearchConfig

	// MaxRawResults caps the number of raw hits fetched before de-duplication.
	// Defaults to 500, capped at 5000.
	MaxRawResults int `validate:"omitempty,min=1,max=5000" jsonschema:"description=Maximum number of raw hits fetched before de-duplication, defaults to 500 (capped at 5000)"`

	// Dedup collapses near-identical logs into groups. Defaults to true.
	Dedup *bool `validate:"omitempty" jsonschema:"description=Collapse near-identical logs into groups, defaults to true"`

	// Normalize replaces timestamps, ids, hex, numbers and IPs in the message
	// before grouping. Defaults to true.
	Normalize *bool `validate:"omitempty" jsonschema:"description=Normalize messages (timestamps, ids, numbers, IPs) before grouping, defaults to true"`

	// MaxSamplesPerGroup caps the raw messages kept per group.
	// Defaults to 3, capped at 20.
	MaxSamplesPerGroup int `validate:"omitempty,min=1,max=20" jsonschema:"description=Number of raw samples kept per group, defaults to 3 (capped at 20)"`

	// SignalFields are the fields inspected to find the log level, in order.
	// Defaults to ["log.level", "level", "event.severity"].
	SignalFields []string `validate:"omitempty" jsonschema:"description=Fields inspected to find the log level, defaults to log.level, level, event.severity"`

	// MessageField is the field holding the log message. Defaults to "message",
	// with "event.original" as a read-only fallback.
	MessageField string `validate:"omitempty" jsonschema:"description=Field holding the log message, defaults to message with event.original as fallback"`
}

// applyDefaults applies default values for optional fields.
func (cfg *LogsSearchConfig) applyDefaults() {
	cfg.applySearchDefaults()
	if cfg.MaxRawResults == 0 {
		cfg.MaxRawResults = defaultMaxRawResults
	}
	if cfg.MaxSamplesPerGroup == 0 {
		cfg.MaxSamplesPerGroup = defaultMaxSamplesPerGroup
	}
	if len(cfg.SignalFields) == 0 {
		cfg.SignalFields = append([]string{}, defaultLogsSignalFields...)
	}
	if cfg.MessageField == "" {
		cfg.MessageField = defaultLogsMessageField
	}
}

// dedupEnabled reports whether near-identical logs must be grouped.
func (cfg *LogsSearchConfig) dedupEnabled() bool {
	return cfg.Dedup == nil || *cfg.Dedup
}

// normalizeEnabled reports whether messages must be normalized before grouping.
func (cfg *LogsSearchConfig) normalizeEnabled() bool {
	return cfg.Normalize == nil || *cfg.Normalize
}

// LogGroup is a group of near-identical log lines.
type LogGroup struct {
	// Key is the normalized message shared by the group.
	Key string `json:"key"`
	// Count is the number of raw hits collapsed into the group.
	Count int `json:"count"`
	// FirstSeen and LastSeen bound the group in time.
	FirstSeen string `json:"first_seen,omitempty"`
	LastSeen  string `json:"last_seen,omitempty"`
	// Signal is "strong", "info" or "weak".
	Signal string `json:"signal"`
	// Level is the log level extracted from the configured signal fields.
	Level string `json:"level,omitempty"`
	// Dataset is the ECS event.dataset of the group.
	Dataset string `json:"dataset,omitempty"`
	// ServiceType is the ECS service.type of the group.
	ServiceType string `json:"service_type,omitempty"`
	// Samples are up to MaxSamplesPerGroup raw messages of the group.
	Samples []string `json:"samples"`
}

// LogsSearchOutput is the result of a log search invocation.
type LogsSearchOutput struct {
	// TotalRaw is the number of raw hits fetched before de-duplication.
	TotalRaw int `json:"total_raw"`
	// TotalGroups is the number of groups returned.
	TotalGroups int `json:"total_groups"`
	// Groups are sorted by signal (strong first) then by descending count.
	Groups []LogGroup `json:"groups"`
}

// LogsSearchTool searches logs and reduces the noise before returning them to
// the LLM: messages are normalized, near-identical hits are collapsed into
// groups and each group is classified as a strong, weak or informational signal.
type LogsSearchTool struct {
	tool.InvokableTool
	tool.StreamableTool
	search *SearchTool
	config LogsSearchConfig
}

// NewLogsSearchTool creates an OpenSearch noise-reducing log search tool.
func NewLogsSearchTool(ctx context.Context, cfg *LogsSearchConfig) (*LogsSearchTool, error) {
	if cfg == nil {
		cfg = &LogsSearchConfig{}
	}
	cfg.applyDefaults()

	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}
	if err := validateIndexPattern(cfg.DefaultIndex); err != nil {
		return nil, errors.Wrap(err, "invalid default index in the configuration")
	}
	if err := validateFieldName(cfg.MessageField); err != nil {
		return nil, errors.Wrap(err, "invalid message field in the configuration")
	}
	if err := validateFieldNames(cfg.SignalFields); err != nil {
		return nil, errors.Wrap(err, "invalid signal field in the configuration")
	}

	c, err := NewClient(ctx, &cfg.Config)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create OpenSearch client")
	}

	toolInst := &LogsSearchTool{
		search: &SearchTool{client: c, config: cfg.SearchConfig},
		config: *cfg,
	}

	description := fmt.Sprintf("%s\n\n%s", logsSearchDescription, logsSearchGuidance)

	t, err := utils.InferTool("opensearch_search_logs", description, toolInst.Invoke)
	if err != nil {
		return nil, err
	}
	toolInst.InvokableTool = t

	streamable, err := utils.InferStreamTool("opensearch_search_logs", description, toolInst.InvokeAsStream)
	if err != nil {
		return nil, err
	}
	toolInst.StreamableTool = streamable

	return toolInst, nil
}

const logsSearchDescription = `
** Log search with noise reduction **
Search OpenSearch log indices with a Lucene query string and an optional date range, then normalize and de-duplicate the hits before returning them: near-identical lines (only the timestamp, a pid, an id or a number changes) are collapsed into groups with a count, a first/last seen time and a signal classification ("strong", "info", "weak").
Results are fetched with PIT (Point-in-Time) scrolling, capped by maxRawResults, and sorted with the strong signals first.

** Parameters **
- indices: indices or index patterns (e.g. logs-*), defaults to the configured index pattern.
- queryString: Lucene query string; only use fields with filterable=true (see opensearch_list_fields).
- from / to: optional date range on the time field (relative like now-1h or absolute RFC3339).
- timeField: override the default timestamp field.
- sort: sort field and direction (e.g. '@timestamp:desc').
- maxResults: maximum number of results returned (capped by the configured maxRawResults).

** Output **
JSON object {total_raw, total_groups, groups:[{key, count, first_seen, last_seen, signal, level, dataset, service_type, samples}]}. Streaming mode sends one group per line.
`

// Invoke searches the logs and returns the grouped result as indented JSON.
func (t *LogsSearchTool) Invoke(ctx context.Context, params *SearchParams) (string, error) {
	if params == nil {
		params = &SearchParams{}
	}
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	groups, rawCount, err := t.searchGroups(ctx, params)
	if err != nil {
		return "", err
	}
	if len(groups) == 0 {
		return noResultMessage, nil
	}

	return marshalPrettyJSON(&LogsSearchOutput{
		TotalRaw:    rawCount,
		TotalGroups: len(groups),
		Groups:      groups,
	})
}

// InvokeAsStream searches the logs and streams the groups one per line.
func (t *LogsSearchTool) InvokeAsStream(ctx context.Context, params *SearchParams) (*schema.StreamReader[string], error) {
	if params == nil {
		params = &SearchParams{}
	}

	if err := t.prepareParams(params); err != nil {
		return nil, err
	}

	sr, sw := schema.Pipe[string](100)

	go func() {
		defer sw.Close()

		streamCtx, cancel := withDefaultTimeout(ctx)
		defer cancel()

		groups, _, err := t.searchGroups(streamCtx, params)
		if err != nil {
			sw.Send("", err)
			return
		}
		if len(groups) == 0 {
			sw.Send(noResultMessage, nil)
			return
		}
		for _, group := range groups {
			line, err := marshalCompactJSON(group)
			if err != nil {
				sw.Send("", err)
				return
			}
			sw.Send(line, nil)
		}
	}()

	return sr, nil
}

// prepareParams applies the configuration defaults, caps the result count and
// validates the invocation parameters.
func (t *LogsSearchTool) prepareParams(params *SearchParams) error {
	params.applyDefaults(&t.config.SearchConfig)
	params.MaxResults = min(params.MaxResults, t.config.MaxRawResults)
	if err := validate.Struct(params); err != nil {
		return err
	}
	return validateIndexPatterns(params.Indices)
}

// searchGroups runs the underlying search and reduces the hits to groups.
func (t *LogsSearchTool) searchGroups(ctx context.Context, params *SearchParams) ([]LogGroup, int, error) {
	if err := t.prepareParams(params); err != nil {
		return nil, 0, err
	}

	var hits []map[string]any
	rawCount, err := t.search.pitScroll(ctx, params, params.MaxResults, func(batch []*querydsl.SearchHit) error {
		for _, hit := range batch {
			hitMap, err := searchHitToMap(hit)
			if err != nil {
				return err
			}
			hits = append(hits, hitMap)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}

	if rawCount == 0 {
		return nil, 0, nil
	}

	groups := dedupLogs(hits, dedupOptions{
		messageField: t.config.MessageField,
		signalFields: t.config.SignalFields,
		timeField:    params.resolveTimeField(t.config.TimeField),
		maxSamples:   t.config.MaxSamplesPerGroup,
		normalize:    t.config.normalizeEnabled(),
		dedup:        t.config.dedupEnabled(),
	})
	sortLogGroups(groups)

	return groups, rawCount, nil
}

// dedupOptions controls the de-duplication and the signal classification.
type dedupOptions struct {
	messageField string
	signalFields []string
	timeField    string
	maxSamples   int
	normalize    bool
	dedup        bool
}

// DedupLogs normalizes the messages of the given hits, collapses the
// near-identical ones into groups and classifies each group as a strong, weak or
// informational signal. Samples are capped at maxSamples per group.
func DedupLogs(hits []map[string]any, messageField string, signalFields []string, timeField string, maxSamples int) []LogGroup {
	return dedupLogs(hits, dedupOptions{
		messageField: messageField,
		signalFields: signalFields,
		timeField:    timeField,
		maxSamples:   maxSamples,
		normalize:    true,
		dedup:        true,
	})
}

// dedupLogs is the configurable implementation of DedupLogs.
func dedupLogs(hits []map[string]any, opts dedupOptions) []LogGroup {
	groups := make(map[string]*LogGroup, len(hits))
	order := make([]string, 0, len(hits))

	for i, hit := range hits {
		message := messageOf(hit, opts.messageField)
		level := firstFieldString(hit, opts.signalFields)
		statusCode := statusCodeOf(hit)
		dataset := fieldString(hit, "event.dataset")
		serviceType := fieldString(hit, "service.type")
		serviceName := fieldString(hit, "service.name")
		timestamp := fieldString(hit, opts.timeField)

		normalized := message
		if opts.normalize {
			normalized = NormalizeMessage(message)
		}

		key := fmt.Sprintf("%s|%s|%s|%s", normalized, level, serviceName, dataset)
		if !opts.dedup {
			// Without de-duplication every hit becomes its own group.
			key = fmt.Sprintf("%s|%d", key, i)
		}

		group, exists := groups[key]
		if !exists {
			group = &LogGroup{
				Key:         normalized,
				Signal:      ClassifySignal(level, message, statusCode),
				Level:       level,
				Dataset:     dataset,
				ServiceType: serviceType,
				Samples:     []string{},
			}
			groups[key] = group
			order = append(order, key)
		}

		group.Count++
		group.FirstSeen, group.LastSeen = extendWindow(group.FirstSeen, group.LastSeen, timestamp)
		if message != "" && len(group.Samples) < opts.maxSamples {
			group.Samples = append(group.Samples, message)
		}
	}

	out := make([]LogGroup, 0, len(order))
	for _, key := range order {
		out = append(out, *groups[key])
	}
	return out
}

// sortLogGroups orders the groups by signal (strong first, then info, then
// weak) and by descending count.
func sortLogGroups(groups []LogGroup) {
	sort.SliceStable(groups, func(i, j int) bool {
		left, right := signalRank(groups[i].Signal), signalRank(groups[j].Signal)
		if left != right {
			return left < right
		}
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Key < groups[j].Key
	})
}

// signalRank orders the signals from the most to the least important.
func signalRank(signal string) int {
	switch signal {
	case signalStrong:
		return 0
	case signalInfo:
		return 1
	default:
		return 2
	}
}

// extendWindow grows the [firstSeen, lastSeen] window with a new timestamp.
func extendWindow(firstSeen, lastSeen, timestamp string) (string, string) {
	if timestamp == "" {
		return firstSeen, lastSeen
	}
	if firstSeen == "" || timestamp < firstSeen {
		firstSeen = timestamp
	}
	if lastSeen == "" || timestamp > lastSeen {
		lastSeen = timestamp
	}
	return firstSeen, lastSeen
}

// NormalizeMessage replaces the volatile parts of a log message — timestamps,
// epoch values, UUIDs, long hexadecimal identifiers, IPv4 addresses and numbers —
// by stable tokens so near-identical lines get the same key.
func NormalizeMessage(msg string) string {
	normalized := msg
	for _, replacement := range []struct {
		pattern *regexp.Regexp
		token   string
	}{
		{isoTimestampRegexp, "<TS>"},
		{uuidRegexp, "<UUID>"},
		{hexRegexp, "<HEX>"},
		{ipRegexp, "<IP>"},
		{epochRegexp, "<TS>"},
		{numberRegexp, "<N>"},
	} {
		normalized = replacement.pattern.ReplaceAllString(normalized, replacement.token)
	}
	return strings.Join(strings.Fields(normalized), " ")
}

// ClassifySignal classifies a log line as a strong, weak or informational
// signal. A line is strong when its level is an error level, when its HTTP status
// code is a server error, or when its message reveals a crash. It is weak when
// its level is a debug level; everything else is informational.
func ClassifySignal(level, message string, statusCode int64) string {
	normalizedLevel := strings.ToLower(strings.TrimSpace(level))

	if _, ok := strongSignalLevels[normalizedLevel]; ok {
		return signalStrong
	}
	if statusCode >= 500 {
		return signalStrong
	}
	if strongSignalRegexp.MatchString(message) {
		return signalStrong
	}
	if _, ok := weakSignalLevels[normalizedLevel]; ok {
		return signalWeak
	}
	return signalInfo
}

// messageOf returns the log message of a hit, falling back to the raw ECS
// field event.original when the configured field is empty.
func messageOf(hit map[string]any, messageField string) string {
	if message := fieldString(hit, messageField); message != "" {
		return message
	}
	return fieldString(hit, fallbackLogsMessageField)
}

// firstFieldString returns the first non-empty string among the given fields.
func firstFieldString(hit map[string]any, fields []string) string {
	for _, field := range fields {
		if value := fieldString(hit, field); value != "" {
			return value
		}
	}
	return ""
}

// statusCodeOf returns the HTTP status code found in the hit, or 0.
func statusCodeOf(hit map[string]any) int64 {
	for _, field := range logsStatusCodeFields {
		if code, ok := toInt64(lookupField(hit, field)); ok {
			return code
		}
	}
	return 0
}

// fieldString returns a hit field as a string, resolving dotted paths in nested
// documents ("log.level", "service.name"). Multi-valued fields yield their first
// value.
func fieldString(hit map[string]any, field string) string {
	value := lookupField(hit, field)
	if values, ok := value.([]any); ok {
		if len(values) == 0 {
			return ""
		}
		value = values[0]
	}
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// lookupField resolves a dotted field path in a hit, first as a literal key (ECS
// documents are often flattened) then through the nested documents.
func lookupField(hit map[string]any, field string) any {
	if field == "" {
		return nil
	}
	if value, ok := hit[field]; ok {
		return value
	}

	var current any = hit
	for _, segment := range strings.Split(field, ".") {
		doc, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current, ok = doc[segment]
		if !ok {
			return nil
		}
	}
	return current
}

// toInt64 converts a JSON value to an int64 when it is numeric.
func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		return int64(v), true
	case int:
		return int64(v), true
	case int64:
		return v, true
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}
