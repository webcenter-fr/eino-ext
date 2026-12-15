** How to limit output (IMPORTANT) **
Narrow the query with confirmed identifiers, and discover the rest:
- Set `project` only when it is confirmed; omit it to list all applications.
- If you do not know the application name, list applications without `project`
  and use `selector` or `filter` to find it.
- Use `selector` (e.g. 'app=nginx,env=prod') to target applications.
- Use `filter` (Go RE2 regex, applied on each resource JSON) to keep only matches.
  RE2 does NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or
  backreferences — such patterns return an error. Prefer simple alternations
  (e.g. 'app-.*|web-.*').
