package sparkhistory

import (
	"context"
	_ "embed"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"emperror.dev/errors"
	"github.com/goccy/go-json"
	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/redact"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/strutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// Embedded agent guidance shared by tool descriptions.
//
//go:embed prompts/discovery_guidance.md
var discoveryGuidance string

//go:embed prompts/diagnosis_guidance.md
var diagnosisGuidance string

//go:embed prompts/sql_plan_guidance.md
var sqlPlanGuidance string

//go:embed prompts/comparison_guidance.md
var comparisonGuidance string

const (
	truncationMarker = "...(truncated)"
	// defaultQuantilesParam is the fixed SHS quantile query.
	defaultQuantilesParam = "0.0,0.5,0.9,0.95,0.99,1.0"
	// maxErrorDivisionSamples caps failed-task sample groups.
	maxFailureReasonGroups = 20
)

func validateParams(v any) error {
	return validate.Struct(v)
}

func formatInt64(value int64) string {
	return strconv.FormatInt(value, 10)
}

func marshalJSON(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", errors.Wrap(err, "failed to marshal output")
	}
	return string(data), nil
}

// truncateSHSText caps value to maxCharacters runes and reports the original
// rune count. Truncation is rune-aware.
func truncateSHSText(value string, maxCharacters int) (text string, originalCharacters int, truncated bool) {
	originalCharacters = utf8.RuneCountInString(value)
	if maxCharacters <= 0 || originalCharacters <= maxCharacters {
		return value, originalCharacters, false
	}
	return strutil.Truncate(value, maxCharacters, truncationMarker), originalCharacters, true
}

// sanitizeText redacts and caps free-form SHS text.
func sanitizeText(value string, maxCharacters int) string {
	if value == "" {
		return ""
	}
	text, _, _ := truncateSHSText(redact.Text(value), maxCharacters)
	return text
}

func isAbsentTime(t time.Time) bool {
	return t.IsZero() || t.Unix() <= 0
}

// formatTimestamp renders an optional timestamp, omitting absent values (zero
// time or Unix epoch) instead of fabricating a date.
func formatTimestamp(timestamp *sparkhistoryclient.SparkTimestamp) string {
	if timestamp == nil || isAbsentTime(timestamp.Time) {
		return ""
	}
	return timestamp.UTC().Format(time.RFC3339Nano)
}

func formatRequiredTimestamp(timestamp sparkhistoryclient.SparkTimestamp) string {
	return formatTimestamp(&timestamp)
}

// durationMS computes end-start only when both timestamps exist and end is not
// before start.
func durationMS(start, end *sparkhistoryclient.SparkTimestamp) *int64 {
	if start == nil || end == nil || isAbsentTime(start.Time) || isAbsentTime(end.Time) {
		return nil
	}
	milliseconds := end.Sub(start.Time).Milliseconds()
	if milliseconds < 0 {
		return nil
	}
	return &milliseconds
}

// sortAttempts returns application attempts newest start first.
func sortAttempts(attempts []sparkhistoryclient.ApplicationAttemptInfo) []sparkhistoryclient.ApplicationAttemptInfo {
	sorted := append([]sparkhistoryclient.ApplicationAttemptInfo(nil), attempts...)
	sort.SliceStable(sorted, func(i, j int) bool {
		left, right := sorted[i], sorted[j]
		leftStart, rightStart := left.StartTime.Time, right.StartTime.Time
		if !leftStart.Equal(rightStart) {
			return leftStart.After(rightStart)
		}
		return left.AttemptID < right.AttemptID
	})
	return sorted
}

func normalizeApplication(app sparkhistoryclient.ApplicationInfo) ApplicationSummary {
	attempts := sortAttempts(app.Attempts)
	summary := ApplicationSummary{
		ApplicationID:       app.ID,
		Name:                app.Name,
		Status:              "unknown",
		AttemptCount:        len(app.Attempts),
		CoresGranted:        app.CoresGranted,
		MaxCores:            app.MaxCores,
		CoresPerExecutor:    app.CoresPerExecutor,
		MemoryPerExecutorMB: app.MemoryPerExecutorMB,
	}
	if len(attempts) > 0 {
		latest := normalizeAttempt(attempts[0])
		summary.LatestAttempt = &latest
		if latest.Completed {
			summary.Status = "completed"
		} else {
			summary.Status = "running"
		}
	}
	return summary
}

func normalizeAttempt(attempt sparkhistoryclient.ApplicationAttemptInfo) ApplicationAttemptOutput {
	return ApplicationAttemptOutput{
		AttemptID:    attempt.AttemptID,
		StartTime:    formatRequiredTimestamp(attempt.StartTime),
		EndTime:      formatTimestamp(&attempt.EndTime),
		LastUpdated:  formatTimestamp(&attempt.LastUpdated),
		DurationMS:   attempt.Duration,
		SparkUser:    attempt.SparkUser,
		Completed:    attempt.Completed,
		SparkVersion: attempt.SparkVersion,
	}
}

func normalizeJob(job sparkhistoryclient.JobData, maxText int) JobOutput {
	return JobOutput{
		JobID:               job.JobID,
		Name:                sanitizeText(job.Name, maxText),
		Description:         sanitizeText(job.Description, maxText),
		SubmissionTime:      formatTimestamp(job.SubmissionTime),
		CompletionTime:      formatTimestamp(job.CompletionTime),
		DurationMS:          durationMS(job.SubmissionTime, job.CompletionTime),
		StageIDs:            copyInt64s(job.StageIDs),
		JobGroup:            sanitizeText(job.JobGroup, maxText),
		JobTags:             job.JobTags,
		Status:              normalizeStatus(job.Status),
		NumTasks:            job.NumTasks,
		NumActiveTasks:      job.NumActiveTasks,
		NumCompletedTasks:   job.NumCompletedTasks,
		NumSkippedTasks:     job.NumSkippedTasks,
		NumFailedTasks:      job.NumFailedTasks,
		NumKilledTasks:      job.NumKilledTasks,
		NumCompletedIndices: job.NumCompletedIndices,
		NumActiveStages:     job.NumActiveStages,
		NumCompletedStages:  job.NumCompletedStages,
		NumSkippedStages:    job.NumSkippedStages,
		NumFailedStages:     job.NumFailedStages,
		KilledTasksSummary:  sortedCountValues(job.KilledTasksSummary),
	}
}

func normalizeStage(stage sparkhistoryclient.StageData, maxText int) StageSummary {
	return StageSummary{
		StageID:               stage.StageID,
		StageAttemptID:        stage.AttemptID,
		Status:                normalizeStatus(stage.Status),
		Name:                  sanitizeText(stage.Name, maxText),
		Description:           sanitizeText(stage.Description, maxText),
		SubmissionTime:        formatTimestamp(stage.SubmissionTime),
		FirstTaskLaunchedTime: formatTimestamp(stage.FirstTaskLaunchedTime),
		CompletionTime:        formatTimestamp(stage.CompletionTime),
		DurationMS:            durationMS(stage.SubmissionTime, stage.CompletionTime),
		NumTasks:              stage.NumTasks,
		NumActiveTasks:        stage.NumActiveTasks,
		NumCompleteTasks:      stage.NumCompleteTasks,
		NumFailedTasks:        stage.NumFailedTasks,
		NumKilledTasks:        stage.NumKilledTasks,
		NumCompletedIndices:   stage.NumCompletedIndices,
		FailureReason:         sanitizeText(stage.FailureReason, maxText),
		SchedulingPool:        sanitizeText(stage.SchedulingPool, maxText),
		ResourceProfileID:     stage.ResourceProfileID,
		RDDIDs:                copyInt64s(stage.RDDIDs),
		Metrics:               totalsFromStage(stage),
	}
}

func normalizeTask(task sparkhistoryclient.TaskData, maxText int) TaskOutput {
	output := TaskOutput{
		TaskID:              task.TaskID,
		Index:               task.Index,
		Attempt:             task.Attempt,
		PartitionID:         task.PartitionID,
		LaunchTime:          formatRequiredTimestamp(task.LaunchTime),
		DurationMS:          task.Duration,
		ExecutorID:          task.ExecutorID,
		Host:                task.Host,
		Status:              normalizeStatus(task.Status),
		TaskLocality:        task.TaskLocality,
		Speculative:         task.Speculative,
		SchedulerDelayMS:    task.SchedulerDelay,
		GettingResultTimeMS: task.GettingResultTime,
		ErrorMessage:        sanitizeText(task.ErrorMessage, maxText),
	}
	if task.TaskMetrics != nil {
		metrics := totalsFromTask(*task.TaskMetrics)
		output.Metrics = &metrics
	}
	return output
}

func normalizeExecutor(executor sparkhistoryclient.ExecutorSummary, maxText int) ExecutorOutput {
	output := ExecutorOutput{
		ID:                     executor.ID,
		HostPort:               executor.HostPort,
		IsActive:               executor.IsActive,
		RDDBlocks:              executor.RDDBlocks,
		MemoryUsedBytes:        executor.MemoryUsed,
		DiskUsedBytes:          executor.DiskUsed,
		TotalCores:             executor.TotalCores,
		MaxTasks:               executor.MaxTasks,
		ActiveTasks:            executor.ActiveTasks,
		FailedTasks:            executor.FailedTasks,
		CompletedTasks:         executor.CompletedTasks,
		TotalTasks:             executor.TotalTasks,
		TotalDurationMS:        executor.TotalDuration,
		TotalGCTimeMS:          executor.TotalGCTime,
		TotalInputBytes:        executor.TotalInputBytes,
		TotalShuffleReadBytes:  executor.TotalShuffleRead,
		TotalShuffleWriteBytes: executor.TotalShuffleWrite,
		MaxMemoryBytes:         executor.MaxMemory,
		AddTime:                formatRequiredTimestamp(executor.AddTime),
		RemoveTime:             formatTimestamp(executor.RemoveTime),
		RemoveReason:           sanitizeText(executor.RemoveReason, maxText),
		ResourceProfileID:      executor.ResourceProfileID,
		IsExcluded:             executor.IsExcluded,
		ExcludedInStages:       copyInt64s(executor.ExcludedInStages),
	}
	if executor.MemoryMetrics != nil {
		output.MemoryMetrics = &MemoryMetrics{
			UsedOnHeapStorageMemoryBytes:   executor.MemoryMetrics.UsedOnHeapStorageMemory,
			UsedOffHeapStorageMemoryBytes:  executor.MemoryMetrics.UsedOffHeapStorageMemory,
			TotalOnHeapStorageMemoryBytes:  executor.MemoryMetrics.TotalOnHeapStorageMemory,
			TotalOffHeapStorageMemoryBytes: executor.MemoryMetrics.TotalOffHeapStorageMemory,
		}
	}
	if len(executor.PeakMemoryMetrics) > 0 {
		output.PeakMemoryMetrics = make(map[string]int64, len(executor.PeakMemoryMetrics))
		for name, value := range executor.PeakMemoryMetrics {
			output.PeakMemoryMetrics[name] = value
		}
	}
	sort.Slice(output.ExcludedInStages, func(i, j int) bool {
		return output.ExcludedInStages[i] < output.ExcludedInStages[j]
	})
	return output
}

// summarizeExecutors aggregates non-driver executors. The driver is reported
// separately and excluded from every aggregate.
func summarizeExecutors(executors []sparkhistoryclient.ExecutorSummary, maxText int) ResourceSummary {
	var summary ResourceSummary
	for _, executor := range executors {
		normalized := normalizeExecutor(executor, maxText)
		if executor.ID == "driver" {
			driver := normalized
			summary.Driver = &driver
			continue
		}

		if executor.IsActive {
			summary.ActiveExecutors++
			summary.ActiveExecutorCores += executor.TotalCores
			summary.ActiveExecutorMaxMemoryBytes += executor.MaxMemory
		} else {
			summary.InactiveExecutors++
		}

		summary.ActiveTasks += executor.ActiveTasks
		summary.CompletedTasks += executor.CompletedTasks
		summary.FailedTasks += executor.FailedTasks
		summary.TotalTasks += executor.TotalTasks
		summary.TotalDurationMS += executor.TotalDuration
		summary.TotalGCTimeMS += executor.TotalGCTime
		summary.TotalInputBytes += executor.TotalInputBytes
		summary.TotalShuffleReadBytes += executor.TotalShuffleRead
		summary.TotalShuffleWriteBytes += executor.TotalShuffleWrite
	}
	return summary
}

// sortExecutors orders the driver first, then decimal executor IDs by numeric
// value, then non-decimal IDs lexically.
func sortExecutors(executors []sparkhistoryclient.ExecutorSummary) {
	sort.SliceStable(executors, func(i, j int) bool {
		left, right := executors[i], executors[j]
		if left.ID == "driver" || right.ID == "driver" {
			return left.ID == "driver" && right.ID != "driver"
		}
		leftNumber, leftOK := parseExecutorNumber(left.ID)
		rightNumber, rightOK := parseExecutorNumber(right.ID)
		switch {
		case leftOK && rightOK && leftNumber != rightNumber:
			return leftNumber < rightNumber
		case leftOK && !rightOK:
			return true
		case !leftOK && rightOK:
			return false
		}
		return left.ID < right.ID
	})
}

func parseExecutorNumber(id string) (int64, bool) {
	if id == "" {
		return 0, false
	}
	var value int64
	for _, r := range id {
		if r < '0' || r > '9' {
			return 0, false
		}
		value = value*10 + int64(r-'0')
	}
	return value, true
}

// applicationNotFoundError performs one bounded candidate search and returns an
// actionable error pointing back to the list tool.
func applicationNotFoundError(ctx context.Context, client sparkhistoryclient.API, applicationID string) error {
	apps, err := client.ListApplications(ctx, sparkhistoryclient.ApplicationQuery{Limit: 200})
	searched := "Searched the 200 most recent applications."
	candidates := make([]string, 0, 2*len(apps))
	if err != nil {
		searched = "A bounded candidate search of recent applications failed; list applications explicitly."
	}
	for _, app := range apps {
		candidates = append(candidates, app.ID)
		if app.Name != "" {
			candidates = append(candidates, app.Name)
		}
	}
	matches := toolutil.CloseMatches(applicationID, candidates, 10)
	return toolutil.NotFoundWithCandidatesError(
		"Spark application", applicationID, "", matches, searched,
		"Call sparkhistory_application_list with name/date/status filters or an exact application ID.",
	)
}

func jobNotFoundError(applicationID string, jobID string) error {
	return errors.Errorf(
		"Spark job %s not found for application %q. Call sparkhistory_job without jobID to list the application jobs with their IDs.",
		jobID, applicationID,
	)
}

func stageNotFoundError(applicationID, stageID, stageAttemptID string) error {
	return errors.Errorf(
		"Spark stage %s attempt %s not found for application %q. Call sparkhistory_stage_list to obtain valid stage and stage attempt IDs.",
		stageID, stageAttemptID, applicationID,
	)
}

func taskPageNotFoundError(applicationID, stageID, stageAttemptID string) error {
	return errors.Errorf(
		"Spark tasks not found for stage %s attempt %s of application %q. Verify the stage IDs with sparkhistory_stage_list; pending or pruned stage attempts may have no task page.",
		stageID, stageAttemptID, applicationID,
	)
}

func sqlExecutionNotFoundError(applicationID, executionID string) error {
	return errors.Errorf(
		"Spark SQL execution %s not found for application %q. Call sparkhistory_sql_list to obtain valid execution IDs.",
		executionID, applicationID,
	)
}

// normalizeStatus lowercases a Spark status for stable tool output.
func normalizeStatus(status string) string {
	return strings.ToLower(strings.TrimSpace(status))
}

func copyInt64s(values []int64) []int64 {
	if len(values) == 0 {
		return []int64{}
	}
	return append([]int64(nil), values...)
}

func sortedCountValues(values map[string]int) []CountValue {
	if len(values) == 0 {
		return nil
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	counts := make([]CountValue, 0, len(names))
	for _, name := range names {
		counts = append(counts, CountValue{Name: name, Count: values[name]})
	}
	return counts
}
