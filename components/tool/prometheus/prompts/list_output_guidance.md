** How to limit output (IMPORTANT) **
Prometheus returns each result set in one call; narrow it before calling:
- Use `filter` (Go RE2 regex, applied on each result JSON) to keep only matches.
  RE2 does NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or
  backreferences — such patterns return an error. Prefer simple alternations
  (e.g. 'node_cpu.*|node_memory.*').
- Use the tool-specific filters: `health` and `scrapePool` for target lists,
  `limit` and a tighter PromQL selector for metric queries.
- There is no pagination on these tools: if a response is too large, narrow the
  query or the filter and call again instead of paging.
