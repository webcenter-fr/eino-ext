** How to inspect SQL plans **
List SQL executions first; list calls deliberately suppress physical plans and
graph nodes. Describe only the selected execution. Use the plan text, the graph
nodes and edges, and the preformatted Spark metric strings together: metric
values keep Spark's units and min/median/max detail and are not parsed by the
tool.

Inspect operator-presence signals (adaptive plan, exchange, sort, broadcast,
join, aggregate, scan, reused exchange) to understand the shape before reading
individual node metrics. Node counts and plan text are capped; truncation is
reported explicitly, so request another execution or narrow the question rather
than assuming missing text does not exist.

Initial and final AQE views are derived only from explicit plan section markers
in the physical plan. When markers are absent the views stay absent: never treat
the full plan as a final plan and never invent pre-/post-AQE semantics. Multiple
sections retain encounter order, and each view reports its own truncation.

Structured Streaming is diagnosed through SQL executions, jobs, stages and
tasks. The streaming endpoints are DStreams only.
