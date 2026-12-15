package sparkhistory

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func TestSQLListPaginationAndPageLocalFiltering(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	var captured sparkhistoryclient.SQLQuery
	api.listSQLExecutionsFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, q sparkhistoryclient.SQLQuery) ([]sparkhistoryclient.SQLExecutionData, error) {
		captured = q
		return []sparkhistoryclient.SQLExecutionData{
			{ID: 9, Status: "COMPLETED", Description: "completed", RunningJobIDs: []int64{3, 1}},
			{ID: 8, Status: "RUNNING", Description: "running"},
			{ID: 7, Status: "FAILED", Description: "failed"},
		}, nil
	}

	tool := &SQLListTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &SQLListParams{
		Instance: "test", ApplicationID: "application_1", Length: 3,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, captured.Offset)
	assert.Equal(t, 3, captured.Length)

	var decoded SQLListOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Equal(t, 3, decoded.PageReturned)
	assert.Equal(t, 3, decoded.Matched)
	require.NotNil(t, decoded.NextOffset)
	assert.Equal(t, 3, *decoded.NextOffset)
	assert.Equal(t, "completed", decoded.Executions[0].Status)
	assert.Equal(t, []int64{1, 3}, decoded.Executions[0].RunningJobIDs, "job IDs are sorted")

	// Filtering is page-local but pagination follows raw SHS rows.
	output, err = tool.Invoke(context.Background(), &SQLListParams{
		Instance: "test", ApplicationID: "application_1", Length: 3, Status: "running",
	})
	require.NoError(t, err)
	decoded = SQLListOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Equal(t, 3, decoded.PageReturned)
	assert.Equal(t, 1, decoded.Matched)
	assert.Equal(t, 1, decoded.Returned)
	require.NotNil(t, decoded.NextOffset)
	assert.Contains(t, decoded.Note, "page-local")
}

func sqlExecutionFixture() sparkhistoryclient.SQLExecutionData {
	return sparkhistoryclient.SQLExecutionData{
		ID:              7,
		Status:          "COMPLETED",
		Description:     "SELECT * FROM events",
		PlanDescription: "== Physical Plan ==\nAdaptiveSparkPlan\n+- Exchange\n   +- HashAggregate\n      +- Scan parquet",
		SubmissionTime:  sparkhistoryclient.SparkTimestamp{},
		Duration:        12345,
		RunningJobIDs:   []int64{3, 1},
		SuccessJobIDs:   []int64{2},
		Nodes: []sparkhistoryclient.SQLNode{
			{NodeID: 5, NodeName: "Scan parquet", Metrics: []sparkhistoryclient.SQLMetric{{Name: "number of output rows", Value: "1,000"}}},
			{NodeID: 2, NodeName: "HashAggregate", WholeStageCodegenID: pointerInt64(1), Metrics: []sparkhistoryclient.SQLMetric{
				{Name: "number of output rows", Value: "500"},
				{Name: "peak memory", Value: "2.0 MiB"},
			}},
			{NodeID: 1, NodeName: "AdaptiveSparkPlan"},
		},
		Edges: []sparkhistoryclient.SQLPlanGraphEdge{{FromID: 2, ToID: 5}, {FromID: 1, ToID: 2}},
	}
}

func TestSQLDescribeGraphSortingAndSignalsBeforeTruncation(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getSQLExecutionFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, executionID int64, details, planDescription bool) (sparkhistoryclient.SQLExecutionData, error) {
		assert.Equal(t, int64(0), executionID, "execution ID zero is valid")
		assert.True(t, details)
		assert.True(t, planDescription)
		execution := sqlExecutionFixture()
		execution.Nodes = append(execution.Nodes,
			sparkhistoryclient.SQLNode{NodeID: 6, NodeName: "BroadcastHashJoin"},
			sparkhistoryclient.SQLNode{NodeID: 7, NodeName: "Sort"},
			sparkhistoryclient.SQLNode{NodeID: 8, NodeName: "ReusedExchange"},
		)
		return execution, nil
	}

	base := mutateConfig(newTestBase(api), func(config *Config) { config.MaxSQLNodes = 3 })
	tool := &SQLDescribeTool{baseTool: base}
	zero := int64(0)
	output, err := tool.Invoke(context.Background(), &SQLDescribeParams{
		Instance: "test", ApplicationID: "application_1", ExecutionID: &zero,
	})
	require.NoError(t, err)

	var decoded SQLDescribeOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Nodes, 3)
	assert.True(t, decoded.NodesTruncated)
	assert.Equal(t, int64(1), decoded.Nodes[0].NodeID)
	require.NotNil(t, decoded.Nodes[1].WholeStageCodegenID)
	assert.Equal(t, int64(1), *decoded.Nodes[1].WholeStageCodegenID)
	assert.Equal(t, []SQLMetricOutput{
		{Name: "number of output rows", Value: "500"},
		{Name: "peak memory", Value: "2.0 MiB"},
	}, decoded.Nodes[1].Metrics)

	signals := decoded.Signals
	assert.Equal(t, 6, signals.NodeCount, "signals cover all fetched nodes")
	assert.Equal(t, 2, signals.EdgeCount)
	assert.True(t, signals.HasAdaptivePlan)
	assert.True(t, signals.HasExchange)
	assert.True(t, signals.HasSort)
	assert.True(t, signals.HasBroadcast)
	assert.True(t, signals.HasJoin)
	assert.True(t, signals.HasAggregate)
	assert.True(t, signals.HasScan)
	assert.True(t, signals.HasReusedExchange)
	assert.False(t, signals.HasAQEPlanSections)

	assert.Equal(t, int64(1), decoded.Edges[0].FromID)
	assert.Equal(t, int64(2), decoded.Edges[1].FromID)
	assert.Equal(t, int64(5), decoded.Edges[1].ToID)
	assert.Contains(t, decoded.PlanDescription, "AdaptiveSparkPlan")
	assert.Equal(t, "2.0 MiB", decoded.Nodes[1].Metrics[1].Value)
}

func TestSQLDescribePlanTruncationAndSecrets(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getSQLExecutionFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, bool, bool) (sparkhistoryclient.SQLExecutionData, error) {
		execution := sqlExecutionFixture()
		execution.PlanDescription = "== Physical Plan ==\n" + strings.Repeat("x", 1200) + " jdbc:mysql://user:pass@db/app?password=hunter2"
		execution.Nodes[0].Metrics = []sparkhistoryclient.SQLMetric{{Name: "peak memory", Value: "token=abc.def"}}
		return execution, nil
	}

	base := mutateConfig(newTestBase(api), func(config *Config) { config.MaxPlanCharacters = 1000 })
	tool := &SQLDescribeTool{baseTool: base}
	output, err := tool.Invoke(context.Background(), &SQLDescribeParams{
		Instance: "test", ApplicationID: "application_1", ExecutionID: pointerInt64(7),
	})
	require.NoError(t, err)

	var decoded SQLDescribeOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.True(t, decoded.PlanTruncated)
	assert.Greater(t, decoded.PlanCharacters, 1000)
	assert.Contains(t, decoded.PlanDescription, "\n...(truncated)")
	assert.NotContains(t, output, "hunter2")
	assert.NotContains(t, output, "user:pass@")
	assert.NotContains(t, output, "abc.def")
	assert.Equal(t, "peak memory", decoded.Nodes[2].Metrics[0].Name)
	assert.NotEqual(t, "token=abc.def", decoded.Nodes[2].Metrics[0].Value)
}

func TestSQLDescribeAQEViewsWiring(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getSQLExecutionFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, bool, bool) (sparkhistoryclient.SQLExecutionData, error) {
		execution := sqlExecutionFixture()
		execution.PlanDescription = "== Physical Plan ==\nAdaptiveSparkPlan isFinalPlan=true\n+- Initial Plan\n== Initial Plan ==\nexchange\n== Final Plan ==\nfinal exchange\n"
		return execution, nil
	}
	tool := &SQLDescribeTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &SQLDescribeParams{
		Instance: "test", ApplicationID: "application_1", ExecutionID: pointerInt64(7),
	})
	require.NoError(t, err)

	var decoded SQLDescribeOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.NotNil(t, decoded.InitialPlanDescription)
	require.NotNil(t, decoded.FinalPlanDescription)
	assert.Contains(t, *decoded.InitialPlanDescription, "== Initial Plan ==")
	assert.Contains(t, *decoded.FinalPlanDescription, "== Final Plan ==")
	assert.True(t, decoded.Signals.HasAQEPlanSections)
	assert.Equal(t, 1, decoded.Signals.AQEInitialSectionCount)
	assert.Equal(t, 1, decoded.Signals.AQEFinalSectionCount)
	assert.Contains(t, decoded.PlanDescription, "== Physical Plan ==")
}

func TestSQLDescribeNotFoundHint(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getSQLExecutionFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, bool, bool) (sparkhistoryclient.SQLExecutionData, error) {
		return sparkhistoryclient.SQLExecutionData{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "sql"}
	}
	tool := &SQLDescribeTool{baseTool: newTestBase(api)}
	_, err := tool.Invoke(context.Background(), &SQLDescribeParams{
		Instance: "test", ApplicationID: "application_1", ExecutionID: pointerInt64(99),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sparkhistory_sql_list")
}

func TestSplitAQEPlanViews(t *testing.T) {
	t.Parallel()

	fullOnly := "== Physical Plan ==\nAdaptiveSparkPlan\n+- Exchange"
	initial, final, initialCount, finalCount, _, _ := splitAQEPlanViews(fullOnly, 1000)
	assert.Nil(t, initial)
	assert.Nil(t, final)
	assert.Zero(t, initialCount)
	assert.Zero(t, finalCount)

	initialOnly := "== Initial Plan ==\nfirst"
	initial, final, initialCount, finalCount, _, _ = splitAQEPlanViews(initialOnly, 1000)
	require.NotNil(t, initial)
	assert.Nil(t, final)
	assert.Equal(t, 1, initialCount)
	assert.Zero(t, finalCount)

	finalOnly := "== Final Plan ==\nfinal"
	initial, final, initialCount, finalCount, _, _ = splitAQEPlanViews(finalOnly, 1000)
	assert.Nil(t, initial)
	require.NotNil(t, final)
	assert.Zero(t, initialCount)
	assert.Equal(t, 1, finalCount)

	repeated := "== Initial Plan ==\nfirst\n== Final Plan ==\nfinal one\n== Initial Plan ==\nsecond\n== Final Plan ==\nfinal two"
	initial, final, initialCount, finalCount, _, _ = splitAQEPlanViews(repeated, 1000)
	require.NotNil(t, initial)
	require.NotNil(t, final)
	assert.Equal(t, 2, initialCount)
	assert.Equal(t, 2, finalCount)
	assert.Contains(t, *initial, "first")
	assert.Contains(t, *initial, "second")
	assert.Less(t, strings.Index(*initial, "first"), strings.Index(*initial, "second"))
	assert.Contains(t, *final, "final one")
	assert.Contains(t, *final, "final two")

	diffPrefixed := "+== Initial Plan ==\nplus\n-== Final Plan ==\nminus"
	initial, final, initialCount, finalCount, _, _ = splitAQEPlanViews(diffPrefixed, 1000)
	require.NotNil(t, initial)
	require.NotNil(t, final)
	assert.Equal(t, 1, initialCount)
	assert.Equal(t, 1, finalCount)
	assert.Contains(t, *initial, "plus")
	assert.Contains(t, *final, "minus")
}

func TestSplitAQEPlanViewsTruncationIsPerView(t *testing.T) {
	t.Parallel()

	plan := "== Initial Plan ==\n" + strings.Repeat("i", 50) + "\n== Final Plan ==\n" + strings.Repeat("f", 1)
	initial, final, _, _, initialTruncated, finalTruncated := splitAQEPlanViews(plan, 20)
	require.NotNil(t, initial)
	require.NotNil(t, final)
	assert.True(t, initialTruncated)
	assert.False(t, finalTruncated)
}

func TestNoCompareTool(t *testing.T) {
	t.Parallel()

	for _, name := range componentNames {
		assert.NotContains(t, name, "compare")
	}
}
