package sparkhistory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return data
}

func jsonResponse(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func TestEndpointApplications(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		jsonResponse(w, []byte(`{"spark":"3.5.6"}`))
	})
	mux.HandleFunc("/api/v1/applications", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		query := r.URL.Query()
		assert.Equal(t, "completed", query.Get("status"))
		assert.Equal(t, "2024-01-01", query.Get("minDate"))
		assert.Equal(t, "2024-01-31T12:00:00.000GMT", query.Get("maxDate"))
		assert.Equal(t, "2024-01-15", query.Get("minEndDate"))
		assert.Equal(t, "2024-02-01", query.Get("maxEndDate"))
		assert.Equal(t, "5", query.Get("limit"))
		jsonResponse(w, fixture(t, "applications.json"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)

	version, err := client.Version(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "3.5.6", version.Spark)

	apps, err := client.ListApplications(context.Background(), ApplicationQuery{
		Status:     "completed",
		MinDate:    "2024-01-01",
		MaxDate:    "2024-01-31T12:00:00Z",
		MinEndDate: "2024-01-15",
		MaxEndDate: "2024-02-01",
		Limit:      5,
	})
	require.NoError(t, err)
	require.Len(t, apps, 2)
	assert.Equal(t, "application_1700000000000_0001", apps[0].ID)
	assert.Equal(t, "etl-daily", apps[0].Name)
	require.NotNil(t, apps[0].CoresGranted)
	assert.Equal(t, 8, *apps[0].CoresGranted)
	require.Len(t, apps[0].Attempts, 1)
	assert.Equal(t, time.Date(2024, 1, 31, 12, 34, 56, 789000000, time.UTC), apps[0].Attempts[0].StartTime.Time)
	assert.True(t, apps[0].Attempts[0].Completed)
	assert.Nil(t, apps[1].CoresGranted)
}

func TestEndpointRejectsInvalidApplicationQueryBeforeRequest(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)

	_, err = client.ListApplications(context.Background(), ApplicationQuery{Status: "unknown"})
	require.Error(t, err)

	_, err = client.ListApplications(context.Background(), ApplicationQuery{MinDate: "nope"})
	require.Error(t, err)

	_, err = client.ListApplications(context.Background(), ApplicationQuery{MinDate: "2024-02-01", MaxDate: "2024-01-01"})
	require.Error(t, err)

	assert.Zero(t, calls.Load())
}

func TestEndpointJobsStagesTasks(t *testing.T) {
	t.Parallel()

	const (
		stageDoneQuery = "details=false&quantiles=0.0%2C0.5%2C0.9%2C0.95%2C0.99%2C1.0&withSummaries=true"
		taskListSuffix = "/api/v1/applications/application_1700000000000_0001/1/stages/3/0/taskList"
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/1/jobs", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "failed", r.URL.Query().Get("status"))
		jsonResponse(w, []byte(`[{
			"jobId": 2, "name": "job-2", "description": "desc", "status": "FAILED",
			"submissionTime": "2024-01-31T12:40:00.000GMT", "completionTime": null,
			"stageIds": [3], "jobGroup": "g", "jobTags": ["t"],
			"numTasks": 10, "numActiveTasks": 0, "numCompletedTasks": 8, "numSkippedTasks": 1,
			"numFailedTasks": 1, "numKilledTasks": 0, "numCompletedIndices": 8,
			"numActiveStages": 0, "numCompletedStages": 1, "numSkippedStages": 0, "numFailedStages": 0,
			"killedTasksSummary": {}
		}]`))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/1/jobs/0", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, []byte(`{
			"jobId": 0, "name": "job-0", "status": "SUCCEEDED",
			"submissionTime": "2024-01-31T12:40:00.000GMT", "completionTime": "2024-01-31T12:41:00.000GMT",
			"stageIds": [], "numTasks": 0, "killedTasksSummary": {}
		}`))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/1/stages", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		assert.Equal(t, "false", query.Get("details"))
		assert.Equal(t, "false", query.Get("withSummaries"))
		assert.Equal(t, "skipped", query.Get("status"))
		jsonResponse(w, []byte(`[]`))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/1/stages/3", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, []byte(`[{"status":"complete","stageId":3,"attemptId":0,"numTasks":1}]`))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/1/stages/3/0", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, stageDoneQuery, r.URL.RawQuery)
		jsonResponse(w, fixture(t, "stage_attempt.json"))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/1/stages/3/0/taskSummary", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "0.0,0.5,0.9,0.95,0.99,1.0", r.URL.Query().Get("quantiles"))
		jsonResponse(w, fixture(t, "task_summary.json"))
	})
	mux.HandleFunc(taskListSuffix, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		assert.Equal(t, "20", query.Get("offset"))
		assert.Equal(t, "5", query.Get("length"))
		assert.Equal(t, "-runtime", query.Get("sortBy"))
		assert.Equal(t, "failed", query.Get("status"))
		jsonResponse(w, fixture(t, "tasks.json"))
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)
	ref := ApplicationRef{ApplicationID: "application_1700000000000_0001", AttemptID: "1"}

	jobs, err := client.ListJobs(context.Background(), ref, "failed")
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, int64(2), jobs[0].JobID)
	assert.Nil(t, jobs[0].CompletionTime)

	job, err := client.GetJob(context.Background(), ref, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(0), job.JobID)
	require.NotNil(t, job.CompletionTime)

	stages, err := client.ListStages(context.Background(), ref, StageQuery{Status: "skipped"})
	require.NoError(t, err)
	assert.Empty(t, stages)

	stageID := int64(3)
	stages, err = client.ListStages(context.Background(), ref, StageQuery{StageID: &stageID})
	require.NoError(t, err)
	require.Len(t, stages, 1)
	assert.Equal(t, int64(3), stages[0].StageID)

	stage, err := client.GetStageAttempt(context.Background(), ref, 3, 0, true, "0.0,0.5,0.9,0.95,0.99,1.0")
	require.NoError(t, err)
	assert.Equal(t, 200, stage.NumTasks)
	assert.Equal(t, int64(1048576), stage.MemoryBytesSpilled)
	assert.Equal(t, int64(2000000), stage.ShuffleRemoteBytesRead)
	assert.Equal(t, int64(100000), stage.ShuffleRemoteBytesReadToDisk)
	assert.Equal(t, int64(1000000), stage.ShuffleLocalBytesRead)
	assert.Equal(t, int64(5000), stage.ShuffleFetchWaitTime)
	require.NotNil(t, stage.SpeculationSummary)
	assert.Equal(t, 4, stage.SpeculationSummary.NumTasks)
	require.NotNil(t, stage.TaskMetricsDistributions)
	assert.Len(t, stage.TaskMetricsDistributions.Quantiles, 6)
	assert.Len(t, stage.TaskMetricsDistributions.ShuffleReadMetrics.ReadBytes, 6)

	summary, err := client.GetTaskSummary(context.Background(), ref, 3, 0, "0.0,0.5,0.9,0.95,0.99,1.0")
	require.NoError(t, err)
	assert.Equal(t, []float64{1000, 2500, 5000, 6000, 9000, 12000}, summary.Duration)

	tasks, err := client.ListTasks(context.Background(), ref, 3, 0, TaskQuery{Offset: 20, Length: 5, SortBy: "-runtime", Status: "failed"})
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	assert.Equal(t, int64(17), tasks[0].TaskID)
	require.NotNil(t, tasks[0].TaskMetrics)
	assert.Equal(t, int64(5), tasks[0].SchedulerDelay)
	assert.Equal(t, "java.lang.OutOfMemoryError: Java heap space", tasks[1].ErrorMessage)
	assert.Nil(t, tasks[1].TaskMetrics)
}

func TestEndpointExecutorsAndEnvironment(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	for _, path := range []string{
		"/api/v1/applications/application_1700000000000_0001/allexecutors",
		"/api/v1/applications/application_1700000000000_0001/executors",
	} {
		path := path
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, fixture(t, "executors.json"))
		})
	}
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/environment", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, fixture(t, "environment.json"))
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)
	ref := ApplicationRef{ApplicationID: "application_1700000000000_0001"}

	executors, err := client.ListExecutors(context.Background(), ref, false)
	require.NoError(t, err)
	require.Len(t, executors, 3)
	assert.Equal(t, "driver", executors[0].ID)
	assert.Equal(t, int64(1024), executors[0].MaxMemory)
	require.NotNil(t, executors[0].MemoryMetrics)
	assert.Equal(t, int64(512), executors[0].MemoryMetrics.UsedOnHeapStorageMemory)
	require.NotNil(t, executors[2].RemoveTime)
	assert.Equal(t, []int64{3, 1}, executors[2].ExcludedInStages)

	active, err := client.ListExecutors(context.Background(), ref, true)
	require.NoError(t, err)
	assert.Len(t, active, 3)

	env, err := client.GetEnvironment(context.Background(), ref)
	require.NoError(t, err)
	assert.Equal(t, "17.0.9", env.Runtime.JavaVersion)
	require.Len(t, env.SparkProperties, 4)
	assert.Equal(t, PropertyPair{Name: "spark.sql.shuffle.partitions", Value: "200"}, env.SparkProperties[1])
	require.Len(t, env.ResourceProfiles, 1)
	assert.Equal(t, 0, env.ResourceProfiles[0].ID)
}

func TestPropertyPairRejectsWrongShape(t *testing.T) {
	t.Parallel()

	var pair PropertyPair
	require.Error(t, pair.UnmarshalJSON([]byte(`["only-name"]`)))
	require.Error(t, pair.UnmarshalJSON([]byte(`["a","b","c"]`)))
	require.Error(t, pair.UnmarshalJSON([]byte(`[1,2]`)))
	require.Error(t, pair.UnmarshalJSON([]byte(`{"name":"a"}`)))
	require.NoError(t, pair.UnmarshalJSON([]byte(`["a","b"]`)))
	assert.Equal(t, "a", pair.Name)
	assert.Equal(t, "b", pair.Value)
}

func TestEndpointSQL(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/sql", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		assert.Equal(t, "false", query.Get("details"))
		assert.Equal(t, "false", query.Get("planDescription"))
		assert.Equal(t, "0", query.Get("offset"))
		assert.Equal(t, "20", query.Get("length"))
		jsonResponse(w, []byte(`[{
			"id": 7, "status": "COMPLETED", "description": "SELECT 1",
			"submissionTime": "2024-01-31T12:45:00.000GMT", "duration": 100,
			"runningJobIds": [3, 1], "successJobIds": [2], "failedJobIds": []
		}]`))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/sql/7", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		assert.Equal(t, "true", query.Get("details"))
		assert.Equal(t, "true", query.Get("planDescription"))
		jsonResponse(w, fixture(t, "sql_execution.json"))
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)
	ref := ApplicationRef{ApplicationID: "application_1700000000000_0001"}

	executions, err := client.ListSQLExecutions(context.Background(), ref, SQLQuery{Length: 20})
	require.NoError(t, err)
	require.Len(t, executions, 1)
	assert.Equal(t, int64(7), executions[0].ID)
	assert.Equal(t, []int64{3, 1}, executions[0].RunningJobIDs)
	assert.Empty(t, executions[0].Nodes)

	execution, err := client.GetSQLExecution(context.Background(), ref, 7, true, true)
	require.NoError(t, err)
	assert.Contains(t, execution.PlanDescription, "AdaptiveSparkPlan")
	require.Len(t, execution.Nodes, 3)
	assert.Equal(t, "HashAggregate", execution.Nodes[1].NodeName)
	require.NotNil(t, execution.Nodes[1].WholeStageCodegenID)
	assert.Equal(t, int64(1), *execution.Nodes[1].WholeStageCodegenID)
	assert.Equal(t, []SQLMetric{{Name: "peak memory", Value: "2.0 MiB"}, {Name: "number of output rows", Value: "500"}}, execution.Nodes[1].Metrics)
	require.Len(t, execution.Edges, 2)
	assert.Equal(t, SQLPlanGraphEdge{FromID: 2, ToID: 5}, execution.Edges[1])
}

func TestEndpointStreaming(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/streaming/statistics", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, fixture(t, "streaming_statistics.json"))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/streaming/batches", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "completed", r.URL.Query().Get("status"))
		jsonResponse(w, fixture(t, "streaming_batches.json"))
	})
	mux.HandleFunc("/api/v1/applications/application_1700000000000_0001/streaming/receivers", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, fixture(t, "streaming_receivers.json"))
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)
	ref := ApplicationRef{ApplicationID: "application_1700000000000_0001"}

	stats, err := client.GetStreamingStatistics(context.Background(), ref)
	require.NoError(t, err)
	assert.Equal(t, int64(5000), stats.BatchDuration)
	require.NotNil(t, stats.AvgInputRate)
	assert.Equal(t, 12.5, *stats.AvgInputRate)

	batches, err := client.ListStreamingBatches(context.Background(), ref, "completed")
	require.NoError(t, err)
	require.Len(t, batches, 2)
	assert.Equal(t, int64(2), batches[0].BatchID)
	assert.Nil(t, batches[0].ProcessingTime)

	receivers, err := client.ListStreamingReceivers(context.Background(), ref)
	require.NoError(t, err)
	require.Len(t, receivers, 2)
	require.Len(t, receivers[0].EventRates, 2)
	assert.Equal(t, 100.5, receivers[0].EventRates[0].EventsPerSecond)
	assert.Contains(t, receivers[1].LastErrorMessage, "token=SHHH-STREAM")
}

func TestEndpointUnsafeIdentifiersNeverReachTheServer(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)

	unsafe := []string{"../version", "foo/bar", "foo%2Fbar", "foo?x=y", "foo#x", `foo\bar`, "foo bar", "foo\tbar"}
	for _, value := range unsafe {
		_, err := client.GetApplication(context.Background(), value)
		require.Error(t, err, value)

		_, err = client.ListJobs(context.Background(), ApplicationRef{ApplicationID: "app", AttemptID: value}, "")
		require.Error(t, err, value)
	}

	_, err = client.GetJob(context.Background(), ApplicationRef{ApplicationID: "app"}, -1)
	require.Error(t, err)

	_, err = client.GetStageAttempt(context.Background(), ApplicationRef{ApplicationID: "app"}, -1, 0, false, "")
	require.Error(t, err)

	_, err = client.ListTasks(context.Background(), ApplicationRef{ApplicationID: "app"}, 1, 0, TaskQuery{Offset: -1})
	require.Error(t, err)

	assert.Zero(t, calls.Load(), "no request must reach the server for rejected input")
}

func TestEndpointPreservesReverseProxyPrefix(t *testing.T) {
	t.Parallel()

	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		jsonResponse(w, []byte(`{"spark":"3.5.6"}`))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL + "/shs"})
	require.NoError(t, err)

	_, err = client.Version(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/shs/api/v1/version", gotPath)
}

func TestEndpointUsesGETOnly(t *testing.T) {
	t.Parallel()

	methods := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods <- r.Method
		jsonResponse(w, []byte(`[]`))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)

	_, err = client.ListJobs(context.Background(), ApplicationRef{ApplicationID: "app"}, "")
	require.NoError(t, err)
	_, err = client.ListExecutors(context.Background(), ApplicationRef{ApplicationID: "app"}, true)
	require.NoError(t, err)

	for i := 0; i < 2; i++ {
		assert.Equal(t, http.MethodGet, <-methods)
	}
}

func TestEndpointRawRequestURIIsEscapedOnce(t *testing.T) {
	t.Parallel()

	requestURIs := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestURIs <- r.RequestURI
		jsonResponse(w, []byte(`{"id":"app.1_2-3:4","attempts":[]}`))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL + "/shs"})
	require.NoError(t, err)

	_, err = client.GetApplication(context.Background(), "app.1_2-3:4")
	require.NoError(t, err)
	assert.Equal(t, "/shs/api/v1/applications/app.1_2-3:4", <-requestURIs)
}
