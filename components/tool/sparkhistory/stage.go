package sparkhistory

import (
	"context"
	"sort"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/goccy/go-json"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
)

const stageListDescription = `
** General Purpose **
It lists stage attempts for a Spark application, with flat metric totals,
task counters, failure reasons and scheduling information.

** Inputs **
- instance (required): configured SHS instance.
- applicationID (required): exact Spark application ID.
- attemptID: optional application attempt ID.
- stageID: restrict to all attempts of this numeric stage; zero is valid.
- status: active, complete, pending, failed or skipped.
- filter: JSON selector or RE2 filter on normalized stages.
- limit: result cap, default 100, maximum 1000.

** Output **
It returns 'stages' sorted by stage ID then stage attempt ID, plus 'meta'.
Metrics use explicit units (MS/NS/bytes/records). This list never requests task
distributions; use sparkhistory_stage_diagnose for quantiles, skew, spill,
speculation and failed/slow task samples.

** Diagnosis guidance **
Stage status is independent of application completion. A skipped stage is not a
failure. Use the stage attempt ID from this output, not just the stage ID, when
asking for diagnosis or tasks.
`

// StageListParams filters stage discovery.
type StageListParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	StageID       *int64 `json:"stageID,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Restrict to all attempts of this stage; zero is valid."`
	Status        string `json:"status,omitempty" validate:"omitempty,oneof=active complete pending failed skipped" jsonschema:"(optional) Native stage status."`
	Filter        string `json:"filter,omitempty" validate:"omitempty,max=4096" jsonschema:"(optional) JSON selector or RE2 filter."`
	Limit         int    `json:"limit,omitempty" validate:"omitempty,gte=1,lte=1000" jsonschema:"(optional) Result cap, default 100."`
}

// StageListTool implements sparkhistory_stage_list.
type StageListTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke lists and locally filters stage attempts.
func (t *StageListTool) Invoke(ctx context.Context, params *StageListParams) (string, error) {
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
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	stages, err := client.ListStages(ctx, ref, sparkhistoryclient.StageQuery{
		StageID: params.StageID,
		Status:  params.Status,
	})
	if err != nil {
		return "", errors.Wrap(err, "failed to list Spark stages")
	}

	sort.SliceStable(stages, func(i, j int) bool {
		if stages[i].StageID != stages[j].StageID {
			return stages[i].StageID < stages[j].StageID
		}
		return stages[i].AttemptID < stages[j].AttemptID
	})

	config := t.config(params.Instance)
	matched := make([]StageSummary, 0, len(stages))
	for _, stage := range stages {
		normalized := normalizeStage(stage, config.MaxTextCharacters)
		raw, marshalErr := json.Marshal(normalized)
		if marshalErr != nil {
			return "", errors.Wrap(marshalErr, "failed to marshal stage")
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
		note = "matched stages are omitted by the limit; narrow with status, stageID or a filter."
	}
	output := StageListOutput{
		Stages: returned,
		Meta: ListMeta{
			Scanned:        len(stages),
			Matched:        len(matched),
			Returned:       len(returned),
			ResultsOmitted: resultsOmitted,
			Note:           note,
		},
	}
	return marshalJSON(output)
}

// NewStageListTool creates a new StageListTool.
func NewStageListTool(ctx context.Context, configs Configs) (*StageListTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	stageListTool := &StageListTool{baseTool: base}
	description := stageListDescription + "\n" + discoveryGuidance + "\n" + diagnosisGuidance
	invokable, err := utils.InferTool(toolNameStageList, description, stageListTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_stage_list")
	}
	stageListTool.InvokableTool = invokable
	return stageListTool, nil
}
