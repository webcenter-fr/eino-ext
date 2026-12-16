# Spark History Server tools

Read-only eino tools for the Apache Spark History Server (SHS) v1 REST API.
Every tool implements `tool.InvokableTool`; no tool is streamable because SHS
responses must be bounded and aggregation needs complete JSON documents.

The Spark 3.5 `/api/v1` contract is the baseline. All HTTP behavior —
base-URL normalization, auth precedence, redirect/retry policy, per-request
timeouts, the uncompressed body limit, decoding and typed errors — comes from
[`libs/sparkhistory`](../../../libs/sparkhistory/README.md). The component owns
only normalization, bounds, redaction and tool presentation; it has no second
client and no `net/http` request code.

## Configuration

```go
import (
    "context"
    "os"

    sparkhistory "github.com/webcenter-fr/eino-ext/components/tool/sparkhistory"
    sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

configs := sparkhistory.Configs{
    "prod": {
        Config: sparkhistoryclient.Config{
            URL:         "https://example.com/shs", // optional reverse-proxy prefix
            BearerToken: os.Getenv("SPARK_HISTORY_TOKEN"),
            Timeout:     "30s",       // default 30s, max 5m
            MaxResponseBytes: 16 << 20, // default 16 MiB, range 64 KiB..64 MiB
        },
        MaxPlanCharacters: 200_000, // default
        MaxTextCharacters: 4_000,   // default
        MaxSQLNodes:       500,     // default
    },
}

tools, err := sparkhistory.NewReadOnlyTools(ctx, configs)
// or: tools, safetyMiddleware, err := sparkhistory.NewAllToolsWithSafety(ctx, configs, nil)
// or: sparkhistory.Check(ctx, configs)
```

`NewAllTools` and `NewReadOnlyTools` return the same 12 tools because every SHS
request is a `GET`. `WriteToolNames()` returns an allocated empty slice, and the
safety middleware therefore has no write names.

Authentication precedence is fixed headers, then Basic (`Username`/`Password`),
then Bearer last (highest priority). Fixed `Authorization` headers are
overridden by configured Basic/Bearer. Redirects are never followed and no
retry/debug/CURL logging is enabled. No package reads environment variables
automatically.

## Tools

| Tool | Inputs | Output | Defaults / limits | Cost |
|---|---|---|---|---|
| `sparkhistory_instance_list` | none | sorted instance names | no remote call | free |
| `sparkhistory_application_list` | `instance`, native `status`/`minDate`/`maxDate`/`minEndDate`/`maxEndDate`, local `applicationID`/`name`/`filter`, `limit`, `scanLimit` | applications newest first, attempt count, latest attempt, scan/matched/returned counters | limit 20 (max 200), scanLimit 500 (max 5000) | one scan |
| `sparkhistory_application_describe` | `instance`, `applicationID`, optional `attemptID` | all attempts, selected attempt, resource summary with driver separated | attempts capped at 20 in errors | app + all executors |
| `sparkhistory_job` | `instance`, app ref, `jobID` or native `status`/`filter`/`limit` | job counters, killed summary, or one job | list limit 100 (max 1000) | list or detail |
| `sparkhistory_stage_list` | `instance`, app ref, optional `stageID`, `status`, `filter`, `limit` | stage attempts sorted by stage/attempt, flat metrics | limit 100 (max 1000) | one list |
| `sparkhistory_stage_diagnose` | `instance`, app ref, required `stageID` and `stageAttemptID`, `sampleSize` | fixed quantiles, totals, skew/GC ratios, spill, speculation, slow/failed samples, reason groups | sample 20 (max 100), 20 reason groups | 3–4 sequential calls |
| `sparkhistory_task_list` | `instance`, app ref, stage IDs, `offset`/`length`/`sortBy`/`status` | one normalized SHS page plus `nextOffset` | length 20 (max 100) | one page |
| `sparkhistory_executor_list` | `instance`, app ref, `activeOnly`, `filter`, `limit` | executors (driver first) and summary over all fetched | limit 100 (max 1000) | one list |
| `sparkhistory_sql_list` | `instance`, app ref, `offset`/`length`, page-local `status`/`filter` | SQL summaries without plans/nodes, `nextOffset` | length 20 (max 100) | one page |
| `sparkhistory_sql_describe` | `instance`, app ref, required `executionID` | plan text, graph nodes/edges, metrics, signals, optional AQE views | plan 200k runes, nodes 500, text 4k | one detail |
| `sparkhistory_environment` | `instance`, app ref, `sections`, `propertyPrefix`, `limit` | redacted runtime/properties/classpaths/resource profiles | limit 500 (max 5000) | one call |
| `sparkhistory_streaming` | `instance`, app ref, `view`, batch `status`, `limit` | DStreams statistics/batches/receivers or `available:false` | limit 50 (max 500), newest 20 rates | one call |

Numeric IDs are pointers in searchable inputs so zero remains valid; negative
IDs, unsafe identifiers (`../version`, slashes, percent escapes, query/fragment
delimiters, controls, whitespace), excessive limits, invalid dates and
incompatible parameters are rejected before any request.

## Diagnostic workflow

1. `sparkhistory_instance_list`, then `sparkhistory_application_list` by exact
   ID, name substring, status or date range.
2. `sparkhistory_application_describe` to choose an application attempt and see
   resources.
3. `sparkhistory_job` and `sparkhistory_stage_list` to locate failed or slow
   work.
4. `sparkhistory_stage_diagnose` for quantiles, skew/straggler ratios, spill,
   GC and sampled failures; follow `sparkhistory_task_list` `nextOffset` when
   more task evidence is needed.
5. `sparkhistory_executor_list` and `sparkhistory_environment` for executor
   health and configuration.
6. `sparkhistory_sql_list` then `sparkhistory_sql_describe` for the selected
   execution's physical plan and operator signals.

Application attempt IDs (`attemptID`) and stage attempt IDs
(`stageAttemptID`) are different identifiers. `completed` on an application
attempt is not success: failure conclusions come from jobs, stages, tasks or
SQL executions. Structured Streaming is diagnosed through SQL, jobs, stages and
tasks; the `streaming` endpoints are DStreams only.

Comparisons use repeated calls to these tools. There is no compare tool and Go
never fetches two sides implicitly: describe each application/stage/SQL
execution, align scopes and units, then reason over the deltas.

## Units, ordering and bounds

- Timestamps are UTC RFC3339/RFC3339Nano strings. Missing, zero and epoch end
  times are omitted; durations are computed only when both ends exist and
  `end >= start`.
- Durations ending in `MS` are milliseconds, `NS` nanoseconds; byte/record
  fields are int64 with explicit names.
- Applications are newest attempt first, then ID; jobs by ID; stages by stage
  then attempt; executors driver first then numeric IDs; SQL pages preserve SHS
  order; batches newest first; receivers by stream ID.
- Ratios are `null` when a denominator is missing or zero, never `NaN`/`Inf`.
- Applications have no offset paging: `scanLimitReached` is a heuristic, not
  proof of more rows. Tasks and SQL use `nextOffset` only when the raw page is
  full, so one empty final page is possible. SQL filtering is page-local.
- SHS data may be stale for incomplete applications, and retained/compacted
  event logs may omit history. Failure-reason groups are scoped to the returned
  sample; the stage failed counter is the real total.
- Empty lists, missing optional metrics and pending stage distributions are
  successful/limited results, not fabricated values. Required HTTP, transport
  and decode failures remain errors.

## Security and exclusions

- Read-only: no writes, cancellation, submission or configuration mutation.
- No driver/executor logs, event-log downloads, executor-log URL following,
  thread dumps, arbitrary URLs/methods/headers or Kerberos/SPNEGO. Use an
  authenticating reverse proxy for Kerberos.
- Environment properties, resource-profile maps, task/stage/streaming errors,
  SQL descriptions/plans/metrics and HTTP error snippets are redacted and
  capped. Sensitive keys and common JDBC/query/URL credentials are replaced with
  `<redacted>`.
- Raw SQL plan text and configuration values can still be sensitive in ways no
  generic redactor can prove: expose a SHS only to trusted agents.

## Integration test

```bash
SPARK_HISTORY_URL=http://localhost:18080 \
SPARK_HISTORY_APP_ID=application_xxx \
go test -tags=integration -v ./components/tool/sparkhistory/...
```

Optional: `SPARK_HISTORY_TOKEN`, `SPARK_HISTORY_USERNAME`,
`SPARK_HISTORY_PASSWORD`, `SPARK_HISTORY_ATTEMPT_ID`, `SPARK_HISTORY_STAGE_ID`,
`SPARK_HISTORY_STAGE_ATTEMPT_ID`, `SPARK_HISTORY_SQL_EXECUTION_ID`. The test
skips cleanly without the two required variables and never assumes DStreams,
specific performance values or AQE sections.

## Gates

```bash
go mod tidy
go build ./...
go vet ./...
make test        # not bare `go test ./...`
make lint
bash scripts/check_components.sh
dagger call vulncheck
```
