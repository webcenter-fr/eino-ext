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

// logTypesAggregationFixture is a search response holding the terms aggregation
// results the tool reads.
const logTypesAggregationFixture = `{
  "took": 3,
  "timed_out": false,
  "hits": {"total": {"value": 42, "relation": "eq"}, "hits": []},
  "aggregations": {
    "datasets": {
      "doc_count_error_upper_bound": 0,
      "sum_other_doc_count": 0,
      "buckets": [
        {"key": "nginx.access", "doc_count": 40},
        {"key": "nginx.error", "doc_count": 2}
      ]
    },
    "service_types": {
      "buckets": [
        {"key": "web", "doc_count": 42}
      ]
    }
  }
}`

// nonAggregatableFixture is the OpenSearch 400 answer returned when a terms
// aggregation targets a text field without fielddata.
const nonAggregatableFixture = `{
  "status": 400,
  "error": {
    "type": "illegal_argument_exception",
    "reason": "Text fields are not optimised for operations that require per-document field data like aggregations; set fielddata=true on [message]"
  }
}`

// logTypesRoutes returns the fake server routes for a log types test.
func logTypesRoutes() map[string]fakeRoute {
	return map[string]fakeRoute{
		"/_search": {status: http.StatusOK, body: logTypesAggregationFixture},
	}
}

// newLogTypesTool builds a log types tool pointed at the fake server.
func newLogTypesTool(t *testing.T, fake *fakeOpenSearch, mutate func(*LogTypesConfig)) *LogTypesTool {
	t.Helper()

	cfg := &LogTypesConfig{
		Config:       osclient.Config{URLs: []string{fake.URL}},
		DefaultIndex: "logs-*",
	}
	if mutate != nil {
		mutate(cfg)
	}

	toolInst, err := NewLogTypesTool(context.Background(), cfg)
	require.NoError(t, err)
	return toolInst
}

func TestLogTypesToolInvoke(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logTypesRoutes())
	toolInst := newLogTypesTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &LogTypesParams{})
	require.NoError(t, err)

	var result LogTypesOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	assert.Equal(t, []string{"logs-*"}, result.Indices)
	assert.Equal(t, int64(42), result.TotalHits)
	assert.Equal(t, "event.dataset", result.DatasetField)
	assert.Equal(t, "service.type", result.ServiceTypeField)
	assert.Equal(t, []LogTypeBucket{
		{Value: "nginx.access", Count: 40},
		{Value: "nginx.error", Count: 2},
	}, result.Datasets)
	assert.Equal(t, []LogTypeBucket{{Value: "web", Count: 42}}, result.ServiceTypes)

	assert.Contains(t, strings.Join(fake.requestedPaths(), " "), "/logs-*/_search")
}

func TestLogTypesToolOverridesDefaultIndexAndBuildsQuery(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logTypesRoutes())
	toolInst := newLogTypesTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &LogTypesParams{
		Indices:     []string{"app-logs-*"},
		From:        "now-1h",
		To:          "now",
		Size:        5,
		QueryString: "log.level:error",
	})
	require.NoError(t, err)

	var result LogTypesOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, []string{"app-logs-*"}, result.Indices)
	assert.Equal(t, "now-1h", result.Window.From)
	assert.Equal(t, "now", result.Window.To)

	paths := strings.Join(fake.requestedPaths(), " ")
	assert.Contains(t, paths, "/app-logs-*/_search")

	bodies := fake.requestBodies("/_search")
	require.Len(t, bodies, 1)
	body := bodies[0]
	assert.Contains(t, body, `"now-1h"`, "the time range must be applied on the time field")
	assert.Contains(t, body, `"@timestamp"`)
	assert.Contains(t, body, "log.level:error")
	assert.Contains(t, body, `"size":5`, "the per-call size overrides the configured default")
	assert.Contains(t, body, "event.dataset")
	assert.Contains(t, body, "service.type")
}

func TestLogTypesToolDefaultSize(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logTypesRoutes())
	toolInst := newLogTypesTool(t, fake, nil)

	_, err := toolInst.Invoke(context.Background(), &LogTypesParams{})
	require.NoError(t, err)

	bodies := fake.requestBodies("/_search")
	require.Len(t, bodies, 1)
	assert.Contains(t, bodies[0], `"size":20`)
}

func TestLogTypesToolCustomFields(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logTypesRoutes())
	toolInst := newLogTypesTool(t, fake, func(cfg *LogTypesConfig) {
		cfg.DatasetField = "log.file.path"
		cfg.ServiceTypeField = "service.name"
		cfg.TimeField = "created_at"
	})

	_, err := toolInst.Invoke(context.Background(), &LogTypesParams{From: "now-1d"})
	require.NoError(t, err)

	body := fake.requestBodies("/_search")[0]
	assert.Contains(t, body, "log.file.path")
	assert.Contains(t, body, "service.name")
	assert.Contains(t, body, "created_at")
}

func TestLogTypesToolNonAggregatableField(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_search": {status: http.StatusBadRequest, body: nonAggregatableFixture},
	})
	toolInst := newLogTypesTool(t, fake, func(cfg *LogTypesConfig) {
		cfg.DatasetField = "message"
	})

	_, err := toolInst.Invoke(context.Background(), &LogTypesParams{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not aggregatable")
	assert.Contains(t, err.Error(), "opensearch_list_fields")
	assert.Contains(t, err.Error(), ".keyword")
}

func TestLogTypesToolRejectsInjection(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logTypesRoutes())
	toolInst := newLogTypesTool(t, fake, nil)

	_, err := toolInst.Invoke(context.Background(), &LogTypesParams{Indices: []string{"logs-*,/_cat/indices"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid index")

	assert.Empty(t, fake.requestedPaths())
}

func TestLogTypesToolStream(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, logTypesRoutes())
	toolInst := newLogTypesTool(t, fake, nil)

	stream, err := toolInst.InvokeAsStream(context.Background(), &LogTypesParams{})
	require.NoError(t, err)

	items, streamErr := readStream(t, stream)
	require.NoError(t, streamErr)
	require.Len(t, items, 3, "two datasets and one service type")

	var first logTypesStreamEntry
	require.NoError(t, json.Unmarshal([]byte(items[0]), &first))
	assert.Equal(t, "event.dataset", first.Field)
	assert.Equal(t, "nginx.access", first.Value)
	assert.Equal(t, int64(40), first.Count)
}

func TestLogTypesToolEmptyResult(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_search": {status: http.StatusOK, body: `{"hits": {"total": {"value": 0, "relation": "eq"}, "hits": []}, "aggregations": {}}`},
	})
	toolInst := newLogTypesTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &LogTypesParams{})
	require.NoError(t, err)
	assert.Equal(t, noResultMessage, out)
}

func TestNewLogTypesToolValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		cfg           *LogTypesConfig
		wantErrSubstr string
	}{
		{
			name:          "nil config",
			cfg:           nil,
			wantErrSubstr: "URLs",
		},
		{
			name:          "missing default index",
			cfg:           &LogTypesConfig{Config: osclient.Config{URLs: []string{"http://localhost:9200"}}},
			wantErrSubstr: "DefaultIndex",
		},
		{
			name: "invalid default index",
			cfg: &LogTypesConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-*?pretty",
			},
			wantErrSubstr: "invalid default index",
		},
		{
			name: "invalid dataset field",
			cfg: &LogTypesConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-*",
				DatasetField: "event dataset",
			},
			wantErrSubstr: "invalid field name",
		},
		{
			name: "size out of range",
			cfg: &LogTypesConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-*",
				DefaultSize:  500,
			},
			wantErrSubstr: "DefaultSize",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewLogTypesTool(context.Background(), tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrSubstr)
		})
	}
}

func TestNewLogTypesToolAppliesDefaults(t *testing.T) {
	t.Parallel()

	toolInst, err := NewLogTypesTool(context.Background(), &LogTypesConfig{
		Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
		DefaultIndex: "app-logs-*",
	})
	require.NoError(t, err)
	assert.Equal(t, "event.dataset", toolInst.config.DatasetField)
	assert.Equal(t, "service.type", toolInst.config.ServiceTypeField)
	assert.Equal(t, "@timestamp", toolInst.config.TimeField)
	assert.Equal(t, defaultLogTypesSize, toolInst.config.DefaultSize)
}
