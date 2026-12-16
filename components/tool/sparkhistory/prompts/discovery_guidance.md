** How to discover work **
Use exact application IDs when they are known. Application names are not unique,
so duplicate names remain distinct by ID and a name search is never proof of a
single application. When an ID is unknown, list applications by status, date
range, exact ID or case-insensitive name substring, then describe the selected
application and its attempts.

Application discovery has no offset paging: it scans at most 'scanLimit' most
recent applications. A reached scan limit is a heuristic, not proof of older
records. Narrow dates/name/status instead of asking for a nonexistent page
token.

Tasks and SQL executions do use offsets. When a tool returns 'nextOffset', call
it again autonomously and keep following pages until you have enough evidence.
Do not ask a supervisor for permission between ordinary read-only pages.
