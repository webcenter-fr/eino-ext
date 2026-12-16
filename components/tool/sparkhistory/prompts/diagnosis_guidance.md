** How to diagnose **
Start cheap: list applications, then jobs and stages, then select the relevant
application attempt and stage attempt before requesting distributions, samples,
executors or configuration. Application attempt IDs and stage attempt IDs are
different identifiers; a stage can have several attempts.

'Completed' is not 'succeeded'. Application attempts expose completion only;
failure conclusions must come from jobs, stages, tasks or SQL executions.

Ratios and quantiles are signals, not proof of a cause. Compare max against the
median for skew, p95 against the median for stragglers, GC time against executor
run time, and spill/shuffle totals against input size. No skew threshold is
imposed: explain the evidence.

Failure-reason groups are scoped to the returned failed-task sample. The
stage's failed-task counter is the real total; never present sampled counts as
application-wide totals. Null ratios, pending stages, empty pages and stale or
retained history are expected; they are not failures. Driver and executor logs
are not available through these tools, so never claim log analysis.
