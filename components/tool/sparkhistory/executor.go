package sparkhistory

import (
	"context"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/goccy/go-json"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
)

const executorListDescription = `
** General Purpose **
It lists executors for an application and returns the driver separately from
executor aggregates.

** Inputs **
- instance, applicationID, attemptID: application reference.
- activeOnly: when true, query active executors only; default false includes
  dead executors.
- filter: JSON selector or RE2 filter on normalized executors.
- limit: result cap, default 100, maximum 1000.

** Output **
It returns 'executors' (driver first, then decimal executor IDs numerically),
'summary' computed over all fetched executors before filtering/limiting, and
'meta'. Memory fields are bytes. Active executor memory sums Spark storage
memory (maxMemory), not configured container memory. Executor log URLs,
attributes, arbitrary resource values and thread dumps are never returned.

** Diagnosis guidance **
Use inactive executors and removal reasons to spot lost or excluded workers.
Executors do not explain a skew by themselves; combine them with stage
distributions and sparkhistory_environment for configured memory and CPU.
`

// ExecutorListParams selects executors.
type ExecutorListParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	ActiveOnly    bool   `json:"activeOnly,omitempty" jsonschema:"(optional) Use active executors only; default false includes dead executors."`
	Filter        string `json:"filter,omitempty" validate:"omitempty,max=4096" jsonschema:"(optional) JSON selector or RE2 filter."`
	Limit         int    `json:"limit,omitempty" validate:"omitempty,gte=1,lte=1000" jsonschema:"(optional) Result cap, default 100."`
}

// ExecutorListTool implements sparkhistory_executor_list.
type ExecutorListTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke lists, sorts, summarizes and locally filters executors.
func (t *ExecutorListTool) Invoke(ctx context.Context, params *ExecutorListParams) (string, error) {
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

	limit := params.Limit
	if limit == 0 {
		limit = 100
	}
	config := t.config(params.Instance)
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	executors, err := client.ListExecutors(ctx, ref, params.ActiveOnly)
	if err != nil {
		return "", errors.Wrap(err, "failed to list Spark executors")
	}

	summary := summarizeExecutors(executors, config.MaxTextCharacters)
	sortExecutors(executors)

	matched := make([]ExecutorOutput, 0, len(executors))
	for _, executor := range executors {
		normalized := normalizeExecutor(executor, config.MaxTextCharacters)
		raw, marshalErr := json.Marshal(normalized)
		if marshalErr != nil {
			return "", errors.Wrap(marshalErr, "failed to marshal executor")
		}
		if !matcher.MatchJSON(raw) {
			continue
		}
		matched = append(matched, normalized)
	}

	returned := matched
	resultsOmitted := 0
	if len(returned) > limit {
		resultsOmitted = len(returned) - limit
		returned = returned[:limit]
	}

	note := ""
	if resultsOmitted > 0 {
		note = "matched executors are omitted by the limit; narrow with activeOnly or a filter."
	}
	output := ExecutorListOutput{
		Executors: returned,
		Summary:   summary,
		Meta: ListMeta{
			Scanned:        len(executors),
			Matched:        len(matched),
			Returned:       len(returned),
			ResultsOmitted: resultsOmitted,
			Note:           note,
		},
	}
	return marshalJSON(output)
}

// NewExecutorListTool creates a new ExecutorListTool.
func NewExecutorListTool(ctx context.Context, configs Configs) (*ExecutorListTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	executorListTool := &ExecutorListTool{baseTool: base}
	description := executorListDescription + "\n" + diagnosisGuidance
	invokable, err := utils.InferTool(toolNameExecutorList, description, executorListTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_executor_list")
	}
	executorListTool.InvokableTool = invokable
	return executorListTool, nil
}
