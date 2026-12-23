# safety — Shared safety primitives for tool invocations

`safety` provides the foundational types and building blocks for constructing a
safety control layer around LLM tool invocations: audit trails, CEL-based policy
evaluation, gate logic, and controller ownership detection.

## Audit

```go
type AuditEvent struct {
    Timestamp  time.Time
    ToolName   string
    CallID     string
    Phase      Phase
    Operation  OperationType
    Arguments  string
    Result     string
    Error      string
    PolicyPass bool
    Metadata   map[string]string
}

type AuditSink interface {
    Write(ctx context.Context, event AuditEvent) error
}
```

Built-in sinks:
- `LogSink` — logs via logrus.
- `ChannelSink` — non-blocking channel-based sink with configurable buffer.

## Policy

```go
type Policy interface {
    Evaluate(ctx context.Context, toolName string, params string) error
}
```

CEL-based policy evaluation:

```go
rules := []CELRule{
    {Name: "no-prod-delete", Expression: `params.namespace != 'production'`},
}
p := NewCELPolicy(rules)
err := p.Evaluate(ctx, "kubernetes_resource_delete", paramsJSON)
```

- `CELRule.Name` — identifier for error messages.
- `CELRule.Expression` — CEL expression evaluated against `params` (JSON string
  → `map[string]interface{}`).
- `CELRule.ToolNames` — optional filter; `nil` applies to all tools.
- `PolicyChain` — evaluates multiple policies in order; first failure stops.

## Gate

```go
func ExtractGateParams(rawJSON string) (GateParams, error)
func ShouldGateWithAuthorization(ctx context.Context, toolName string, writeTools map[string]bool, gp GateParams, args json.RawMessage, auth ExecutionAuthorizer) error
```

The gate pattern requires write tools to go through a two-step confirmation:
1. First call with `dryRun=true` — tool returns what would be done.
2. Second call with `confirmed=true` — tool executes, but only if the host
   application authorized it (see [Authorization](#authorization)).

Read tools and non-write operations skip the gate. The `ErrGateRequired`
sentinel error signals the LLM to retry with the proper gate parameters.

`DryRunGuidance` is the exported guidance text appended to dry-run outputs. It
instructs the LLM to show the preview to the user and ask for confirmation
before re-calling with `confirmed=true`. The safety middleware
(`components/middleware/safety`) and the MCP server adapter in
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform)
both append it, so every surface emits the same guidance.

> `ShouldGate` was removed: it trusted the model-supplied `Confirmed` field and
> was not an authorization boundary. Use `ShouldGateWithAuthorization`.

## Authorization

Real execution of a write tool requires host-app authorization carried in the
`context.Context` — never the model-supplied `confirmed:true` argument, which
prompt injection can fabricate.

```go
type ExecutionAuthorizer interface {
    AuthorizeExecute(ctx context.Context, toolName string, args json.RawMessage) error
}
```

- `ErrExecutionNotAuthorized` — fail-closed sentinel: with no
  `ExecutionAuthorizer` configured, write tools may only dry-run.
- `WithExecutionAuthorized(ctx, toolName)` — returns a copy of ctx marking
  toolName as authorized to execute. The safety middleware sets this
  automatically; programmatic callers who own the authorization decision
  (tests, non-ADK hosts) can set it directly.
- `ExecutionAuthorizedFor(ctx, toolName)` — reports whether toolName was
  marked executable. Fails closed: nil ctx, empty toolName, or no grant all
  return false.

`ShouldGateWithAuthorization` rules, in order:

1. Read-only tool (not in `writeTools`) → allow.
2. `DryRun` → allow (previews are safe).
3. Not `Confirmed` → `ErrGateRequired`.
4. `Confirmed` and `auth == nil` → `ErrExecutionNotAuthorized`.
5. `Confirmed` and the authorizer denies → the authorizer's error, wrapped
   with the tool name (`errors.Is`/`errors.As` preserved through the chain).
6. Otherwise → allow.

## Ownership

```go
func CheckOwnership(obj runtime.Object) OwnershipInfo
```

Detects managed-by annotations (ArgoCD, Helm, Flux, kubectl) and controller
owner references. Returns `IsManaged`, `ManagedBy`, `ControllerName`, and any
`Warnings`.

## Operation Types

| Operation | Description |
|---|---|
| `OpCreate` | Resource creation |
| `OpUpdate` | Resource update |
| `OpDelete` | Resource deletion |
| `OpSync` | Sync operation |
| `OpExec` | Command execution |

## Phases

| Phase | Description |
|---|---|
| `PhaseRead` | Read-only tool call |
| `PhaseDryRun` | Write tool dry-run preview |
| `PhaseExecute` | Write tool confirmed execution |
| `PhaseRejected` | Call rejected by policy or gate |

## Command classification (`classify.go`)

`shell_exec` and `pipe_exec` gate **conditionally**: provably read-only commands
run without any gate, everything else keeps the dry-run/`confirmed`/authorizer
gate.

```go
safety.ClassifyCommand(argv)      // CommandSafe | CommandGated
safety.ClassifyPipeline(argvs)    // gated if ANY step is gated (worst-of)
safety.SafeCommandNames()         // sorted allowlist, for docs/tests
```

- `CommandGated` is the **zero value**, so an unknown/empty argv is gated — the
  classifier fails closed by construction.
- `argv[0]` must be a bare name or an absolute path under `/bin/`, `/usr/bin/`,
  `/sbin/`, `/usr/sbin/` or `/usr/local/bin/`; a relative or out-of-tree path is
  gated because the model could have placed the binary.
- Argument rules restrict `env` (bare only), `printenv` (no credential-bearing
  name), `find` (`-delete`/`-exec`/`-fprint*`), `sed` (conservative segment
  analysis: `-i`, scripts from a file, every `w`/`W` write form including
  `s/a/b/wfile`, and GNU sed's `e`/`s///e` shell execution), `tar` (list and
  create-to-stdout only; `--checkpoint-action`, `--use-compress-program`,
  `-I`, `--rmt-command`, `--rsh-command` always gated), `rg` (`--pre`), `top`
  (batch + bounded iterations), `git` (read-only subcommands; list-only
  `branch`/`tag` — a bare name creates a ref; `git grep -O` executes a pager;
  `fetch` is gated), `sort` (`-o`/`--output` writes a file), `uniq` (a second
  operand is an OUTPUT file), `less` (`-o`/`-O`/`--log-file`, `+cmd` init
  commands), `more` (`+cmd`), `tree` (`-o`/`--file`), `yq` (`-i`/`--inplace`/
  `--split-output`) and `hostname` (an operand or `-F` sets the hostname).
- Classification is only sound because both backends exec an argv vector with no
  shell: `|`, `>`, `;` inside an argument are literal text, never operators.

## Conditional gating helper (`gate.go`)

```go
ctx, err = safety.GateExecution(ctx, "shell_exec", gp, argsJSON, authorizer)
```

Rules, in order: `DryRun` → allow; not `Confirmed` → `ErrGateRequired`; ctx
already carries `ExecutionAuthorizedFor(ctx, toolName)` → allow; otherwise an
authorizer is mandatory (`nil` ⇒ `ErrExecutionNotAuthorized`, fail closed), its
denial is wrapped with the tool name, and its approval marks the ctx with
`WithExecutionAuthorized`.

Tools that gate themselves are **not** listed in `WriteToolNames()`; the
middleware remains the audit + CEL policy layer for every call. Host
responsibilities: bind approvals to the args hash + call ID with a short TTL,
never derive a decision from the arguments, and audit denials.
