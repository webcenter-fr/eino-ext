package sparkhistory

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func sixQuantiles() []float64 { return []float64{0, 0.5, 0.9, 0.95, 0.99, 1} }

func durationDistribution() sparkhistoryclient.TaskMetricDistributions {
	return sparkhistoryclient.TaskMetricDistributions{
		Quantiles: sixQuantiles(),
		Duration:  []float64{1000, 2000, 3000, 4000, 5000, 10000},
		JVMGCTime: []float64{0, 10, 20, 30, 40, 50},
		InputMetrics: sparkhistoryclient.InputMetricDistributions{
			BytesRead: []float64{10, 20, 30, 40, 50, 60},
		},
		ShuffleReadMetrics: sparkhistoryclient.ShuffleReadMetricDistributions{
			ReadBytes: []float64{1, 2, 3},
		},
	}
}

func TestStageDiagnoseUsesEmbeddedDistributions(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	var capturedQuantiles string
	var capturedWithSummaries bool
	distribution := durationDistribution()
	api.getStageAttemptFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, withSummaries bool, quantiles string) (sparkhistoryclient.StageData, error) {
		assert.Equal(t, int64(0), stageID)
		assert.Equal(t, int64(0), attemptID)
		capturedWithSummaries = withSummaries
		capturedQuantiles = quantiles
		return sparkhistoryclient.StageData{
			StageID:                  stageID,
			AttemptID:                attemptID,
			Status:                   "COMPLETE",
			NumTasks:                 10,
			NumFailedTasks:           0,
			ExecutorRunTime:          1000,
			JVMGCTime:                100,
			MemoryBytesSpilled:       4096,
			DiskBytesSpilled:         8192,
			TaskMetricsDistributions: &distribution,
			SpeculationSummary:       &sparkhistoryclient.SpeculationStageSummary{NumTasks: 2, NumCompletedTasks: 1, NumKilledTasks: 1},
		}, nil
	}
	api.getTaskSummaryFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, string) (sparkhistoryclient.TaskMetricDistributions, error) {
		t.Fatal("taskSummary must not be called when the stage embeds distributions")
		return sparkhistoryclient.TaskMetricDistributions{}, nil
	}

	tool := &StageDiagnoseTool{baseTool: newTestBase(api)}
	zero := int64(0)
	output, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
	})
	require.NoError(t, err)
	assert.True(t, capturedWithSummaries)
	assert.Equal(t, defaultQuantilesParam, capturedQuantiles)

	var decoded StageDiagnoseOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Equal(t, "stage", decoded.TaskSummarySource)
	assert.Equal(t, []float64{0, 0.5, 0.9, 0.95, 0.99, 1}, decoded.Quantiles)
	require.NotNil(t, decoded.TaskSummary)
	require.NotNil(t, decoded.TaskSummary.DurationMS)
	assert.Equal(t, 1000.0, *decoded.TaskSummary.DurationMS.Min)
	assert.Equal(t, 2000.0, *decoded.TaskSummary.DurationMS.P50)
	assert.Equal(t, 3000.0, *decoded.TaskSummary.DurationMS.P90)
	assert.Equal(t, 4000.0, *decoded.TaskSummary.DurationMS.P95)
	assert.Equal(t, 5000.0, *decoded.TaskSummary.DurationMS.P99)
	assert.Equal(t, 10000.0, *decoded.TaskSummary.DurationMS.Max)

	require.NotNil(t, decoded.Skew.DurationMaxToMedian)
	assert.Equal(t, 5.0, *decoded.Skew.DurationMaxToMedian)
	require.NotNil(t, decoded.Skew.DurationP95ToMedian)
	assert.Equal(t, 2.0, *decoded.Skew.DurationP95ToMedian)
	require.NotNil(t, decoded.Skew.GCTimeMaxToMedian)
	assert.Equal(t, 5.0, *decoded.Skew.GCTimeMaxToMedian)
	require.NotNil(t, decoded.Skew.GCTimeToExecutorRunTime)
	assert.InDelta(t, 0.1, *decoded.Skew.GCTimeToExecutorRunTime, 1e-9)
	assert.Equal(t, int64(4096), decoded.Skew.MemoryBytesSpilledTotal)
	assert.Equal(t, int64(8192), decoded.Skew.DiskBytesSpilledTotal)

	require.NotNil(t, decoded.Speculation)
	assert.Equal(t, 2, decoded.Speculation.NumTasks)
	assert.Equal(t, 1, decoded.Speculation.NumKilledTasks)
	assert.True(t, decoded.FailedTaskSampleComplete)
}

func TestStageDiagnoseTaskSummaryFallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		summaryErr error
		wantSource string
		wantWarn   bool
	}{
		{name: "summary available", wantSource: "taskSummary"},
		{
			name:       "pending summary",
			summaryErr: &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "taskSummary"},
			wantSource: "none",
			wantWarn:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			api := &fakeAPI{}
			api.getStageAttemptFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, _ bool, _ string) (sparkhistoryclient.StageData, error) {
				return sparkhistoryclient.StageData{StageID: stageID, AttemptID: attemptID, NumTasks: 1}, nil
			}
			api.getTaskSummaryFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, string) (sparkhistoryclient.TaskMetricDistributions, error) {
				return durationDistribution(), tt.summaryErr
			}

			tool := &StageDiagnoseTool{baseTool: newTestBase(api)}
			zero := int64(0)
			output, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
				Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
			})
			require.NoError(t, err)

			var decoded StageDiagnoseOutput
			require.NoError(t, jsonUnmarshal(output, &decoded))
			assert.Equal(t, tt.wantSource, decoded.TaskSummarySource)
			if tt.wantWarn {
				assert.Nil(t, decoded.TaskSummary)
				assert.NotEmpty(t, decoded.Warnings)
			} else {
				assert.NotNil(t, decoded.TaskSummary)
			}
		})
	}
}

func TestStageDiagnoseFallbackErrorIsFatal(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getStageAttemptFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, _ bool, _ string) (sparkhistoryclient.StageData, error) {
		return sparkhistoryclient.StageData{StageID: stageID, AttemptID: attemptID}, nil
	}
	api.getTaskSummaryFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, string) (sparkhistoryclient.TaskMetricDistributions, error) {
		return sparkhistoryclient.TaskMetricDistributions{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 500, Operation: "taskSummary"}
	}

	tool := &StageDiagnoseTool{baseTool: newTestBase(api)}
	zero := int64(0)
	_, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "task summary")
}

func TestStageDiagnoseShortArraysAndZeroDenominators(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	distribution := sparkhistoryclient.TaskMetricDistributions{
		Quantiles: sixQuantiles(),
		Duration:  []float64{0, 0, 0, 0, 0, 0},
		JVMGCTime: []float64{0, 0, 0, 0, 0, 0},
		InputMetrics: sparkhistoryclient.InputMetricDistributions{
			BytesRead: []float64{5, 10},
		},
		ShuffleReadMetrics: sparkhistoryclient.ShuffleReadMetricDistributions{
			ReadBytes: []float64{1, 2, 3},
		},
	}
	api.getStageAttemptFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, _ bool, _ string) (sparkhistoryclient.StageData, error) {
		return sparkhistoryclient.StageData{
			StageID: stageID, AttemptID: attemptID, TaskMetricsDistributions: &distribution,
		}, nil
	}

	tool := &StageDiagnoseTool{baseTool: newTestBase(api)}
	zero := int64(0)
	output, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
	})
	require.NoError(t, err)

	var decoded StageDiagnoseOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.NotNil(t, decoded.TaskSummary)
	require.NotNil(t, decoded.TaskSummary.DurationMS)
	assert.Equal(t, 0.0, *decoded.TaskSummary.DurationMS.Min)
	require.NotNil(t, decoded.TaskSummary.JVMGCTimeMS)
	assert.Nil(t, decoded.TaskSummary.OutputBytes, "absent metrics stay nil")

	require.NotNil(t, decoded.TaskSummary.InputBytes)
	assert.Equal(t, 5.0, *decoded.TaskSummary.InputBytes.Min)
	assert.Equal(t, 10.0, *decoded.TaskSummary.InputBytes.P50)
	assert.Nil(t, decoded.TaskSummary.InputBytes.P90)

	require.NotNil(t, decoded.TaskSummary.ShuffleReadBytes)
	assert.Equal(t, 1.0, *decoded.TaskSummary.ShuffleReadBytes.Min)
	assert.Equal(t, 3.0, *decoded.TaskSummary.ShuffleReadBytes.P90)
	assert.Nil(t, decoded.TaskSummary.ShuffleReadBytes.Max)

	assert.Nil(t, decoded.Skew.DurationMaxToMedian)
	assert.Nil(t, decoded.Skew.DurationP95ToMedian)
	assert.Nil(t, decoded.Skew.GCTimeMaxToMedian)
	assert.Nil(t, decoded.Skew.GCTimeToExecutorRunTime)

	warnings := strings.Join(decoded.Warnings, "\n")
	assert.Contains(t, warnings, "inputMetrics.bytesRead")
	assert.Contains(t, warnings, "shuffleReadMetrics.readBytes")
	assert.NotContains(t, warnings, "outputMetrics.bytesWritten")
}

func TestStageDiagnoseSamplesAndFailureGroups(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getStageAttemptFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, _ bool, _ string) (sparkhistoryclient.StageData, error) {
		return sparkhistoryclient.StageData{
			StageID: stageID, AttemptID: attemptID, NumTasks: 10, NumFailedTasks: 5,
			TaskMetricsDistributions: &sparkhistoryclient.TaskMetricDistributions{Quantiles: sixQuantiles(), Duration: []float64{1, 2, 3, 4, 5, 6}},
		}, nil
	}
	api.listTasksFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, _ int64, _ int64, q sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		assert.Equal(t, "-runtime", q.SortBy)
		switch q.Status {
		case "success":
			duration := int64(100)
			return []sparkhistoryclient.TaskData{{
				TaskID: 1, Status: "SUCCESS", Duration: &duration,
				TaskMetrics: &sparkhistoryclient.TaskMetrics{
					ShuffleReadMetrics: sparkhistoryclient.ShuffleReadMetrics{RemoteBytesRead: 7, LocalBytesRead: 3},
					JVMGCTime:          5,
				},
			}}, nil
		case "failed":
			return []sparkhistoryclient.TaskData{
				{TaskID: 2, Status: "FAILED", ErrorMessage: "b error"},
				{TaskID: 3, Status: "FAILED", ErrorMessage: "a error"},
				{TaskID: 4, Status: "FAILED", ErrorMessage: ""},
			}, nil
		}
		return nil, nil
	}

	tool := &StageDiagnoseTool{baseTool: newTestBase(api)}
	zero := int64(0)
	output, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero, SampleSize: 3,
	})
	require.NoError(t, err)

	var decoded StageDiagnoseOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.SlowestSuccessfulTasks, 1)
	require.NotNil(t, decoded.SlowestSuccessfulTasks[0].Metrics)
	assert.Equal(t, int64(10), decoded.SlowestSuccessfulTasks[0].Metrics.ShuffleReadBytes, "remote plus local")
	assert.Equal(t, int64(5), decoded.SlowestSuccessfulTasks[0].Metrics.JVMGCTimeMS)

	require.Len(t, decoded.FailedTasks, 3)
	assert.Equal(t, []FailureReasonGroup{
		{Reason: "(no error message)", Count: 1},
		{Reason: "a error", Count: 1},
		{Reason: "b error", Count: 1},
	}, decoded.FailureReasons)
	assert.False(t, decoded.FailedTaskSampleComplete, "5 failed tasks but only 3 sampled")
}

func TestFailureReasonGroupingCap(t *testing.T) {
	t.Parallel()

	tasks := make([]TaskOutput, 0, 25)
	for i := 0; i < 25; i++ {
		tasks = append(tasks, TaskOutput{ErrorMessage: string(rune('a'+i)) + " reason"})
	}
	groups, omitted := groupFailureReasons(tasks, maxFailureReasonGroups)
	assert.Len(t, groups, maxFailureReasonGroups)
	assert.Equal(t, 5, omitted)
	for i := 1; i < len(groups); i++ {
		assert.LessOrEqual(t, groups[i-1].Reason, groups[i].Reason)
	}
}

func TestStageDiagnoseTruncatesUTF8Reasons(t *testing.T) {
	t.Parallel()

	distribution := durationDistribution()
	api := &fakeAPI{}
	api.getStageAttemptFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, _ bool, _ string) (sparkhistoryclient.StageData, error) {
		return sparkhistoryclient.StageData{
			StageID: stageID, AttemptID: attemptID, NumFailedTasks: 1,
			TaskMetricsDistributions: &distribution,
		}, nil
	}
	api.listTasksFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, _ int64, _ int64, q sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		if q.Status == "failed" {
			return []sparkhistoryclient.TaskData{{TaskID: 1, Status: "FAILED", ErrorMessage: "échec très long de la tâche"}}, nil
		}
		return nil, nil
	}

	base := newTestBase(api)
	base.configs["test"] = func() Config {
		config := base.configs["test"]
		config.MaxTextCharacters = 10
		return config
	}()
	tool := &StageDiagnoseTool{baseTool: base}
	zero := int64(0)
	output, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
	})
	require.NoError(t, err)
	assert.Contains(t, output, "échec")
	assert.NotContains(t, output, "\\ufffd")
}

func TestStageDiagnoseNotFoundHint(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getStageAttemptFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, bool, string) (sparkhistoryclient.StageData, error) {
		return sparkhistoryclient.StageData{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "stage"}
	}
	tool := &StageDiagnoseTool{baseTool: newTestBase(api)}
	zero := int64(0)

	_, err := tool.Invoke(context.Background(), &StageDiagnoseParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sparkhistory_stage_list")
}
