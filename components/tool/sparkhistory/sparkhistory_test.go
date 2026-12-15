package sparkhistory

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func TestApplyConfigDefaults(t *testing.T) {
	t.Parallel()

	config := applyConfigDefaults(Config{})
	assert.Equal(t, defaultMaxPlanCharacters, config.MaxPlanCharacters)
	assert.Equal(t, defaultMaxTextCharacters, config.MaxTextCharacters)
	assert.Equal(t, defaultMaxSQLNodes, config.MaxSQLNodes)
	// Transport defaults stay library-owned.
	assert.Empty(t, config.Timeout)
	assert.Zero(t, config.MaxResponseBytes)

	explicit := applyConfigDefaults(Config{MaxPlanCharacters: 5000, MaxTextCharacters: 500, MaxSQLNodes: 10})
	assert.Equal(t, 5000, explicit.MaxPlanCharacters)
	assert.Equal(t, 500, explicit.MaxTextCharacters)
	assert.Equal(t, 10, explicit.MaxSQLNodes)
}

func TestNewBaseToolRejectsEmptyConfigs(t *testing.T) {
	t.Parallel()

	_, err := newBaseTool(context.Background(), Configs{})
	require.Error(t, err)
}

func TestNewBaseToolValidatesPresentationLimits(t *testing.T) {
	t.Parallel()

	_, err := newBaseTool(context.Background(), Configs{
		"test": {Config: sparkhistoryclient.Config{URL: "http://example.com"}, MaxSQLNodes: -1},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MaxSQLNodes")
}

func TestInstanceListAndUnknownInstance(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	tool := &InstanceListTool{knownInstances: []string{"prod", "test"}}
	output, err := tool.Invoke(context.Background(), &InstanceListParams{})
	require.NoError(t, err)
	assert.JSONEq(t, `["prod","test"]`, output)

	base := newTestBase(api)
	appTool := &ApplicationListTool{baseTool: base}
	_, err = appTool.Invoke(context.Background(), &ApplicationListParams{Instance: "missing"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Spark History Server instance")
	assert.Contains(t, err.Error(), "test")
}

func TestRegistrySymmetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	configs := testConfigs("http://example.com")

	all, err := NewAllTools(ctx, configs)
	require.NoError(t, err)
	readOnly, err := NewReadOnlyTools(ctx, configs)
	require.NoError(t, err)

	expectedNames := []string{
		"sparkhistory_instance_list",
		"sparkhistory_application_list",
		"sparkhistory_application_describe",
		"sparkhistory_job",
		"sparkhistory_stage_list",
		"sparkhistory_stage_diagnose",
		"sparkhistory_task_list",
		"sparkhistory_executor_list",
		"sparkhistory_sql_list",
		"sparkhistory_sql_describe",
		"sparkhistory_environment",
		"sparkhistory_streaming",
	}

	names := make([]string, 0, len(all))
	for _, created := range all {
		info, infoErr := created.Info(ctx)
		require.NoError(t, infoErr)
		assert.NotEmpty(t, info.Desc)
		assert.NotNil(t, info.ParamsOneOf)
		names = append(names, info.Name)
	}
	assert.Equal(t, expectedNames, names)

	readOnlyNames := make([]string, 0, len(readOnly))
	for _, created := range readOnly {
		info, infoErr := created.Info(ctx)
		require.NoError(t, infoErr)
		readOnlyNames = append(readOnlyNames, info.Name)
	}
	assert.Equal(t, names, readOnlyNames)

	assert.NotNil(t, WriteToolNames())
	assert.Empty(t, WriteToolNames())

	writeNames, err := ExtractWriteToolNames(ctx, configs)
	require.NoError(t, err)
	assert.NotNil(t, writeNames)
	assert.Empty(t, writeNames)
}

func TestInstanceListToolAcceptsEmptyArguments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	created, err := NewInstanceListTool(ctx, testConfigs("http://example.com"))
	require.NoError(t, err)

	for _, args := range []string{"", "{}"} {
		output, runErr := created.InvokableRun(ctx, args)
		require.NoError(t, runErr)
		assert.JSONEq(t, `["test"]`, output)
	}
}

func TestGuidanceContent(t *testing.T) {
	t.Parallel()

	assert.Contains(t, discoveryGuidance, "exact application IDs")
	assert.Contains(t, discoveryGuidance, "nextOffset")
	assert.Contains(t, discoveryGuidance, "attempts")
	assert.Contains(t, diagnosisGuidance, "Completed' is not 'succeeded'")
	assert.Contains(t, diagnosisGuidance, "sample")
	assert.Contains(t, diagnosisGuidance, "logs")
	assert.Contains(t, sqlPlanGuidance, "truncation")
	assert.Contains(t, sqlPlanGuidance, "markers")
	assert.Contains(t, sqlPlanGuidance, "final")
	assert.Contains(t, comparisonGuidance, "stage")
	assert.Contains(t, comparisonGuidance, "SQL execution")
	assert.Contains(t, comparisonGuidance, "not necessarily stable")
}

func TestTimestampAndTextHelpers(t *testing.T) {
	t.Parallel()

	start := sparkhistoryclient.SparkTimestamp{Time: time.Date(2024, 1, 31, 12, 0, 0, 0, time.UTC)}
	end := sparkhistoryclient.SparkTimestamp{Time: time.Date(2024, 1, 31, 12, 0, 5, 500000000, time.UTC)}
	epoch := sparkhistoryclient.SparkTimestamp{Time: time.Unix(0, 0).UTC()}
	zero := sparkhistoryclient.SparkTimestamp{}

	assert.Equal(t, "2024-01-31T12:00:00Z", formatTimestamp(&start))
	assert.Empty(t, formatTimestamp(&epoch))
	assert.Empty(t, formatTimestamp(&zero))
	assert.Empty(t, formatTimestamp(nil))

	duration := durationMS(&start, &end)
	require.NotNil(t, duration)
	assert.Equal(t, int64(5500), *duration)
	assert.Nil(t, durationMS(&end, &start))
	assert.Nil(t, durationMS(&start, &epoch))
	assert.Nil(t, durationMS(nil, &end))

	text, original, truncated := truncateSHSText("héllo wörld", 5)
	assert.True(t, truncated)
	assert.Equal(t, 11, original)
	assert.Equal(t, "héllo...(truncated)", text)

	unchanged, original, truncated := truncateSHSText("small", 10)
	assert.False(t, truncated)
	assert.Equal(t, "small", unchanged)
	assert.Equal(t, 5, original)
}

func TestSortExecutorsOrdering(t *testing.T) {
	t.Parallel()

	executors := []sparkhistoryclient.ExecutorSummary{
		{ID: "10"}, {ID: "driver"}, {ID: "2"}, {ID: "worker-b"}, {ID: "1"}, {ID: "worker-a"},
	}
	sortExecutors(executors)

	ids := make([]string, 0, len(executors))
	for _, executor := range executors {
		ids = append(ids, executor.ID)
	}
	assert.Equal(t, []string{"driver", "1", "2", "10", "worker-a", "worker-b"}, ids)
}

func TestNormalizeStatus(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "succeeded", normalizeStatus("SUCCEEDED"))
	assert.Equal(t, "complete", normalizeStatus(" COMPLETE "))
	assert.Equal(t, "success", normalizeStatus("success"))
}

func TestApplicationDescriptionGuidanceMentionsComparison(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	created, err := NewApplicationDescribeTool(ctx, testConfigs("http://example.com"))
	require.NoError(t, err)
	info, err := created.Info(ctx)
	require.NoError(t, err)
	assert.True(t, strings.Contains(info.Desc, "There is no dedicated compare tool"))
}

func TestFixturesDecodeWithOfficialShapes(t *testing.T) {
	t.Parallel()

	read := func(name string) []byte {
		data, err := os.ReadFile("testdata/" + name)
		require.NoError(t, err)
		return data
	}

	var apps []sparkhistoryclient.ApplicationInfo
	require.NoError(t, json.Unmarshal(read("applications.json"), &apps))
	require.Len(t, apps, 2)
	assert.Equal(t, "3.5.6", apps[0].Attempts[0].SparkVersion)

	var stage sparkhistoryclient.StageData
	require.NoError(t, json.Unmarshal(read("stage_attempt.json"), &stage))
	require.NotNil(t, stage.TaskMetricsDistributions)
	assert.Equal(t, int64(3), stage.StageID)

	var summary sparkhistoryclient.TaskMetricDistributions
	require.NoError(t, json.Unmarshal(read("task_summary.json"), &summary))
	assert.Len(t, summary.Quantiles, 6)

	var tasks []sparkhistoryclient.TaskData
	require.NoError(t, json.Unmarshal(read("tasks.json"), &tasks))
	require.Len(t, tasks, 2)
	require.NotNil(t, tasks[0].TaskMetrics)

	var execution sparkhistoryclient.SQLExecutionData
	require.NoError(t, json.Unmarshal(read("sql_execution.json"), &execution))
	require.Len(t, execution.Nodes, 3)
	require.Len(t, execution.Edges, 2)

	var environment sparkhistoryclient.ApplicationEnvironmentInfo
	require.NoError(t, json.Unmarshal(read("environment.json"), &environment))
	require.Len(t, environment.SparkProperties, 4)
	assert.Equal(t, "SHHH-S3", environment.SparkProperties[2].Value, "raw wire values are not pre-redacted; normalized output is")
}

func TestTotalsFromStageIncludesShuffleDetails(t *testing.T) {
	t.Parallel()

	totals := totalsFromStage(sparkhistoryclient.StageData{
		ShuffleReadBytes:             30,
		ShuffleReadRecords:           3,
		ShuffleRemoteBytesRead:       20,
		ShuffleRemoteBytesReadToDisk: 5,
		ShuffleLocalBytesRead:        10,
		ShuffleFetchWaitTime:         15,
		ShuffleWriteBytes:            40,
		ShuffleWriteRecords:          4,
		ShuffleWriteTime:             50,
	})
	assert.Equal(t, int64(30), totals.ShuffleReadBytes)
	assert.Equal(t, int64(3), totals.ShuffleReadRecords)
	assert.Equal(t, int64(20), totals.ShuffleRemoteBytesRead)
	assert.Equal(t, int64(5), totals.ShuffleRemoteBytesReadToDisk)
	assert.Equal(t, int64(10), totals.ShuffleLocalBytesRead)
	assert.Equal(t, int64(15), totals.ShuffleFetchWaitTimeMS)
	assert.Equal(t, int64(40), totals.ShuffleWriteBytes)
	assert.Equal(t, int64(4), totals.ShuffleWriteRecords)
	assert.Equal(t, int64(50), totals.ShuffleWriteTimeNS)
}
