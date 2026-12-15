** How to limit output (IMPORTANT) **
Narrow the query with confirmed identifiers, and page when needed:
- Use `query` to search by title (e.g. 'production', 'kubernetes').
- Use `tags` to filter by dashboard tags (e.g. ['prod', 'infra']).
- Use `type` to restrict to 'dash-db' (dashboards only) or 'dash-folder'.
- Use `folderUIDs` to search within specific folders.
- Use `filter` (Go RE2 regex, applied on each dashboard JSON output) to keep
  only matches. RE2 does NOT support lookahead (?=...)/(?!...), lookbehind
  (?<=...)/(?<!...), or backreferences — such patterns return an error. Prefer
  simple alternations (e.g. 'prod|staging').
- Use `paginate.pageSize` (default 100, max 5000) and `paginate.page`. There is
  no next-page token: increase `paginate.page` while the page returns `pageSize`
  dashboards, or until you have what you need.
- To describe a dashboard, set `uid`. If the UID is unknown, search first; a
  failed describe returns close UIDs and titles.
