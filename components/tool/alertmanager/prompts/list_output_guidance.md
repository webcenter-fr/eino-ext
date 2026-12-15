** How to limit output (IMPORTANT) **
Narrow the query with confirmed identifiers, and follow pagination when the goal
needs the full set:
- Use `filter` (Go RE2 regex, applied on each result JSON) to keep only matches.
  RE2 does NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or
  backreferences — such patterns return an error. Prefer simple alternations
  (e.g. 'node_cpu.*|node_memory.*').
- Use `state` to filter alerts by firing/pending/inactive.
- Use `paginate.pageSize` (default 20). When more alerts remain, the last element
  of the result list carries `paginateToken` and a `note`: call this tool again
  with `paginate.paginateToken` set to that value, until no token is returned or
  until you have what you need.
