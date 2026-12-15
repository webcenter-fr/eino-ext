//go:build integration

package sparkhistory

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

// TestIntegration exercises a live Spark History Server. It is opt-in:
//
//	SPARK_HISTORY_URL=http://localhost:18080 \
//	SPARK_HISTORY_APP_ID=application_xxx \
//	go test -tags=integration -v ./components/tool/sparkhistory/...
//
// Optional: SPARK_HISTORY_TOKEN, SPARK_HISTORY_USERNAME,
// SPARK_HISTORY_PASSWORD, SPARK_HISTORY_ATTEMPT_ID, SPARK_HISTORY_STAGE_ID,
// SPARK_HISTORY_STAGE_ATTEMPT_ID, SPARK_HISTORY_SQL_EXECUTION_ID.
func TestIntegration(t *testing.T) {
	url := os.Getenv("SPARK_HISTORY_URL")
	applicationID := os.Getenv("SPARK_HISTORY_APP_ID")
	if url == "" || applicationID == "" {
		t.Skip("set SPARK_HISTORY_URL and SPARK_HISTORY_APP_ID to run the Spark History Server integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	config := applyConfigDefaults(Config{Config: sparkhistoryclient.Config{
		URL:         url,
		BearerToken: os.Getenv("SPARK_HISTORY_TOKEN"),
		Username:    os.Getenv("SPARK_HISTORY_USERNAME"),
		Password:    os.Getenv("SPARK_HISTORY_PASSWORD"),
	}})
	configs := Configs{"integration": config}
	attemptID := os.Getenv("SPARK_HISTORY_ATTEMPT_ID")

	// Library-level discovery.
	client, err := sparkhistoryclient.NewClient(ctx, config.Config)
	require.NoError(t, err)

	version, err := client.Version(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, version.Spark)

	applications, err := client.ListApplications(ctx, sparkhistoryclient.ApplicationQuery{Limit: 10})
	require.NoError(t, err)
	assert.NotEmpty(t, applications)

	// eino tools.
	instanceTool, err := NewInstanceListTool(ctx, configs)
	require.NoError(t, err)
	instanceOutput, err := instanceTool.Invoke(ctx, &InstanceListParams{})
	require.NoError(t, err)
	assert.Contains(t, instanceOutput, "integration")

	applicationListTool, err := NewApplicationListTool(ctx, configs)
	require.NoError(t, err)
	applicationOutput, err := applicationListTool.Invoke(ctx, &ApplicationListParams{
		Instance: "integration", ApplicationID: applicationID, Limit: 5,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, applicationOutput)

	applicationDescribeTool, err := NewApplicationDescribeTool(ctx, configs)
	require.NoError(t, err)
	describeOutput, err := applicationDescribeTool.Invoke(ctx, &ApplicationDescribeParams{
		Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
	})
	require.NoError(t, err)
	assert.Contains(t, describeOutput, applicationID)

	jobTool, err := NewJobTool(ctx, configs)
	require.NoError(t, err)
	jobOutput, err := jobTool.Invoke(ctx, &JobParams{
		Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID, Limit: 10,
	})
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(jobOutput)))

	stageListTool, err := NewStageListTool(ctx, configs)
	require.NoError(t, err)
	stageOutput, err := stageListTool.Invoke(ctx, &StageListParams{
		Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID, Limit: 10,
	})
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(stageOutput)))

	executorTool, err := NewExecutorListTool(ctx, configs)
	require.NoError(t, err)
	executorOutput, err := executorTool.Invoke(ctx, &ExecutorListParams{
		Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
	})
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(executorOutput)))

	environmentTool, err := NewEnvironmentTool(ctx, configs)
	require.NoError(t, err)
	environmentOutput, err := environmentTool.Invoke(ctx, &EnvironmentParams{
		Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
		Sections: []string{sectionRuntime, sectionSparkProperties, sectionResourceProfiles},
		Limit:    50,
	})
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(environmentOutput)))

	sqlListTool, err := NewSQLListTool(ctx, configs)
	require.NoError(t, err)
	sqlOutput, err := sqlListTool.Invoke(ctx, &SQLListParams{
		Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
	})
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(sqlOutput)))

	if stageIDValue := os.Getenv("SPARK_HISTORY_STAGE_ID"); stageIDValue != "" {
		stageAttemptValue := os.Getenv("SPARK_HISTORY_STAGE_ATTEMPT_ID")
		require.NotEmpty(t, stageAttemptValue, "SPARK_HISTORY_STAGE_ATTEMPT_ID is required with SPARK_HISTORY_STAGE_ID")
		stageID, parseErr := strconv.ParseInt(stageIDValue, 10, 64)
		require.NoError(t, parseErr)
		stageAttemptID, parseErr := strconv.ParseInt(stageAttemptValue, 10, 64)
		require.NoError(t, parseErr)

		diagnoseTool, err := NewStageDiagnoseTool(ctx, configs)
		require.NoError(t, err)
		diagnoseOutput, err := diagnoseTool.Invoke(ctx, &StageDiagnoseParams{
			Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
			StageID: &stageID, StageAttemptID: &stageAttemptID,
		})
		require.NoError(t, err)
		assert.True(t, json.Valid([]byte(diagnoseOutput)))

		taskTool, err := NewTaskListTool(ctx, configs)
		require.NoError(t, err)
		taskOutput, err := taskTool.Invoke(ctx, &TaskListParams{
			Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
			StageID: &stageID, StageAttemptID: &stageAttemptID, Length: 5, SortBy: "-runtime",
		})
		require.NoError(t, err)
		assert.True(t, json.Valid([]byte(taskOutput)))
	}

	if executionValue := os.Getenv("SPARK_HISTORY_SQL_EXECUTION_ID"); executionValue != "" {
		executionID, parseErr := strconv.ParseInt(executionValue, 10, 64)
		require.NoError(t, parseErr)

		sqlDescribeTool, err := NewSQLDescribeTool(ctx, configs)
		require.NoError(t, err)
		executionOutput, err := sqlDescribeTool.Invoke(ctx, &SQLDescribeParams{
			Instance: "integration", ApplicationID: applicationID, AttemptID: attemptID,
			ExecutionID: &executionID,
		})
		require.NoError(t, err)
		assert.True(t, json.Valid([]byte(executionOutput)))
	}

	results := Check(ctx, configs)
	assert.True(t, results.OK(), "checkup reported an error: %s", results.JSON(""))

	if token := os.Getenv("SPARK_HISTORY_TOKEN"); token != "" {
		assert.NotContains(t, environmentOutput, token)
		assert.NotContains(t, sqlOutput, token)
	}
}
