package sparkhistory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func sparkTime(t *testing.T, value string) sparkhistoryclient.SparkTimestamp {
	t.Helper()
	parsed, err := sparkhistoryclient.ParseSparkTime(value)
	require.NoError(t, err)
	return sparkhistoryclient.SparkTimestamp{Time: parsed}
}

func intPointer(value int) *int { return &value }

func TestApplicationListFiltersAndOrdering(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	var captured sparkhistoryclient.ApplicationQuery
	api.listApplicationsFunc = func(_ context.Context, q sparkhistoryclient.ApplicationQuery) ([]sparkhistoryclient.ApplicationInfo, error) {
		captured = q
		return []sparkhistoryclient.ApplicationInfo{
			{
				ID:   "application_1",
				Name: "etl-daily",
				Attempts: []sparkhistoryclient.ApplicationAttemptInfo{
					{AttemptID: "1", StartTime: sparkTime(t, "2024-01-01T00:00:00.000GMT"), Completed: true},
					{AttemptID: "2", StartTime: sparkTime(t, "2024-01-02T00:00:00.000GMT"), Completed: true},
				},
			},
			{
				ID:   "application_2",
				Name: "ETL-Nightly",
				Attempts: []sparkhistoryclient.ApplicationAttemptInfo{
					{AttemptID: "1", StartTime: sparkTime(t, "2024-01-03T00:00:00.000GMT"), Completed: false},
				},
			},
			{
				ID:   "application_3",
				Name: "other",
			},
		}, nil
	}

	tool := &ApplicationListTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &ApplicationListParams{
		Instance:  "test",
		Name:      "etl",
		Limit:     1,
		ScanLimit: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, captured.Limit)

	var decoded ApplicationListOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Applications, 1)
	assert.Equal(t, "application_2", decoded.Applications[0].ApplicationID)
	assert.Equal(t, "running", decoded.Applications[0].Status)
	assert.Equal(t, 1, decoded.Applications[0].AttemptCount)
	assert.Equal(t, 3, decoded.Meta.Scanned)
	assert.Equal(t, 2, decoded.Meta.Matched)
	assert.Equal(t, 1, decoded.Meta.Returned)
	assert.Equal(t, 1, decoded.Meta.ResultsOmitted)
	assert.True(t, decoded.ScanLimitReached)
	assert.Contains(t, decoded.Meta.Note, "no offset paging")

	filtered, err := tool.Invoke(context.Background(), &ApplicationListParams{
		Instance: "test",
		Filter:   `{"status":"unknown"}`,
	})
	require.NoError(t, err)
	decoded = ApplicationListOutput{}
	require.NoError(t, jsonUnmarshal(filtered, &decoded))
	require.Len(t, decoded.Applications, 1)
	assert.Equal(t, "application_3", decoded.Applications[0].ApplicationID)
	assert.Nil(t, decoded.Applications[0].LatestAttempt)
	assert.False(t, decoded.ScanLimitReached)

	byID, err := tool.Invoke(context.Background(), &ApplicationListParams{
		Instance:      "test",
		ApplicationID: "application_1",
	})
	require.NoError(t, err)
	decoded = ApplicationListOutput{}
	require.NoError(t, jsonUnmarshal(byID, &decoded))
	require.Len(t, decoded.Applications, 1)
	assert.Equal(t, "application_1", decoded.Applications[0].ApplicationID)
	require.NotNil(t, decoded.Applications[0].LatestAttempt)
	assert.Equal(t, "2", decoded.Applications[0].LatestAttempt.AttemptID)
	assert.Equal(t, "completed", decoded.Applications[0].Status)
}

func TestApplicationListRejectsInvalidDates(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	tool := &ApplicationListTool{baseTool: newTestBase(api)}

	tests := []ApplicationListParams{
		{Instance: "test", MinDate: "31/01/2024"},
		{Instance: "test", MinDate: "2024-02-01", MaxDate: "2024-01-01"},
		{Instance: "test", MinEndDate: "2024-02-01", MaxEndDate: "2024-01-01"},
		{Instance: "test", Status: "unknown"},
	}
	for _, params := range tests {
		_, err := tool.Invoke(context.Background(), &params)
		require.Error(t, err, params)
	}
	assert.Zero(t, api.calls)
}

func TestApplicationDescribeAggregatesResources(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{
			ID:           applicationID,
			Name:         "etl",
			CoresGranted: intPointer(8),
			Attempts: []sparkhistoryclient.ApplicationAttemptInfo{
				{AttemptID: "1", StartTime: sparkTime(t, "2024-01-01T00:00:00.000GMT"), Completed: true},
				{AttemptID: "2", StartTime: sparkTime(t, "2024-01-02T00:00:00.000GMT"), Completed: false, SparkVersion: "3.5.6"},
			},
		}, nil
	}
	api.listExecutorsFunc = func(_ context.Context, ref sparkhistoryclient.ApplicationRef, activeOnly bool) ([]sparkhistoryclient.ExecutorSummary, error) {
		assert.Equal(t, "2", ref.AttemptID)
		assert.False(t, activeOnly)
		return []sparkhistoryclient.ExecutorSummary{
			{ID: "driver", IsActive: true, TotalCores: 1, TotalTasks: 100, MaxMemory: 1024},
			{ID: "10", IsActive: true, TotalCores: 4, MaxMemory: 2048, ActiveTasks: 2, CompletedTasks: 10, FailedTasks: 1, TotalTasks: 13, TotalDuration: 500, TotalGCTime: 20, TotalInputBytes: 100, TotalShuffleRead: 200, TotalShuffleWrite: 300},
			{ID: "2", IsActive: false, TotalCores: 2, MaxMemory: 1024, TotalTasks: 4, TotalDuration: 50},
		}, nil
	}

	tool := &ApplicationDescribeTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &ApplicationDescribeParams{Instance: "test", ApplicationID: "application_1"})
	require.NoError(t, err)

	var decoded ApplicationDescribeOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Attempts, 2)
	assert.Equal(t, "2", decoded.Attempts[0].AttemptID, "attempts must be newest first")
	require.NotNil(t, decoded.SelectedAttempt)
	assert.Equal(t, "2", decoded.SelectedAttempt.AttemptID)

	summary := decoded.ResourceSummary
	require.NotNil(t, summary.Driver)
	assert.Equal(t, "driver", summary.Driver.ID)
	assert.Equal(t, 1, summary.ActiveExecutors)
	assert.Equal(t, 1, summary.InactiveExecutors)
	assert.Equal(t, 4, summary.ActiveExecutorCores, "driver cores must be excluded")
	assert.Equal(t, int64(2048), summary.ActiveExecutorMaxMemoryBytes, "dead executor storage memory must not be summed")
	assert.Equal(t, 2, summary.ActiveTasks)
	assert.Equal(t, 10, summary.CompletedTasks)
	assert.Equal(t, 1, summary.FailedTasks)
	assert.Equal(t, 17, summary.TotalTasks)
	assert.Equal(t, int64(550), summary.TotalDurationMS)
	assert.Equal(t, int64(20), summary.TotalGCTimeMS)
	assert.Equal(t, int64(100), summary.TotalInputBytes)
	assert.Equal(t, int64(200), summary.TotalShuffleReadBytes)
	assert.Equal(t, int64(300), summary.TotalShuffleWriteBytes)
}

func TestApplicationDescribeSelectsExplicitAttempt(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{
			ID: applicationID,
			Attempts: []sparkhistoryclient.ApplicationAttemptInfo{
				{AttemptID: "1", StartTime: sparkTime(t, "2024-01-01T00:00:00.000GMT")},
				{AttemptID: "2", StartTime: sparkTime(t, "2024-01-02T00:00:00.000GMT")},
			},
		}, nil
	}
	tool := &ApplicationDescribeTool{baseTool: newTestBase(api)}

	output, err := tool.Invoke(context.Background(), &ApplicationDescribeParams{
		Instance: "test", ApplicationID: "application_1", AttemptID: "1",
	})
	require.NoError(t, err)
	var decoded ApplicationDescribeOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.NotNil(t, decoded.SelectedAttempt)
	assert.Equal(t, "1", decoded.SelectedAttempt.AttemptID)

	_, err = tool.Invoke(context.Background(), &ApplicationDescribeParams{
		Instance: "test", ApplicationID: "application_1", AttemptID: "9",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Valid attempt IDs: 2, 1")
}

func TestApplicationDescribeMissingAttempts(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{ID: applicationID}, nil
	}
	tool := &ApplicationDescribeTool{baseTool: newTestBase(api)}

	output, err := tool.Invoke(context.Background(), &ApplicationDescribeParams{Instance: "test", ApplicationID: "application_1"})
	require.NoError(t, err)
	var decoded ApplicationDescribeOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Nil(t, decoded.SelectedAttempt)
	assert.Equal(t, "unknown", decoded.Application.Status)
}

func TestApplicationDescribeNotFoundCandidates(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "get application"}
	}
	api.listApplicationsFunc = func(_ context.Context, q sparkhistoryclient.ApplicationQuery) ([]sparkhistoryclient.ApplicationInfo, error) {
		assert.Equal(t, 200, q.Limit)
		return []sparkhistoryclient.ApplicationInfo{
			{ID: "application_1700000000000_0001", Name: "etl-daily"},
			{ID: "application_1700000000000_0002", Name: "etl-nightly"},
		}, nil
	}
	tool := &ApplicationDescribeTool{baseTool: newTestBase(api)}

	_, err := tool.Invoke(context.Background(), &ApplicationDescribeParams{Instance: "test", ApplicationID: "application_1700000000000_0003"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Close matches")
	assert.Contains(t, err.Error(), "sparkhistory_application_list")
}

func TestApplicationDescribeExecutorFailureIsFatal(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{ID: applicationID}, nil
	}
	api.listExecutorsFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, _ bool) ([]sparkhistoryclient.ExecutorSummary, error) {
		return nil, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 500, Operation: "executors"}
	}
	tool := &ApplicationDescribeTool{baseTool: newTestBase(api)}

	_, err := tool.Invoke(context.Background(), &ApplicationDescribeParams{Instance: "test", ApplicationID: "application_1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list Spark executors")
}
