# OpenSearch logs discovery & pre-filtering — Technical design

> **Scope:** the three OpenSearch tools that let an LLM discover the shape of a
> log index before querying it, and that reduce the noise of log search results:
> `opensearch_list_fields`, `opensearch_list_log_types` and
> `opensearch_search_logs`, plus the shared `libs/toolkit/osclient` field
> discovery helpers.
>
> **Companion documents:**
> - [`02-eino-ext-shared-libraries.en.md`](./02-eino-ext-shared-libraries.en.md) —
>   the shared `libs/toolkit` helpers and the OpenSearch tool family.
> - Component usage: [`components/tool/opensearch/README.md`](../../components/tool/opensearch/README.md)
> - Implementation plan: [`.opencode/plans/opensearch-logs-field-discovery.md`](../../.opencode/plans/opensearch-logs-field-discovery.md)
> - Français : [`03-opensearch-logs-discovery.fr.md`](./03-opensearch-logs-discovery.fr.md)

---

## 1. Problem

A generic search tool gives an LLM a Lucene query string and an index pattern.
On real log indices this is not enough:

1. the LLM does not know **which fields exist**, and worse, it does not know
   whether a field is **indexed**. `event.original` (a `text` field with
   `index: false`), fields under an object declared `enabled: false`, and
   metadata fields (`_id`, `_score`) cannot be used in a `query_string`: the
   query either fails or silently matches everything;
2. the LLM does not know **which log types exist**. Filtering
   `event.dataset:"nginx.access"` requires knowing that this dataset exists;
3. raw log results are **noisy**: the same error repeats thousands of times,
   differing only by a timestamp, a pid, a UUID or an IP. Dumping raw hits
   saturates the context and hides the strong signals.

The tools described here answer those three problems.

## 2. Architecture

```mermaid
flowchart TB
    subgraph agent["adk ChatModelAgent"]
        LLM["LLM"]
    end

    subgraph tools["components/tool/opensearch"]
        SEARCH["opensearch_search<br/>NewSearchTool"]
        LOGS["opensearch_search_logs<br/>NewLogsSearchTool"]
        FIELDS["opensearch_list_fields<br/>NewFieldDiscoveryTool"]
        TYPES["opensearch_list_log_types<br/>NewLogTypesTool"]
        ALL["NewAllTools<br/>factory"]
        PROMPTS["prompts/*.md<br/>go:embed guidance"]
    end

    subgraph shared["libs/toolkit/osclient"]
        DISC["DiscoverFields<br/>FieldInfo"]
        CLIENT["New (client v4)"]
    end

    OS[("OpenSearch<br/>_mapping · _field_caps · _search")]

    LLM --> SEARCH
    LLM --> LOGS
    LLM --> FIELDS
    LLM --> TYPES
    ALL -.-> SEARCH & LOGS & FIELDS & TYPES
    PROMPTS -.description.-> FIELDS & LOGS
    FIELDS --> DISC
    TYPES --> CLIENT
    LOGS --> SEARCH
    DISC --> CLIENT
    CLIENT --> OS
    SEARCH --> OS
```

All tools share `osclient.Config` (URLs, Username, Password, TLSSkipVerify) and
are **read-only**: they only issue `GET /<indices>/_mapping`,
`GET /<indices>/_field_caps`, `POST /<indices>/_search` and the PIT endpoints
already used by `SearchTool`. No mutating endpoint is reachable.

## 3. Target indices: configuration and per-call override

Every tool takes its target index from its **configuration**, and every
invocation may **override** it:

| Config | Field | Used by |
|---|---|---|
| `FieldDiscoveryConfig` | `DefaultIndex` | `opensearch_list_fields` |
| `LogTypesConfig` | `DefaultIndex` | `opensearch_list_log_types` |
| `SearchConfig` (embedded in `LogsSearchConfig`) | `DefaultIndex` | `opensearch_search`, `opensearch_search_logs` |
| `AllToolsConfig` | `DefaultIndex` | propagated to the four sub-configs by `NewAllTools` |

- `DefaultIndex` accepts an **index pattern with wildcards** (`logs-*`,
  `app-logs-*`, `*`) and is validated in the constructor (`validate.Struct`
  first, then `validateIndexPattern`).
- When a call provides `indices`, it replaces the configured value; otherwise the
  configured value is used.
- One index or pattern per list entry: several targets are expressed as several
  `indices` entries (the tool joins them with `,` after validating each of them).

```mermaid
flowchart LR
    CFG["Config.DefaultIndex<br/>e.g. logs-*"] --> RESOLVE{"params.indices<br/>provided?"}
    PARAMS["params.indices<br/>e.g. app-logs-*"] --> RESOLVE
    RESOLVE -- yes --> USE1["use params.indices"]
    RESOLVE -- no --> USE2["use Config.DefaultIndex"]
    USE1 --> VALID["validateIndexPattern<br/>^[a-zA-Z0-9_*][a-zA-Z0-9._*-]*$"]
    USE2 --> VALID
    VALID --> REQ["GET /&lt;indices&gt;/_mapping<br/>GET /&lt;indices&gt;/_field_caps<br/>POST /&lt;indices&gt;/_search"]
```

## 4. Field discovery — `opensearch_list_fields`

`DiscoverFields` merges two sources and computes the flags of each field.

```mermaid
sequenceDiagram
    participant T as FieldDiscoveryTool
    participant O as osclient
    participant OS as OpenSearch

    T->>O: DiscoverFields(indices, fields, maxFields)
    O->>OS: GET /<indices>/_mapping
    OS-->>O: {index: {mappings: {properties: …}}}
    O->>OS: GET /<indices>/_field_caps?fields=…
    OS-->>O: {fields: {name: {type: {searchable, aggregatable, metadata_field}}}}
    O->>O: flatten properties (objects, multi fields, enabled:false)
    O->>O: merge mapping ⟕ field_caps
    O-->>T: []FieldInfo sorted by name
    T->>T: filter (prefix, filterableOnly), cap (MaxFields), truncated
    T-->>T: {indices, fields, truncated}
```

### 4.1 Detection rules

```mermaid
flowchart TD
    F["field path"] --> M{"mapping index:false<br/>or ancestor enabled:false?"}
    M -- yes --> NOTIDX["indexed = false"]
    M -- no --> C{"present in _field_caps?"}
    C -- no --> NOTIDX2["indexed = false<br/>aggregatable = false"]
    C -- yes --> S{"searchable?"}
    S -- no --> NOTIDX
    S -- yes --> IDX["indexed = true<br/>aggregatable = _field_caps.aggregatable"]
    IDX --> META{"metadata_field?"}
    META -- yes --> NF["filterable = false"]
    META -- no --> EN{"enabled?"}
    EN -- no --> NF
    EN -- yes --> FL["filterable = true"]
```

| Flag | Rule |
|---|---|
| `indexed` | `_field_caps.searchable` **and** `mapping.index != false` **and** no ancestor with `enabled: false`. A field known to the mapping but absent from `_field_caps` is searchable nowhere: `indexed = false`. |
| `filterable` | `indexed && !metadata_field && enabled`. Only these fields may appear in a `queryString` or a term filter. |
| `aggregatable` | `_field_caps.aggregatable`: true for `keyword`, numeric, `ip`, `date`; false for analysed `text` without `fielddata`. |
| `enabled` | `false` when the field or one of its ancestors declares `enabled: false`. |
| `multi_fields` | The `fields` sub-map of a node (`message.keyword`) is exposed as a sub-field with its own flags instead of a duplicated top-level entry. |
| `indices` / `non_searchable_indices` / `non_aggregatable_indices` | Union of the per-index capability lists, so a field can be filterable in most indices but not in a few of them. |

Object containers (mapping nodes with `properties`) are **not** listed: they are
not queryable.

### 4.2 Limits

- `MaxFields` (default 1000, capped at 5000) truncates the list and sets
  `truncated: true`; the helper is asked for one extra field so the flag is exact.
- `fields` accepts exact names and wildcard patterns (`event.*`) and is forwarded
  to `_field_caps`, which keeps the payload small.

## 5. Log types — `opensearch_list_log_types`

A single search with `size: 0`, `track_total_hits: true`, two `terms`
aggregations (`event.dataset` and `service.type`, both configurable), an optional
date range on the time field and an optional Lucene pre-filter:

```mermaid
flowchart LR
    P["params<br/>indices, from/to, size, queryString"] --> Q["bool query<br/>range(timeField) + query_string"]
    Q --> S["POST /&lt;indices&gt;/_search<br/>size 0 · two terms aggs"]
    S --> R["aggregations.datasets<br/>aggregations.service_types"]
    R --> OUT["{indices, total_hits,<br/>datasets, service_types, window}"]
    S -. 400 fielddata .-> ERR["prescriptive error:<br/>field X is not aggregatable,<br/>see opensearch_list_fields, use .keyword"]
```

Buckets are `{value, count}`. `size` defaults to 20 and is capped at 100. An
OpenSearch 400 caused by a non-aggregatable field (`text` without `fielddata`) is
rewritten into an actionable message instead of being surfaced raw.

## 6. Noise-reducing log search — `opensearch_search_logs`

`LogsSearchTool` wraps the generic `SearchTool` (same `SearchParams`, same PIT
scrolling) and post-processes the hits **before** they reach the LLM.

```mermaid
flowchart TD
    A["params<br/>indices, queryString, from/to, sort, maxResults"] --> B["cap maxResults<br/>min(params, MaxRawResults)"]
    B --> C["PIT scroll<br/>(SearchTool.pitScroll)"]
    C --> D["for each hit: extract<br/>message, level, status, dataset, service, timestamp"]
    D --> E{"Normalize?"}
    E -- yes --> F["NormalizeMessage<br/>TS · UUID · HEX · IP · N"]
    E -- no --> G["raw message"]
    F --> H["group key =<br/>message | level | service.name | event.dataset"]
    G --> H
    H --> I["aggregate:<br/>count, first/last seen, samples"]
    I --> J["ClassifySignal<br/>strong · info · weak"]
    J --> K["sort: strong first,<br/>then count desc"]
    K --> L["{total_raw, total_groups, groups}"]
```

### 6.1 Normalization

`NormalizeMessage` replaces the volatile parts of a message with stable tokens,
in this order: ISO8601/RFC3339 timestamps → `<TS>`, UUIDs → `<UUID>`, long
hexadecimal ids (≥ 16 chars, `0x…`) → `<HEX>`, IPv4 addresses → `<IP>`, epoch
seconds/millis/micros → `<TS>`, remaining numbers → `<N>`; whitespace is
collapsed. Two lines that only differ by an IP, a pid or a timestamp therefore
share the same key and are collapsed into one group.

### 6.2 Signal classification

| Signal | Condition |
|---|---|
| `strong` | level ∈ {error, fatal, critical, panic, err} (case-insensitive), **or** HTTP status ≥ 500, **or** the message matches `exception`, `stack trace`, `panic`, `fatal`, `out of memory`, `segfault`, `oom`, `killed process` |
| `weak` | level ∈ {debug, trace, verbose} |
| `info` | everything else |

### 6.3 Output contract

```json
{
  "total_raw": 42,
  "total_groups": 1,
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

`key` is the normalized message; the group identity (de-duplication key) also
includes the level, the service name and the dataset, which are returned as
separate fields. `samples` holds at most `MaxSamplesPerGroup` raw messages
(default 3). Streaming mode sends one group per line.

## 7. LLM guidance

Tool descriptions are static strings concatenated (with `fmt.Sprintf`) to a
Markdown file embedded with `//go:embed`:

| File | Tool | Content |
|---|---|---|
| `prompts/fields_guidance.md` | `opensearch_list_fields` | Meaning of `indexed` / `filterable` / `aggregatable` / `enabled` / `metadata_field`; a `filterable: false` field must never go into a `queryString`; alternatives (analysed `match`, tool-side post-filtering, `filterable` sibling field). |
| `prompts/logs_search_guidance.md` | `opensearch_search_logs` | Pre-filtering rules: discover first, never filter a non-indexed field, discover log types, always bound the time window, strong signals first, interpret groups rather than samples, narrow the window when there are too many results, aggregate only on `aggregatable` fields. |

## 8. Error handling, validation and limits

| Situation | Behaviour |
|---|---|
| Unknown index or pattern on `_mapping` (404) | Wrapped error: `failed to get mappings for indices …` |
| Unknown index on `_field_caps` (404) | The client returns an empty response: no fields, no error |
| Empty mapping (`mappings: {}`) | Empty field list, `No result found` at the tool level |
| Field known to `_mapping` but absent from `_field_caps` | Listed with `indexed: false` |
| Field in `non_searchable_indices` | `indexed` reflects the searchable indices; the list is exposed |
| Terms aggregation on a `text` field (400) | Prescriptive error naming the field, `opensearch_list_fields` and the `.keyword` sub-field |
| Invalid index/pattern or field name | Rejected **before** any request: `^[a-zA-Z0-9_*][a-zA-Z0-9._*-]*$` for indices, `^[a-zA-Z0-9_@.\-*]+$` for fields |
| No context deadline | Bounded by the package `defaultOpensearchTimeout` (30 s) |
| Volume | `MaxFields` ≤ 5000, terms `size` ≤ 100, `MaxRawResults` ≤ 5000, samples ≤ 20 per group |

Secrets never appear in the outputs, and upstream HTTP error messages are
truncated before being returned.

## 9. Checkup

`Check()` probes, read-only and for every configured instance: `_cat/health`,
`_mapping` (field discovery) and `_field_caps` (log types). Results are `ok`,
`limited` (access granted but nothing to report) or `error`, per component:
`opensearch`, `opensearch_search`, `opensearch_list_fields`,
`opensearch_list_log_types`.

## 10. Testing

Table-driven unit tests cover the pure functions (`WalkMapping`,
`IsIndexedFromMapping`, `mergeFieldCaps`, `NormalizeMessage`, `ClassifySignal`,
`DedupLogs`, `lookupField`) and `net/http/httptest` fakes serve the OpenSearch
endpoints (`_mapping`, `_field_caps`, `_search`, `_search/point_in_time`). No test
needs a live cluster.

## 11. Implementation deep-dives

- **`libs/toolkit/osclient/fields.go`** — `flattenMappings` walks the
  `properties` tree once per index and records, for every field, the node and
  whether an ancestor is disabled; `collectMappingEntries` aggregates those walks
  across indices (`indexed` and `enabled` are OR-ed, the index names are
  collected); `buildFieldInfo` merges the aggregate with `mergeFieldCaps` (also
  OR-ed across the type variants reported per index) and computes `filterable`.
  Multi fields are collected separately (`multiFieldNames`) so they are attached
  to their parent instead of being listed twice.
- **`components/tool/opensearch/opensearch_fields.go`** — resolves the target
  indices (params first, then `DefaultIndex`), validates index/field patterns,
  turns `prefix` into a `prefix*` discovery pattern, asks for `MaxFields + 1`
  fields to compute `truncated` exactly, then filters and marshals.
- **`components/tool/opensearch/opensearch_log_types.go`** — builds the query with
  `querydsl` (`NewRangeQuery` mutated through its pointer, as the builder returns
  values), parses the buckets with `Aggregations.Terms(name)`, and inspects
  `*types.OpenSearchError` with `errors.As` to rewrite fielddata errors.
- **`components/tool/opensearch/opensearch_logs_search.go`** — `searchGroups`
  caps `MaxResults` with `MaxRawResults`, scrolls the PIT through
  `SearchTool.pitScroll`, converts each hit with `searchHitToMap`, then calls
  `dedupLogs` with the configured options (`Dedup` and `Normalize` are `*bool` so
  their default is `true` without losing the ability to disable them).
- **`components/tool/opensearch/check.go`** — one probe per read endpoint, each
  mapped to `ok` / `limited` / `error`, so an operator sees which permission is
  missing.
