# osclient — Shared OpenSearch client constructor

`osclient` provides a shared constructor for the eino-ext OpenSearch v4 client
(`github.com/disaster37/opensearch/v4`). It centralizes the connection
configuration and error-wrapping convention that was duplicated across the
OpenSearch indexer, retriever, loader, memory and tool components.

This is the eino-component OpenSearch client. It is distinct from the eino
OpenSearch client scaffolding used by the upstream eino-ext
`retriever/indexer` abstractions — do not unify them.

## API

```go
type Config struct {
    URLs          []string
    Username      string
    Password      string
    TLSSkipVerify bool
}

func New(cfg Config, timeout time.Duration) (opensearchv4.Client, error)
```

- `Config` — the connection fields shared by every OpenSearch component, with
  the shared `validate`+`jsonschema` tags.
- `New` — builds an OpenSearch v4 client. A zero `timeout` leaves the client
  default in place.
- Logging — the full HTTP request/response dump is only enabled at `trace`
  log level; at `debug` level or lower only the request/response summary
  lines are logged, the HTTP response itself is not.

## Usage

```go
import "github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"

client, err := osclient.New(osclient.Config{
    URLs:          config.URLs,
    Username:      config.Username,
    Password:      config.Password,
    TLSSkipVerify: config.TLSSkipVerify,
}, 30*time.Second)
if err != nil {
    return nil, err
}
```

## Field discovery

`fields.go` adds the low-level helpers that discover the fields of an index or
index pattern and tell, for each one, whether it can be filtered and aggregated.
They merge two OpenSearch APIs:

- `GET /<indices>/_mapping` — the declared field types, `index: false` flags and
  `enabled: false` objects;
- `GET /<indices>/_field_caps` — the runtime capabilities: `searchable`,
  `aggregatable`, `metadata_field`, plus the per-index `indices`,
  `non_searchable_indices` and `non_aggregatable_indices` lists.

### API

```go
type FieldInfo struct {
    Name                   string      // dotted field path
    Type                   string      // text, keyword, long, date, ...
    Indexed                bool        // searchable in at least one index
    Filterable             bool        // Indexed && !MetadataField && Enabled
    Aggregatable           bool        // usable in an aggregation
    MetadataField          bool        // _id, _index, _score, ...
    Enabled                bool        // false under an enabled:false object
    MultiFields            []FieldInfo // message.keyword, ...
    Indices                []string
    NonSearchableIndices   []string
    NonAggregatableIndices []string
}

func DiscoverFields(ctx context.Context, client opensearchv4.Client, indices []string, fields []string, maxFields int) ([]FieldInfo, error)
func GetMappings(ctx context.Context, client opensearchv4.Client, indices []string) (map[string]any, error)
func GetFieldCaps(ctx context.Context, client opensearchv4.Client, indices, fields []string) (*querydsl.FieldCapsResponse, error)
func WalkMapping(mappings map[string]any) map[string]map[string]any
func IsIndexedFromMapping(m map[string]any, ancestorsDisabled bool) bool
```

### Detection rules

| Value | Rule |
|---|---|
| `Indexed` | `_field_caps.searchable` **and** no `index: false` in the mapping **and** no ancestor object with `enabled: false`. A field known to the mapping but absent from `_field_caps` is not searchable anywhere: `indexed=false`. |
| `Filterable` | `Indexed && !MetadataField && Enabled`. It is the only value that may be used in a Lucene query string or a term filter. |
| `Aggregatable` | `_field_caps.aggregatable` — true for `keyword`, numeric, `ip`…, false for analysed `text`. |
| `Enabled` | `false` as soon as the field or one of its parent objects declares `enabled: false`. |
| `MultiFields` | The `fields` sub-map of a mapping node (`message.keyword`) is exposed as a sub-field, not as a top-level field. |
| `Indices` / `non_*_indices` | Union of the per-index capability lists, so a field can be filterable in most indices but not in the ones listed in `non_searchable_indices`. |

`DiscoverFields` returns the fields sorted by name. `fields` accepts exact names
and wildcard patterns (`event.*`) and is forwarded to `_field_caps`; `maxFields`
caps the result (`<= 0` means no cap). A 404 on `_field_caps` is not an error —
the OpenSearch client maps it to an empty response — while a 404 on `_mapping`
is wrapped into an error.

### Usage

```go
import "github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"

fields, err := osclient.DiscoverFields(ctx, client, []string{"logs-*"}, []string{"event.*"}, 1000)
if err != nil {
    return nil, err
}
for _, field := range fields {
    if field.Filterable {
        // usable in a query_string / term filter
    }
}
```

`components/tool/opensearch` builds its `opensearch_list_fields` tool on top of
these helpers.
