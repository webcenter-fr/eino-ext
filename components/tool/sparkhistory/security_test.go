package sparkhistory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func TestUnsafeInputIsRejectedBeforeAnyCall(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	base := newTestBase(api)
	zero := int64(0)
	negative := int64(-1)
	tooLarge := 201

	cases := []struct {
		name   string
		invoke func() error
	}{
		{
			name: "application path traversal",
			invoke: func() error {
				_, err := (&ApplicationDescribeTool{baseTool: base}).Invoke(context.Background(), &ApplicationDescribeParams{
					Instance: "test", ApplicationID: "../version",
				})
				return err
			},
		},
		{
			name: "attempt slash",
			invoke: func() error {
				_, err := (&JobTool{baseTool: base}).Invoke(context.Background(), &JobParams{
					Instance: "test", ApplicationID: "application_1", AttemptID: "foo/bar",
				})
				return err
			},
		},
		{
			name: "encoded slash",
			invoke: func() error {
				_, err := (&StageListTool{baseTool: base}).Invoke(context.Background(), &StageListParams{
					Instance: "test", ApplicationID: "foo%2Fbar",
				})
				return err
			},
		},
		{
			name: "negative stage id",
			invoke: func() error {
				_, err := (&StageDiagnoseTool{baseTool: base}).Invoke(context.Background(), &StageDiagnoseParams{
					Instance: "test", ApplicationID: "application_1", StageID: &negative, StageAttemptID: &zero,
				})
				return err
			},
		},
		{
			name: "negative task offset",
			invoke: func() error {
				_, err := (&TaskListTool{baseTool: base}).Invoke(context.Background(), &TaskListParams{
					Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero, Offset: -1,
				})
				return err
			},
		},
		{
			name: "excessive list limit",
			invoke: func() error {
				_, err := (&ApplicationListTool{baseTool: base}).Invoke(context.Background(), &ApplicationListParams{
					Instance: "test", Limit: tooLarge + 100,
				})
				return err
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			require.Error(t, tt.invoke())
		})
	}
	assert.Zero(t, api.calls, "no remote call is allowed for rejected input")
}

func TestEnvironmentOutputDoesNotLeakSecrets(t *testing.T) {
	t.Parallel()

	const (
		accessKey = "AKIA-SENTINEL"
		secretKey = "SECRET-SENTINEL"
		clientSec = "CLIENT-SENTINEL"
		jdbcPass  = "hunter2-SENTINEL"
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"runtime": {"javaVersion": "17", "javaHome": "/usr/lib/jvm/java-17", "scalaVersion": "2.12"},
			"sparkProperties": [
				["spark.hadoop.fs.s3a.access.key", "` + accessKey + `"],
				["spark.hadoop.fs.s3a.secret.key", "` + secretKey + `"],
				["spark.jdbc.url", "jdbc:mysql://user:pass@db/app?password=` + jdbcPass + `"],
				["spark.authMode", "oidc"]
			],
			"hadoopProperties": [],
			"systemProperties": [],
			"metricsProperties": [],
			"classpathEntries": [],
			"resourceProfiles": [
				{"id": 0, "executorResources": {"clientSecret": "` + clientSec + `", "authMode": "oidc"}, "taskResources": {}}
			]
		}`))
	}))
	t.Cleanup(server.Close)

	tool, err := NewEnvironmentTool(context.Background(), testConfigs(server.URL))
	require.NoError(t, err)
	output, err := tool.Invoke(context.Background(), &EnvironmentParams{Instance: "test", ApplicationID: "application_1"})
	require.NoError(t, err)

	for _, sentinel := range []string{accessKey, secretKey, clientSec, jdbcPass, "user:pass@"} {
		assert.NotContains(t, output, sentinel)
	}
	assert.Contains(t, output, `"spark.authMode"`)
	assert.Contains(t, output, "oidc", "benign authMode is preserved")
}

func TestTaskErrorsAreRedacted(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.listTasksFunc = func(context.Context, sparkhistoryclient.ApplicationRef, int64, int64, sparkhistoryclient.TaskQuery) ([]sparkhistoryclient.TaskData, error) {
		return []sparkhistoryclient.TaskData{{
			TaskID:       1,
			Status:       "FAILED",
			ErrorMessage: "failed org.postgresql.Driver password=hunter2 token=abc.def jdbc:mysql://u:p@db/x",
		}}, nil
	}
	tool := &TaskListTool{baseTool: newTestBase(api)}
	zero := int64(0)
	output, err := tool.Invoke(context.Background(), &TaskListParams{
		Instance: "test", ApplicationID: "application_1", StageID: &zero, StageAttemptID: &zero,
	})
	require.NoError(t, err)
	for _, sentinel := range []string{"hunter2", "abc.def", "u:p@"} {
		assert.NotContains(t, output, sentinel)
	}
}

func TestHTTPErrorBodiesAreRedacted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		body       string
		notContain []string
	}{
		{
			name:       "500 echoes bearer and JDBC",
			status:     http.StatusInternalServerError,
			body:       "Bearer BEARER-SENTINEL jdbc:mysql://user:pass@db/app?password=hunter2-SENTINEL",
			notContain: []string{"BEARER-SENTINEL", "hunter2-SENTINEL", "user:pass@"},
		},
		{
			name:       "401 hides body",
			status:     http.StatusUnauthorized,
			body:       "token=UNAUTHORIZED-SENTINEL",
			notContain: []string{"UNAUTHORIZED-SENTINEL"},
		},
		{
			name:       "403 hides body",
			status:     http.StatusForbidden,
			body:       "password=FORBIDDEN-SENTINEL",
			notContain: []string{"FORBIDDEN-SENTINEL"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)

			tool, err := NewApplicationListTool(context.Background(), testConfigs(server.URL))
			require.NoError(t, err)
			_, err = tool.Invoke(context.Background(), &ApplicationListParams{Instance: "test"})
			require.Error(t, err)
			for _, sentinel := range tt.notContain {
				assert.NotContains(t, err.Error(), sentinel)
			}
		})
	}
}

func TestMaliciousHTMLResponseIsADecodeError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`<html><body>login <script>alert(1)</script></body></html>`))
	}))
	t.Cleanup(server.Close)

	tool, err := NewApplicationListTool(context.Background(), testConfigs(server.URL))
	require.NoError(t, err)
	_, err = tool.Invoke(context.Background(), &ApplicationListParams{Instance: "test"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to decode")
	assert.NotContains(t, err.Error(), "<html>")
}

func TestOversizedTextIsCapped(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getEnvironmentFunc = func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.ApplicationEnvironmentInfo, error) {
		return sparkhistoryclient.ApplicationEnvironmentInfo{
			SparkProperties: []sparkhistoryclient.PropertyPair{{Name: "spark.long", Value: strings.Repeat("é", 500)}},
		}, nil
	}
	base := mutateConfig(newTestBase(api), func(config *Config) { config.MaxTextCharacters = 100 })
	tool := &EnvironmentTool{baseTool: base}
	output, err := tool.Invoke(context.Background(), &EnvironmentParams{
		Instance: "test", ApplicationID: "application_1", Sections: []string{sectionSparkProperties},
	})
	require.NoError(t, err)

	var decoded EnvironmentOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.SparkProperties, 1)
	assert.Contains(t, decoded.SparkProperties[0].Value, "...(truncated)")
	assert.LessOrEqual(t, len([]rune(decoded.SparkProperties[0].Value)), 100+len("...(truncated)"))
}
