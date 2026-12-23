package osclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/disaster37/opensearch/v4/querydsl"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testMapping is an ECS-like mapping fixture exercising the discovery rules:
// an analysed text field with a keyword multi field, a non-indexed field
// (event.original), a disabled object (hidden), nested objects and several
// field types.
const testMapping = `{
  "logs-2024.01": {
    "mappings": {
      "properties": {
        "@timestamp": {"type": "date"},
        "message": {"type": "text", "fields": {"keyword": {"type": "keyword", "ignore_above": 256}}},
        "event": {
          "properties": {
            "dataset": {"type": "keyword"},
            "original": {"type": "text", "index": false},
            "severity": {"type": "long"}
          }
        },
        "http": {
          "properties": {
            "response": {
              "properties": {
                "status_code": {"type": "long"}
              }
            }
          }
        },
        "hidden": {
          "type": "object",
          "enabled": false,
          "properties": {
            "inner": {"type": "text"}
          }
        }
      }
    }
  }
}`

// testFieldCaps is the field capabilities fixture matching testMapping. It
// deliberately omits event.original (multi field excepted): a field that is not
// searchable anywhere does not appear in _field_caps.
const testFieldCaps = `{
  "fields": {
    "@timestamp": {"date": {"type": "date", "searchable": true, "aggregatable": true}},
    "message": {"text": {"type": "text", "searchable": true, "aggregatable": false}},
    "message.keyword": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "event.dataset": {"keyword": {"type": "keyword", "searchable": true, "aggregatable": true}},
    "event.severity": {"long": {"type": "long", "searchable": true, "aggregatable": true}},
    "http.response.status_code": {"long": {"type": "long", "searchable": true, "aggregatable": true}},
    "_id": {"_id": {"type": "_id", "searchable": true, "aggregatable": false, "metadata_field": true}}
  }
}`

// newFieldsTestServer returns an httptest server answering the mapping and
// field caps endpoints with the given payloads and status codes.
func newFieldsTestServer(t *testing.T, mappingStatus, capsStatus int, mapping, caps string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case hasSuffix(r.URL.Path, "/_mapping"):
			writeJSON(w, mappingStatus, mapping)
		case hasSuffix(r.URL.Path, "/_field_caps"):
			writeJSON(w, capsStatus, caps)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func hasSuffix(value, suffix string) bool {
	return len(value) >= len(suffix) && value[len(value)-len(suffix):] == suffix
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// fieldByName returns the discovered field with the given name.
func fieldByName(fields []FieldInfo, name string) (FieldInfo, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f, true
		}
	}
	return FieldInfo{}, false
}

func TestWalkMapping(t *testing.T) {
	t.Parallel()

	mappings := map[string]any{
		"mappings": map[string]any{
			"properties": map[string]any{
				"@timestamp": map[string]any{"type": "date"},
				"event": map[string]any{
					"properties": map[string]any{
						"dataset": map[string]any{"type": "keyword"},
					},
				},
			},
		},
	}

	flat := WalkMapping(mappings)
	assert.Len(t, flat, 3, "object containers are flattened, multi fields are not")
	assert.Equal(t, "date", flat["@timestamp"]["type"])
	assert.Equal(t, "keyword", flat["event.dataset"]["type"])
	assert.Contains(t, flat, "event", "object containers are kept in the raw flattening")

	// A bare mappings node ({"properties": ...}) is accepted too.
	flat = WalkMapping(map[string]any{"properties": map[string]any{"a": map[string]any{"type": "keyword"}}})
	assert.Contains(t, flat, "a")

	assert.Empty(t, WalkMapping(nil))
}

func TestIsIndexedFromMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		node              map[string]any
		ancestorsDisabled bool
		want              bool
	}{
		{name: "text type is indexed by default", node: map[string]any{"type": "text"}, want: true},
		{name: "keyword type is indexed by default", node: map[string]any{"type": "keyword"}, want: true},
		{name: "index false disables indexing", node: map[string]any{"type": "text", "index": false}, want: false},
		{name: "index true keeps indexing", node: map[string]any{"type": "text", "index": true}, want: true},
		{name: "index false as a string disables indexing", node: map[string]any{"type": "text", "index": "false"}, want: false},
		{name: "enabled false disables the node", node: map[string]any{"type": "object", "enabled": false}, want: false},
		{name: "ancestor disabled disables the field", node: map[string]any{"type": "text"}, ancestorsDisabled: true, want: false},
		{name: "no property defaults to indexed", node: map[string]any{}, want: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, IsIndexedFromMapping(tt.node, tt.ancestorsDisabled))
		})
	}
}

func TestDiscoverFields(t *testing.T) {
	t.Parallel()

	server := newFieldsTestServer(t, http.StatusOK, http.StatusOK, testMapping, testFieldCaps)
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	fields, err := DiscoverFields(context.Background(), client, []string{"logs-*"}, nil, 0)
	require.NoError(t, err)
	require.NotEmpty(t, fields)

	// Sorted by name.
	names := make([]string, 0, len(fields))
	for _, f := range fields {
		names = append(names, f.Name)
	}
	assert.IsIncreasing(t, names)

	timestamp, ok := fieldByName(fields, "@timestamp")
	require.True(t, ok)
	assert.Equal(t, "date", timestamp.Type)
	assert.True(t, timestamp.Indexed)
	assert.True(t, timestamp.Filterable)
	assert.True(t, timestamp.Aggregatable)
	assert.True(t, timestamp.Enabled)
	assert.Equal(t, []string{"logs-2024.01"}, timestamp.Indices)

	message, ok := fieldByName(fields, "message")
	require.True(t, ok)
	assert.True(t, message.Indexed)
	assert.True(t, message.Filterable)
	assert.False(t, message.Aggregatable, "analysed text fields are not aggregatable")
	require.Len(t, message.MultiFields, 1, "the keyword multi field must be exposed")
	assert.Equal(t, "message.keyword", message.MultiFields[0].Name)
	assert.True(t, message.MultiFields[0].Aggregatable)
	assert.True(t, message.MultiFields[0].Filterable)

	_, ok = fieldByName(fields, "message.keyword")
	assert.False(t, ok, "multi fields must not be duplicated at the top level")

	original, ok := fieldByName(fields, "event.original")
	require.True(t, ok, "a non-indexed field known to the mapping must still be listed")
	assert.Equal(t, "text", original.Type)
	assert.False(t, original.Indexed)
	assert.False(t, original.Filterable)
	assert.False(t, original.Aggregatable)

	dataset, ok := fieldByName(fields, "event.dataset")
	require.True(t, ok)
	assert.True(t, dataset.Filterable)
	assert.True(t, dataset.Aggregatable)

	statusCode, ok := fieldByName(fields, "http.response.status_code")
	require.True(t, ok)
	assert.True(t, statusCode.Filterable)

	hidden, ok := fieldByName(fields, "hidden.inner")
	require.True(t, ok)
	assert.False(t, hidden.Enabled, "a field under an enabled:false object is disabled")
	assert.False(t, hidden.Filterable)
	assert.False(t, hidden.Indexed)

	meta, ok := fieldByName(fields, "_id")
	require.True(t, ok)
	assert.True(t, meta.MetadataField)
	assert.True(t, meta.Indexed)
	assert.False(t, meta.Filterable, "metadata fields are never filterable")
}

func TestDiscoverFieldsFieldPatterns(t *testing.T) {
	t.Parallel()

	server := newFieldsTestServer(t, http.StatusOK, http.StatusOK, testMapping, testFieldCaps)
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	fields, err := DiscoverFields(context.Background(), client, []string{"logs-*"}, []string{"event.*"}, 0)
	require.NoError(t, err)
	require.NotEmpty(t, fields)
	for _, f := range fields {
		assert.Contains(t, f.Name, "event.", "only event.* fields are expected")
	}

	fields, err = DiscoverFields(context.Background(), client, []string{"logs-*"}, []string{"message"}, 0)
	require.NoError(t, err)
	require.Len(t, fields, 1)
	assert.Equal(t, "message", fields[0].Name)
}

func TestDiscoverFieldsMaxFields(t *testing.T) {
	t.Parallel()

	server := newFieldsTestServer(t, http.StatusOK, http.StatusOK, testMapping, testFieldCaps)
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	all, err := DiscoverFields(context.Background(), client, []string{"logs-*"}, nil, 0)
	require.NoError(t, err)
	require.Greater(t, len(all), 2)

	capped, err := DiscoverFields(context.Background(), client, []string{"logs-*"}, nil, 2)
	require.NoError(t, err)
	assert.Len(t, capped, 2)
	assert.Equal(t, all[:2], capped)
}

func TestDiscoverFieldsMissingFieldCaps(t *testing.T) {
	t.Parallel()

	// A 404 on _field_caps is mapped by the client to an empty response: the
	// mapping-only fields are returned, none of them searchable.
	server := newFieldsTestServer(t, http.StatusOK, http.StatusNotFound, testMapping, "")
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	fields, err := DiscoverFields(context.Background(), client, []string{"logs-*"}, nil, 0)
	require.NoError(t, err)
	require.NotEmpty(t, fields)
	for _, f := range fields {
		assert.False(t, f.Indexed, "field %s must not be indexed without field caps", f.Name)
		assert.False(t, f.Filterable)
	}
}

func TestDiscoverFieldsEmptyMapping(t *testing.T) {
	t.Parallel()

	server := newFieldsTestServer(t, http.StatusOK, http.StatusOK, `{"logs-2024.01": {"mappings": {}}}`, `{"fields": {}}`)
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	fields, err := DiscoverFields(context.Background(), client, []string{"logs-*"}, nil, 0)
	require.NoError(t, err)
	assert.Empty(t, fields)
}

func TestDiscoverFieldsMappingError(t *testing.T) {
	t.Parallel()

	server := newFieldsTestServer(t, http.StatusNotFound, http.StatusOK, "", testFieldCaps)
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	_, err = DiscoverFields(context.Background(), client, []string{"missing"}, nil, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get mappings")
}

func TestDiscoverFieldsFieldCapsError(t *testing.T) {
	t.Parallel()

	server := newFieldsTestServer(t, http.StatusOK, http.StatusForbidden, testMapping, "")
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	_, err = DiscoverFields(context.Background(), client, []string{"logs-*"}, nil, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get field capabilities")
}

func TestDiscoverFieldsRequiresClient(t *testing.T) {
	t.Parallel()

	_, err := DiscoverFields(context.Background(), nil, []string{"logs-*"}, nil, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "client is required")
}

func TestMergeFieldCaps(t *testing.T) {
	t.Parallel()

	merged := mergeFieldCaps(querydsl.FieldCapsType{
		"keyword": {
			Type:         "keyword",
			Searchable:   true,
			Aggregatable: true,
			Indices:      []string{"b"},
		},
		"text": {
			Type:                 "text",
			Searchable:           false,
			NonSearchableIndices: []string{"a"},
		},
	})

	assert.Equal(t, "keyword", merged.typ)
	assert.True(t, merged.searchable)
	assert.True(t, merged.aggregatable)
	assert.False(t, merged.metadata)
	assert.Equal(t, []string{"b"}, merged.indices)
	assert.Equal(t, []string{"a"}, merged.nonSearchable)
}

func TestGetFieldCapsEmptyFieldsDefaultsToWildcard(t *testing.T) {
	t.Parallel()

	var gotFields string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasSuffix(r.URL.Path, "/_field_caps") {
			gotFields = r.URL.Query().Get("fields")
			writeJSON(w, http.StatusOK, `{"fields": {}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client, err := New(context.Background(), Config{URLs: []string{server.URL}}, 0)
	require.NoError(t, err)

	// Empty fields slice must default to ["*"] so the server does not reject
	// the request with "specified fields can't be null or empty".
	_, err = GetFieldCaps(context.Background(), client, []string{"logs-*"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "*", gotFields, "empty fields must send fields=* to _field_caps")

	// An explicit fields list must be passed through unchanged.
	_, err = GetFieldCaps(context.Background(), client, []string{"logs-*"}, []string{"@timestamp", "message"})
	require.NoError(t, err)
	assert.Equal(t, "@timestamp,message", gotFields, "explicit fields must be sent as-is")
}
