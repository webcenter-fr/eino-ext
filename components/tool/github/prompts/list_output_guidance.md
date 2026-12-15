** How to limit output (IMPORTANT) **
These tools fetch every page by default, so narrow the query before calling:
- Set `state` (open/closed/all) to filter by issue/PR status.
- Set `labels` to filter by labels.
- Use `filter` (Go RE2 regex, applied on each item JSON) to keep only matches.
  RE2 does NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or
  backreferences — such patterns return an error. Prefer simple alternations
  (e.g. 'bug|fix').
- `perPage` only controls the request batch size and does not truncate the final
  result. Set `maxPages` (e.g. 1) only when you intentionally want to cap the
  number of pages fetched.
