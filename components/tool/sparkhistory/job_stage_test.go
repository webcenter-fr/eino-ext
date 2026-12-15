package sparkhistory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func TestJobListSortsFiltersAndLimits(t *testing.T) {
	t.Parallel()

	submission := sparkTime(t, "2024-01-31T12:00:00.000GMT")
	completion := sparkTime(t, "2024-01-31T12:01:00.000GMT")
	api := &fakeAPI{}
	var capturedStatus string
	api.listJobsFunc = func(_ context.Context, ref sparkhistoryclient.ApplicationRef, status string) ([]sparkhistoryclient.JobData, error) {
		assert.Equal(t, "application_1", ref.ApplicationID)
		assert.Equal(t, "1", ref.AttemptID)
		capturedStatus = status
		return []sparkhistoryclient.JobData{
			{
				JobID: 5, Name: "failed job", Status: "FAILED", SubmissionTime: &submission,
				StageIDs: []int64{3, 1}, JobTags: []string{"t"},
				NumTasks: 10, NumActiveTasks: 0, NumCompletedTasks: 8, NumSkippedTasks: 1,
				NumFailedTasks: 1, NumKilledTasks: 0, NumCompletedIndices: 8,
				NumActiveStages: 0, NumCompletedStages: 1, NumSkippedStages: 0, NumFailedStages: 0,
				KilledTasksSummary: map[string]int{"z reason": 2, "a reason": 1},
			},
			{JobID: 2, Name: "succeeded job", Status: "SUCCEEDED", SubmissionTime: &submission, CompletionTime: &completion},
			{JobID: 0, Name: "zero job", Status: "UNKNOWN"},
		}, nil
	}

	tool := &JobTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &JobParams{
		Instance: "test", ApplicationID: "application_1", AttemptID: "1", Limit: 2,
	})
	require.NoError(t, err)
	assert.Empty(t, capturedStatus)

	var decoded JobToolOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Jobs, 2)
	assert.Equal(t, int64(0), decoded.Jobs[0].JobID)
	assert.Equal(t, int64(2), decoded.Jobs[1].JobID)
	assert.Equal(t, "succeeded", decoded.Jobs[1].Status)
	require.NotNil(t, decoded.Jobs[1].DurationMS)
	assert.Equal(t, int64(60000), *decoded.Jobs[1].DurationMS)
	require.NotNil(t, decoded.Meta)
	assert.Equal(t, 3, decoded.Meta.Scanned)
	assert.Equal(t, 2, decoded.Meta.Returned)
	assert.Equal(t, 1, decoded.Meta.ResultsOmitted)

	filtered, err := tool.Invoke(context.Background(), &JobParams{
		Instance: "test", ApplicationID: "application_1", AttemptID: "1", Status: "failed", Filter: `{"status":"failed"}`,
	})
	require.NoError(t, err)
	assert.Equal(t, "failed", capturedStatus)
	decoded = JobToolOutput{}
	require.NoError(t, jsonUnmarshal(filtered, &decoded))
	require.Len(t, decoded.Jobs, 1)
	assert.Equal(t, int64(5), decoded.Jobs[0].JobID)
	assert.Equal(t, []int64{3, 1}, decoded.Jobs[0].StageIDs)
	assert.Equal(t, []CountValue{{Name: "a reason", Count: 1}, {Name: "z reason", Count: 2}}, decoded.Jobs[0].KilledTasksSummary)
}

func TestJobDetailAndConflicts(t *testing.T) {
	t.Parallel()

	submission := sparkTime(t, "2024-01-31T12:00:00.000GMT")
	api := &fakeAPI{}
	api.getJobFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, jobID int64) (sparkhistoryclient.JobData, error) {
		assert.Equal(t, int64(0), jobID)
		return sparkhistoryclient.JobData{JobID: jobID, Name: "zero job", Status: "SUCCEEDED", SubmissionTime: &submission}, nil
	}
	tool := &JobTool{baseTool: newTestBase(api)}
	zero := int64(0)

	output, err := tool.Invoke(context.Background(), &JobParams{Instance: "test", ApplicationID: "application_1", JobID: &zero})
	require.NoError(t, err)
	var decoded JobToolOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.NotNil(t, decoded.Job)
	assert.Equal(t, int64(0), decoded.Job.JobID)
	assert.Empty(t, decoded.Jobs)
	assert.Nil(t, decoded.Meta)

	calls := api.calls
	_, err = tool.Invoke(context.Background(), &JobParams{Instance: "test", ApplicationID: "application_1", JobID: &zero, Limit: 10})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be combined")
	assert.Equal(t, calls, api.calls)
}

func TestJobNotFoundHint(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getJobFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, _ int64) (sparkhistoryclient.JobData, error) {
		return sparkhistoryclient.JobData{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "job"}
	}
	tool := &JobTool{baseTool: newTestBase(api)}
	jobID := int64(7)

	_, err := tool.Invoke(context.Background(), &JobParams{Instance: "test", ApplicationID: "application_1", JobID: &jobID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sparkhistory_job without jobID")
}

func TestStageListSortsFiltersAndForwardsStageID(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	var captured sparkhistoryclient.StageQuery
	api.listStagesFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, q sparkhistoryclient.StageQuery) ([]sparkhistoryclient.StageData, error) {
		captured = q
		return []sparkhistoryclient.StageData{
			{StageID: 3, AttemptID: 1, Status: "COMPLETE", Name: "three-one", NumTasks: 1, ExecutorRunTime: 10, JVMGCTime: 2},
			{StageID: 1, AttemptID: 0, Status: "COMPLETE", Name: "one", NumTasks: 2},
			{StageID: 3, AttemptID: 0, Status: "SKIPPED", Name: "three-zero", NumTasks: 3},
		}, nil
	}

	tool := &StageListTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &StageListParams{Instance: "test", ApplicationID: "application_1"})
	require.NoError(t, err)

	var decoded StageListOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Stages, 3)
	assert.Equal(t, int64(1), decoded.Stages[0].StageID)
	assert.Equal(t, int64(3), decoded.Stages[1].StageID)
	assert.Equal(t, int64(0), decoded.Stages[1].StageAttemptID)
	assert.Equal(t, int64(3), decoded.Stages[2].StageID)
	assert.Equal(t, int64(1), decoded.Stages[2].StageAttemptID)
	assert.Equal(t, "complete", decoded.Stages[2].Status)
	assert.Equal(t, int64(10), decoded.Stages[2].Metrics.ExecutorRunTimeMS)
	assert.Equal(t, int64(2), decoded.Stages[2].Metrics.JVMGCTimeMS)

	stageZero := int64(0)
	filtered, err := tool.Invoke(context.Background(), &StageListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &stageZero, Status: "skipped", Filter: `{"status":"skipped"}`,
	})
	require.NoError(t, err)
	require.NotNil(t, captured.StageID)
	assert.Equal(t, int64(0), *captured.StageID)
	assert.Equal(t, "skipped", captured.Status)

	decoded = StageListOutput{}
	require.NoError(t, jsonUnmarshal(filtered, &decoded))
	require.Len(t, decoded.Stages, 1)
	assert.Equal(t, int64(3), decoded.Stages[0].StageID)
	assert.Equal(t, int64(0), decoded.Stages[0].StageAttemptID)
}
