package sparkhistory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func TestTaskListPagingAndDefaults(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	var captured sparkhistoryclient.TaskQuery
	api.listTasksFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, stageID, attemptID int64, q sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		assert.Equal(t, int64(3), stageID)
		assert.Equal(t, int64(0), attemptID)
		captured = q
		tasks := make([]sparkhistoryclient.TaskData, 0, q.Length)
		for i := 0; i < q.Length; i++ {
			tasks = append(tasks, sparkhistoryclient.TaskData{TaskID: int64(q.Offset + i), Status: "SUCCESS"})
		}
		return tasks, nil
	}

	tool := &TaskListTool{baseTool: newTestBase(api)}
	stageID, stageAttemptID := int64(3), int64(0)

	output, err := tool.Invoke(context.Background(), &TaskListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &stageID, StageAttemptID: &stageAttemptID,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, captured.Offset)
	assert.Equal(t, 20, captured.Length)
	assert.Equal(t, "ID", captured.SortBy)

	var decoded TaskListOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Equal(t, 20, decoded.Returned)
	require.NotNil(t, decoded.NextOffset)
	assert.Equal(t, 20, *decoded.NextOffset)
	assert.Contains(t, decoded.Note, "full")

	output, err = tool.Invoke(context.Background(), &TaskListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &stageID, StageAttemptID: &stageAttemptID,
		Offset: 40, Length: 20, SortBy: "-runtime", Status: "failed",
	})
	require.NoError(t, err)
	assert.Equal(t, 40, captured.Offset)
	assert.Equal(t, "-runtime", captured.SortBy)
	assert.Equal(t, "failed", captured.Status)
	decoded = TaskListOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Len(t, decoded.Tasks, 20)
	require.NotNil(t, decoded.NextOffset)
	assert.Equal(t, 60, *decoded.NextOffset)

	// A short page is final.
	api.listTasksFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, _ int64, _ int64, _ sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		return []sparkhistoryclient.TaskData{{TaskID: 1}}, nil
	}
	output, err = tool.Invoke(context.Background(), &TaskListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &stageID, StageAttemptID: &stageAttemptID, Length: 20,
	})
	require.NoError(t, err)
	decoded = TaskListOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Nil(t, decoded.NextOffset)
	assert.Empty(t, decoded.Note)

	// An offset past the end is an empty successful page.
	api.listTasksFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, _ int64, _ int64, _ sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		return []sparkhistoryclient.TaskData{}, nil
	}
	output, err = tool.Invoke(context.Background(), &TaskListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &stageID, StageAttemptID: &stageAttemptID, Offset: 100000,
	})
	require.NoError(t, err)
	decoded = TaskListOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Empty(t, decoded.Tasks)
	assert.Nil(t, decoded.NextOffset)
}

func TestTaskListNotFoundHint(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.listTasksFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		return nil, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "tasks"}
	}
	tool := &TaskListTool{baseTool: newTestBase(api)}
	stageID, stageAttemptID := int64(3), int64(0)

	_, err := tool.Invoke(context.Background(), &TaskListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &stageID, StageAttemptID: &stageAttemptID,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sparkhistory_stage_list")
}

func TestExecutorListOrderSummaryAndFiltering(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	var capturedActiveOnly bool
	api.listExecutorsFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, activeOnly bool) ([]sparkhistoryclient.ExecutorSummary, error) {
		capturedActiveOnly = activeOnly
		return []sparkhistoryclient.ExecutorSummary{
			{ID: "10", IsActive: true, TotalCores: 4, MaxMemory: 2048, TotalTasks: 10, TotalDuration: 100, TotalShuffleRead: 5},
			{ID: "driver", IsActive: true, TotalCores: 1, MaxMemory: 512, TotalTasks: 99},
			{ID: "worker-b", IsActive: false, TotalCores: 2, MaxMemory: 1024, FailedTasks: 2, RemoveReason: "password=SHHH"},
			{ID: "2", IsActive: true, TotalCores: 2, MaxMemory: 1024, TotalTasks: 5, TotalShuffleWrite: 7},
		}, nil
	}

	tool := &ExecutorListTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &ExecutorListParams{
		Instance: "test", ApplicationID: "application_1", ActiveOnly: true, Limit: 2,
	})
	require.NoError(t, err)
	assert.True(t, capturedActiveOnly)

	var decoded ExecutorListOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Executors, 2)
	assert.Equal(t, "driver", decoded.Executors[0].ID)
	assert.Equal(t, "2", decoded.Executors[1].ID)

	summary := decoded.Summary
	assert.Equal(t, 2, summary.ActiveExecutors)
	assert.Equal(t, 1, summary.InactiveExecutors)
	assert.Equal(t, 6, summary.ActiveExecutorCores)
	require.NotNil(t, summary.Driver)
	assert.Equal(t, 99, summary.Driver.TotalTasks)
	assert.Equal(t, 15, summary.TotalTasks)

	assert.Equal(t, 4, decoded.Meta.Scanned)
	assert.Equal(t, 4, decoded.Meta.Matched)
	assert.Equal(t, 2, decoded.Meta.Returned)
	assert.Equal(t, 2, decoded.Meta.ResultsOmitted)

	output, err = tool.Invoke(context.Background(), &ExecutorListParams{
		Instance: "test", ApplicationID: "application_1", Filter: `{"isActive":false}`,
	})
	require.NoError(t, err)
	assert.False(t, capturedActiveOnly)
	decoded = ExecutorListOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Executors, 1)
	assert.Equal(t, "worker-b", decoded.Executors[0].ID)
	assert.Equal(t, 2, decoded.Executors[0].FailedTasks)
	assert.Equal(t, 1, decoded.Meta.Matched)
	assert.NotContains(t, output, "SHHH")
}
