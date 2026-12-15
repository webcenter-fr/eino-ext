package sparkhistory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

func environmentFixture() sparkhistoryclient.ApplicationEnvironmentInfo {
	return sparkhistoryclient.ApplicationEnvironmentInfo{
		Runtime: sparkhistoryclient.RuntimeInfo{
			JavaVersion:  "17.0.9",
			JavaHome:     "/usr/lib/jvm/java-17",
			ScalaVersion: "2.12.18",
		},
		SparkProperties: []sparkhistoryclient.PropertyPair{
			{Name: "spark.sql.shuffle.partitions", Value: "200"},
			{Name: "spark.app.name", Value: "etl"},
			{Name: "spark.hadoop.fs.s3a.secret.key", Value: "SHHH-S3"},
			{Name: "spark.kubernetes.password", Value: "hunter2"},
		},
		HadoopProperties: []sparkhistoryclient.PropertyPair{
			{Name: "fs.defaultFS", Value: "hdfs://namenode:8020"},
		},
		SystemProperties: []sparkhistoryclient.PropertyPair{
			{Name: "java.vm.name", Value: "OpenJDK"},
		},
		MetricsProperties: []sparkhistoryclient.PropertyPair{
			{Name: "*.sink.servlet.class", Value: "MetricsServlet"},
		},
		ClasspathEntries: []sparkhistoryclient.PropertyPair{
			{Name: "spark-core", Value: "file:/opt/spark/jars/spark-core.jar"},
		},
		ResourceProfiles: []sparkhistoryclient.ResourceProfileInfo{
			{
				ID:                1,
				ExecutorResources: map[string]any{"cores": 4, "password": "SHHH-RP"},
				TaskResources:     map[string]any{"cpus": 1, "nested": map[string]any{"token": "SHHH-NESTED"}},
			},
			{ID: 0, ExecutorResources: map[string]any{"memory": "4096m"}},
		},
	}
}

func TestEnvironmentDefaultSectionsAndRedaction(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getEnvironmentFunc = func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.ApplicationEnvironmentInfo, error) {
		return environmentFixture(), nil
	}

	tool := &EnvironmentTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &EnvironmentParams{Instance: "test", ApplicationID: "application_1"})
	require.NoError(t, err)

	var decoded EnvironmentOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.NotNil(t, decoded.Runtime)
	assert.Equal(t, "17.0.9", decoded.Runtime.JavaVersion)
	assert.Equal(t, "/usr/lib/jvm/java-17", decoded.Runtime.JavaHome, "paths are not secrets")

	require.Len(t, decoded.SparkProperties, 4)
	assert.Equal(t, "spark.app.name", decoded.SparkProperties[0].Name, "properties are sorted by name")
	assert.Equal(t, "200", firstProperty(decoded.SparkProperties, "spark.sql.shuffle.partitions").Value)
	assert.Equal(t, "<redacted>", firstProperty(decoded.SparkProperties, "spark.kubernetes.password").Value, "sensitive key value must be replaced")
	assert.Equal(t, "<redacted>", firstProperty(decoded.SparkProperties, "spark.hadoop.fs.s3a.secret.key").Value)

	assert.Len(t, decoded.HadoopProperties, 1)
	assert.Empty(t, decoded.SystemProperties)
	assert.Empty(t, decoded.MetricsProperties)
	assert.Empty(t, decoded.ClasspathEntries)
	require.Len(t, decoded.ResourceProfiles, 2)
	assert.Equal(t, 0, decoded.ResourceProfiles[0].ID, "profiles are sorted by ID")
	assert.Equal(t, "<redacted>", decoded.ResourceProfiles[1].ExecutorResources["password"])
	nested, ok := decoded.ResourceProfiles[1].TaskResources["nested"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "<redacted>", nested["token"])
	assert.NotContains(t, output, "SHHH")
}

func firstProperty(properties []Property, name string) Property {
	for _, property := range properties {
		if property.Name == name {
			return property
		}
	}
	return Property{}
}

func TestEnvironmentExplicitSectionsAndPrefix(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getEnvironmentFunc = func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.ApplicationEnvironmentInfo, error) {
		return environmentFixture(), nil
	}
	tool := &EnvironmentTool{baseTool: newTestBase(api)}

	output, err := tool.Invoke(context.Background(), &EnvironmentParams{
		Instance: "test", ApplicationID: "application_1",
		Sections:       []string{sectionSparkProperties, sectionClasspathEntries},
		PropertyPrefix: "spark.sql.",
	})
	require.NoError(t, err)

	var decoded EnvironmentOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Nil(t, decoded.Runtime)
	require.Len(t, decoded.SparkProperties, 1)
	assert.Equal(t, "spark.sql.shuffle.partitions", decoded.SparkProperties[0].Name)
	assert.Empty(t, decoded.ClasspathEntries)

	output, err = tool.Invoke(context.Background(), &EnvironmentParams{
		Instance: "test", ApplicationID: "application_1",
		Sections: []string{sectionClasspathEntries},
	})
	require.NoError(t, err)
	decoded = EnvironmentOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.ClasspathEntries, 1)
	assert.Equal(t, "file:/opt/spark/jars/spark-core.jar", decoded.ClasspathEntries[0].Value)
}

func TestEnvironmentTruncationAndValidation(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getEnvironmentFunc = func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.ApplicationEnvironmentInfo, error) {
		return environmentFixture(), nil
	}
	tool := &EnvironmentTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &EnvironmentParams{
		Instance: "test", ApplicationID: "application_1",
		Sections: []string{sectionSparkProperties},
		Limit:    2,
	})
	require.NoError(t, err)
	var decoded EnvironmentOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.Len(t, decoded.SparkProperties, 2)
	assert.Equal(t, []string{sectionSparkProperties}, decoded.TruncatedSections)

	calls := api.calls
	_, err = tool.Invoke(context.Background(), &EnvironmentParams{
		Instance: "test", ApplicationID: "application_1",
		Sections: []string{sectionRuntime, sectionRuntime},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate")

	_, err = tool.Invoke(context.Background(), &EnvironmentParams{
		Instance: "test", ApplicationID: "application_1",
		Sections: []string{"unknownSection"},
	})
	require.Error(t, err)
	assert.Equal(t, calls, api.calls)
}

func TestStreamingStatisticsAndUnavailable(t *testing.T) {
	t.Parallel()

	average := 12.5
	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{ID: applicationID}, nil
	}
	api.getStreamingStatsFunc = func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.StreamingStatistics, error) {
		return sparkhistoryclient.StreamingStatistics{
			StartTime:     sparkTime(t, "2024-01-31T12:00:00.000GMT"),
			BatchDuration: 5000,
			NumReceivers:  2,
			AvgInputRate:  &average,
		}, nil
	}
	tool := &StreamingTool{baseTool: newTestBase(api)}

	output, err := tool.Invoke(context.Background(), &StreamingParams{
		Instance: "test", ApplicationID: "application_1", View: "statistics", Status: "",
	})
	require.NoError(t, err)
	var decoded StreamingOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.True(t, decoded.Available)
	assert.Equal(t, "dstreams", decoded.Kind)
	assert.Equal(t, 1, decoded.Returned)
	require.NotNil(t, decoded.Statistics)
	assert.Equal(t, int64(5000), decoded.Statistics.BatchDurationMS)
	require.NotNil(t, decoded.Statistics.AvgInputRate)
	assert.Equal(t, 12.5, *decoded.Statistics.AvgInputRate)

	api.getStreamingStatsFunc = func(context.Context, sparkhistoryclient.ApplicationRef) (sparkhistoryclient.StreamingStatistics, error) {
		return sparkhistoryclient.StreamingStatistics{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "streaming"}
	}
	output, err = tool.Invoke(context.Background(), &StreamingParams{
		Instance: "test", ApplicationID: "application_1", View: "statistics",
	})
	require.NoError(t, err)
	decoded = StreamingOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	assert.False(t, decoded.Available)
	assert.Equal(t, "dstreams", decoded.Kind)
	assert.Contains(t, decoded.Message, "Structured Streaming")
	assert.Zero(t, decoded.Returned)

	// A missing application is a real error, not unavailable.
	api.getApplicationFunc = func(context.Context, string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{}, &sparkhistoryclient.APIError{Kind: sparkhistoryclient.ErrorKindHTTP, StatusCode: 404, Operation: "app"}
	}
	_, err = tool.Invoke(context.Background(), &StreamingParams{
		Instance: "test", ApplicationID: "application_missing", View: "statistics",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Spark application")
}

func TestStreamingBatchesAndReceivers(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	api.getApplicationFunc = func(_ context.Context, applicationID string) (sparkhistoryclient.ApplicationInfo, error) {
		return sparkhistoryclient.ApplicationInfo{ID: applicationID}, nil
	}
	var capturedStatus string
	api.listStreamingBatchesFunc = func(_ context.Context, _ sparkhistoryclient.ApplicationRef, status string) ([]sparkhistoryclient.StreamingBatchInfo, error) {
		capturedStatus = status
		return []sparkhistoryclient.StreamingBatchInfo{
			{BatchID: 1, Status: "COMPLETED", InputSize: 10},
			{BatchID: 3, Status: "PROCESSING", InputSize: 30},
			{BatchID: 2, Status: "QUEUED", InputSize: 20},
		}, nil
	}

	rates := make([]sparkhistoryclient.StreamingEventRate, 0, 25)
	for i := 0; i < 25; i++ {
		rates = append(rates, sparkhistoryclient.StreamingEventRate{BatchTime: int64(i), EventsPerSecond: float64(i)})
	}
	active := true
	api.listStreamingReceiversFunc = func(context.Context, sparkhistoryclient.ApplicationRef) ([]sparkhistoryclient.StreamingReceiverInfo, error) {
		return []sparkhistoryclient.StreamingReceiverInfo{
			{StreamID: 2, StreamName: "second", IsActive: &active, EventRates: rates},
			{StreamID: 1, StreamName: "first", LastErrorMessage: "failed token=SHHH-STREAM", EventRates: rates},
		}, nil
	}

	tool := &StreamingTool{baseTool: newTestBase(api)}
	output, err := tool.Invoke(context.Background(), &StreamingParams{
		Instance: "test", ApplicationID: "application_1", View: "batches", Status: "queued", Limit: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "queued", capturedStatus)

	var decoded StreamingOutput
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Batches, 2)
	assert.Equal(t, int64(3), decoded.Batches[0].BatchID, "batches are newest first")
	assert.Equal(t, int64(2), decoded.Batches[1].BatchID)
	assert.Equal(t, 1, decoded.ResultsOmitted)
	assert.Equal(t, 2, decoded.Returned)

	output, err = tool.Invoke(context.Background(), &StreamingParams{
		Instance: "test", ApplicationID: "application_1", View: "receivers", Limit: 50,
	})
	require.NoError(t, err)
	decoded = StreamingOutput{}
	require.NoError(t, jsonUnmarshal(output, &decoded))
	require.Len(t, decoded.Receivers, 2)
	assert.Equal(t, 1, decoded.Receivers[0].StreamID)
	assert.NotContains(t, output, "SHHH")
	require.Len(t, decoded.Receivers[0].EventRates, maxReceiverEventRates)
	assert.Equal(t, int64(24), decoded.Receivers[0].EventRates[0].BatchTimeMS, "newest rates first")
	assert.Equal(t, 5, decoded.Receivers[0].EventRatesOmitted)
}

func TestStreamingRejectsStatusOutsideBatches(t *testing.T) {
	t.Parallel()

	api := &fakeAPI{}
	tool := &StreamingTool{baseTool: newTestBase(api)}
	_, err := tool.Invoke(context.Background(), &StreamingParams{
		Instance: "test", ApplicationID: "application_1", View: "statistics", Status: "completed",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only valid with view 'batches'")
}
