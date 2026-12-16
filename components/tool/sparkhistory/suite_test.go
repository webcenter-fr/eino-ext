package sparkhistory

import (
	"context"

	"github.com/goccy/go-json"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

// fakeAPI is an injectable read-only client. Each method uses its override when
// set and otherwise returns a benign empty result.
type fakeAPI struct {
	calls int

	versionFunc                func(context.Context) (sparkhistoryclient.VersionInfo, error)
	listApplicationsFunc       func(context.Context, sparkhistoryclient.ApplicationQuery) ([]sparkhistoryclient.ApplicationInfo, error)
	getApplicationFunc         func(context.Context, string) (sparkhistoryclient.ApplicationInfo, error)
	listJobsFunc               func(context.Context, sparkhistoryclient.ApplicationRef, string) ([]sparkhistoryclient.JobData, error)
	getJobFunc                 func(context.Context, sparkhistoryclient.ApplicationRef, int64) (sparkhistoryclient.JobData, error)
	listStagesFunc             func(context.Context, sparkhistoryclient.ApplicationRef, sparkhistoryclient.StageQuery) ([]sparkhistoryclient.StageData, error)
	getStageAttemptFunc        func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, bool, string) (sparkhistoryclient.StageData, error)
	getTaskSummaryFunc         func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, string) (sparkhistoryclient.TaskMetricDistributions, error)
	listTasksFunc              func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error)
	listExecutorsFunc          func(context.Context, sparkhistoryclient.ApplicationRef, bool) ([]sparkhistoryclient.ExecutorSummary, error)
	listSQLExecutionsFunc      func(context.Context, sparkhistoryclient.ApplicationRef, sparkhistoryclient.SQLQuery) ([]sparkhistoryclient.SQLExecutionData, error)
	getSQLExecutionFunc        func(context.Context, sparkhistoryclient.ApplicationRef, int64, bool, bool) (sparkhistoryclient.SQLExecutionData, error)
	getEnvironmentFunc         func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.ApplicationEnvironmentInfo, error)
	getStreamingStatsFunc      func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.StreamingStatistics, error)
	listStreamingBatchesFunc   func(context.Context, sparkhistoryclient.ApplicationRef, string) ([]sparkhistoryclient.StreamingBatchInfo, error)
	listStreamingReceiversFunc func(context.Context, sparkhistoryclient.ApplicationRef) ([]sparkhistoryclient.StreamingReceiverInfo, error)
}

func jsonUnmarshal(data string, v any) error {
	return json.Unmarshal([]byte(data), v)
}

func (f *fakeAPI) Version(ctx context.Context) (sparkhistoryclient.VersionInfo, error) {
	f.calls++
	if f.versionFunc != nil {
		return f.versionFunc(ctx)
	}
	return sparkhistoryclient.VersionInfo{Spark: "3.5.6"}, nil
}

func (f *fakeAPI) ListApplications(ctx context.Context, q sparkhistoryclient.ApplicationQuery) ([]sparkhistoryclient.ApplicationInfo, error) {
	f.calls++
	if f.listApplicationsFunc != nil {
		return f.listApplicationsFunc(ctx, q)
	}
	return []sparkhistoryclient.ApplicationInfo{}, nil
}

func (f *fakeAPI) GetApplication(ctx context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
	f.calls++
	if f.getApplicationFunc != nil {
		return f.getApplicationFunc(ctx, applicationID)
	}
	return sparkhistoryclient.ApplicationInfo{}, nil
}

func (f *fakeAPI) ListJobs(ctx context.Context, ref sparkhistoryclient.ApplicationRef, status string) ([]sparkhistoryclient.JobData, error) {
	f.calls++
	if f.listJobsFunc != nil {
		return f.listJobsFunc(ctx, ref, status)
	}
	return []sparkhistoryclient.JobData{}, nil
}

func (f *fakeAPI) GetJob(ctx context.Context, ref sparkhistoryclient.ApplicationRef, jobID int64) (sparkhistoryclient.JobData, error) {
	f.calls++
	if f.getJobFunc != nil {
		return f.getJobFunc(ctx, ref, jobID)
	}
	return sparkhistoryclient.JobData{}, nil
}

func (f *fakeAPI) ListStages(ctx context.Context, ref sparkhistoryclient.ApplicationRef, q sparkhistoryclient.StageQuery) ([]sparkhistoryclient.StageData, error) {
	f.calls++
	if f.listStagesFunc != nil {
		return f.listStagesFunc(ctx, ref, q)
	}
	return []sparkhistoryclient.StageData{}, nil
}

func (f *fakeAPI) GetStageAttempt(ctx context.Context, ref sparkhistoryclient.ApplicationRef, stageID, stageAttemptID int64, withSummaries bool, quantiles string) (sparkhistoryclient.StageData, error) {
	f.calls++
	if f.getStageAttemptFunc != nil {
		return f.getStageAttemptFunc(ctx, ref, stageID, stageAttemptID, withSummaries, quantiles)
	}
	return sparkhistoryclient.StageData{}, nil
}

func (f *fakeAPI) GetTaskSummary(ctx context.Context, ref sparkhistoryclient.ApplicationRef, stageID, stageAttemptID int64, quantiles string) (sparkhistoryclient.TaskMetricDistributions, error) {
	f.calls++
	if f.getTaskSummaryFunc != nil {
		return f.getTaskSummaryFunc(ctx, ref, stageID, stageAttemptID, quantiles)
	}
	return sparkhistoryclient.TaskMetricDistributions{}, nil
}

func (f *fakeAPI) ListTasks(ctx context.Context, ref sparkhistoryclient.ApplicationRef, stageID, stageAttemptID int64, q sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
	f.calls++
	if f.listTasksFunc != nil {
		return f.listTasksFunc(ctx, ref, stageID, stageAttemptID, q)
	}
	return []sparkhistoryclient.TaskData{}, nil
}

func (f *fakeAPI) ListExecutors(ctx context.Context, ref sparkhistoryclient.ApplicationRef, activeOnly bool) ([]sparkhistoryclient.ExecutorSummary, error) {
	f.calls++
	if f.listExecutorsFunc != nil {
		return f.listExecutorsFunc(ctx, ref, activeOnly)
	}
	return []sparkhistoryclient.ExecutorSummary{}, nil
}

func (f *fakeAPI) ListSQLExecutions(ctx context.Context, ref sparkhistoryclient.ApplicationRef, q sparkhistoryclient.SQLQuery) ([]sparkhistoryclient.SQLExecutionData, error) {
	f.calls++
	if f.listSQLExecutionsFunc != nil {
		return f.listSQLExecutionsFunc(ctx, ref, q)
	}
	return []sparkhistoryclient.SQLExecutionData{}, nil
}

func (f *fakeAPI) GetSQLExecution(ctx context.Context, ref sparkhistoryclient.ApplicationRef, executionID int64, details, planDescription bool) (sparkhistoryclient.SQLExecutionData, error) {
	f.calls++
	if f.getSQLExecutionFunc != nil {
		return f.getSQLExecutionFunc(ctx, ref, executionID, details, planDescription)
	}
	return sparkhistoryclient.SQLExecutionData{}, nil
}

func (f *fakeAPI) GetEnvironment(ctx context.Context, ref sparkhistoryclient.ApplicationRef) (sparkhistoryclient.ApplicationEnvironmentInfo, error) {
	f.calls++
	if f.getEnvironmentFunc != nil {
		return f.getEnvironmentFunc(ctx, ref)
	}
	return sparkhistoryclient.ApplicationEnvironmentInfo{}, nil
}

func (f *fakeAPI) GetStreamingStatistics(ctx context.Context, ref sparkhistoryclient.ApplicationRef) (sparkhistoryclient.StreamingStatistics, error) {
	f.calls++
	if f.getStreamingStatsFunc != nil {
		return f.getStreamingStatsFunc(ctx, ref)
	}
	return sparkhistoryclient.StreamingStatistics{}, nil
}

func (f *fakeAPI) ListStreamingBatches(ctx context.Context, ref sparkhistoryclient.ApplicationRef, status string) ([]sparkhistoryclient.StreamingBatchInfo, error) {
	f.calls++
	if f.listStreamingBatchesFunc != nil {
		return f.listStreamingBatchesFunc(ctx, ref, status)
	}
	return []sparkhistoryclient.StreamingBatchInfo{}, nil
}

func (f *fakeAPI) ListStreamingReceivers(ctx context.Context, ref sparkhistoryclient.ApplicationRef) ([]sparkhistoryclient.StreamingReceiverInfo, error) {
	f.calls++
	if f.listStreamingReceiversFunc != nil {
		return f.listStreamingReceiversFunc(ctx, ref)
	}
	return []sparkhistoryclient.StreamingReceiverInfo{}, nil
}

// newTestBase builds a baseTool whose single "test" instance returns the given
// fake client.
func newTestBase(api sparkhistoryclient.API) *baseTool {
	config := applyConfigDefaults(Config{Config: sparkhistoryclient.Config{URL: "http://shs.test"}})
	return &baseTool{
		clients:        map[string]sparkhistoryclient.API{"test": api},
		configs:        Configs{"test": config},
		knownInstances: []string{"test"},
	}
}

// mutateConfig updates the "test" instance configuration on a fake base.
func mutateConfig(base *baseTool, mutate func(*Config)) *baseTool {
	config := base.configs["test"]
	mutate(&config)
	base.configs["test"] = config
	return base
}

func pointerInt64(value int64) *int64 { return &value }

func sparkhistoryTestConfig(url string) sparkhistoryclient.Config {
	return sparkhistoryclient.Config{URL: url}
}

// testConfigs builds real component configs for an httptest server.
func testConfigs(url string) Configs {
	return Configs{"test": applyConfigDefaults(Config{Config: sparkhistoryclient.Config{URL: url}})}
}
