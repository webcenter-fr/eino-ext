# confirm — Confirmation gate for destructive tool operations

`confirm` centralizes the "preview first, then confirm" gate shared by write
tools across the Kubernetes, ArgoCD, Grafana, shell, and GitHub components, so
the wording and semantics stay consistent.

## Functions

```go
func RequireConfirmationCtx(ctx context.Context, toolName string, dryRun, confirmed bool) error
func RequireConfirmationForActionCtx(ctx context.Context, toolName, action string, confirmed bool) error
```

- `RequireConfirmationCtx` — returns an error unless the call is a dry run or
  has been explicitly confirmed. Real execution (`dryRun=false, confirmed=true`)
  additionally requires that the host application authorized execution for
  `toolName` via `safety.WithExecutionAuthorized`; otherwise it fails closed
  with `safety.ErrExecutionNotAuthorized`. Use it for tools that expose both
  `dryRun` and `confirmed` flags.
- `RequireConfirmationForActionCtx` — returns an action-scoped error when
  `confirmed` is false; when `confirmed` is true it applies the same
  `safety.WithExecutionAuthorized` authorization requirement. Use it for tools
  that handle the dry-run path separately and only need to enforce confirmation
  before executing.

The old non-context helpers were removed:

- `RequireConfirmation` and `RequireConfirmationForAction` — deleted; they
  trusted the model-supplied confirmed flag and were not authorization
  boundaries. Use `RequireConfirmationCtx` / `RequireConfirmationForActionCtx`,
  which additionally require `safety.WithExecutionAuthorized` for real
  execution.

## Usage

```go
import "github.com/webcenter-fr/eino-ext/libs/toolkit/confirm"

if err := confirm.RequireConfirmationCtx(ctx, "kubernetes_resource_create", params.DryRun, params.Confirmed); err != nil {
    return "", err
}
```

Real execution only proceeds when the context carries a grant:

```go
import "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"

// The host application (or the safety middleware) marks the tool authorized:
ctx = safety.WithExecutionAuthorized(ctx, "kubernetes_resource_create")
```

## Security expectations for hosts

`confirm` is the per-tool second layer: even if the safety middleware is
bypassed (a tool invoked directly in a test, a script, another server), real
execution still requires the host's grant. It is not a substitute for the
middleware — it validates that *a* grant exists, not who produced it.

- Wire `safety.ExecutionAuthorizer` on the middleware **and** pass the same
  authorizer to tools that gate themselves (`shell.Config.ExecutionAuthorizer`),
  so conditional gating (read-only commands ungated, everything else gated) uses
  one consistent approval source.
- Approvals must be bound to the args hash + call ID + a short TTL, and derived
  from server-side state (approval store, signed token, operator policy) — never
  from the tool arguments or the conversation text.
- `AllowModelConfirmation` (`components/middleware/safety`) trusts the
  model-supplied `confirmed=true`; it exists for tests and sandboxes only.
