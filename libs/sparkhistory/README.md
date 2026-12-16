# libs/sparkhistory

Standalone, read-only Go client for the Apache Spark History Server (SHS) v1
REST API. It is reusable outside eino and does not depend on eino.

```go
import (
    "context"

    sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

client, err := sparkhistoryclient.NewClient(ctx, sparkhistoryclient.Config{
    URL:         "https://example.com/shs", // reverse-proxy prefix is supported
    BearerToken: os.Getenv("SPARK_HISTORY_TOKEN"),
    Timeout:     "30s",
})
if err != nil {
    return err
}

version, err := client.Version(ctx)
apps, err := client.ListApplications(ctx, sparkhistoryclient.ApplicationQuery{Limit: 20})
ref := sparkhistoryclient.ApplicationRef{ApplicationID: apps[0].ID}
stage, err := client.GetStageAttempt(ctx, ref, 3, 0, true, "0.0,0.5,0.9,0.95,0.99,1.0")
```

## API surface

Exported contracts:

- `Config` — URL, optional Basic/Bearer credentials, fixed headers,
  `TLSSkipVerify`, `Timeout`, `MaxResponseBytes`.
- `API` — the read-only endpoint contract; `Client` is the only implementation.
- `ApplicationRef`, `ApplicationQuery`, `StageQuery`, `TaskQuery`, `SQLQuery`.
- Raw SHS v1 DTOs (`ApplicationInfo`, `JobData`, `StageData`, `TaskData`,
  `TaskMetricDistributions`, `ExecutorSummary`, `ApplicationEnvironmentInfo`,
  `SQLExecutionData`, `StreamingStatistics`, ...). They intentionally mirror
  Spark's field names and units so direct callers keep full fidelity.
- `NewClient(ctx, config)`, `ValidateIdentifier`, `ParseSparkTime`,
  `FormatDateParam`.
- `APIError`, `ErrorKind`, `IsHTTPStatus`, `IsResponseBodyTooLarge`.

`Version`, `ListApplications`, `GetApplication`, `ListJobs`, `GetJob`,
`ListStages`, `GetStageAttempt`, `GetTaskSummary`, `ListTasks`,
`ListExecutors`, `ListSQLExecutions`, `GetSQLExecution`, `GetEnvironment`,
`GetStreamingStatistics`, `ListStreamingBatches` and `ListStreamingReceivers`
are the only operations. There is no generic URL or method entry point: every
request is a `GET` to a fixed `/api/v1` path built from validated identifiers.

## DTO stability

The DTOs follow the stable Spark 3.5 `/api/v1` wire contract and decode
tolerantly, so additive fields from other v1 implementations are ignored. They
are the useful return types of a reusable client, not a promise that Spark will
never add fields. Timestamp fields use `SparkTimestamp` (UTC RFC3339Nano when
marshaled); metric units are Spark's own (milliseconds for executor/GC/fetch
waits, nanoseconds for CPU and shuffle write time, integers for bytes and
records).

## HTTP behavior

- Resty v2.17.2 (`github.com/go-resty/resty/v2`). Resty v3 is not used.
- Base URL: the configured root plus `/api/v1`. A reverse-proxy prefix such as
  `https://host/shs` becomes `https://host/shs/api/v1`. The configured URL must
  not carry `/api/v1`, a query, a fragment or userinfo.
- Authentication precedence: fixed headers, then forced
  `Accept: application/json`, then Basic (`Username`/`Password`) when
  configured, then Bearer (`BearerToken`) last, which therefore wins. Fixed
  `Authorization` headers are allowed but are overridden by Basic/Bearer.
- No redirects (`resty.NoRedirectPolicy`), no retries (`SetRetryCount(0)`), no
  debug logging, no CURL generation. A 3xx becomes an `ErrorKindRedirect` error
  and the redirect target is never fetched, so credentials cannot cross hosts.
- Per-request context deadline from `Timeout` (default `30s`, maximum `5m`).
  Cancellation and deadline causes are preserved through `APIError.Unwrap`.
- `MaxResponseBytes` (default `16 MiB`, range 64 KiB to 64 MiB) caps the
  **uncompressed** body that Resty buffers. Exceeding it yields
  `resty.ErrResponseBodyTooLarge`, mapped to `ErrorKindResponseTooLarge` and
  detected with `IsResponseBodyTooLarge`. Partial bodies are never decoded.
- Response parsing stays on Resty's normal buffered path.
  `SetDoNotParseResponse`, `SetOutput`, `SetResult` and `SetError` are
  deliberately not used: they would bypass the body limit or hide transport
  errors.
- Identifiers must match `^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`; Resty's
  `SetPathParams` escapes them exactly once. No `SetRawPathParams` is used.

## Errors

`APIError` carries `Kind`, `Operation`, `StatusCode` and a redacted, capped
`Body`. Kinds: `http`, `decode`, `transport`, `response-too-large`, `redirect`.
401/403 responses use a fixed credential/ACL message with no body. Remote error
bodies are scrubbed for configured secrets and common credential/JDBC patterns,
then capped at 512 characters. Successful payloads never appear in errors.

## Security and scope

- Read-only: no writes, mutations, job cancellation or submission.
- No driver/executor logs, event-log downloads or executor-log URL following.
- No arbitrary SHS paths or URLs, no Kerberos/SPNEGO, no mTLS/custom CA, no
  caching, rate limiting or automatic multi-page fan-out.
- Basic auth, Bearer auth and fixed reverse-proxy headers cover the initial auth
  contract; use an authenticating proxy for Kerberos.
- Raw SQL plan text and configuration values can be sensitive. Expose a SHS only
  to trusted callers.

## Schema references

- Apache Spark 3.5.6 monitoring and REST endpoints:
  <https://spark.apache.org/docs/3.5.6/monitoring.html>
- Spark 3.5.6 v1 DTOs:
  <https://github.com/apache/spark/blob/v3.5.6/core/src/main/scala/org/apache/spark/status/api/v1/api.scala>
- Public SHS OpenAPI spec (cross-check only, not imported):
  <https://github.com/kubeflow/mcp-apache-spark-history-server/blob/main/openapi/spark-history-server.yaml>
- Resty v2.17.2:
  <https://github.com/go-resty/resty/blob/v2.17.2/client.go>

The Kubeflow `oapi-codegen` client was reviewed but not imported: it is nested
in a CLI module, uses `net/http`, and would still require this client's
buffer/auth/redirect/error behavior.

## Gates

```bash
go build ./...
go vet ./...
make test        # not bare `go test ./...`
make lint
bash scripts/check_components.sh
dagger call vulncheck
```
