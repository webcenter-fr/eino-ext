# Field discovery — how to read and use the result

`opensearch_list_fields` merges the index mapping (`_mapping`) and the field
capabilities (`_field_caps`) of the requested indices or index patterns and
returns one entry per field. Read the flags before writing any query.

## Flags

| Flag | Meaning | What you may do with it |
|---|---|---|
| `indexed` | The field is searchable in at least one index. | Full-text `match` queries, `query_string` terms. |
| `filterable` | `indexed` **and** not a metadata field **and** not nested under an object with `enabled: false`. | Use it in `queryString`, in term/range filters, and in `sort`. |
| `aggregatable` | The field has doc values (`keyword`, numeric, `ip`, `date`, …). | Use it in aggregations (`terms`, `cardinality`, …). `text` fields are usually **not** aggregatable. |
| `enabled` | `false` when the field (or an ancestor object) is declared `enabled: false`. | Such a field is not queryable at all. |
| `metadata_field` | `_id`, `_index`, `_score`, … | Never use them in `queryString`. |
| `multi_fields` | Sub-fields of an analysed field, typically `message.keyword`. | Sub-fields inherit the parent name; `*.keyword` is the filterable/aggregatable twin of a `text` field. |

## Rules

1. **`filterable: true` only in `queryString`.** A field with
   `filterable: false` (for example `event.original`, an `index: false` field, or
   anything under `enabled: false`) must never be used in a Lucene query: the
   query either fails or silently matches every document.
2. **When you need to filter on a non-filterable field**, use one of these
   alternatives instead of putting it in `queryString`:
   - use its analysed twin with a full-text `match` on the `text` field;
   - post-filter the results client-side — `opensearch_search_logs` does this
     for you;
   - filter on a `filterable` sibling field (`event.dataset`, `service.name`,
     `log.level`, `http.response.status_code`, …).
3. **Aggregations require `aggregatable: true`.** To count or group by an
   analysed field, aggregate on its `.keyword` sub-field.
4. **Discover before filtering.** On an unknown index, call
   `opensearch_list_fields` first, then `opensearch_list_log_types` to learn the
   `event.dataset` / `service.type` values, then query.
5. **Non-searchable indices.** A field may be searchable in most indices but not
   in the ones listed in `non_searchable_indices`. Results from those indices
   will be missing when you filter on that field.

## Parameters

- `indices`: indices or index patterns (`logs-*`). Defaults to the configured
  index pattern.
- `fields`: restrict the discovery to exact names or wildcard patterns
  (`event.*`, `*.keyword`).
- `prefix`: keep only fields starting with the given prefix (`event.`).
- `filterableOnly`: return only the fields usable in a query.

## Python-style pseudo example

```text
fields = opensearch_list_fields(indices=["logs-*"], prefix="log.")
# keep only entries with filterable == true before building the query
query = "log.level:(error OR fatal) AND event.dataset:\"nginx.access\""
```
