package sparkhistory

import (
	"context"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

const stageDiagnoseDescription = `
** General Purpose **
It diagnoses one stage attempt with bounded evidence: SHS-computed quantiles,
flat stage totals, skew and straggler ratios, GC pressure, spill and shuffle
totals, speculation counters, the slowest successful tasks and a failed-task
sample with grouped reasons.

** Inputs **
- instance (required): configured SHS instance.
- applicationID (required): exact Spark application ID.
- attemptID: optional application attempt ID.
- stageID (required): numeric stage ID; zero is valid.
- stageAttemptID (required): numeric stage attempt ID; zero is valid.
- sampleSize: size of each slow/failed sample, default 20, maximum 100.

** Output **
It returns JSON with 'stage', fixed 'quantiles' (0, 0.5, 0.9, 0.95, 0.99, 1),
'taskSummary', 'taskSummarySource' (stage/taskSummary/none), 'skew',
'speculation', 'slowestSuccessfulTasks', 'failedTasks', 'failureReasons',
'failureReasonGroupsOmitted', 'failedTaskSampleComplete' and 'warnings'.

Ratios are null when the denominator is missing or zero; they are never NaN or
Infinite. Failure-reason counts are scoped to the returned failed-task sample:
the stage's failed-task counter is the real total. A pending stage may have no
task metric distributions yet; that is reported with a warning, not an error.

** Diagnosis guidance **
Treat ratios as evidence, not a verdict. Compare max/median for skew,
p95/median for stragglers, GC/executor-run-time for memory pressure, and spill
or shuffle totals against input size. Use sparkhistory_task_list to page more
tasks and sparkhistory_executor_list or sparkhistory_environment to inspect
resources and configuration. Driver/executor logs are unavailable.
`

// StageDiagnoseParams selects one stage attempt.
type StageDiagnoseParams struct {
	Instance       string `json:"instance" validate:"required,max=128" jsonschema:"(required) SHS instance."`
	ApplicationID  string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Spark application ID."`
	AttemptID      string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	StageID        *int64 `json:"stageID" validate:"required,gte=0" jsonschema:"(required) Numeric stage ID; zero is valid."`
	StageAttemptID *int64 `json:"stageAttemptID" validate:"required,gte=0" jsonschema:"(required) Numeric stage attempt ID; zero is valid."`
	SampleSize     int    `json:"sampleSize,omitempty" validate:"omitempty,gte=1,lte=100" jsonschema:"(optional) Size of each slow/failed sample, default 20."`
}

// StageDiagnoseTool implements sparkhistory_stage_diagnose.
type StageDiagnoseTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke performs the sequential diagnosis request plan.
func (t *StageDiagnoseTool) Invoke(ctx context.Context, params *StageDiagnoseParams) (string, error) {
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

	sampleSize := params.SampleSize
	if sampleSize == 0 {
		sampleSize = 20
	}
	config := t.config(params.Instance)
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	stageID, stageAttemptID := *params.StageID, *params.StageAttemptID

	stage, err := client.GetStageAttempt(ctx, ref, stageID, stageAttemptID, true, defaultQuantilesParam)
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", stageNotFoundError(params.ApplicationID, formatInt64(stageID), formatInt64(stageAttemptID))
		}
		return "", errors.Wrap(err, "failed to get Spark stage attempt")
	}

	warnings := make([]string, 0, 4)
	var distribution *sparkhistoryclient.TaskMetricDistributions
	source := "none"
	switch {
	case stage.TaskMetricsDistributions != nil:
		distribution = stage.TaskMetricsDistributions
		source = "stage"
	default:
		summary, summaryErr := client.GetTaskSummary(ctx, ref, stageID, stageAttemptID, defaultQuantilesParam)
		switch {
		case summaryErr == nil:
			distribution = &summary
			source = "taskSummary"
		case sparkhistoryclient.IsHTTPStatus(summaryErr, 404):
			warnings = append(warnings, "No task metric distributions are available yet for this stage attempt; it may be pending or have no retained task metrics.")
		default:
			return "", errors.Wrap(summaryErr, "failed to get Spark task summary")
		}
	}

	var taskSummary *MetricQuantiles
	if distribution != nil {
		taskSummary = quantilesFromDistribution(*distribution, &warnings)
	}

	successfulTasks, err := client.ListTasks(ctx, ref, stageID, stageAttemptID, sparkhistoryclient.TaskQuery{
		Offset: 0,
		Length: sampleSize,
		SortBy: "-runtime",
		Status: "success",
	})
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", taskPageNotFoundError(params.ApplicationID, formatInt64(stageID), formatInt64(stageAttemptID))
		}
		return "", errors.Wrap(err, "failed to list slow successful Spark tasks")
	}

	failedTasks, err := client.ListTasks(ctx, ref, stageID, stageAttemptID, sparkhistoryclient.TaskQuery{
		Offset: 0,
		Length: sampleSize,
		SortBy: "-runtime",
		Status: "failed",
	})
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", taskPageNotFoundError(params.ApplicationID, formatInt64(stageID), formatInt64(stageAttemptID))
		}
		return "", errors.Wrap(err, "failed to list failed Spark tasks")
	}

	slowest := make([]TaskOutput, 0, len(successfulTasks))
	for _, task := range successfulTasks {
		slowest = append(slowest, normalizeTask(task, config.MaxTextCharacters))
	}
	failed := make([]TaskOutput, 0, len(failedTasks))
	for _, task := range failedTasks {
		failed = append(failed, normalizeTask(task, config.MaxTextCharacters))
	}

	reasons, omittedReasons := groupFailureReasons(failed, maxFailureReasonGroups)
	skew := buildSkewSignals(taskSummary, stage)

	output := StageDiagnoseOutput{
		Stage:                      normalizeStage(stage, config.MaxTextCharacters),
		Quantiles:                  defaultQuantiles,
		TaskSummary:                taskSummary,
		TaskSummarySource:          source,
		Skew:                       skew,
		Speculation:                normalizeSpeculation(stage.SpeculationSummary),
		SlowestSuccessfulTasks:     slowest,
		FailedTasks:                failed,
		FailureReasons:             reasons,
		FailureReasonGroupsOmitted: omittedReasons,
		FailedTaskSampleComplete:   len(failed) == stage.NumFailedTasks,
		Warnings:                   warnings,
	}
	return marshalJSON(output)
}

func buildSkewSignals(summary *MetricQuantiles, stage sparkhistoryclient.StageData) SkewSignals {
	signals := SkewSignals{
		MemoryBytesSpilledTotal: stage.MemoryBytesSpilled,
		DiskBytesSpilledTotal:   stage.DiskBytesSpilled,
	}
	if summary != nil {
		signals.DurationMaxToMedian = positiveRatio(quantileMax(summary.DurationMS), quantileP50(summary.DurationMS))
		signals.DurationP95ToMedian = positiveRatio(quantileP95(summary.DurationMS), quantileP50(summary.DurationMS))
		signals.InputBytesMaxToMedian = positiveRatio(quantileMax(summary.InputBytes), quantileP50(summary.InputBytes))
		signals.ShuffleReadBytesMaxToMedian = positiveRatio(quantileMax(summary.ShuffleReadBytes), quantileP50(summary.ShuffleReadBytes))
		signals.ShuffleWriteBytesMaxToMedian = positiveRatio(quantileMax(summary.ShuffleWriteBytes), quantileP50(summary.ShuffleWriteBytes))
		signals.MemorySpillMaxToMedian = positiveRatio(quantileMax(summary.MemoryBytesSpilled), quantileP50(summary.MemoryBytesSpilled))
		signals.DiskSpillMaxToMedian = positiveRatio(quantileMax(summary.DiskBytesSpilled), quantileP50(summary.DiskBytesSpilled))
		signals.GCTimeMaxToMedian = positiveRatio(quantileMax(summary.JVMGCTimeMS), quantileP50(summary.JVMGCTimeMS))
	}

	gcTime := float64(stage.JVMGCTime)
	runTime := float64(stage.ExecutorRunTime)
	signals.GCTimeToExecutorRunTime = positiveRatio(&gcTime, &runTime)
	return signals
}

func normalizeSpeculation(summary *sparkhistoryclient.SpeculationStageSummary) *SpeculationSummary {
	if summary == nil {
		return nil
	}
	return &SpeculationSummary{
		NumTasks:          summary.NumTasks,
		NumActiveTasks:    summary.NumActiveTasks,
		NumCompletedTasks: summary.NumCompletedTasks,
		NumFailedTasks:    summary.NumFailedTasks,
		NumKilledTasks:    summary.NumKilledTasks,
	}
}

// NewStageDiagnoseTool creates a new StageDiagnoseTool.
func NewStageDiagnoseTool(ctx context.Context, configs Configs) (*StageDiagnoseTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	stageDiagnoseTool := &StageDiagnoseTool{baseTool: base}
	description := stageDiagnoseDescription + "\n" + diagnosisGuidance + "\n" + comparisonGuidance
	invokable, err := utils.InferTool(toolNameStageDiagnose, description, stageDiagnoseTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_stage_diagnose")
	}
	stageDiagnoseTool.InvokableTool = invokable
	return stageDiagnoseTool, nil
}
