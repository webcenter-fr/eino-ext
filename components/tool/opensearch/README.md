# OpenSearch tools

The `opensearch` package provides four eino tools:

| Tool name | Constructor | Purpose |
|---|---|---|
| `opensearch_search` | `NewSearchTool` | Generic search: arbitrary indices, Lucene query, date range, PIT scrolling. |
| `opensearch_search_logs` | `NewLogsSearchTool` | Log search with noise reduction: message normalization, de-duplication into groups, strong/weak/info signal classification. |
| `opensearch_list_fields` | `NewFieldDiscoveryTool` | Field discovery: lists the fields of an index and tells whether each one is indexed, filterable and aggregatable. |
| `opensearch_list_log_types` | `NewLogTypesTool` | Log types discovery: ECS `event.dataset` and `service.type` values with their document counts. |

`NewAllTools` builds the four of them at once. Every tool implements both
`tool.InvokableTool` and `tool.StreamableTool`.

## Generic search tool (`opensearch_search`)

### Design

- **OpenSearch client** — uses `github.com/disaster37/opensearch/v4` via the
  shared `osclient.Config` connection configuration. Only `URLs[0]` is used.
  `TLSSkipVerify` controls certificate verification (defaults to `false`).
- **PIT scrolling** — uses Point-in-Time (`POST /_search/point_in_time`) with
  `search_after` for consistent deep pagination (500 hits per batch).
- **Result formatting** — each hit is converted to a map enriched with `_id`,
  `_index`, `_score`, and `_version` metadata, then passed through an optional
  `SearchResultParser` callback. When no parser is configured, hits are
  serialized as compact JSON.
- **Streaming** — implements both `tool.InvokableTool` and `tool.StreamableTool`
  for batch and streaming result retrieval.

### Configuration

```go
import (
    "context"

    "github.com/webcenter-fr/eino-ext/components/tool/opensearch"
    "github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

cfg := &opensearch.SearchConfig{
    Config: osclient.Config{
        URLs:          []string{"https://opensearch.example.com:9200"},
        Username:      "admin",
        Password:      os.Getenv("OPENSEARCH_PASSWORD"),
        TLSSkipVerify: false,
    },
    DefaultIndex: "logs-*",
    TimeField:    "@timestamp",
    DefaultSort:  "@timestamp:desc",
    MaxResults:   100,
}

tool, err := opensearch.NewSearchTool(ctx, cfg)
```

#### SearchConfig Fields

| Field | Type | Default | Description |
|---|---|---|---|
| `Config` | `osclient.Config` | (required) | OpenSearch connection configuration |
| `DefaultIndex` | `string` | (required) | Default index pattern to search |
| `TimeField` | `string` | `@timestamp` | Default timestamp field for date range queries |
| `DefaultSort` | `string` | `@timestamp:desc` | Default sort (`field:asc` or `field:desc`) |
| `MaxResults` | `int` | `100` | Default maximum results (capped at 10,000) |
| `ResultParser` | `SearchResultParser` | `nil` | Optional custom hit→string formatter |

### Parameters

The LLM provides per-invocation parameters via JSON:

```json
{
    "indices": ["app-logs-*"],
    "queryString": "level:error AND service:api",
    "from": "now-1h",
    "to": "now",
    "timeField": "created_at",
    "sort": "@timestamp:desc",
    "maxResults": 200
}
```

#### SearchParams Fields

| Field | Type | Required | Description |
|---|---|---|---|
| `indices` | `[]string` | no | Indices to search (falls back to `DefaultIndex`) |
| `queryString` | `string` | no | Lucene query string; `"*"` for all documents |
| `from` | `string` | no | Start time (relative like `now-1h` or absolute RFC3339) |
| `to` | `string` | no | End time (relative like `now` or absolute RFC3339) |
| `timeField` | `string` | no | Override the default timestamp field |
| `sort` | `string` | no | Override the default sort |
| `maxResults` | `int` | no | Override the default max results (capped at 10,000) |

### SearchResultParser

Customize hit formatting by providing a `SearchResultParser` in the config:

```go
type SearchResultParser func(ctx context.Context, hit map[string]any) (string, error)
```

The hit map contains all source fields plus metadata (`_id`, `_index`, `_score`,
`_version`). When `ResultParser` is nil, hits are serialized as compact JSON.

Example parser that extracts a specific field:

```go
cfg.ResultParser = func(ctx context.Context, hit map[string]any) (string, error) {
    msg, _ := hit["message"].(string)
    return fmt.Sprintf("[%s] %s", hit["_index"], msg), nil
}
```

### Usage

```go
// Batch mode
result, err := tool.InvokableRun(ctx, `{
    "indices": ["app-logs-*"],
    "queryString": "level:error",
    "from": "now-1h",
    "maxResults": 50
}`)

// Streaming mode
stream, err := tool.StreamableRun(ctx, `{
    "indices": ["app-logs-*"],
    "queryString": "status:500",
    "maxResults": 100
}`)
```

## Logs field discovery & pre-filtering

The three additional tools give an LLM what it needs to query logs without
guessing: **which fields exist and can be filtered**, **which log types exist**
(`event.dataset`, `service.type`), and **a search that separates strong signals
from noise**. See the design document
[`docs/design/03-opensearch-logs-discovery.en.md`](../../../docs/design/03-opensearch-logs-discovery.en.md)
for the architecture and the detection rules.

```go
import (
    "context"

    "github.com/webcenter-fr/eino-ext/components/tool/opensearch"
    "github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

allTools, err := opensearch.NewAllTools(ctx, &opensearch.AllToolsConfig{
    Config: osclient.Config{
        URLs:     []string{"https://opensearch.example.com:9200"},
        Username: "admin",
        Password: os.Getenv("OPENSEARCH_PASSWORD"),
    },
    DefaultIndex: "logs-*",   // index or index pattern, overridable per call
    TimeField:    "@timestamp",
    MaxResults:   100,
    MaxFields:    1000,
    MaxRawResults: 500,
})
```

### Target indices: configuration vs per-call override

Every tool takes its target index **from the configuration** and accepts an
optional `indices` parameter that **overrides** the configured value:

- `FieldDiscoveryConfig.DefaultIndex`, `LogTypesConfig.DefaultIndex`,
  `SearchConfig.DefaultIndex` (inherited by `LogsSearchConfig`) and
  `AllToolsConfig.DefaultIndex` (propagated to each sub-config by `NewAllTools`).
- The configured value accepts **index patterns with wildcards**
  (`logs-*`, `app-logs-*`, `*`); it is validated in the constructor and again in
  every invocation. The valid pattern is
  `^[a-zA-Z0-9_*][a-zA-Z0-9._*-]*$` — one index or pattern per entry, list the
  entries in `indices` when several are needed.
- When a call provides `indices`, it wins over the configured
  `DefaultIndex`; otherwise the configured value is used.

```go
// Configuration: the whole application searches "logs-*" by default.
discovery, err := opensearch.NewFieldDiscoveryTool(ctx, &opensearch.FieldDiscoveryConfig{
    Config:       osclient.Config{URLs: []string{"https://opensearch.example.com:9200"}},
    DefaultIndex: "logs-*",
    MaxFields:    1000,
})

// No indices parameter: "logs-*" (the configured pattern) is discovered.
fields, err := discovery.InvokableRun(ctx, `{"prefix": "event."}`)

// indices parameter: "app-logs-*" overrides the configured pattern.
fields, err = discovery.InvokableRun(ctx, `{"indices": ["app-logs-*"], "filterableOnly": true}`)
```

### `FieldDiscoveryConfig`

| Field | Type | Default | Description |
|---|---|---|---|
| `Config` | `osclient.Config` | (required) | OpenSearch connection configuration |
| `DefaultIndex` | `string` | (required) | Index or index pattern discovered when a call omits `indices` (e.g. `logs-*`) |
| `MaxFields` | `int` | `1000` | Maximum number of fields returned (capped at 5000) |

Parameters: `indices`, `fields` (exact names or wildcard patterns such as
`event.*`), `prefix`, `filterableOnly`.

`opensearch_list_fields` merges `GET /<indices>/_mapping` and
`GET /<indices>/_field_caps`; for each field it reports:

| Flag | Rule |
|---|---|
| `indexed` | `_field_caps.searchable` in at least one index, and the mapping does not set `index: false`, and no ancestor object is `enabled: false` |
| `filterable` | `indexed && !metadata_field && enabled` — the only fields that may be used in `queryString` |
| `aggregatable` | `_field_caps.aggregatable` (true for `keyword`, numeric, `ip`…; false for analysed `text`) |
| `enabled` | `false` when the field or an ancestor object is `enabled: false` |
| `multi_fields` | Sub-fields such as `message.keyword`, with their own flags |

Example output:

```json
{
  "indices": ["logs-*"],
  "fields": [
    {
      "name": "event.dataset",
      "type": "keyword",
      "indexed": true,
      "filterable": true,
      "aggregatable": true,
      "metadata_field": false,
      "enabled": true,
      "indices": ["logs-2024.05.01"]
    },
    {
      "name": "event.original",
      "type": "text",
      "indexed": false,
      "filterable": false,
      "aggregatable": false,
      "metadata_field": false,
      "enabled": true,
      "indices": ["logs-2024.05.01"]
    },
    {
      "name": "message",
      "type": "text",
      "indexed": true,
      "filterable": true,
      "aggregatable": false,
      "metadata_field": false,
      "enabled": true,
      "multi_fields": [
        {"name": "message.keyword", "type": "keyword", "indexed": true, "filterable": true, "aggregatable": true, "metadata_field": false, "enabled": true}
      ]
    }
  ],
  "truncated": false
}
```

### `LogTypesConfig`

| Field | Type | Default | Description |
|---|---|---|---|
| `Config` | `osclient.Config` | (required) | OpenSearch connection configuration |
| `DefaultIndex` | `string` | (required) | Index or index pattern inspected when a call omits `indices` |
| `DatasetField` | `string` | `event.dataset` | ECS dataset field aggregated with a terms aggregation |
| `ServiceTypeField` | `string` | `service.type` | ECS service type field aggregated with a terms aggregation |
| `TimeField` | `string` | `@timestamp` | Field used by the optional `from`/`to` range |
| `DefaultSize` | `int` | `20` | Buckets returned per field (capped at 100) |

Parameters: `indices`, `from`, `to`, `size`, `queryString`. Example output:

```json
{
  "indices": ["logs-*"],
  "total_hits": 4213,
  "dataset_field": "event.dataset",
  "datasets": [{"value": "nginx.access", "count": 4000}, {"value": "nginx.error", "count": 213}],
  "service_type_field": "service.type",
  "service_types": [{"value": "web", "count": 4213}],
  "window": {"from": "now-24h", "to": "now"}
}
```

When a configured field is not aggregatable (`text` without `fielddata`), the
OpenSearch 400 is turned into a prescriptive error pointing at
`opensearch_list_fields`, the `.keyword` sub-fields and the `aggregatable` flag.

### `LogsSearchConfig`

`LogsSearchConfig` embeds `SearchConfig` (connection, `DefaultIndex`,
`TimeField`, `DefaultSort`, `MaxResults`, `ResultParser`) and adds:

| Field | Type | Default | Description |
|---|---|---|---|
| `MaxRawResults` | `int` | `500` | Raw hits fetched before de-duplication (capped at 5000) |
| `Dedup` | `*bool` | `true` | Collapse near-identical logs into groups |
| `Normalize` | `*bool` | `true` | Normalize messages (timestamps, UUIDs, hex, IPs, numbers) before grouping |
| `MaxSamplesPerGroup` | `int` | `3` | Raw samples kept per group (capped at 20) |
| `SignalFields` | `[]string` | `log.level`, `level`, `event.severity` | Fields inspected to find the log level |
| `MessageField` | `string` | `message` | Message field, with `event.original` as a read-only fallback |

`opensearch_search_logs` takes the same parameters as `opensearch_search`
(`indices`, `queryString`, `from`, `to`, `timeField`, `sort`, `maxResults`) and
returns groups instead of raw lines:

```json
{
  "total_raw": 42,
  "total_groups": 2,
  "groups": [
    {
      "key": "connection refused to <IP>:<N> after <N> retries",
      "count": 40,
      "first_seen": "2024-05-01T10:00:00Z",
      "last_seen": "2024-05-01T10:29:59Z",
      "signal": "strong",
      "level": "error",
      "dataset": "nginx.error",
      "service_type": "web",
      "samples": ["connection refused to 10.0.0.12:5432 after 12 retries"]
    }
  ]
}
```

Groups are sorted with the strong signals first, then by descending `count`. Use
`make test` for the package tests; none of them needs a real cluster (they run
against `net/http/httptest` fakes).

### LLM guidance

The tool descriptions embed two prompt files with `//go:embed`:
`prompts/fields_guidance.md` (how to read `indexed` / `filterable` /
`aggregatable`, and why a `filterable: false` field must never go into a query
string) and `prompts/logs_search_guidance.md` (the pre-filtering rules: discover
first, bound the time window, strong signals first, aggregate only on
`aggregatable` fields).
