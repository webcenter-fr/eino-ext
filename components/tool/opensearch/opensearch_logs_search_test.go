package opensearch

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

// logsSearchHitsFixture is a PIT search response holding three noisy log lines:
// two near-identical errors (only the IP changes) and one debug line.
const logsSearchHitsFixture = `{
  "pit_id": "fake-pit",
  "hits": {
    "total": {"value": 3, "relation": "eq"},
    "hits": [
      {
        "_id": "1",
        "_index": "logs-2024.05.01",
        "_source": {
          "@timestamp": "2024-05-01T10:00:00Z",
          "message": "connection refused to 10.0.0.12:5432 after 12 retries",
          "log": {"level": "error"},
          "event": {"dataset": "nginx.error"},
          "service": {"name": "api", "type": "web"}
        }
      },
      {
        "_id": "2",
        "_index": "logs-2024.05.01",
        "_source": {
          "@timestamp": "2024-05-01T10:05:00Z",
          "message": "connection refused to 10.0.0.13:5432 after 12 retries",
          "log": {"level": "error"},
          "event": {"dataset": "nginx.error"},
          "service": {"name": "api", "type": "web"}
        }
      },
      {
        "_id": "3",
        "_index": "logs-2024.05.01",
        "_source": {
          "@timestamp": "2024-05-01T10:06:00Z",
          "message": "started worker 4242",
          "log": {"level": "debug"},
          "event": {"dataset": "api.runtime"},
          "service": {"name": "api", "type": "web"}
        }
      }
    ]
  }
}`

// logsSearchRoutes returns the fake server routes of a log search test, including
// the PIT endpoints used for pagination.
func logsSearchRoutes() map[string]fakeRoute {
	return map[string]fakeRoute{
		"/_search/point_in_time": {status: http.StatusOK, body: `{"pit_id": "fake-pit"}`},
		"/_search":               {status: http.StatusOK, body: logsSearchHitsFixture},
	}
}

// newLogsSearchTool builds a log search tool pointed at the fake server.
func newLogsSearchTool(t *testing.T, fake *fakeOpenSearch, mutate func(*LogsSearchConfig)) *LogsSearchTool {
	t.Helper()

	cfg := &LogsSearchConfig{
		SearchConfig: SearchConfig{
			Config:       osclient.Config{URLs: []string{fake.URL}},
			DefaultIndex: "logs-*",
		},
	}
	if mutate != nil {
		mutate(cfg)
	}

	toolInst, err := NewLogsSearchTool(context.Background(), cfg)
	require.NoError(t, err)
	return toolInst
}

func TestLogsSearchToolInvoke(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &SearchParams{From: "now-1h", MaxResults: 10})
	require.NoError(t, err)

	var result LogsSearchOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	assert.Equal(t, 3, result.TotalRaw)
	assert.Equal(t, 2, result.TotalGroups, "the two near-identical errors are collapsed")

	require.Len(t, result.Groups, 2)

	strong := result.Groups[0]
	assert.Equal(t, signalStrong, strong.Signal, "strong signals come first")
	assert.Equal(t, 2, strong.Count)
	assert.Equal(t, "error", strong.Level)
	assert.Equal(t, "nginx.error", strong.Dataset)
	assert.Equal(t, "web", strong.ServiceType)
	assert.Equal(t, "connection refused to <IP>:<N> after <N> retries", strong.Key)
	assert.Equal(t, "2024-05-01T10:00:00Z", strong.FirstSeen)
	assert.Equal(t, "2024-05-01T10:05:00Z", strong.LastSeen)
	assert.Len(t, strong.Samples, 2)
	assert.Contains(t, strong.Samples[0], "10.0.0.12")

	weak := result.Groups[1]
	assert.Equal(t, signalWeak, weak.Signal)
	assert.Equal(t, 1, weak.Count)

	assert.Contains(t, strings.Join(fake.requestedPaths(), " "), "/logs-*/_search/point_in_time")
}

func TestLogsSearchToolOverridesDefaultIndexAndCapsResults(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, func(cfg *LogsSearchConfig) { cfg.MaxRawResults = 2 })

	_, err := toolInst.Invoke(context.Background(), &SearchParams{Indices: []string{"app-logs-*"}, MaxResults: 1000})
	require.NoError(t, err)

	paths := strings.Join(fake.requestedPaths(), " ")
	assert.Contains(t, paths, "/app-logs-*/_search/point_in_time")

	bodies := fake.requestBodies("/_search")
	require.NotEmpty(t, bodies)
	assert.Contains(t, bodies[0], `"size":2`, "maxRawResults caps the fetched results")
}

func TestLogsSearchToolDedupDisabled(t *testing.T) {
	t.Parallel()

	disabled := false
	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, func(cfg *LogsSearchConfig) { cfg.Dedup = &disabled })

	out, err := toolInst.Invoke(context.Background(), &SearchParams{})
	require.NoError(t, err)

	var result LogsSearchOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, 3, result.TotalGroups, "every hit is its own group when de-duplication is disabled")
}

func TestLogsSearchToolNormalizationDisabled(t *testing.T) {
	t.Parallel()

	disabled := false
	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, func(cfg *LogsSearchConfig) { cfg.Normalize = &disabled })

	out, err := toolInst.Invoke(context.Background(), &SearchParams{})
	require.NoError(t, err)

	var result LogsSearchOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, 3, result.TotalGroups, "un-normalized messages of the same template are not collapsed")
	assert.Contains(t, result.Groups[0].Key, "10.0.0.12")
}

func TestLogsSearchToolMaxSamples(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, func(cfg *LogsSearchConfig) { cfg.MaxSamplesPerGroup = 1 })

	out, err := toolInst.Invoke(context.Background(), &SearchParams{})
	require.NoError(t, err)

	var result LogsSearchOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.NotEmpty(t, result.Groups)
	assert.Len(t, result.Groups[0].Samples, 1)
}

func TestLogsSearchToolRejectsInjection(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, nil)

	_, err := toolInst.Invoke(context.Background(), &SearchParams{Indices: []string{"logs-* /_delete_by_query"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid index")
	assert.Empty(t, fake.requestedPaths())
}

func TestLogsSearchToolStream(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logsSearchRoutes())
	toolInst := newLogsSearchTool(t, fake, nil)

	stream, err := toolInst.InvokeAsStream(context.Background(), &SearchParams{})
	require.NoError(t, err)

	items, streamErr := readStream(t, stream)
	require.NoError(t, streamErr)
	require.Len(t, items, 2)

	var group LogGroup
	require.NoError(t, json.Unmarshal([]byte(items[0]), &group))
	assert.Equal(t, signalStrong, group.Signal)
	assert.Equal(t, 2, group.Count)
}

func TestLogsSearchToolEmptyResult(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_search/point_in_time": {status: http.StatusOK, body: `{"pit_id": "fake-pit"}`},
		"/_search":               {status: http.StatusOK, body: `{"hits": {"total": {"value": 0}, "hits": []}}`},
	})
	toolInst := newLogsSearchTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &SearchParams{})
	require.NoError(t, err)
	assert.Equal(t, noResultMessage, out)
}

func TestNewLogsSearchToolValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		cfg           *LogsSearchConfig
		wantErrSubstr string
	}{
		{
			name:          "nil config",
			cfg:           nil,
			wantErrSubstr: "URLs",
		},
		{
			name:          "missing default index",
			cfg:           &LogsSearchConfig{SearchConfig: SearchConfig{Config: osclient.Config{URLs: []string{"http://localhost:9200"}}}},
			wantErrSubstr: "DefaultIndex",
		},
		{
			name: "invalid default index",
			cfg: &LogsSearchConfig{SearchConfig: SearchConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-* /_search",
			}},
			wantErrSubstr: "invalid default index",
		},
		{
			name: "invalid message field",
			cfg: &LogsSearchConfig{
				SearchConfig: SearchConfig{
					Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
					DefaultIndex: "logs-*",
				},
				MessageField: "message; DROP",
			},
			wantErrSubstr: "invalid message field",
		},
		{
			name: "invalid signal field",
			cfg: &LogsSearchConfig{
				SearchConfig: SearchConfig{
					Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
					DefaultIndex: "logs-*",
				},
				SignalFields: []string{"log level"},
			},
			wantErrSubstr: "invalid signal field",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewLogsSearchTool(context.Background(), tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrSubstr)
		})
	}
}

func TestNewLogsSearchToolAppliesDefaults(t *testing.T) {
	t.Parallel()

	toolInst, err := NewLogsSearchTool(context.Background(), &LogsSearchConfig{
		SearchConfig: SearchConfig{
			Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
			DefaultIndex: "app-logs-*",
		},
	})
	require.NoError(t, err)

	assert.Equal(t, defaultMaxRawResults, toolInst.config.MaxRawResults)
	assert.Equal(t, defaultMaxSamplesPerGroup, toolInst.config.MaxSamplesPerGroup)
	assert.Equal(t, defaultLogsMessageField, toolInst.config.MessageField)
	assert.Equal(t, defaultLogsSignalFields, toolInst.config.SignalFields)
	assert.True(t, toolInst.config.dedupEnabled())
	assert.True(t, toolInst.config.normalizeEnabled())
	assert.Equal(t, "@timestamp", toolInst.config.TimeField, "the embedded SearchConfig defaults are applied")
}

func TestNormalizeMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		msg  string
		want string
	}{
		{
			name: "RFC3339 timestamp",
			msg:  "2024-05-01T10:00:00Z failed to connect",
			want: "<TS> failed to connect",
		},
		{
			name: "timestamp with offset and millis",
			msg:  "at 2024-05-01T10:00:00.123+02:00 failed",
			want: "at <TS> failed",
		},
		{
			name: "epoch seconds",
			msg:  "ts=1714557600 processed",
			want: "ts=<TS> processed",
		},
		{
			name: "epoch millis",
			msg:  "ts=1714557600123 processed",
			want: "ts=<TS> processed",
		},
		{
			name: "uuid",
			msg:  "request 550e8400-e29b-41d4-a716-446655440000 failed",
			want: "request <UUID> failed",
		},
		{
			name: "long hex id",
			msg:  "span deadbeefdeadbeefcafe closed",
			want: "span <HEX> closed",
		},
		{
			name: "ipv4",
			msg:  "connection refused to 10.0.0.12:5432",
			want: "connection refused to <IP>:<N>",
		},
		{
			name: "numbers",
			msg:  "worker 42 handled 12 requests in 3.5s",
			want: "worker <N> handled <N> requests in <N>s",
		},
		{
			name: "whitespace is normalized",
			msg:  "  too   many\tspaces  ",
			want: "too many spaces",
		},
		{
			name: "empty message",
			msg:  "",
			want: "",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, NormalizeMessage(tt.msg))
		})
	}
}

func TestNormalizeMessageIsStable(t *testing.T) {
	t.Parallel()

	first := "2024-05-01T10:00:00Z connection refused to 10.0.0.12:5432 after 12 retries"
	second := "2024-05-01T10:05:00Z connection refused to 10.0.0.13:5432 after 12 retries"

	assert.Equal(t, NormalizeMessage(first), NormalizeMessage(second))
}

func TestClassifySignal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		level      string
		message    string
		statusCode int64
		want       string
	}{
		{name: "error level", level: "error", want: signalStrong},
		{name: "uppercase fatal level", level: "FATAL", want: signalStrong},
		{name: "critical level", level: "critical", want: signalStrong},
		{name: "server error status", level: "info", statusCode: 503, want: signalStrong},
		{name: "exception in message", level: "info", message: "java.lang.IllegalStateException: boom", want: signalStrong},
		{name: "oom keyword", level: "info", message: "process was OOM killed", want: signalStrong},
		{name: "debug level", level: "debug", want: signalWeak},
		{name: "trace level", level: "trace", want: signalWeak},
		{name: "info level", level: "info", want: signalInfo},
		{name: "empty everything", level: "", want: signalInfo},
		{name: "client error status stays info", level: "info", statusCode: 404, want: signalInfo},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, ClassifySignal(tt.level, tt.message, tt.statusCode))
		})
	}
}

func TestDedupLogs(t *testing.T) {
	t.Parallel()

	hits := []map[string]any{
		{
			"@timestamp": "2024-05-01T10:00:00Z",
			"message":    "connection refused to 10.0.0.12:5432",
			"log":        map[string]any{"level": "error"},
			"event":      map[string]any{"dataset": "nginx.error"},
			"service":    map[string]any{"name": "api", "type": "web"},
		},
		{
			"@timestamp": "2024-05-01T10:05:00Z",
			"message":    "connection refused to 10.0.0.13:5432",
			"log":        map[string]any{"level": "error"},
			"event":      map[string]any{"dataset": "nginx.error"},
			"service":    map[string]any{"name": "api", "type": "web"},
		},
	}

	groups := DedupLogs(hits, "message", []string{"log.level", "level", "event.severity"}, "@timestamp", 1)
	require.Len(t, groups, 1)
	assert.Equal(t, 2, groups[0].Count)
	assert.Equal(t, signalStrong, groups[0].Signal)
	assert.Equal(t, "error", groups[0].Level)
	assert.Equal(t, "nginx.error", groups[0].Dataset)
	assert.Equal(t, "2024-05-01T10:00:00Z", groups[0].FirstSeen)
	assert.Equal(t, "2024-05-01T10:05:00Z", groups[0].LastSeen)
	assert.Len(t, groups[0].Samples, 1, "maxSamples caps the kept raw messages")
}

func TestDedupLogsDistinguishesLevelsAndDatasets(t *testing.T) {
	t.Parallel()

	hits := []map[string]any{
		{"message": "same message", "log": map[string]any{"level": "error"}, "event": map[string]any{"dataset": "a"}},
		{"message": "same message", "log": map[string]any{"level": "info"}, "event": map[string]any{"dataset": "a"}},
		{"message": "same message", "log": map[string]any{"level": "error"}, "event": map[string]any{"dataset": "b"}},
	}

	groups := DedupLogs(hits, "message", []string{"log.level"}, "@timestamp", 3)
	assert.Len(t, groups, 3, "the level and the dataset are part of the group key")
}

func TestDedupLogsFallsBackToEventOriginal(t *testing.T) {
	t.Parallel()

	hits := []map[string]any{
		{"event": map[string]any{"original": "raw line 1"}},
		{"event": map[string]any{"original": "raw line 2"}},
	}

	groups := DedupLogs(hits, "message", []string{"log.level"}, "@timestamp", 5)
	require.Len(t, groups, 1)
	assert.Equal(t, 2, groups[0].Count)
	assert.Equal(t, "raw line <N>", groups[0].Key)
	assert.Len(t, groups[0].Samples, 2)
}

func TestLookupField(t *testing.T) {
	t.Parallel()

	hit := map[string]any{
		"log.level": "error",
		"log":       map[string]any{"level": "warn"},
		"nested":    map[string]any{"deep": map[string]any{"value": 42}},
	}

	assert.Equal(t, "error", lookupField(hit, "log.level"), "the literal key wins over the nested path")
	assert.Nil(t, lookupField(hit, "log.level.nested"), "a non-map intermediate segment stops the walk")
	assert.Equal(t, 42, lookupField(hit, "nested.deep.value"))
	assert.Nil(t, lookupField(hit, "missing.path"))
	assert.Nil(t, lookupField(hit, ""))
	assert.Equal(t, "error", fieldString(hit, "log.level"))
	assert.Equal(t, "", fieldString(hit, "missing"))
}
