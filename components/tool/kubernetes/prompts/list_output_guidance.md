** How to limit output (IMPORTANT) **
Narrow the query with confirmed identifiers, and discover the rest:
- Set `namespace` only when the name is confirmed. If you are unsure, omit it to
  list across all namespaces and discover the namespace in the results.
- To find a namespace or a workload, list `Namespace` without a namespace, or
  list `Pod` without a namespace and use `filter` on the project or workload
  name.
- Use `labelsSelector` (e.g. 'app=nginx,env=prod') to target resources.
- Use `filter` to keep only matching resources. It accepts either a JSON object
  selector (e.g. '{"status.conditions[].reason":"NotSupported"}') — all keys must
  match (AND), `[]` matches any array element, an array value means IN, matching
  is type-coerced and case-insensitive, and a bare key matches any field with that
  name at any depth — or a Go RE2 regex applied on the raw resource JSON. RE2 does
  NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or
  backreferences — such patterns return an error. Prefer the selector for
  field-value filters; prefer simple alternations (e.g. 'app-.*|web-.*') for regex.
- To collect a large result set, follow `paginateToken` yourself: call this tool
  again with `paginate.paginateToken` set to the returned token, until no token
  is returned or until you have what you need. The token is the last element of
  the result list and carries a `note` when more results are available. Do not
  stop at the first page when the goal needs the full set.
