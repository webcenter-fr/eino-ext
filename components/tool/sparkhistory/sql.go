package sparkhistory

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/goccy/go-json"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
)

const sqlListDescription = `
** General Purpose **
It lists SQL executions for an application. Physical plans and graph nodes are
deliberately suppressed to keep the call cheap.

** Inputs **
- instance, applicationID, attemptID: application reference.
- offset: zero-based SQL execution offset, default 0.
- length: page length, default 20, maximum 100.
- status: page-local lowercase filter: running, completed or failed.
- filter: page-local JSON selector or RE2 filter on normalized executions.

** Output **
It returns 'executions' in SHS page order with execution ID, status,
description, submission time, duration and running/success/failed job IDs,
plus 'offset', 'length', 'pageReturned', 'matched', 'returned' and
'nextOffset' when the raw SHS page is full.

Filtering is page-local: pagination metadata follows raw SHS rows, not the
filtered subset. Follow 'nextOffset' until no offset is returned. Use
sparkhistory_sql_describe for the selected execution only.

** Plan guidance **
List first, then describe one execution. Do not expect plans in this list.
Structured Streaming is diagnosed through SQL executions, jobs, stages and
tasks.
`

const sqlDescribeDescription = `
** General Purpose **
It returns one SQL execution with its physical plan text, graph nodes, edges,
preformatted node metrics, whole-stage codegen IDs, operator-presence signals
and optional initial/final AQE plan views.

** Inputs **
- instance, applicationID, attemptID: application reference.
- executionID (required): numeric SQL execution ID; zero is valid.

** Output **
It returns 'execution', 'planDescription' (capped text with explicit
truncation), 'planCharacters', 'planTruncated', optional
'initialPlanDescription'/'finalPlanDescription' with their own truncation flags,
'nodes' (sorted by node ID), 'nodesTruncated', 'edges' (sorted) and 'signals'.

Metric values remain Spark's preformatted strings: units, thousand separators
and min/median/max detail are preserved. Signals are computed from all fetched
node names before the node cap. Empty nodes/metrics are valid for running,
pruned or unsupported executions.

Initial/final AQE views are derived only from explicit '== Initial Plan ==' and
'== Final Plan ==' markers, retain encounter order and are never fabricated. An
absent view stays absent; the full plan is never substituted. Diff-prefixed
markers are recognized.

** Plan guidance **
Inspect adaptive/exchange/sort/broadcast/join/aggregate/reuse signals, then read
the plan and node metrics. A 404 points back to sparkhistory_sql_list.
`

var (
	aqeInitialMarker = regexp.MustCompile(`^\s*[+-]?\s*==\s*Initial Plan\s*==\s*$`)
	aqeFinalMarker   = regexp.MustCompile(`^\s*[+-]?\s*==\s*Final Plan\s*==\s*$`)
)

// SQLListParams pages SQL executions.
type SQLListParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	Offset        int    `json:"offset,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Zero-based SQL execution offset, default 0."`
	Length        int    `json:"length,omitempty" validate:"omitempty,gte=1,lte=100" jsonschema:"(optional) Page length, default 20."`
	Status        string `json:"status,omitempty" validate:"omitempty,oneof=running completed failed" jsonschema:"(optional) Page-local lowercase SQL status filter."`
	Filter        string `json:"filter,omitempty" validate:"omitempty,max=4096" jsonschema:"(optional) Page-local JSON selector or RE2 filter."`
}

// SQLListTool implements sparkhistory_sql_list.
type SQLListTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns one page of SQL execution summaries.
func (t *SQLListTool) Invoke(ctx context.Context, params *SQLListParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationRefParams(params.ApplicationID, params.AttemptID); err != nil {
		return "", err
	}
	matcher, err := filter.CompileMatcher(params.Filter)
	if err != nil {
		return "", errors.Wrap(err, "error when compiling filter")
	}
	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	length := params.Length
	if length == 0 {
		length = 20
	}
	config := t.config(params.Instance)
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	executions, err := client.ListSQLExecutions(ctx, ref, sparkhistoryclient.SQLQuery{Offset: params.Offset, Length: length})
	if err != nil {
		return "", errors.Wrap(err, "failed to list Spark SQL executions")
	}

	matched := make([]SQLExecutionSummary, 0, len(executions))
	for _, execution := range executions {
		normalized := normalizeSQLExecution(execution, config.MaxTextCharacters)
		if params.Status != "" && normalized.Status != params.Status {
			continue
		}
		raw, marshalErr := json.Marshal(normalized)
		if marshalErr != nil {
			return "", errors.Wrap(marshalErr, "failed to marshal SQL execution")
		}
		if !matcher.MatchJSON(raw) {
			continue
		}
		matched = append(matched, normalized)
	}

	output := SQLListOutput{
		Executions:   matched,
		Offset:       params.Offset,
		Length:       length,
		PageReturned: len(executions),
		Matched:      len(matched),
		Returned:     len(matched),
	}
	if len(executions) == length {
		next := params.Offset + len(executions)
		output.NextOffset = &next
		output.Note = "The page is full. Call again with nextOffset to continue; SHS provides no total count and filtering is page-local, so one empty final page is possible."
	} else if len(matched) < len(executions) {
		output.Note = "Some rows on this page were removed by the local status/filter; pagination follows raw SHS rows."
	}
	return marshalJSON(output)
}

// SQLDescribeParams selects one SQL execution.
type SQLDescribeParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	ExecutionID   *int64 `json:"executionID" validate:"required,gte=0" jsonschema:"(required) Numeric SQL execution ID; zero is valid."`
}

// SQLDescribeTool implements sparkhistory_sql_describe.
type SQLDescribeTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns the bounded plan detail for one execution.
func (t *SQLDescribeTool) Invoke(ctx context.Context, params *SQLDescribeParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationRefParams(params.ApplicationID, params.AttemptID); err != nil {
		return "", err
	}
	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	executionID := *params.ExecutionID
	config := t.config(params.Instance)
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	execution, err := client.GetSQLExecution(ctx, ref, executionID, true, true)
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", sqlExecutionNotFoundError(params.ApplicationID, formatInt64(executionID))
		}
		return "", errors.Wrap(err, "failed to get Spark SQL execution")
	}

	planText, planCharacters, planTruncated := sanitizePlanText(execution.PlanDescription, config.MaxPlanCharacters)
	initial, final, initialCount, finalCount, initialTruncated, finalTruncated := splitAQEPlanViews(execution.PlanDescription, config.MaxPlanCharacters)

	allNodes := append([]sparkhistoryclient.SQLNode(nil), execution.Nodes...)
	sort.SliceStable(allNodes, func(i, j int) bool {
		return allNodes[i].NodeID < allNodes[j].NodeID
	})
	signals := sqlPlanSignals(allNodes, execution.Edges)
	signals.HasAQEPlanSections = initialCount+finalCount > 0
	signals.HasAdaptivePlan = signals.HasAdaptivePlan || signals.HasAQEPlanSections
	signals.AQEInitialSectionCount = initialCount
	signals.AQEFinalSectionCount = finalCount

	nodes := allNodes
	nodesTruncated := false
	if len(nodes) > config.MaxSQLNodes {
		nodes = nodes[:config.MaxSQLNodes]
		nodesTruncated = true
	}
	nodeOutputs := make([]SQLNodeOutput, 0, len(nodes))
	for _, node := range nodes {
		nodeOutputs = append(nodeOutputs, normalizeSQLNode(node, config.MaxTextCharacters))
	}

	edgeOutputs := make([]SQLEdgeOutput, 0, len(execution.Edges))
	for _, edge := range execution.Edges {
		edgeOutputs = append(edgeOutputs, SQLEdgeOutput{FromID: edge.FromID, ToID: edge.ToID})
	}
	sort.SliceStable(edgeOutputs, func(i, j int) bool {
		if edgeOutputs[i].FromID != edgeOutputs[j].FromID {
			return edgeOutputs[i].FromID < edgeOutputs[j].FromID
		}
		return edgeOutputs[i].ToID < edgeOutputs[j].ToID
	})

	output := SQLDescribeOutput{
		Execution:              normalizeSQLExecution(execution, config.MaxTextCharacters),
		PlanDescription:        planText,
		PlanCharacters:         planCharacters,
		PlanTruncated:          planTruncated,
		InitialPlanDescription: initial,
		InitialPlanTruncated:   initialTruncated,
		FinalPlanDescription:   final,
		FinalPlanTruncated:     finalTruncated,
		Nodes:                  nodeOutputs,
		NodesTruncated:         nodesTruncated,
		Edges:                  edgeOutputs,
		Signals:                signals,
	}
	return marshalJSON(output)
}

func normalizeSQLExecution(execution sparkhistoryclient.SQLExecutionData, maxText int) SQLExecutionSummary {
	return SQLExecutionSummary{
		ExecutionID:    execution.ID,
		Status:         normalizeStatus(execution.Status),
		Description:    sanitizeText(execution.Description, maxText),
		SubmissionTime: formatRequiredTimestamp(execution.SubmissionTime),
		DurationMS:     execution.Duration,
		RunningJobIDs:  sortedInt64s(execution.RunningJobIDs),
		SuccessJobIDs:  sortedInt64s(execution.SuccessJobIDs),
		FailedJobIDs:   sortedInt64s(execution.FailedJobIDs),
	}
}

func normalizeSQLNode(node sparkhistoryclient.SQLNode, maxText int) SQLNodeOutput {
	metrics := make([]SQLMetricOutput, 0, len(node.Metrics))
	for _, metric := range node.Metrics {
		metrics = append(metrics, SQLMetricOutput{
			Name:  sanitizeText(metric.Name, maxText),
			Value: sanitizeText(metric.Value, maxText),
		})
	}
	sort.SliceStable(metrics, func(i, j int) bool {
		if metrics[i].Name != metrics[j].Name {
			return metrics[i].Name < metrics[j].Name
		}
		return metrics[i].Value < metrics[j].Value
	})
	return SQLNodeOutput{
		NodeID:              node.NodeID,
		NodeName:            sanitizeText(node.NodeName, maxText),
		WholeStageCodegenID: node.WholeStageCodegenID,
		Metrics:             metrics,
	}
}

// sqlPlanSignals computes robust operator-presence signals from all fetched
// node names.
func sqlPlanSignals(nodes []sparkhistoryclient.SQLNode, edges []sparkhistoryclient.SQLPlanGraphEdge) SQLPlanSignals {
	signals := SQLPlanSignals{NodeCount: len(nodes), EdgeCount: len(edges)}
	for _, node := range nodes {
		name := strings.ToLower(node.NodeName)
		if strings.Contains(name, "adaptivesparkplan") || strings.Contains(name, "adaptive") {
			signals.HasAdaptivePlan = true
		}
		if strings.Contains(name, "exchange") {
			signals.HasExchange = true
		}
		if strings.Contains(name, "reusedexchange") {
			signals.HasReusedExchange = true
		}
		if strings.Contains(name, "sort") {
			signals.HasSort = true
		}
		if strings.Contains(name, "broadcast") {
			signals.HasBroadcast = true
		}
		if strings.Contains(name, "join") {
			signals.HasJoin = true
		}
		if strings.Contains(name, "aggregate") {
			signals.HasAggregate = true
		}
		if strings.Contains(name, "scan") {
			signals.HasScan = true
		}
	}
	return signals
}

// splitAQEPlanViews derives optional initial/final views from explicit plan
// section markers. Sections of the same kind are joined in encounter order.
func splitAQEPlanViews(plan string, maxCharacters int) (initial, final *string, initialCount, finalCount int, initialTruncated, finalTruncated bool) {
	if plan == "" {
		return nil, nil, 0, 0, false, false
	}

	type section struct {
		kind  string
		lines []string
	}
	sections := make([]section, 0, 2)
	current := -1
	for _, line := range strings.Split(plan, "\n") {
		switch {
		case aqeInitialMarker.MatchString(line):
			sections = append(sections, section{kind: "initial", lines: []string{line}})
			current = len(sections) - 1
		case aqeFinalMarker.MatchString(line):
			sections = append(sections, section{kind: "final", lines: []string{line}})
			current = len(sections) - 1
		default:
			if current >= 0 {
				sections[current].lines = append(sections[current].lines, line)
			}
		}
	}

	initialSections := make([]string, 0, 2)
	finalSections := make([]string, 0, 2)
	for _, part := range sections {
		text := strings.TrimRight(strings.Join(part.lines, "\n"), "\n")
		switch part.kind {
		case "initial":
			initialSections = append(initialSections, text)
		case "final":
			finalSections = append(finalSections, text)
		}
	}

	if len(initialSections) > 0 {
		initialCount = len(initialSections)
		text, _, truncated := sanitizePlanText(strings.Join(initialSections, "\n\n"), maxCharacters)
		initial = &text
		initialTruncated = truncated
	}
	if len(finalSections) > 0 {
		finalCount = len(finalSections)
		text, _, truncated := sanitizePlanText(strings.Join(finalSections, "\n\n"), maxCharacters)
		final = &text
		finalTruncated = truncated
	}
	return initial, final, initialCount, finalCount, initialTruncated, finalTruncated
}

func sortedInt64s(values []int64) []int64 {
	sorted := append([]int64{}, values...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i] < sorted[j]
	})
	return sorted
}

// NewSQLListTool creates a new SQLListTool.
func NewSQLListTool(ctx context.Context, configs Configs) (*SQLListTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	sqlListTool := &SQLListTool{baseTool: base}
	description := sqlListDescription + "\n" + discoveryGuidance + "\n" + sqlPlanGuidance
	invokable, err := utils.InferTool(toolNameSQLList, description, sqlListTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_sql_list")
	}
	sqlListTool.InvokableTool = invokable
	return sqlListTool, nil
}

// NewSQLDescribeTool creates a new SQLDescribeTool.
func NewSQLDescribeTool(ctx context.Context, configs Configs) (*SQLDescribeTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	sqlDescribeTool := &SQLDescribeTool{baseTool: base}
	description := sqlDescribeDescription + "\n" + sqlPlanGuidance + "\n" + comparisonGuidance
	invokable, err := utils.InferTool(toolNameSQLDescribe, description, sqlDescribeTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_sql_describe")
	}
	sqlDescribeTool.InvokableTool = invokable
	return sqlDescribeTool, nil
}
