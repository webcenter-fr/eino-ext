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

// logsMappingFixture is an ECS-like mapping served by the fake OpenSearch
// server: an analysed text field with a keyword multi field, a non-indexed field
// (event.original) and a disabled object (debug).
const logsMappingFixture = `{
  "logs-2024.01": {
    "mappings": {
      "properties": {
        "@timestamp": {"type": "date"},
        "message": {"type": "text", "fields": {"keyword": {"type": "keyword"}}},
        "event": {
          "properties": {
            "dataset": {"type": "keyword"},
            "original": {"type": "text", "index": false},
            "severity": {"type": "long"}
          }
        },
        "log": {"properties": {"level": {"type": "keyword"}}},
        "service": {"properties": {"name": {"type": "keyword"}, "type": {"type": "keyword"}}},
        "http": {"properties": {"response": {"properties": {"status_code": {"type": "long"}}}}},
        "debug": {"type": "object", "enabled": false, "properties": {"dump": {"type": "text"}}}
      }
    }
  }
}`

// logsFieldCapsFixture is the field capabilities answer matching
// logsMappingFixture.
const logsFieldCapsFixture = `{
  "fields": {
    "@timestamp": {"date": {"type": "date", "searchable": true, "aggregatable": true}},
    "message": {"text": {"type": "text", "searchable": true, "aggregatable": false}},
    "message.keyword": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "event.dataset": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "event.severity": {"long": {"type": "long", "searchable": true, "aggregatable": true}},
    "log.level": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "service.name": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "service.type": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "http.response.status_code": {"long": {"type": "long", "searchable": true, "aggregatable": true}},
    "_id": {"_id": {"type": "_id", "searchable": true, "aggregatable": false, "metadata_field": true}}
  }
}`

// discoveryRoutes returns the fake server routes for a field discovery test.
func discoveryRoutes() map[string]fakeRoute {
	return map[string]fakeRoute{
		"/_mapping":    {status: http.StatusOK, body: logsMappingFixture},
		"/_field_caps": {status: http.StatusOK, body: logsFieldCapsFixture},
	}
}

// newDiscoveryTool builds a field discovery tool pointed at the fake server.
func newDiscoveryTool(t *testing.T, fake *fakeOpenSearch, mutate func(*FieldDiscoveryConfig)) *FieldDiscoveryTool {
	t.Helper()

	cfg := &FieldDiscoveryConfig{
		Config:       osclient.Config{URLs: []string{fake.URL}},
		DefaultIndex: "logs-*",
	}
	if mutate != nil {
		mutate(cfg)
	}

	toolInst, err := NewFieldDiscoveryTool(context.Background(), cfg)
	require.NoError(t, err)
	return toolInst
}

func TestFieldDiscoveryToolInvoke(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{})
	require.NoError(t, err)

	var result FieldDiscoveryOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	assert.Equal(t, []string{"logs-*"}, result.Indices, "the configured DefaultIndex is used when no index is given")
	assert.False(t, result.Truncated)

	byName := map[string]osclient.FieldInfo{}
	for _, field := range result.Fields {
		byName[field.Name] = field
	}

	original, ok := byName["event.original"]
	require.True(t, ok)
	assert.False(t, original.Filterable, "event.original must not be filterable")

	dataset, ok := byName["event.dataset"]
	require.True(t, ok)
	assert.True(t, dataset.Filterable)
	assert.True(t, dataset.Aggregatable)

	message, ok := byName["message"]
	require.True(t, ok)
	require.Len(t, message.MultiFields, 1)
	assert.Equal(t, "message.keyword", message.MultiFields[0].Name)
	assert.True(t, message.MultiFields[0].Aggregatable)

	assert.Contains(t, strings.Join(fake.requestedPaths(), " "), "/logs-*/_mapping")
}

func TestFieldDiscoveryToolOverridesDefaultIndex(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{Indices: []string{"app-logs-*"}})
	require.NoError(t, err)

	var result FieldDiscoveryOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, []string{"app-logs-*"}, result.Indices)
	assert.Contains(t, strings.Join(fake.requestedPaths(), " "), "/app-logs-*/_mapping")
}

func TestFieldDiscoveryToolFilters(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{Prefix: "event."})
	require.NoError(t, err)

	var result FieldDiscoveryOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.NotEmpty(t, result.Fields)
	for _, field := range result.Fields {
		assert.True(t, strings.HasPrefix(field.Name, "event."), "field %s does not match the prefix", field.Name)
	}

	out, err = toolInst.Invoke(context.Background(), &FieldDiscoveryParams{FilterableOnly: true})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.NotEmpty(t, result.Fields)
	for _, field := range result.Fields {
		assert.True(t, field.Filterable, "field %s is not filterable", field.Name)
	}
	_, hasOriginal := indexOfField(result.Fields, "event.original")
	assert.False(t, hasOriginal)
}

func TestFieldDiscoveryToolTruncates(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, func(cfg *FieldDiscoveryConfig) { cfg.MaxFields = 2 })

	out, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{})
	require.NoError(t, err)

	var result FieldDiscoveryOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Len(t, result.Fields, 2)
	assert.True(t, result.Truncated)
}

func TestFieldDiscoveryToolFilterableOnlyTruncatesAfterFilter(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	// MaxFields is smaller than the schema, so a filter applied after the
	// truncation would return a list holding non-filterable fields.
	toolInst := newDiscoveryTool(t, fake, func(cfg *FieldDiscoveryConfig) { cfg.MaxFields = 2 })

	out, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{FilterableOnly: true})
	require.NoError(t, err)

	var result FieldDiscoveryOutput
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.Len(t, result.Fields, 2)
	assert.True(t, result.Truncated)
	for _, field := range result.Fields {
		assert.True(t, field.Filterable, "field %s is not filterable", field.Name)
	}
	// The alphabetical head of the unfiltered schema holds non-filterable
	// fields (debug.dump); they must not be returned by a filterableOnly call.
	_, hasDisabled := indexOfField(result.Fields, "debug.dump")
	assert.False(t, hasDisabled)
	_, hasOriginal := indexOfField(result.Fields, "event.original")
	assert.False(t, hasOriginal)
}

func TestFieldDiscoveryToolDoesNotMutateParams(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	params := &FieldDiscoveryParams{Prefix: "event."}
	_, err := toolInst.Invoke(context.Background(), params)
	require.NoError(t, err)
	assert.Empty(t, params.Fields, "the prefix must not be appended to the caller's Fields slice")

	// A second invocation with the same value must behave identically.
	first, err := toolInst.Invoke(context.Background(), params)
	require.NoError(t, err)
	second, err := toolInst.Invoke(context.Background(), params)
	require.NoError(t, err)
	assert.Equal(t, first, second)
}

func TestFieldDiscoveryToolRejectsInjection(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	tests := []struct {
		name   string
		params *FieldDiscoveryParams
	}{
		{name: "index with a space", params: &FieldDiscoveryParams{Indices: []string{"bad index"}}},
		{name: "index with a query injection", params: &FieldDiscoveryParams{Indices: []string{"logs-*/_delete_by_query"}}},
		{name: "field injection", params: &FieldDiscoveryParams{Fields: []string{"field;DROP"}}},
		{name: "field with a space", params: &FieldDiscoveryParams{Fields: []string{"bad field"}}},
		{name: "empty index", params: &FieldDiscoveryParams{Indices: []string{""}}},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := toolInst.Invoke(context.Background(), tt.params)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid")
		})
	}

	assert.Empty(t, fake.requestedPaths(), "an invalid parameter must not reach OpenSearch")
}

func TestFieldDiscoveryToolStaysOnReadEndpoints(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	_, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{})
	require.NoError(t, err)

	for _, path := range fake.requestedPaths() {
		assert.True(t,
			strings.HasSuffix(path, "/_mapping") || strings.HasSuffix(path, "/_field_caps"),
			"unexpected write endpoint %s", path)
	}
}

func TestFieldDiscoveryToolEmptyIndex(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_mapping":    {status: http.StatusOK, body: `{}`},
		"/_field_caps": {status: http.StatusOK, body: `{"fields": {}}`},
	})
	toolInst := newDiscoveryTool(t, fake, nil)

	out, err := toolInst.Invoke(context.Background(), &FieldDiscoveryParams{})
	require.NoError(t, err)
	assert.Equal(t, noResultMessage, out)
}

func TestFieldDiscoveryToolStream(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, discoveryRoutes())
	toolInst := newDiscoveryTool(t, fake, nil)

	stream, err := toolInst.InvokeAsStream(context.Background(), &FieldDiscoveryParams{Prefix: "event."})
	require.NoError(t, err)

	items, streamErr := readStream(t, stream)
	require.NoError(t, streamErr)
	require.NotEmpty(t, items)
	for _, item := range items {
		var field osclient.FieldInfo
		require.NoError(t, json.Unmarshal([]byte(item), &field))
		assert.True(t, strings.HasPrefix(field.Name, "event."))
	}
}

func TestFieldDiscoveryToolStreamPropagatesErrors(t *testing.T) {
	t.Parallel()

	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_mapping":    {status: http.StatusForbidden, body: `{"error": "forbidden"}`},
		"/_field_caps": {status: http.StatusOK, body: logsFieldCapsFixture},
	})
	toolInst := newDiscoveryTool(t, fake, nil)

	stream, err := toolInst.InvokeAsStream(context.Background(), &FieldDiscoveryParams{})
	require.NoError(t, err)

	_, streamErr := readStream(t, stream)
	require.Error(t, streamErr)
}

func TestNewFieldDiscoveryToolValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		cfg           *FieldDiscoveryConfig
		wantErrSubstr string
	}{
		{
			name:          "nil config",
			cfg:           nil,
			wantErrSubstr: "URLs",
		},
		{
			name:          "missing default index",
			cfg:           &FieldDiscoveryConfig{Config: osclient.Config{URLs: []string{"http://localhost:9200"}}},
			wantErrSubstr: "DefaultIndex",
		},
		{
			name: "invalid default index",
			cfg: &FieldDiscoveryConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-* /_delete_by_query",
			},
			wantErrSubstr: "invalid default index",
		},
		{
			name: "max fields out of range",
			cfg: &FieldDiscoveryConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: "logs-*",
				MaxFields:    9000,
			},
			wantErrSubstr: "MaxFields",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewFieldDiscoveryTool(context.Background(), tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrSubstr)
		})
	}
}

func TestNewFieldDiscoveryToolAcceptsWildcardDefaultIndex(t *testing.T) {
	t.Parallel()

	for _, index := range []string{"logs-*", "app-logs-*", "*", "_all", "logs-2024.01.01"} {
		index := index
		t.Run(index, func(t *testing.T) {
			t.Parallel()
			toolInst, err := NewFieldDiscoveryTool(context.Background(), &FieldDiscoveryConfig{
				Config:       osclient.Config{URLs: []string{"http://localhost:9200"}},
				DefaultIndex: index,
			})
			require.NoError(t, err)
			assert.NotNil(t, toolInst)
			assert.Equal(t, defaultMaxFields, toolInst.config.MaxFields)
		})
	}
}

// indexOfField returns the position of a field in a discovered list.
func indexOfField(fields []osclient.FieldInfo, name string) (int, bool) {
	for i, field := range fields {
		if field.Name == name {
			return i, true
		}
	}
	return 0, false
}
