package sparkhistory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
)

func resultByComponent(t *testing.T, results checkup.Results, component string) checkup.Result {
	t.Helper()
	for _, result := range results {
		if result.Component == component {
			return result
		}
	}
	t.Fatalf("missing checkup result for %s", component)
	return checkup.Result{}
}

func assertAllComponentsCovered(t *testing.T, results checkup.Results) {
	t.Helper()
	assert.Len(t, results, len(componentNames))
	counts := make(map[string]int, len(results))
	for _, result := range results {
		counts[result.Component]++
		assert.NotEmpty(t, result.Status)
	}
	for _, name := range componentNames {
		assert.Equal(t, 1, counts[name], "expected exactly one result for %s", name)
	}
}

func newCheckServer(t *testing.T, handler http.Handler) Configs {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return testConfigs(server.URL)
}

func appListHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func TestCheckNoConfigs(t *testing.T) {
	t.Parallel()

	results := Check(context.Background(), Configs{})
	require.Len(t, results, 1)
	assert.Equal(t, toolNameInstanceList, results[0].Component)
	assert.Equal(t, checkup.StatusError, results[0].Status)
	assert.Contains(t, results[0].Error, "no Spark History Server instances configured")
}

func TestCheckInvalidConfigCoversEveryTool(t *testing.T) {
	t.Parallel()

	results := Check(context.Background(), Configs{
		"bad": {Config: sparkhistoryTestConfig("ftp://example.com")},
	})
	assertAllComponentsCovered(t, results)
	for _, result := range results {
		assert.Equal(t, checkup.StatusError, result.Status)
		assert.NotEmpty(t, result.Error)
	}
}

func TestCheckPopulatedInstance(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/version", appListHandler(`{"spark":"3.5.6"}`))
	mux.HandleFunc("/api/v1/applications", appListHandler(`[{"id":"application_1","name":"etl","attempts":[{"attemptId":"1","startTime":"2024-01-31T12:00:00.000GMT"}]}]`))
	mux.HandleFunc("/api/v1/applications/application_1", appListHandler(`{"id":"application_1","attempts":[{"attemptId":"1","startTime":"2024-01-31T12:00:00.000GMT"}]}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/jobs", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/stages", appListHandler(`[{"stageId":0,"attemptId":0,"status":"COMPLETE","numTasks":1}]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/stages/0", appListHandler(`[{"stageId":0,"attemptId":0,"status":"COMPLETE","numTasks":1}]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/stages/0/0", appListHandler(`{"stageId":0,"attemptId":0,"status":"COMPLETE","numTasks":1,"taskMetricsDistributions":{"quantiles":[0,0.5,0.9,0.95,0.99,1],"duration":[1,2,3,4,5,6]}}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/stages/0/0/taskList", appListHandler(`[{"taskId":0,"status":"SUCCESS"}]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/executors", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/allexecutors", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/sql", appListHandler(`[{"id":0,"status":"COMPLETED","submissionTime":"2024-01-31T12:00:00.000GMT","duration":1}]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/sql/0", appListHandler(`{"id":0,"status":"COMPLETED","submissionTime":"2024-01-31T12:00:00.000GMT","duration":1}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/environment", appListHandler(`{"runtime":{"javaVersion":"17"},"sparkProperties":[],"hadoopProperties":[],"systemProperties":[],"metricsProperties":[],"classpathEntries":[],"resourceProfiles":[]}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/streaming/statistics", appListHandler(`{"startTime":"2024-01-31T12:00:00.000GMT","batchDuration":1000}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/streaming/batches", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/streaming/receivers", appListHandler(`[]`))

	results := Check(context.Background(), newCheckServer(t, mux))
	assertAllComponentsCovered(t, results)
	assert.True(t, results.OK())
	for _, result := range results {
		assert.Equal(t, checkup.StatusOK, result.Status, "%s: %s", result.Component, result.Error)
	}
}

func TestCheckNoApplicationsMarksDependentsLimited(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/version", appListHandler(`{"spark":"3.5.6"}`))
	mux.HandleFunc("/api/v1/applications", appListHandler(`[]`))

	results := Check(context.Background(), newCheckServer(t, mux))
	assertAllComponentsCovered(t, results)
	assert.Equal(t, checkup.StatusOK, resultByComponent(t, results, toolNameInstanceList).Status)
	assert.Equal(t, checkup.StatusLimited, resultByComponent(t, results, toolNameApplicationList).Status)
	for _, name := range componentNames[2:] {
		assert.Equal(t, checkup.StatusLimited, resultByComponent(t, results, name).Status, name)
	}
	assert.True(t, results.OK(), "limited is not an error")
}

func TestCheckNoStagesSQLOrDStreams(t *testing.T) {
	t.Parallel()

	notFound := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) }
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/version", appListHandler(`{"spark":"3.5.6"}`))
	mux.HandleFunc("/api/v1/applications", appListHandler(`[{"id":"application_1","attempts":[{"attemptId":"1","startTime":"2024-01-31T12:00:00.000GMT"}]}]`))
	mux.HandleFunc("/api/v1/applications/application_1", appListHandler(`{"id":"application_1","attempts":[{"attemptId":"1","startTime":"2024-01-31T12:00:00.000GMT"}]}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/jobs", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/stages", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/executors", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/allexecutors", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/sql", appListHandler(`[]`))
	mux.HandleFunc("/api/v1/applications/application_1/1/environment", appListHandler(`{}`))
	mux.HandleFunc("/api/v1/applications/application_1/1/streaming/statistics", notFound)
	mux.HandleFunc("/api/v1/applications/application_1/1/streaming/batches", notFound)
	mux.HandleFunc("/api/v1/applications/application_1/1/streaming/receivers", notFound)

	results := Check(context.Background(), newCheckServer(t, mux))
	assertAllComponentsCovered(t, results)
	for _, name := range []string{toolNameStageList, toolNameStageDiagnose, toolNameTaskList, toolNameSQLList, toolNameSQLDescribe, toolNameStreaming} {
		assert.Equal(t, checkup.StatusLimited, resultByComponent(t, results, name).Status, name)
	}
	assert.Equal(t, checkup.StatusOK, resultByComponent(t, results, toolNameExecutorList).Status)
	assert.Equal(t, checkup.StatusOK, resultByComponent(t, results, toolNameEnvironment).Status)
}

func TestCheckAuthAndMalformedResponsesAreErrors(t *testing.T) {
	t.Parallel()

	t.Run("authentication failure", func(t *testing.T) {
		t.Parallel()

		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/version", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
		results := Check(context.Background(), newCheckServer(t, mux))
		assertAllComponentsCovered(t, results)
		assert.Equal(t, checkup.StatusOK, resultByComponent(t, results, toolNameInstanceList).Status)
		for _, name := range componentNames[1:] {
			assert.Equal(t, checkup.StatusError, resultByComponent(t, results, name).Status, name)
		}
	})

	t.Run("malformed application list", func(t *testing.T) {
		t.Parallel()

		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/version", appListHandler(`{"spark":"3.5.6"}`))
		mux.HandleFunc("/api/v1/applications", appListHandler(`<html>not json</html>`))
		results := Check(context.Background(), newCheckServer(t, mux))
		assertAllComponentsCovered(t, results)
		assert.Equal(t, checkup.StatusError, resultByComponent(t, results, toolNameApplicationList).Status)
		assert.False(t, results.OK())
	})
}

func TestCheckCreateClientFailureCoversEveryTool(t *testing.T) {
	t.Parallel()

	configs := Configs{"bad": {Config: sparkhistoryTestConfig("https://user:pass@example.com/")}}
	results := Check(context.Background(), configs)
	assertAllComponentsCovered(t, results)
	for _, result := range results {
		assert.Equal(t, checkup.StatusError, result.Status)
	}
}
