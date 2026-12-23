# Log search — pre-filtering rules that separate signal from noise

`opensearch_search_logs` searches log indices and, before returning them,
normalises the messages, collapses near-duplicates into groups and classifies
each group as a strong, weak or informational signal.

## Output shape

```json
{
  "total_raw": 42,
  "total_groups": 3,
  "groups": [
    {
      "key": "connection refused to <IP>:<N>",
      "count": 40,
      "first_seen": "2024-05-01T10:00:00Z",
      "last_seen": "2024-05-01T10:29:59Z",
      "signal": "strong",
      "level": "error",
      "dataset": "nginx.error",
      "service_type": "web",
      "samples": ["connection refused to 10.0.0.12:5432"]
    }
  ]
}
```

Groups are sorted with `signal: "strong"` first, then by descending `count`.

## Rules

1. **Discover before filtering.** On an unknown index, call
   `opensearch_list_fields` first and put only `filterable: true` fields in
   `queryString`.
2. **Never filter on a non-indexed field.** `filterable: false` fields such as
   `event.original` cannot be used in a Lucene query — it fails or matches
   everything. Use the analysed `text` field with a `match` query instead, or
   let this tool post-filter the raw messages for you.
3. **Discover the log types first.** Call `opensearch_list_log_types` to obtain
   the ECS `event.dataset` and `service.type` values actually present, then
   filter on the exact values: `event.dataset:"nginx.access"`.
4. **Always bound the time window.** Set `from` and `to` (a good first pass is
   `now-1h`), sort with `sort: "@timestamp:desc"` and keep `maxResults <= 200`
   for the first look.
5. **Strong signals first:** `log.level:(error OR fatal OR critical)` or
   `http.response.status_code:>=500`, or message keywords such as `exception`,
   `panic`, `OOM`, `segfault`, `killed process`. Those hits come back with
   `signal: "strong"`. Widen later to the weak signals (`debug`, `trace` →
   `signal: "weak"`) and to `signal: "info"` for context.
6. **Interpret the groups, not the samples.** Near-identical logs (only the
   timestamp, the pid, a UUID or a number changes) are collapsed into one group
   with a `count`. Use `count`, `first_seen`/`last_seen` and `signal` to triage;
   read `samples` only to get the exact wording of a representative line. Do not
   re-issue one query per sample.
7. **Too many results?** Narrow the time window, add a `filterable` filter on
   `event.dataset`, `service.name` or `log.level`, or use
   `opensearch_list_log_types` to pick the right source first.
8. **Aggregations need `aggregatable: true`.** To count or group, aggregate on
   `keyword` fields (or the `.keyword` sub-field of an analysed field) — never on
   a `text` field.

## Example workflow

```text
1. opensearch_list_fields(indices=["logs-*"], filterableOnly=true)
2. opensearch_list_log_types(indices=["logs-*"], from="now-24h")
3. opensearch_search_logs(
     indices=["logs-*"],
     queryString="log.level:(error OR fatal) AND event.dataset:\"nginx.access\"",
     from="now-1h",
     sort="@timestamp:desc",
     maxResults=200)
4. if a group has a high count, re-query the narrowed window and dataset to get
   its samples and its first occurrence.
```
