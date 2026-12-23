# eino-ext shared libraries — Technical design

> **Scope:** the eino-ext shared libraries in this repository — the safety /
> approval / mutation machinery, conversation memory (history), context
> compaction, cost saving & observability, the long-term memory agent, the
> callbacks, and the `libs/` helpers.
>
> **Companion documents:**
> - [`01-eino-framework-and-adk.en.md`](./01-eino-framework-and-adk.en.md) — the
>   eino framework and its `adk` subpackage (prerequisite reading).
> - Implementation plan: [`.opencode/plans/mcp-servers-per-tool-family.md`](../../.opencode/plans/mcp-servers-per-tool-family.md)
> - Français : [`02-eino-ext-shared-libraries.fr.md`](./02-eino-ext-shared-libraries.fr.md)

---

## 1. Introduction

**eino-ext** extends eino with production-grade building blocks. Its layout:

```
components/   eino component abstractions + project-specific extensions
  tool/       tool families (kubernetes, argocd, prometheus, grafana, sparkhistory, …)
  model/      model components (copilot, chatmodel, …)
  middleware/ adk middlewares (safety, contextopt, promptenhance, agentattr)  ← project extension
  memory/     conversation history (memory, session, runner, file, opensearch)
  agent/      adk agents (memory, profilesupervisor)
  document/ indexer/ retriever/ prompt/   (eino components)
callbacks/    callbacks.Handler implementations (activity, log, oteltrace)
libs/         shared, non-component support libraries
  toolkit/    cross-cutting helpers (safety, confirm, validate, filter, …)
  contentcomp costtrack counter docid modelsdev otelmetrics sparkhistory
  promptenhance  summarizer
```

**Design principles** (from `CONTRIBUTING.md` / `AGENTS.md`):

- Every `Config` has `validate` + `jsonschema` tags; every `New...` calls
  `libs/toolkit/validate.Struct` **after** applying defaults.
- Every constructor takes `ctx context.Context` as first parameter and threads
  it through.
- Errors are wrapped with `emperror.dev/errors`.
- Every package ships a table-driven `*_test.go` and a `README.md`; every
  component ships a `check.go` probe returning `checkup.Results`.
- No license headers. Naming: `ToJSON`, `URL`, `OpenSearch`, `GitHub`, `ID`.
- Shared logic lives in `libs/toolkit/`; duplication across tool packages is
  extracted there.

---

## 2. Architecture overview

```mermaid
flowchart TB
    subgraph app["Application (eino + adk)"]
        AGENT["adk.ChatModelAgent<br/>+ adk.Runner"]
        MODEL["model.ToolCallingChatModel"]
        TOOLS["components/tool/*<br/>(kubernetes, argocd, …)"]
        AGENT --> MODEL
        AGENT --> TOOLS
    end

    subgraph middlewares["adk middlewares (Handlers)"]
        SAFETY["middleware/safety<br/>audit · CEL policy · gate · authorization"]
        CTXOPT["middleware/contextopt<br/>context compaction"]
        PE["middleware/promptenhance<br/>prompt rewriting + human confirm"]
        ATTR["middleware/agentattr<br/>agent attribution"]
    end
    AGENT --- middlewares

    subgraph obs["observability (callbacks.Handler)"]
        ACT["callbacks/activity<br/>event bus + SSE + metrics"]
        LOG["callbacks/log"]
        OTEL["callbacks/oteltrace"]
        COST["libs/costtrack<br/>pricing + Prometheus + snapshots"]
    end
    app --- obs
    ATTR -. sets agent ctx .-> ACT

    subgraph mem["memory (history)"]
        SESS["memory/session<br/>SessionManager · Turn"]
        RUN["memory/runner<br/>adk ↔ session bridge"]
        STORE["memory/file · memory/opensearch<br/>(memory.Memory backends)"]
        SESS --> STORE
        RUN --> SESS
    end
    app --- mem

    subgraph ltm["long-term memory agent"]
        MAGENT["agent/memory<br/>(retrieve → enrich → extract → store)"]
        MSTORE["agent/memory/file · opensearch<br/>(MemoryStore backends)"]
        MAGENT --> MSTORE
    end
    app --- ltm

    subgraph libs["libs/"]
        TK["toolkit (safety, confirm, validate, filter, …)"]
        CC["contentcomp (+jsoncrush, shellout)"]
        MD["modelsdev (catalog + pricer)"]
        CNT["counter"]
    end
    middlewares --- libs
    obs --- libs
    ltm --- libs

    subgraph space["session workspace (libs/toolkit/workspace)"]
        WSTORE["Store<br/>atomic text I/O · quotas · os.Root"]
        WFILE["file_* tools<br/>read/write/list/glob/search"]
        WSH["shell_exec<br/>/workspace = current session"]
        WOFF["offload middleware<br/>upstream reduction"]
        WCTX["contextopt Backend<br/>content/sha256/..."]
        WSTORE --> WFILE
        WSTORE --> WSH
        WSTORE --> WOFF
        WSTORE --> WCTX
    end
    TOOLS --- space
    middlewares --- space
```

A session-scoped `workspace.Store` is the single filesystem surface shared by
the file tools, the shell sandboxes (the Kubernetes sidecar by default, Dagger on
explicit opt-in), the offload middleware and `contextopt`. The
model keeps only a relative path (for example
`outputs/trunc/kubernetes_pod_log/ab12cd34.txt`) and reads a line range or a
search result on demand, which is the "just-in-time context" pattern rather than
a replacement for conversational or semantic memory.

---

## 3. Tool families — `components/tool/*`

Every tool family follows the same contract:

| Element | Purpose |
|---|---|
| `Configs` | `map[string]Config` — named instances (clusters for kubernetes, instances for argocd/prometheus/grafana) |
| `NewAllTools(ctx, configs, …)` | build all tools (read + write) as `[]tool.InvokableTool` |
| `NewReadOnlyTools(ctx, configs, …)` | build only read-only tools |
| `WriteToolNames()` | static list of write tool names (drives the safety gate) |
| `NewAllToolsWithSafety(ctx, configs, …, safetyCfg)` | tools + pre-configured safety middleware |
| `Check(ctx, configs)` | `checkup.Results` connectivity/RBAC probe |
| `check.go` + `check_test.go` | the checkup, per CONTRIBUTING |

The **target argument** differs per family and is reused by the safety/authz
layers: `cluster` for kubernetes, `instance` for argocd / prometheus / grafana / github.

| Family | Instance arg | Read tools | Write tools |
|---|---|---|---|
| `kubernetes` | `cluster` | cluster_list, list, describe, pod_log | pod_exec, resource_create, resource_patch, resource_delete, resource_apply |
| `argocd` | `instance` | instance_list, application_list/describe, certificate_list, cluster_list/describe, project_list/describe, repository_list/describe | application_create, application_delete, application_sync |
| `prometheus` | `instance` | instance_list, metric, target_list | — (none) |
| `sparkhistory` | `instance` | instance_list, application_list/describe, job, stage_list/diagnose, task_list, executor_list, sql_list/describe, environment, streaming | — (none) |
| `grafana` | `instance` | instance_list, dashboard, datasource, query, dashboard_validate | dashboard_write |
| `github` | `instance` | instance_list, issue_list/get, pr_list/get, org_repo_list, repo_search, repo_clone, repo_pull, file_read, file_search, file_list, file_write, file_edit, file_delete, file_copy, file_move, branch_checkout, status, diff | branch_create, release_create, issue_create/comment, pr_create/comment/review/suggest_change/request_reviewers, repo_settings_update, webhook_upsert, commit_push |

Other families present in the repo: `alertmanager`,
`shell` (Kubernetes sidecar by default, Dagger on explicit opt-in), `file`, `s3`,
`websearch`, `opensearch`,
`opensearch_retriever`, `pipe`, `convertor`.

The `file` family is `file_read`, `file_write` (atomic overwrite or append),
`file_delete`, `file_copy`, `file_move`, `file_list`, `file_glob` and
`file_search`. The three discovery tools are read-only, paged
(`hasMore`/`nextOffset`), bounded by the workspace store limits, and accept an
injected `workspace.Store` so the same session files are visible to `shell_exec`
under `/workspace`. `file_read`, `file_list`, `file_glob` and `file_search` are
never offloaded, which prevents a large page from being replaced by a path to a
path.

**Contract for write tools** (documented on every `WriteToolNames()`): every name
listed there **MUST honor `dryRun=true` as a no-side-effect preview** — the
safety gate treats dry-run as always-safe, so a tool that mutates during dry-run
would let an unconfirmed model call bypass the gate.

**Discovery and not-found recovery.** List tool descriptions carry the discovery
rules: set a scope identifier (`namespace`, `project`) only when it is confirmed,
omit it to search all scopes, and follow `paginateToken` / `page` until the
result set is complete or the goal is met. When a named resource is not found,
the read paths return an actionable error instead of the raw API message:

- a missing namespace is reported as such (with close namespace names) before
  the resource name is blamed — `describe`, `list`, `pod_log` and the
  `pod_exec` dry-run all use it;
- close names are listed (containment, shared prefix, bounded
  Damerau-Levenshtein distance; capped at 20) with a retry hint;
- when nothing resembles the requested name, the error states what was searched
  and points at the list tool, so the agent can discover the identifier itself.

`toolutil.CloseMatches` / `toolutil.NotFoundWithCandidatesError` back these
errors. Write tools keep the same rule: the candidate search only runs in
`dryRun=true`, never during an actual execution.

### 3.1 `sparkhistory` — read-only Spark History Server family

`components/tool/sparkhistory` exposes 12 invokable tools over a host-configured
Spark History Server (SHS). All HTTP behavior belongs to the standalone
`libs/sparkhistory` client: the component carries normalization, bounds,
redaction and presentation, not a second transport.

```mermaid
sequenceDiagram
    autonumber
    participant A as Agent
    participant T as sparkhistory tools
    participant N as normalization / bounds / redaction
    participant L as libs/sparkhistory.API
    participant R as Resty v2.17.2
    participant S as Spark History Server /api/v1

    A->>T: application_list(instance, filters)
    T->>L: ListApplications(ApplicationQuery)
    L->>R: GET /applications?limit=scanLimit
    R->>S: fixed GET path + validated identifiers
    S-->>R: bounded JSON
    R-->>L: buffered body (uncompressed cap)
    L-->>T: []ApplicationInfo (raw DTO)
    T->>N: newest-first sort, local filter, limits
    N-->>A: compact JSON + meta counters
```

Design points:

- **Two layers, one transport.** `libs/sparkhistory` owns `Config`, `API`,
  Resty setup, path construction, `SparkTimestamp`, typed `APIError` and the raw
  SHS v1 DTOs. The eino component embeds `sparkhistoryclient.Config`, builds one
  client per sorted instance name and adds only `MaxPlanCharacters`,
  `MaxTextCharacters`, `MaxSQLNodes`.
- **Read-only by construction.** Every request is a `GET` to a fixed
  `/api/v1` path; identifiers must match
  `^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`, numeric IDs are non-negative, and
  `WriteToolNames()` is an allocated empty slice. Redirects are not followed and
  no retry/debug/CURL logging exists.
- **Auth precedence.** Fixed headers, then forced
  `Accept: application/json`, then Basic when configured, then Bearer last.
  Resty applies Basic before token, so Bearer wins; fixed `Authorization`
  headers are overridden. No Kerberos/SPNEGO: use an authenticating reverse
  proxy.
- **Bounds before parsing.** `SetResponseBodyLimit(int)` caps the
  **uncompressed** body (default 16 MiB, max 64 MiB). `SetDoNotParseResponse`,
  `SetOutput`, `SetResult` and `SetError` are deliberately unused because they
  would bypass the cap or hide transport errors. Oversize maps to
  `ErrorKindResponseTooLarge`; partial bodies are never decoded.
- **Tool taxonomy.** Discovery (`instance_list`, `application_list`,
  `application_describe`), failure evidence (`job`, `stage_list`,
  `stage_diagnose`, `task_list`), resources/configuration (`executor_list`,
  `environment`), SQL plans (`sql_list`, `sql_describe`) and DStreams
  (`streaming`). Application and stage attempts are distinct identifiers;
  application `completed` is not success.
- **Pagination.** Applications have no offset API: `scanLimit` bounds the scan,
  `scanLimitReached` is a heuristic. Tasks and SQL expose `nextOffset` only when
  the raw SHS page is full, so one empty final page is possible. SQL filtering
  is page-local; pagination follows raw rows.
- **Diagnosis.** `stage_diagnose` issues at most four sequential calls: the
  stage attempt with summaries, a `taskSummary` fallback only when the embedded
  distribution is absent (404 = pending, `source: none`), then `-runtime`
  success and failed samples. Quantiles are zipped by index with warnings for
  short arrays; ratios are `null` on zero/missing denominators; failure groups
  are sample-scoped.
- **Redaction and errors.** Remote error bodies, normalized configuration,
  task/stage/streaming error text, SQL descriptions/plans/metrics and
  environment values pass through `libs/toolkit/redact` (`Text`, `Literals`,
  `Map`, `IsSensitiveKey`) and per-field caps. 401/403 use fixed messages with
  no body. `IsHTTPStatus` / `IsResponseBodyTooLarge` avoid string matching.
- **Comparisons without fan-out.** There is no compare tool. The agent repeats
  the deterministic calls for each side, aligns attempt/workload scope, fixed
  quantiles and units, and compares AQE initial/final views only when explicit
  `== Initial Plan ==` / `== Final Plan ==` markers exist.

### 3.2 `github` — the intentional local-clone trust model (SEC-004)

`components/tool/github` is deliberately split in two halves:

| Half | Tools | Gate |
|---|---|---|
| remote API (the outside world) | `issue_*`, `pr_*`, `release_create`, `branch_create`, `repo_settings_update`, `webhook_upsert`, `commit_push`, … | gated write tools (`WriteToolNames()`) |
| local session clone (scratch space) | `repo_clone`, `repo_pull`, `file_write`, `file_edit`, `file_delete`, `file_copy`, `file_move`, `branch_checkout` | **intentionally ungated** |

**The design decision.** The clone lives under the session workspace
(`libs/toolkit/workspace`), is discarded with the session, and reaches a remote
**only** through `github_commit_push` — the single gated persistence point.
Gating the eight local mutations would not add security: the agent can produce
the same bytes through `shell_exec` inside the same sandbox, and the repository
content is model-controlled anyway, so the only trustworthy decision is the one
taken *at push time* (diff review + host authorization). What the tools do
guarantee is **confinement**: `fileutil.ValidateRelativePath` /
`ResolveSymlinkSafe` keep every write inside the session clone, and `.git` paths
are rejected.

```mermaid
flowchart LR
    LLM["model"] --> CLONE["github_repo_clone / repo_pull<br/>(ungated, network read)"]
    LLM --> LOCAL["github_file_write / edit / delete / copy / move<br/>github_branch_checkout<br/>(ungated — session clone only)"]
    LOCAL --> WS[("session clone<br/>workspace.Store")]
    CLONE --> WS
    WS --> PUSH{"github_commit_push<br/>GATED: Policy → dry-run → confirmed → ExecutionAuthorizer"}
    PUSH -- allow --> REMOTE[("GitHub remote")]
    PUSH -- deny --> REJ["rejected + audit(rejected)"]
```

`TestLocalMutationToolsAreIntentionallyUngated` pins the contract: those eight
tools stay in the read-only set **and** out of `WriteToolNames()`. Changing this
list means changing the trust model — the MCP server operators rely on it.

### 3.3 `websearch` — SSRF-hardened `web_fetch` (SEC-006)

`components/tool/websearch` resolves the destination itself and then dials the
**validated IP**, so DNS rebinding between the pre-flight check and the
connection cannot redirect the request into the local network:

- `checkSSRF` uses `net.ParseIP` for literal IPs and `egress.IsBlockedIP`
  semantics; hostnames go through `egress.ResolveAndValidateHostFunc` with the
  package (`Config.Resolver`) or system resolver — *every* returned address must
  be public, otherwise the call fails closed.
- The transport's `DialContext` resolves again and dials a pinned, validated
  address (`ssrfSafeDialer`), so the TCP connection cannot land on a
  re-resolved private IP.
- Redirects are re-evaluated by `ssrfRedirectPolicy` (max 10 hops, scheme +
  host + IP revalidated on every hop).
- Blocked ranges are shared with the egress proxy: RFC1918, loopback,
  link-local (incl. `169.254.169.254`), IPv6 ULA/link-local, CGNAT, unspecified
  and the other reserved blocks (`egress.BlockedIPRanges`).
- **Proxy policy.** An environment `HTTP(S)_PROXY` would resolve the real
  destination and defeat both checks, so with SSRF protection on, `getHTTPClient`
  refuses to build a client when a proxy is configured **unless**
  `Config.AllowProxy=true`. Set that flag only when the proxy is itself an
  egress-enforcing proxy (`libs/toolkit/egress`).
- `Config.HTTPClient` is the escape hatch for a caller-supplied transport: it
  then owns SSRF protection entirely. `Config.SkipSSRFCheck` is test-only.

### 3.4 `document/loader/github` — host allowlist, per-host credentials (SEC-002)

`NewGithubLoaderWithConfig(ctx, &github.LoaderConfig{…})` wraps the eino URL
loader so the GitHub PAT can never be exfiltrated to an attacker-chosen host:

| Field | Meaning |
|---|---|
| `Token` | PAT for the default GitHub hosts (`api.github.com`, `raw.githubusercontent.com`) |
| `GHESHost` / `GHESHostToken` | optional GitHub Enterprise Server host and its own token |
| `AllowedHosts` | replaces the default allowlist (hostnames only, validated by `validate.Struct`) |
| `Client` | optional caller-supplied client; when nil a hardened one is built |

Rejected before any request: non-HTTPS schemes, hosts outside the allowlist,
URL `userinfo` (`https://user@host/…`), and non-443 ports. The hardened client
has a 60 s timeout, a 10-redirect budget and a `CheckRedirect` hook that
revalidates every destination and **rebinds the credential to the new host**
(dropping it when the host left the allowlist). `tokenForHost` keeps the GHES
token and the github.com token strictly separate. `NewGithubLoader(ctx, token)`
is the two-argument convenience wrapper.

### 3.5 Credential redaction in error bodies — `grafana` / `copilot` (SEC-007)

Upstream error bodies are attacker-influenced text: a proxy or a malicious
endpoint can echo the credentials it received. `components/tool/grafana`
(`(*grafanaClient).errorSecrets`) and `components/model/copilot`
(`errorSecrets`, `redactErrorBody`) therefore run
`redact.CredentialLiterals(username, password, bearerToken)` over the body
**before** it is truncated and before it reaches an error message or a log line.
`CredentialLiterals(username, password, bearerToken)` returns the raw values
plus their derived forms (`Bearer <token>`, `base64(user:password)` and
`Basic <base64>`), and `redact.Literals` scrubs them longest first so a secret
that contains another secret is not partially left behind, replacing each with
`redact.Placeholder` (`[REDACTED]`). Truncation happens afterwards, so a
partially redacted body is never emitted.


---

## 4. Safety / approval / mutation machinery

Three layers, all reused by the MCP servers in `webcenter-fr/go-mcp-platform`. The core invariant:
**real execution of a write tool requires host-app authorization carried in
`context.Context` — never the model-supplied `confirmed=true` argument.**

### 4.1 `libs/toolkit/safety` — shared primitives

| File | Contents |
|---|---|
| `types.go` | `OperationType` (create/update/delete/sync/exec), `Phase` (`read`/`dry-run`/`execute`/`rejected`), `MutabilityLevel` |
| `audit.go` | `AuditEvent{Timestamp, ToolName, CallID, Phase, Operation, Arguments, Result, Error, PolicyPass, Metadata, ApprovalID, ApproverSub, JTI, Decision, Policy, ArgsHash, ArgsTruncated}`, `AuditSink` interface, `AuditSinkFunc`, `LogSink` (logrus), `ChannelSink` (buffered, non-blocking) |
| `policy.go` | `Policy` interface (`Evaluate(ctx, toolName, params)`), `CELPolicy` + `CELRule{Name, Expression, ToolNames}` (cel-go), `PolicyChain` (first failure stops) |
| `gate.go` | `GateParams{DryRun, Confirmed}`, `ExtractGateParams(rawJSON)`, `NewWriteToolSet(names)`, `ShouldGateWithAuthorization(ctx, toolName, writeTools, gp, args, auth)`, `GateExecution(ctx, toolName, gp, args, auth) (context.Context, error)` (§4.5), `ErrGateRequired`, `DryRunGuidance` (exported guidance text appended to dry-run results) |
| `classify.go` | argv command classifier (§4.5): `CommandClass` (`CommandSafe`, `CommandGated` — the zero value, so anything unclassified is gated), `ClassifyCommand(argv)`, `ClassifyPipeline(argvs)`, `SafeCommandNames()`, the read-only allowlist and its per-command argument rules |
| `authorization.go` | `ExecutionAuthorizer` interface (`AuthorizeExecute(ctx, toolName, args) error` — MUST derive the decision from server-side state, never from args), `ErrExecutionNotAuthorized` (fail-closed sentinel), `WithExecutionAuthorized(ctx, toolName)`, `ExecutionAuthorizedFor(ctx, toolName)` |
| `ownership.go` | `CheckOwnership(obj)` — detects managed-by annotations (ArgoCD, Helm, Flux, kubectl) and controller owner references |
| `blocklist.go` | robust command blocklist helpers (shell tool) |

**Gate rules** (`ShouldGateWithAuthorization`), in order:

1. Read-only tool (not in `writeTools`) → allow.
2. `DryRun` → allow (previews are safe; see the `WriteToolNames` contract).
3. Not `Confirmed` → `ErrGateRequired` (the model must dry-run first).
4. `Confirmed` and `auth == nil` → `ErrExecutionNotAuthorized` (**fail closed**).
5. `Confirmed` and the authorizer denies → the authorizer's error, wrapped with
   the tool name (`errors.Is`/`errors.As` preserved).
6. Otherwise → allow.

### 4.2 `libs/toolkit/confirm` — per-tool second layer

```go
confirm.RequireConfirmationCtx(ctx, toolName, dryRun, confirmed bool) error
confirm.RequireConfirmationForActionCtx(ctx, toolName, action string, confirmed bool) error
```

Every write tool calls one of these at the top of its `Invoke`. When executing
(`dryRun=false, confirmed=true`), they additionally require
`safety.ExecutionAuthorizedFor(ctx, toolName)` — so a tool invoked **directly**
(outside the middleware) is also protected. Defense in depth: even if the
middleware wrapper is bypassed, the tool itself refuses.

### 4.3 `components/middleware/safety` — the adk middleware

An `adk.ChatModelAgentMiddleware` (embeds `*adk.BaseChatModelAgentMiddleware`)
registered on `adk.ChatModelAgentConfig.Handlers`:

```go
type Config struct {
    WriteToolNames        []string                    // write/mutative tools (gate applies)
    AuditSink             safety.AuditSink            // default LogSink; receives EVERY call
    Policy                safety.Policy               // CEL; evaluated for ALL calls
    ExecutionAuthorizer   safety.ExecutionAuthorizer  // gates real execution; nil ⇒ dry-run only
    AllowModelConfirmation bool                       // INSECURE escape hatch (tests/sandboxes only)
    CheckOwnership        bool                        // reserved
}
```

It wraps all four tool-call hooks (`WrapInvokableToolCall`,
`WrapStreamableToolCall`, `WrapEnhancedInvokableToolCall`,
`WrapEnhancedStreamableToolCall`) and passes `WrapModel` through. Per call:
**policy → gate → endpoint → audit**; dry-run results get `DryRunGuidance`
appended; on authorization it marks the ctx with
`safety.WithExecutionAuthorized(ctx, toolName)` so the per-tool layer passes.

```mermaid
flowchart TD
    CALL["tool call (model-supplied args)"] --> POL{"Policy.Evaluate<br/>(all calls)"}
    POL -- deny --> REJ["reject + audit(rejected, policyPass=false)"]
    POL -- pass --> ISW{"write tool?"}
    ISW -- no --> RUN["execute + audit(read)"]
    ISW -- yes --> GP["ExtractGateParams<br/>{dryRun, confirmed}"]
    GP --> G{"ShouldGateWithAuthorization"}
    G -- "dryRun=true" --> DRY["execute preview + DryRunGuidance<br/>audit(dry-run)"]
    G -- "neither" --> GREJ["ErrGateRequired + audit(rejected)"]
    G -- "confirmed=true, no authorizer" --> NA["ErrExecutionNotAuthorized (fail closed)"]
    G -- "confirmed=true, authorizer denies" --> DENY["deny + audit(rejected)"]
    G -- "confirmed=true, authorizer allows" --> MARK["ctx = WithExecutionAuthorized(ctx, toolName)"]
    MARK --> RUN2["execute + audit(execute)"]
    RUN2 --> SECOND["tool's confirm.RequireConfirmationCtx<br/>re-checks ExecutionAuthorizedFor(ctx, toolName)"]
```

### 4.4 The trust boundary (why the LLM cannot self-approve)

| Channel | Controlled by | Trusted as authorization? |
|---|---|---|
| Tool arguments (incl. `confirmed=true`) | LLM | **No** — `confirmed=true` only *triggers* the authorizer |
| Conversation text (« the user said yes ») | LLM | **No** — approval is never read from chat text |
| `ExecutionAuthorizer` decision | Host app (server-side state: approval store, signed token, operator policy) | **Yes — the only approval source** |
| `context.Context` grant | Server only | Yes — the model cannot write to ctx |

`AllowModelConfirmation` is deliberately **not** used in production paths; the
MCP servers in `webcenter-fr/go-mcp-platform` do not wire it at all.

### 4.5 Conditional gating for `shell_exec` / `pipe_exec` (argv classification)

Treating *every* command as mutating is unusable: a single `ls` would need a
dry-run, a `confirmed=true` and a host authorization, so the model routes around
the gate instead of using it. Since the security audit of 2026-12-23 the gate is
**conditional** — provably read-only commands execute directly, everything else
keeps the full gate (rules 3–6 of §4.1).

**Why argv classification is sound.** Both shell backends exec an argv vector
directly: Kubernetes prefixes `"/usr/bin/env --chdir=<dir> --"`, Dagger uses
`WithExec`; there is no shell. `>`, `|`, `;`, `&&`, `$(…)` and backticks inside
an argument are literal argument *text*, never operators, so a read-only command
cannot write a file, exec another program or open a socket through shell syntax.
Only commands that do it themselves (`tee`, `-delete`, `sed -i`, `curl`,
`git fetch`, …) are dangerous — and all of them are gated. The regex
`CheckBlocklist` still runs on every execution as defense-in-depth; it is **not**
the authorization boundary.

**Allowlist** (`SafeCommandNames()`) — anything absent defaults to
`CommandGated`:

| Group | Commands | Argument rules |
|---|---|---|
| pure readers / filters | `ls dir pwd cat tac head tail nl wc rev expand unexpand fold fmt column paste join comm cut tr diff cmp base64 hexdump od xxd strings jq echo printf yes true false sleep cal ncal which whereis type md5sum sha1sum sha256sum sha512sum file stat du df free uptime uname whoami id groups logname arch tty ps pgrep pidof grep egrep fgrep zcat bzcat xzcat gzcat` | none — unconditional |
| write-capable filters | `sort` (`-o`/`--output` gated), `uniq` (second operand = OUTPUT, gated), `tree` (`-o`/`--file` gated), `yq` (`-i`/`--inplace`/`--split-output` gated), `hostname` (operand or `-F` sets the hostname → gated) | gate the argument forms that write a file or mutate host state |
| pager | `less more` | both backends run with `tty=false`, so the interactive shell escape is inert; `less -o/-O/--log-file` (log-file copy) and every `+cmd` init command (`+!command` shell escape) are additionally gated |
| `env` | | bare `env` only (any argument runs a command or sets a variable) |
| `printenv` | | gated when a requested name looks credential-bearing (`redact.IsSensitiveKey`) |
| `find` | | gated on `-delete -exec -execdir -ok -okdir -fprint -fprint0 -fls -fprintf` |
| `sed` | | conservative segment analysis: gated on `-i`/`--in-place`, on scripts read from a file (`-f`), on the `w`/`W` write command in every form (`w file`, `wfile`, `s/a/b/wfile`, any delimiter) and on GNU sed's `e` command / `s///e` flag (shell execution). Only simple `s`/`y` scripts with read-only flags (`[0-9gGpPiImM]`) plus a small read-only command set (`p P d D n N g G h H x z = l F q b t T :`) are safe |
| `tar` | | safe for list mode and create-to-stdout only (`-f -`); a create with a real `-f` target writes a file and is gated, as are `--checkpoint-action`, `--use-compress-program`, `-I`, `--rmt-command` and `--rsh-command` (they execute programs) |
| `rg` | | gated on `--pre` / `--pre-glob` (executes a preprocessor) |
| `top` | | safe only as `-b`/`--batch-mode` with a bounded `--iterations` |
| `git` | | read-only subcommands only (`status diff log show ls-files blame rev-parse describe shortlog grep cat-file rev-list count-objects name-rev merge-base verify-tag whatchanged`) plus `remote -v`, list-only `branch`/`tag` (bare or `--list` patterns; a bare name creates a ref → gated) and `config --get*`; `git grep -O/--open-files-in-pager` executes the pager → gated — `fetch` writes `.git` and is gated |

`argv[0]` may be a bare name or an absolute path inside the trusted system
directories (`/bin/`, `/usr/bin/`, `/sbin/`, `/usr/sbin/`, `/usr/local/bin/`).
Anything else (`./ls`, `/workspace/ls`, `/usr/bin/x/y`) is gated: the model
could have placed that binary.

**`GateExecution`** (`libs/toolkit/safety/gate.go`) is the helper both tools
call for a gated call, in order:

1. `gp.DryRun` → allow (a preview never touches the world).
2. not `gp.Confirmed` → `ErrGateRequired`.
3. `ExecutionAuthorizedFor(ctx, toolName)` → already granted, allow.
4. real execution: `auth == nil` ⇒ `ErrExecutionNotAuthorized` (**fail closed**);
   the authorizer denies ⇒ its error, wrapped with the tool name; it allows ⇒
   `ctx = WithExecutionAuthorized(ctx, toolName)`.

It receives the full `json.RawMessage` of the tool params, so the host
authorizer sees the exact argv / pipeline — approvals must be bound to that
hash plus the call ID and a short TTL.

**Conditional gating contract.** `shell_exec` and `pipe_exec` are no longer
listed in `WriteToolNames()`: the middleware only gates what a tool declares as
a write tool, and these two now decide per call. They gate themselves **after**
the blocklist and **before** the first side effect:

* `shell_exec`: `ClassifyCommand(params.Command)` — `CommandSafe` runs, otherwise
  `GateExecution(ctx, "shell_exec", …)`.
* `pipe_exec`: `ClassifyPipeline(steps)` — the pipeline is gated when **at least
  one step** is gated (worst-of); a write-capable step is additionally checked
  against `ExecutionAuthorizedFor(ctx, "pipe_exec")`, so one approval covers the
  whole pipeline exactly once and no step is silently downgraded.

```mermaid
flowchart TD
    CALL["shell_exec / pipe_exec call"] --> MW["middleware: audit + Policy.Evaluate (all calls)"]
    MW --> CLS{"ClassifyCommand /<br/>ClassifyPipeline"}
    CLS -- safe --> RUN["execute + audit(read)"]
    CLS -- gated --> DRY{"dryRun?"}
    DRY -- yes --> PREV["preview: class=... , confirmationRequired=true<br/>audit(dry-run)"]
    DRY -- no --> CONF{"confirmed?"}
    CONF -- no --> REQ["ErrGateRequired"]
    CONF -- yes --> AUTH{"ExecutionAuthorizer<br/>(nil ⇒ fail closed)"}
    AUTH -- "deny" --> NA["ErrExecutionNotAuthorized"]
    AUTH -- "allow" --> MARK["ctx = WithExecutionAuthorized(ctx, toolName)"]
    MARK --> RUN2["execute + audit(execute)"]
```

Host responsibilities: wire `Config.ExecutionAuthorizer` (a `nil` authorizer
means "dry-run only"), bind an approval to the args hash + call ID with a short
TTL, and audit denials. The classifier decides *which call needs a human*; it is
never the approval itself.

---

## 5. Conversation memory (history) — `components/memory`

Cross-request conversation storage, independent of adk (except `runner`).

### 5.1 Core — `memory.go`, `conversation.go`, `markers.go`

```go
type Memory interface {
    GetConversation(userId, id string, createIfNotExist bool) (Conversation, error)
    ListConversations(userId string) ([]string, error)
    DeleteConversation(userId, id string) error
}
type Conversation interface {
    Append(msg *schema.Message)
    GetFullMessages() []*schema.Message
    GetMessages() []*schema.Message
    Load() error
    Save(msg *schema.Message) error
    AppendSummary(summary *schema.Message)
    GetWindow(budget int) []*schema.Message
    CountTokens() int
    LastSummaryIndex() int
    GetActivities() []json.RawMessage
    SetActivities(raw []json.RawMessage)
    GetUpdatedAt() string
}
```

- **Windowing:** `SelectWindow(msgs, count, budget, maxWindowTokens)` — returns
  `[last summary + following messages]` bounded by a token budget; binary-search
  trimming (O(log N) count calls); always preserves the leading summary and the
  last message.
- **Markers** (boolean `Extra` markers): `SummaryMarkerKey`
  (`IsSummary`/`NewSummaryMessage`), `IncompleteMarkerKey`
  (`MarkIncomplete`/`IsIncomplete` — generation was interrupted), `EphemeralMarkerKey`
  (`NewEphemeralMessage`/`IsEphemeral` — streamed but never persisted).
- `TokenCounter` = alias of `libs/counter.TokenCounter`
  (`DefaultTokenCounter` ≈ 4 chars/token).

### 5.2 Backends

- **`memory/file`** — JSONL file-backed `memory.Memory`; one file per conversation
  at `<dir>/<userId>/<id>.jsonl`, activities in a sibling `.activities` file.
  `FileMemoryConfig{Dir, MaxWindowSize, TokenCounter, MaxWindowTokens}`.
- **`memory/opensearch`** — OpenSearch-backed `memory.Memory`; one document per
  conversation, doc ID `{userId}:{conversationId}`, full-document upsert on
  `Append`, auto-creates the index. `Config{URLs, Username, Password,
  TLSSkipVerify, IndexName, MaxWindowSize, MaxWindowTokens, TokenCounter}`.
  Uses `libs/toolkit/osclient.New`.

**Path-traversal hardening (SEC-009).** Both ids come from untrusted callers (an
HTTP API, an LLM tool argument) and are used as path segments, so every backend
validates them with `memory.ValidateIDSegment(kind, value)` **before any
filesystem or network access**. Rejected: `""`, `.`, `..`, any `..` substring,
`/` and `\`, absolute paths, NUL/control characters, and values longer than
`MaxIDLength` (128 bytes). `FileMemory` additionally opens its directory once
with `os.OpenRoot` and performs every operation through that `*os.Root`
(`root.Stat/MkdirAll/WriteFile/OpenFile/ReadFile/Remove`, plus
`fs.ReadDir(root.FS(), userDir)` for listings), so even a symlink planted inside
a tenant directory cannot escape the root. Conversation file paths are stored
*root-relative* (`<userId>/<id>.jsonl`).

### 5.3 Session lifecycle — `memory/session`

```go
type Config struct {
    Memory            memory.Memory          // required
    Summarizer        Summarizer             // = libs/summarizer.Summarizer
    CondenseThreshold int                    // token threshold for condensation
    WindowBudget      int
    TokenCounter      memory.TokenCounter
}
sm, _ := session.NewSessionManager(cfg)
turn, _ := sm.BeginTurn(userId, conversationId, userMsg)   // locks the session (ref-counted)
msgs := turn.Window(budget)                                // [last summary + tail]
condensed, _ := turn.Condense(ctx)                         // optional anchored summary at threshold
// ... run the agent ...
turn.CommitAssistant(assistantMsg)                         // persists user + answer, releases lock
turn.Discard()                                             // drops the pending user message
```

`BeginTurn`, `ListConversations` and `DeleteConversation` call
`memory.ValidateIDSegment` on both ids before delegating to the store, which
protects non-file backends (OpenSearch, …) exactly like `FileMemory`.

`Turn` is the unit of work between two requests: `BeginTurn → [Condense] →
Window → agent run → CommitAssistant | Discard`. Condensation is **non-destructive**
(anchored summary message with `SummaryMarkerKey`), interoperable with
`contextopt` (`trimBeforeLastSummary`).

### 5.4 adk bridge — `memory/runner`

```go
type Config struct {
    Turn       *session.Turn                        // required; the bridge owns it
    Iterator   *adk.AsyncIterator[*adk.AgentEvent]  // required; from adk.Runner.Run
    Predicate  MessagePredicate                     // default: assistant-only
    OnError    func(err error) *schema.Message      // ephemeral notice (streamed, not persisted)
    OnSkip     func(event *adk.AgentEvent)           // debug/trace observer
    BufferSize int                                  // default 1000
}
stream, _ := runner.Run(cfg)   // *schema.StreamReader[*schema.Message] to forward to the client
```

`Run` splits the adk event iterator over one duplicated stream
(`schema.Pipe` + `Copy(2)`): a **proxy** goroutine streams selected assistant
messages to the caller; a **persistence** goroutine drains the second copy,
concatenates the full answer (`schema.ConcatMessages`), and commits it through
the `Turn`. Guarantees:

- **no-dangling-user:** if no assistant content is produced, the turn is
  `Discard()`ed (the pending user message is never persisted alone).
- **incomplete:** an iterator error or truncated stream tags the committed answer
  with `memory.MarkIncomplete`.
- **ephemeral:** `OnError` notices (`memory.NewEphemeralMessage`) are streamed but
  not persisted; tool-call messages are excluded from persistence.
- The run is driven under `context.Background()` so a client disconnect neither
  aborts generation nor persistence.

Predicates: `runner.Role(schema.Assistant)`, `runner.AgentRole(name, role)`,
`runner.And/Or/Not(...)`.

```mermaid
sequenceDiagram
    participant App as Application
    participant SM as session.SessionManager
    participant R as adk.Runner
    participant BR as memory/runner bridge
    participant T as session.Turn
    App->>SM: BeginTurn(userId, convId, userMsg)
    SM-->>App: Turn (locked)
    App->>T: Window(budget) / Condense(ctx)
    App->>R: Run(messages)
    R-->>App: AsyncIterator[AgentEvent]
    App->>BR: runner.Run({Turn, Iterator})
    par proxy (stream to client)
        BR-->>App: StreamReader[Message] chunks
    and persist
        BR->>T: CommitAssistant(concat answer) / Discard()
    end
```

---

## 6. Context compaction — `components/middleware/contextopt` + `libs/contentcomp`

Keeps long histories under the model's context window. The core `Optimizer` is
**pure** (no LLM, no I/O); LLM access enters only through the optional
`Summarizer`.

### 6.1 `contextopt.Optimizer`

```go
type Config struct {
    ContextLimit          int                     // model total context window (tokens)
    MaxInputTokens        int                     // >0 takes precedence over ContextLimit-ReservedTokens
    ReservedTokens        int                     // output buffer, default 20_000
    TailTurns             int                     // most-recent turns preserved verbatim, default 2
    PreserveRecentTokens  int                     // tail token budget, default clamp(usable*0.25, 2k, 8k)
    PruneToolOutputs      bool
    PruneProtectTokens    int                     // protected recent window, default 40_000
    PruneMinimum          int                     // min eligible tokens before pruning, default 20_000
    ToolOutputMaxChars    int                     // default 2_000
    ProtectedTools        []string                // never pruned
    TokenCounter          memory.TokenCounter     // default memory.DefaultTokenCounter
    Summarizer            Summarizer              // LLM-backed compaction on overflow; nil disables
    Backend               contentcomp.Store       // reversible prune (content-addressed offload)
    ContentCompressors    []contentcomp.Compressor // deterministic, applied before truncation
    VolatileCheck         bool                    // warn-only volatile-token detection
    VolatileObserver      func(context.Context, VolatileFinding)
    VerbositySteer        string                  // appended to first system message (cache-safe)
}
opt, _ := contextopt.NewOptimizer(cfg)
msgs, _ := opt.Optimize(ctx, msgs)
overflow := opt.IsOverflow(msgs)
orig, _ := opt.RestorePruned(ctx, prunedMsg)
```

Pipeline (`Optimize`), cheapest-first:

1. **trim** everything before the last summary (`trimBeforeLastSummary`);
2. **volatile check** (warn-only: ISO-8601 timestamps, UUIDs, `*_id` fields in the
   cached prefix);
3. **lossless content compression** of tool outputs (`ContentCompressors`);
4. **prune** stale tool outputs beyond the protected window (reversible when
   `Backend` is set — original offloaded, handle in `Extra[PruneRefKey]`);
5. **on overflow with a Summarizer:** replace the summarizable head with an
   anchored summary (`memory.NewSummaryMessage`) and keep the verbatim tail;
6. **verbosity steer** (append-only to the first system message).

Markers: `PruneMarkerKey`, `PruneRefKey`, `CompressedMarkerKey` (idempotence across
turns). Never mutates input messages (clones only changed ones).

### 6.2 Two surfaces over the same optimizer

- **`contextopt.Middleware`** — an `adk.ChatModelAgentMiddleware` rewriting
  `state.Messages` in `BeforeModelRewriteState` (intra-run, every model call).
- **`contextopt.ChatModel` / `contextopt.ToolCallingChatModel`** —
  `model.BaseChatModel` decorators optimizing the input before
  `Generate`/`Stream` (compose-level, portable outside adk).

### 6.3 `libs/contentcomp` — deterministic compressors

```go
type Ref struct { Key string; Size int }              // content-addressed handle
type Store interface { Put(ctx, content string) (Ref, error); Get(ctx, Ref) (string, error) }
type Compressor interface { Name() string; Compress(ctx, content string) (out string, changed bool, err error) }
contentcomp.NewMemoryStore()                          // in-memory Store
```

Design constraints: **determinism** (pure functions, byte-stable prompt-cache
prefix) and **reversibility** (lossy reductions move original bytes behind a
`Ref`/`Store`, never discard them).

- **`jsoncrush`** — lossless crush of JSON arrays of objects: hoists keys common
  to every row into a shared `_defaults` block; opt-in lossy stage offloads
  high-entropy columns behind Store handles. `Crush`, `Expand`, `ExpandWithStore`,
  `IsCrushed`, `NewCompressor()`.
- **`shellout`** — declarative pattern-table compaction of noisy CLI/log/diff
  output (progress bars, CR redraws, blank runs, repeated lines); unmatched
  content passes through byte-identically. `Compress`, `NewCompressor()`,
  `DefaultPatterns()`.

### 6.4 `libs/summarizer` — summarization abstraction

```go
type Summarizer interface {
    Summarize(ctx context.Context, history []*schema.Message, previousSummary string) (string, error)
}
type SummarizerFunc func(...) // adapter
```

`contextopt.NewModelSummarizer(model, opts...)` builds an LLM-backed
`Summarizer` (embedded `prompts/summary_template.md`); `session.Summarizer` and
`contextopt.Summarizer` are aliases of the same interface, so one instance feeds
both. **Anti-double-cost invariant:** share the same `TokenCounter` across
`session.Config`, the memory store, and the contextopt middleware, and keep
`WindowBudget ≤` the middleware's usable window.

```mermaid
flowchart LR
    H["history []*schema.Message"] --> TRIM["trim before last summary"]
    TRIM --> VOL["volatile check (warn-only)"]
    VOL --> COMP["content compressors<br/>(jsoncrush, shellout)"]
    COMP --> PRUNE{"PruneToolOutputs?"}
    PRUNE -- yes --> P["prune stale tool outputs<br/>(reversible via Backend)"]
    PRUNE -- no --> OV{"IsOverflow?"}
    P --> OV
    OV -- no --> STEER["verbosity steer → model"]
    OV -- "yes + Summarizer" --> SUM["LLM summarize head<br/>+ anchored summary + verbatim tail"]
    SUM --> STEER
    OV -- "yes, no Summarizer" --> STEER
```

---

### 6.5 Immediate offload vs later compaction

Two different problems share the same store:

| Layer | Trigger | Effect |
|---|---|---|
| `workspace.NewOffloadMiddleware` (upstream `adk/middlewares/reduction`) | right after a tool call returns | a result above `MaxInlineBytes` is written to `outputs/trunc/<tool>/<hash>.txt` and replaced by a bounded preview plus the relative path |
| `contextopt` (this section) | before the next model call, when the window is under pressure | compresses and prunes history; with `Config.Backend` the original is kept at `content/sha256/<hex>` and recoverable via `RestorePruned` |

Offload answers "this single result is too big to carry"; compaction answers
"the accumulated history no longer fits". Keeping both, with reduction's
historical clear phase disabled (`SkipClear: true`), avoids two competing
pruning policies. Pruning stays reversible because the same `workspace.Store`
satisfies `contentcomp.Store`.

```mermaid
flowchart LR
    T["tool result"] --> R{"reduction<br/>len > MaxInlineBytes?"}
    R -->|no| INLINE["keep inline"]
    R -->|yes| SPILL["Store.Write<br/>outputs/trunc/..." ]
    SPILL --> PREVIEW["preview + relative path"]
    INLINE --> H["history"]
    PREVIEW --> H
    H --> C{"contextopt<br/>window pressure?"}
    C -->|no| MODEL["model call"]
    C -->|yes| PRUNE["compress / prune<br/>Store.Put content/sha256/..."]
    PRUNE --> MODEL
    MODEL --> FR["file_read(path, line range)"]
    FR --> H
```

## 7. Cost saving & observability

### 7.1 `callbacks/activity` — the live activity stream

A Kilocode-style typed event bus bridging eino component lifecycle into a
transport-agnostic event stream (fan-out to UIs over SSE or anything else).
Three layers:

1. **Event model** (`event.go`) — `Event{ID, SessionID, Type, Agent, Timestamp, Data}`
   plus the typed payload catalog: `step.started/ended/failed`, `agent.switched`,
   `model.switched`, `prompted`, `text.started/delta/ended`,
   `reasoning.started/delta/ended`, `tool.input.started/delta/ended`,
   `tool.called/progress/success/failed`, `retried`, `compaction.started/delta/ended`,
   `session.ended`. Notable payloads: `StepEnded{Finish, Cost, Tokens, Estimated}`,
   `Tokens{Input, Output, Reasoning, Cache{Read, Write}}`,
   `SessionEnded{Duration, Cost, Steps, Tools}`. `MarshalSSEData(e)` renders the
   SSE `data:` body (merges the `agent` key into the payload).
2. **Bus** (`bus.go`) — in-memory per-session fan-out with bounded ring-buffer
   replay for `Last-Event-ID`:
   ```go
   type Bus interface {
       Publish(ctx context.Context, e Event)
       Subscribe(ctx context.Context, sessionID, lastEventID string) (<-chan Event, func())
       Replay(sessionID string) ([]Event, error)
       Close() error
   }
   // Config{BufferSize(256), SubscriberQueueSize(64), SlowPolicy(DropEvent|DropSubscriber), MaxSessions(4096), Clock}
   // HasSubscribers(sessionID) bool  (SubscriberCounter)
   ```
3. **Producer** (`handler.go`) — `Handler` implements `callbacks.Handler` +
   `callbacks.TimingChecker`, translating model/tool lifecycle into events:
   `OnStart/OnEnd/OnError/OnStartWithStreamInput/OnEndWithStreamOutput` +
   `Needed` (skips expensive stream timings when the bus has no subscribers).
   ```go
   type Pricer interface { Cost(model string, t Tokens) float64 }
   type TokenCounter func(msgs []*schema.Message) int
   h := activity.NewHandlerWithConfig(bus, activity.WithPricer(pricer), activity.WithTokenCounter(tc))
   callbacks.AppendGlobalHandlers(h)            // or compose.WithCallbacks(h)
   ```
   Streaming: text deltas, reasoning deltas (started/delta/ended with a
   `ReasoningID`), tool input deltas (with a `CallID`), step end with finish
   reason + usage + cost. When the gateway reports no usage, the
   `TokenCounter` fallback estimates tokens (marked `Estimated: true`).
   Cache accounting flows end to end:
   `usage.PromptTokenDetails.CacheWriteTokens` (provider) → `convUsage` →
   `Tokens.Cache.Write` → `Pricer.Cost` (cache-write rate) → `libs/costtrack`
   totals and metrics. Both cache counters are provider-reported only: when the
   usage details are absent they stay `0`, and the `TokenCounter` fallback never
   invents cache values.
   Session/agent attribution comes from the context: `activity.WithSession(ctx, id)`,
   `activity.WithAgent(ctx, name)`, `activity.WithAgentMeta(ctx, AgentMeta{Name, Model, Description})`
   (see `middleware/agentattr`).

**Cost-saver** (`costsaver.go`): at session end, `SessionSummarizer` replays the
bus into a `SessionSummary{Duration, TotalCost, TotalTokens, Steps, ToolsCalled,
TextOutput, ReasoningContent, FinishReasons, HadFailures}`;
`CompositeComplexityAnalyzer` tries an LLM analysis (`ComplexityAnalyzer`,
embedded prompt) and falls back to a formula (`FallbackComplexityAnalyzer`:
tokens/tool/step factors, ×0.8 on failures, zero floor when no tools) →
`ComplexityAnalysis{ComplexityRatio, HumanTimeSavedSeconds, MoneySavedUSD}`.

**`sse/` subpackage:** Hertz SSE adapter (`sse.NewHandler(cfg)` →
`app.HandlerFunc`) fanning a `Bus` out as `text/event-stream` (session from a
query param, `Last-Event-ID` replay, heartbeats). The only web-framework-dependent
package.

**`metrics/` subpackage:** optional Prometheus collector consuming
`step.ended` events (`llm_tokens_total`, `llm_cost_usd_total`, savings/component
variants, cost-saver gauges).

### 7.2 `libs/costtrack` — the cost facade

```go
type Config struct {
    Bus             activity.Bus
    Resolve         modelsdev.NameResolver
    CatalogHolder   *atomic.Pointer[modelsdev.Catalog]
    PricingProvider string                              // required
    TokenCounter    activity.TokenCounter               // default counter.DefaultTokenCounter
    Savings         activity.ComplexityAnalyzerConfig
    TerminalTypes   []activity.Type                     // default {"answer.ended", "question"}
    Registry        prometheus.Registerer               // default: private registry
    Recorder        Recorder                            // default: PrometheusRecorder
}
tracker, _ := costtrack.NewTracker(ctx, cfg)
callbacks.AppendGlobalHandlers(tracker.ActivityHandler())   // the activity.Handler
tracker.Watch(ctx, sessionID)                               // goroutine per session
snap := tracker.Snapshot(sessionID)                         // real-time per-session + global totals
http.Handle("/metrics", tracker.PrometheusHandler())
```

`Recorder` abstracts the metric backend (nil-receiver safe); the default
`PrometheusRecorder` registers `agent_tasks_total`, `agent_task_cost_usd`,
`llm_compactions_total`, `llm_realtime_cost_usd`, `human_savings_usd_total`,
`llm_cost_savings_usd_total`, `llm_cost_usd_by_component_total` plus the
`metrics.Collector` / `metrics.CostSaverCollector`. `Watch` aggregates real-time
totals per session, and on a terminal event publishes a synthetic
`session.ended` (so the cost-saver path fires) and records task-level metrics.

### 7.3 `libs/counter` & `libs/modelsdev`

- **`counter`**: `TokenCounter func(msgs []*schema.Message) int`;
  `DefaultTokenCounter` ≈ len(content)/4 heuristic (also counts tool-call
  arguments). Used as the fallback everywhere usage is missing.
- **`modelsdev`**: the [models.dev](https://models.dev) catalog — per-model
  context/output limits and USD-per-million-token cost.
  `Load(ctx, LoadOptions)` fetches `api.json` (falls back to the embedded
  snapshot; never errors). `CatalogPricer{Catalog, Resolve}` implements
  `activity.Pricer`: `Cost(gatewayModel, tokens)` and
  `Breakdown(...) (CostBreakdown{Input, Output, CacheRead, CacheWrite, Total, Savings}, ok)`.
  `NameResolver` maps gateway model names → `(provider, id)`; unknown models
  yield `ok=false` (never guesses). `Catalog.Limits` / `Catalog.Usage` are query
  helpers for compaction triggers.

### 7.4 `callbacks/log` & `callbacks/oteltrace`

- **`callbacks/log`** — `callbacks.Handler` logging lifecycle via logrus with
  structured fields (`component`, `component_name`, `component_type`, `agent`);
  chat-model entries add `content`/`reasoning`/`finish_reason`/token usage; tool
  entries add `input`/`output`; content truncated (`maxContentLen=500`,
  `maxInputLen=2000`).
- **`callbacks/oteltrace`** — `callbacks.Handler` + `TimingChecker` recording
  OpenTelemetry spans: `chat_model.generate` (INTERNAL; `gen_ai.request.model`,
  `gen_ai.usage.*`, `gen_ai.response.finish_reason`) and `tool.<name>` (CLIENT;
  `tool.name`); errors via `RecordError` + `codes.Error`; tool I/O redacted by
  default. `Config{TracerProvider, TracerName, SpanKindClient, IncludeToolIO, MaxSpanIO}`.
  Reads `activity.AgentFromContext`/`SessionFromContext` for `agent`/`session.id`
  attributes.

### 7.5 `libs/otelmetrics` — OTel metrics scope

Thin wrapper over the global `MeterProvider`: `NewScope(ctx, *Config)` →
`Scope` with nil-receiver-safe instruments `FloatCounter`, `IntCounter`,
`Histogram`, `Gauge` (observable, backed by a thread-safe value store), plus
`Attrs(kv ...string)`. Components embed a `*Scope` and record metrics that flow
to the host app's exporter.

```mermaid
flowchart LR
    RUN["adk run / compose graph"] --> CB["callbacks.Handler(s)"]
    CB --> ACT["activity.Handler → activity.Bus"]
    CB --> LOG["log.Handler"]
    CB --> OT["oteltrace.Handler"]
    ACT --> SSE["sse adapter (Hertz)"]
    ACT --> MColl["activity/metrics (Prometheus)"]
    ACT --> COST["costtrack.Tracker<br/>(pricer + snapshots + savings)"]
    COST --> PROM["/metrics (Prometheus)"]
    COST --> SNAP["Snapshot(sessionID) real-time"]
    ATTR["middleware/agentattr<br/>WithAgentMeta"] -.-> CB
```

---

## 8. Long-term memory agent — `components/agent/memory`

An `adk.Agent` **decorator** that adds long-term memory around an inner agent:

- **Before each turn:** retrieve relevant memories from a `MemoryStore`
  (BM25/kNN via eino `indexer`/`retriever`) and inject them into the system
  prompt as a marked context message (`NewMemoryContextMessage` /
  `MemoryContextMarkerKey`).
- **After each turn:** an LLM `Extractor` pulls structured memories from the
  exchange and persists them (deterministic IDs `sha256(category+content)[:32]`
  ⇒ re-learning upserts instead of duplicating).
- **Background `Maintainer`:** Jaccard clustering + optional LLM merge for
  compaction, and age-based cleanup.
- **`EndSession`:** compacts session-scoped memories into summaries.

```go
type Config struct {
    InnerAgent             adk.Agent          // required
    Store                  MemoryStore
    Model                  model.BaseChatModel // for extraction
    UserID, SessionID      string              // defaults; overridden by adk.AddSessionValue
    AutoExtract            bool                // default true when Store+Model set
    MaintenanceInterval    time.Duration       // 0 disables the background maintainer
    MaxAge                 time.Duration       // cleanup horizon
    MaxMemoriesPerRetrieve int                 // default 5
    MaxQueryChars          int
    SystemPromptPrefix     string
    Trace                  TraceConfig         // opt-in run-trace extraction
    ExtractTimeout         time.Duration       // default 30s
    AsyncExtract           bool
    RetrieveTopK           int
    QueryMessageFilter     func(*schema.Message) bool
    ShouldRetrieve         func(ctx) bool
    ShouldExtract          func(ctx) bool
}
agent, _ := memory.NewAgent(ctx, cfg)
agent.SetUserID(...) / agent.SetSessionID(...)
agent.EndSession(ctx)
```

- **`Extractor`**: `Extract(ctx, userContent, assistantContent) []ExtractionResult`,
  `ExtractTrace(ctx, userContent, renderedTrace)`, `Summarize(...)`.
  `ExtractionResult{Content, Category, Source, Confidence, Scope}` — results
  filtered to `Confidence >= 0.7`.
- **Categories:** `fact`, `preference`, `learning`, `summary`, `procedure`
  (reusable operational know-how, surfaced first at retrieval). **Sources:**
  `user`, `assistant`, `observation`, `session`.
- **`MemoryStore`**: `indexer.Indexer` + `retriever.Retriever` + `Delete`,
  `DeleteByFilter`, `List`, `Count`. Backends: `agent/memory/file` (JSONL) and
  `agent/memory/opensearch` (BM25 + optional kNN).
- **`Entry`** ⇄ `schema.Document` (`ToDocument` / `EntryFromDocument`); scope is
  folded into the content so BM25 sees it, and kept in metadata.
- **Trace mode** (`trace.go`): `RunTrace []TraceStep{Kind: assistant_text |
  tool_call | tool_result | terminal_answer, Agent, Name, Text}`;
  `RenderTrace(trace, TraceConfig)` (bounded, redaction, keep-priority trimming);
  `TerminalTools` maps tool names → the argument field holding the final answer.

The agent monitors the inner run's event iterator (`adk.AsyncIterator`), copies
streams (`Copy(2)`) to both forward and record, concatenates per-turn chunks
(`schema.ConcatMessages`), and extracts after the run closes (sync by default,
`AsyncExtract` opt-in, detached from the run ctx so cancelled runs are still
learned from).

```mermaid
flowchart TB
    IN["adk.AgentInput"] --> RET["store.Retrieve(userQuery)<br/>(top-K, user-scoped)"]
    RET --> ENR["inject memory context message<br/>into system prompt"]
    ENR --> INNER["inner agent run"]
    INNER --> MON["monitor event stream<br/>(copy streams, record trace)"]
    MON --> EXT{"AutoExtract?"}
    EXT -- yes --> EX["Extractor.Extract / ExtractTrace (LLM)"]
    EX --> ST["store.Store (deterministic IDs)"]
    EXT -- no --> END((end))
    ST --> END
    MAINT["Maintainer (background)<br/>Jaccard cluster → LLM merge → cleanup"] -.-> ST
```

---

## 9. Other agents — `components/agent/profilesupervisor`

`NewProfileSupervisor(ctx, *SupervisorConfig)` builds a **profile supervisor
agent**: one `adk.ChatModelAgent` sub-agent per detected project profile
(golang/node/python/java/rust/php), each backed by a `components/tool/shell`
tool configured with the profile's OCI base image, exposed to a top-level
`profile_supervisor` ChatModelAgent as `adk.NewAgentTool` tools. The supervisor
dynamically selects the right language-specific sub-agent per task
(`EmitInternalEvents: true`). Optionally attaches `components/middleware/safety`
to the supervisor and each sub-agent (write tools default to
`shell.WriteToolNames()`).

The supervisor selects a Dagger image per profile and forwards
`NetworkPolicy`, so it pins `Backend: shell.BackendDagger` in both the
per-profile shell configurations and its own health check. The shell component's
Kubernetes default therefore does not change supervisor behavior, and no
supervisor configuration migration is needed.

```go
type SupervisorConfig struct {
    Model        model.BaseChatModel     // required
    Workdir      string                  // required
    NetworkPolicy *egress.Policy         // SSRF guard for the shell sandboxes
    Profiles     []profile.Profile       // auto-detected if empty
    Resolver     *profile.Resolver
    SafetyCfg    *safety.Config          // optional gate
    SystemPrompt string
}
```

---

## 10. `libs/toolkit` — shared helpers

| Package | Purpose | Key symbols |
|---|---|---|
| `validate` | shared go-playground/validator wrapper; LLM-friendly messages | `Struct(s any) error` |
| `checkup` | connectivity/RBAC probe result types; every component ships `Check()` | `Result{Component, Instance, Status, Error, Message}`, `Results`, `StatusOK/Error/Limited`, `DependencyFailed`, `Merge`, `OK()`, `JSON()` |
| `safety` | safety primitives (§4.1, §4.5) | `ShouldGateWithAuthorization`, `GateExecution`, `ClassifyCommand`, `ClassifyPipeline`, `CommandSafe`/`CommandGated`, `SafeCommandNames`, `ExecutionAuthorizer`, `WithExecutionAuthorized`, `ExecutionAuthorizedFor`, `AuditSink`, `CELPolicy`, `CheckOwnership` |
| `confirm` | per-tool confirmation gate (§4.2) | `RequireConfirmationCtx`, `RequireConfirmationForActionCtx` |
| `toolutil` | shared tool helpers | `NotFoundError(kind, name, known)`, `CloseMatches(name, known, limit)`, `NotFoundWithCandidatesError(kind, name, scope, candidates, searched, nextStep)`, `MaxCandidates`, `EmptyJSONUnmarshaler[T]()`, `SortedKeys[V]` |
| `filter` | regex + JSON-selector filtering for tool output | `CompileMatcher(pattern)`, `Matcher`, `Selector`, `Compile(pattern)` |
| `marshal` | JSON marshaling helpers | `MustMarshal(v)`, `Outputs(outputs)` |
| `strutil` | string helpers | `Truncate`, `StripMarkdownFences`, `ExtractJSONBlock` |
| `redact` | generic best-effort secret redaction shared by tool components: key matching, recursive JSON redaction, configured literal scrubbing (longest literal first), credential-literal derivation, URL/JDBC/query text scrubbing | `Placeholder`, `IsSensitiveKey`, `JSON`, `Map`, `Literals`, `CredentialLiterals`, `Text` |
| `kretry` | retry helper for transient Kubernetes API errors | `Retry(ctx, fn)`, `Do(ctx, backoff, fn)`, `IsTransient(err)`, `DefaultBackoff` |
| `fileutil` | filesystem safety helpers (path validation, symlink rejection CWE-59/22, binary detection, `.git` exclusion) | `ValidateRelativePath`, `ResolveSymlinkSafe`, `IsWithinPath`, `IsBinary`, `RejectDotGitPath`, `ValidateRootDir`, `CopyDir`, `WalkDirFiles`, `SanitizePathSegment`, `SessionDirName`, `SweepStaleDirs` |
| `egress` | policy-driven HTTP/HTTPS egress proxy — « local network forbidden by default » (RFC1918, IPv6 ULA, link-local, loopback, CGNAT, unspecified and cloud-metadata blocks) with allowlist; for Dagger containers — plus the shared blocked-IP semantics reused by every SSRF check | `Policy{AllowHosts, AllowCIDRs, AllowLocalNetwork, DefaultDeny}`, `Policy.Allows(host, ip)`, `Policy.ProxyEnv(proxyURL)`, `NewProxy(ctx, pol)`, `Proxy.Serve(ctx, ln)`, `Proxy.Addr`, `Proxy.EnvVars`, `BlockedIPRanges`, `IsBlockedIP(ip)`, `ResolveAndValidateHost(ctx, resolver, host)`, `ResolveAndValidateHostFunc(ctx, lookup, host)`, `LookupIPFunc` |
| `osclient` | shared constructor for the OpenSearch v4 client across indexer/retriever/loader/memory components | `Config{URLs, Username, Password, TLSSkipVerify}`, `New(ctx, cfg, timeout)` |
| `dagger` | wrapper around the Dagger engine client (OCI containers, shared cache volumes, egress-proxy bindings, workspace mount/export) | `EngineConfig{RegistryAuth, LogOutput, Workdir}`, `NewClient(ctx, cfg)`, `Client.Container(ctx, baseImage, opts...)`, `WithWorkspace/WithWorkdir/WithCacheVolume/WithProfileCaches/WithEgressPolicy/WithUser/WithRegistryAuth`, `Client.EgressProxyService(ctx, pol)`, `ErrEgressProxyUnavailable`, `Client.ExportWorkspace(ctx, container, hostPath)`, `CacheKeyForProfile/Tool`, `CacheMountsForProfile` |
| `workspace` | session workspace: layout for GitHub clones and shell sandboxes (Kubernetes shared volume or Dagger mount), plus a secure artifact `Store` implementing `adk/filesystem.Backend` and `contentcomp.Store`, and the offload middleware factory | `Layout{Root, SessionKey, RequireSession, FallbackSessionSegment}`, `NewLayout`, `SessionDir`, `EnsureSessionDir`, `RepoDir`, `Touch`, `StartGC`, `Exists`, `ResolvePath`; `Config`, `DefaultConfig`, `NewStore`, `Store.ReadFile/WriteFile/Edit/List/Glob/Search/Put/Get/DeleteSessionFor/StartGC/Close`, `ErrSessionRequired/ErrInvalidPath/ErrNotFound/ErrFileTooLarge/ErrQuotaExceeded/ErrBinaryContent/ErrResultTooLarge/ErrClosed`, `NewOffloadMiddleware`, `OffloadConfig`, `CheckStore` |
| `profile` | project-type detection + base-image selection for Dagger-backed shell sandboxes (marker files: go.mod, package.json, pyproject.toml, pom.xml, Cargo.toml, composer.json, …); only used with an explicit `BackendDagger` because the Kubernetes sidecar runs a fixed platform image | `Profile{Name, BaseImage, SystemPrompt, InstallCmd, ToolPresets, Env}`, `Resolver{ImageMap}`, `NewResolver(opts...)`, `Resolver.Resolve(ctx, workdir)`, `DefaultImageMap`, `WithImageOverrides` |

### 10.1 Shell backends: Kubernetes sidecar (default) and Dagger (opt-in)

`components/tool/shell` executes argv-only commands in an isolated backend. The
tool name (`shell_exec`), the parameters, the `RawExec` compositor primitive and
the output contract are the same for both backends.

- `Config.Backend == ""` resolves through `ResolveBackend` to `DefaultBackend`,
  which is `BackendKubernetes`. Dagger is reachable **only** with an explicit
  `shell.BackendDagger`.
- There is **no fallback in either direction**. A missing target, a missing
  in-cluster configuration, or a failed Pod preflight returns an actionable error
  that names the missing Kubernetes piece and the explicit-Dagger alternative; it
  never constructs the other backend.
- Dagger-only settings (`BaseImage`, `Profiles`, `NetworkPolicy`, `CacheKey`,
  `RegistryAuth`, `SessionIdleTTL`) and Dagger-only per-call options (`profile`,
  `persistChanges`, `allowLocalNetwork`) are rejected with
  `ErrUnsupportedBackendOption` on Kubernetes, the empty-backend default
  included.
- On Kubernetes, `Config.Workdir` (or `Workspace.Root`) is the shared volume
  mount and defaults to `/workspace`; the target namespace, Pod and container
  names come from `POD_NAMESPACE`, `POD_NAME`/`HOSTNAME`,
  `SHELL_CONTAINER_NAME` and `AGENT_CONTAINER_NAME` unless configured.

**Transport.** `pods/exec` against one administrator-configured container of one
administrator-configured Pod: a WebSocket executor first, a SPDY executor as a
fallback restricted to upgrade/proxy negotiation failures, one executor per call,
and no automatic retry of a command. `MaxConcurrentExecs` (default 4) bounds
concurrency per tool; stdout and stderr drain into bounded buffers
(`MaxCaptureBytes`, default 1 MiB) that keep reading past the cap and record the
real totals. A non-zero exit status is data: client-go's `utilexec.ExitError`
becomes `execResult.ExitCode` with no Go error, and any other stream failure
returns exit code `-1` with a wrapped error. The working directory comes from
prefixing argv with `/usr/bin/env --chdir=<workspace> --` (no `sh -c`, no `cd`,
no interpolation) after confining the path under the workspace root and rejecting
symlink components. The model never chooses a namespace, Pod, container, image or
identity.

```mermaid
flowchart LR
    M[LLM] -->|shell_exec argv| T[components/tool/shell]
    T -->|blocklist, workspace and option validation| K[Kubernetes API]
    K -->|pods/exec WebSocket or SPDY| S[Shell sidecar container]
    A[Agent container] <-->|same absolute /workspace path| V[(emptyDir or PVC)]
    S <-->|live files| V
    T -.explicit Dagger opt-in.-> D[Dagger engine snapshots]
    S -.no agent env, rootfs or token.-> X[Agent secrets]
    A --- N[Pod network namespace<br/>shared with the sidecar]
    S --- N
```

**Classification and the gate (both backends).** `Invoke` and `InvokeAsStream`
run, in order: `validate.Struct` → `safety.CheckBlocklist` →
`enforceCommandGate` → dry-run → backend dispatch. The classifier (§4.5) is
backend-agnostic — it inspects the argv only — so a safe read-only command runs
without any gate on Kubernetes and on Dagger alike, while a gated command goes
through dry-run + `confirmed` + `ExecutionAuthorizer`, keyed on the tool name
`shell_exec` and bound to the full params JSON (the exact argv). A gated call
that is not authorized therefore never reaches the Kubernetes API or the Dagger
engine. The dry-run preview reports `"class": "safe" | "gated"` plus
`"confirmationRequired": true, "confirmed": <bool>` for gated commands, so the
model learns what it must ask for without seeing a shell.

**`RawExec` is a trusted primitive, never a tool.** `RawExec` executes an argv
in the backend and returns raw bytes for a trusted in-process pipeline (the pipe
tool, the agent compositor). It applies **no** classification, **no** gate and
**no** redaction: every caller must apply `GateExecution` itself when the argv is
model-derived. `components/tool/pipe` is such a caller (§4.5).

**Sidecar isolation (SEC-008).** `checkShellIsolation` (run by `Check` and by the
Pod preflight) refuses any way for the shell container to *read* the agent's
credentials: every `env.valueFrom.secretKeyRef` and
`env.valueFrom.configMapKeyRef`, every `envFrom.secretRef` /
`envFrom.configMapRef`, and any inline `env` whose **name** looks
credential-bearing (`redact.IsSensitiveKey`, e.g. `GH_TOKEN`,
`AWS_SECRET_ACCESS_KEY`) is rejected with `ErrSidecarSecurity`. Secret,
`hostPath`, projected (Secret / service-account token) and every volume other
than the shared workspace plus a private `emptyDir` are rejected too. The
sidecar therefore cannot exfiltrate a token that the agent container legitimately
holds — and `printenv`/`env` in the classifier are safe *because of* this
invariant.

**Storage contract.** The same named volume must be mounted read-write at the
**same absolute path and effective `subPath`** in the agent and shell containers
(normally `/workspace` in both). Access modes constrain nodes and Pods, never
individual containers, so `ReadWriteOnce` and `ReadWriteOncePod` both work for
agent + sidecar in one Pod; `ReadWriteMany` is unnecessary for that topology and
only matters when multiple Pods on different nodes write concurrently.

| Volume type | Agent + sidecar in one Pod | Requires | Survives container restart | Survives Pod deletion |
|---|---|---|---|---|
| `emptyDir` | yes | same named volume, same absolute path, writable ownership (`fsGroup`), optional `sizeLimit` | yes | no |
| `emptyDir{medium: Memory}` | yes | same as `emptyDir` plus a strict size limit; tmpfs writes count against the writer's memory | yes | no |
| PVC `ReadWriteOncePod` | yes | Kubernetes 1.29+ and a CSI driver supporting RWOP | yes | yes, if the PV/PVC is retained |
| PVC `ReadWriteOnce` | yes | an RWO provisioner; all containers of the mounting Pod share it | yes | yes, if retained and reattachable |
| PVC `ReadWriteMany` | yes, but unnecessary | multi-node provisioner | yes | yes |
| `hostPath` | **forbidden** | — | — | — |

Access modes control attachment, not write protection once mounted. A hardened
non-root sidecar with a read-only rootfs cannot write a `root:root 0755` volume,
so the Pod must set a non-zero `securityContext.fsGroup` (`fsGroupChangePolicy:
OnRootMismatch` avoids a recursive chown on every mount; the policy only applies
to volume types with `fsGroup`-controlled ownership, and CSI drivers supporting
`VOLUME_MOUNT_GROUP` may do it themselves). A root-owned or unwritable volume is
a deployment error, not a library bug: `shell.Check` runs `/usr/bin/test -w
<workspace>` and reports `ErrWorkspaceNotWritable` with the path, the exit status
and the `fsGroup`/ownership remediation, without leaking stderr or secret values.

The agent container's own image rootfs and its private `/tmp` are **not** the
shared volume and can never appear in the shell. Shared artifacts go to the
mount; agent-only scratch needs a separate agent-only `emptyDir`, and the
sidecar's `/tmp` is a separate sidecar-only `emptyDir`. Agent, sidecar and
concurrent exec writes are unsynchronized POSIX operations: no locking, no
transaction, no conflict resolution. Workflows that must be ordered are
serialized by the caller (`pipe` already serializes its steps).

**Security contract.** Every exec runs `validateSidecarPod`, which fails closed
with `ErrSidecarNotReady`/`ErrSidecarSecurity`: the Pod is running and not
deleting, the shell container is ready, `shareProcessNamespace`, `hostPID`,
`hostIPC` and `hostNetwork` are all false (a host or shared PID namespace exposes
`/proc/<pid>/root` and `/proc/<pid>/environ`, hence the agent environment,
credentials and token; host IPC/network are host namespaces that bypass the
sidecar contract and Pod egress controls), `automountServiceAccountToken` is
explicitly false, the shell container is non-root with no privilege escalation, a
read-only rootfs, dropped `ALL` capabilities, no added capabilities, a seccomp
profile, no `Secret` env/envFrom/volume (including a Secret projected into a
`projected` volume), no `hostPath`, the Pod has a non-zero `fsGroup`, and both
containers mount the expected volume at the expected path. Env injection is
refused on every channel (SEC-008): `valueFrom.secretKeyRef`,
`valueFrom.configMapKeyRef`, `envFrom.secretRef`, `envFrom.configMapRef`, and
inline `env` values whose **name** looks credential-bearing
(`redact.IsSensitiveKey`) — an operator can no longer hand the shell a token
through a ConfigMap or a literal value, which is what made `printenv`/`env` safe
to classify as read-only (§4.5).

Two mount rules make the token guarantee structural:

- The **shell mounts only `emptyDir`/PVC volumes** — the shared workspace and a
  private scratch directory (normally `/tmp`). Every other source (`Secret`,
  `ConfigMap`, any `projected` volume including a Secret or the service-account
  token, `CSI`, `DownwardAPI`, `hostPath`, NFS, `ephemeral`, `image`) is
  rejected.
- **No container (agent, init, or sidecar) mounts a non-`emptyDir`/PVC volume at
  or under the shared workspace root.** The shell reads that tree, so credential
  material mounted there by any container would be readable by model-directed
  commands. The agent's projected token at
  `/var/run/secrets/kubernetes.io/serviceaccount` is outside the workspace and
  remains valid.

The shell process therefore receives no Kubernetes token: a model-directed
command cannot use the Pod's identity to `kubectl`-edit the current Deployment,
read a Secret, or escalate inside the cluster. The agent's namespaced Role grants
only `get` on `pods` and `create` on `pods/exec` with `resourceNames` pinned to
its own Pod. This is a Pod-spec contract, not an identity sandbox: ambient
cloud/node credentials (instance roles, metadata endpoints, provider CSI secret
drivers reachable from the shell) remain platform concerns and require egress and
identity controls outside this library.

#### Helm integration

`eino-ext` ships **no** Helm chart, library chart or `include` helper: the
manifest below is a documented snippet to copy into a client chart. The reusable
sidecar image and any Helm library chart belong to
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform).
The full copy-pasteable StatefulSet and RBAC live in
[`components/tool/shell/README.md`](../../components/tool/shell/README.md#helm-integration-snippet).

The preflight validates the Pod, not only the container, so the mandatory
Pod-level fields are:

- `automountServiceAccountToken: false`, with the projected token/CA mounted only
  in the agent container at `/var/run/secrets/kubernetes.io/serviceaccount`
  (outside the workspace);
- no `shareProcessNamespace`, `hostPID`, `hostIPC` or `hostNetwork`;
- a non-zero `securityContext.fsGroup` shared by both containers;
- both containers mounting the same `emptyDir` or PVC at `/workspace`, with the
  same empty `subPath`, read-write, and no mount propagation;
- the shell mounting only the workspace and a private `/tmp` `emptyDir`;
- a Role restricted to `get` on `pods` and `create` on `pods/exec` with
  `resourceNames: [<stable-pod-name>]` — a StatefulSet pod name (`agent-0`),
  because a Deployment's random pod names would force widening the Role;
- `POD_NAMESPACE` and `POD_NAME` injected into the agent container, so
  `shell.Config{}` resolves its target from the environment and `Workdir`
  defaults to `/workspace`.

**Tenancy limits.** A same-Pod sidecar isolates the agent's environment and
filesystem, not its network namespace, Pod identity, loopback services or the
other directories of a shared volume. One Pod is one shell trust domain: use
separate Pods and volumes for mutually untrusted tenants, keep unauthenticated
privileged agent APIs off Pod loopback, and remember that an ordinary
`NetworkPolicy` sees the Pod rather than the container, so differing agent and
shell egress needs separate Pods (or explicit Dagger). Workspace session
directories are identifiers, not authorization boundaries.

**Output.** `Invoke` and stream replay share one formatter: filtered stdout, an
explicit `[stderr]` frame, `[exit code: N]` after the diagnostics, and markers
that name the limits, the totals and the refinement advice. Defaults on
Kubernetes are 64 KiB and 500 lines per stream (`MaxOutputBytes`,
`MaxOutputLines`); Dagger keeps unlimited presentation unless configured, and
neither truncates silently. Invalid UTF-8 and NUL bytes are replaced and marked.
Kubernetes `Invoke`/stream text passes through `redact.Text`, while `RawExec`
never redacts and returns `ErrOutputLimit` with the captured bytes when a stream
exceeds `MaxCaptureBytes` instead of handing a partial result to a trusted
pipeline.

**Dagger path (explicit opt-in).** Profile detection selects an OCI image, a
container snapshot is cached per `{session, profile, baseImage, owner, repo}`
with apt cache volumes, the egress proxy service is bound when
`NetworkPolicy` is set, and `/workspace` is re-mounted on every exec. Writes are
throwaway unless a GitHub clone call sets `persistChanges: true`, which exports
`/workspace` and synchronizes the non-`.git` entries (refused in general
shared-session mode). `SessionIdleTTL` (default 1h) evicts idle snapshots.
`profilesupervisor` pins `BackendDagger` in both its per-profile construction
and its health check, so it keeps selecting per-profile images regardless of the
shell default.

**Test strategy.** Kubernetes coverage uses a fake clientset and a fake
`remotecommand.Executor`: readiness, RBAC, every hardening/mount/`fsGroup`
violation, cwd wrapping, exit codes, transport errors without retry, bounded
capture, concurrency, `test -w` outcomes and the `pods/exec` URL query are
deterministic and need neither a cluster nor Dagger. Opt-in
(`EINO_K8S_SHELL_E2E`, `EINO_DAGGER_E2E`) tests log first-call and warm p50 for
the same echo sequence plus large-output behavior; they never assert a timing
threshold and no latency or answer-quality claim is made without those numbers.

### 10.2 Workspace data flow (store, shell, offload, contextopt)

The host filesystem is the single source of truth. Two layouts coexist:

- the historical GitHub clone layout `<Root>/<session>/<owner>/<repo>`, mounted
  by `shell_exec` when `owner`/`repo` are given; container writes are throwaway
  unless the call opts into `persistChanges`, which exports `/workspace` and
  syncs the non-`.git` entries back (`persistChanges` is refused in general
  shared-session mode);
- the artifact store layout `<BaseDir>/<session-hash>/{plans,logs,outputs,content}`,
  written by the file tools, the offload middleware and `contextopt`, and
  mounted at `/workspace` **as the session directory only** by `shell_exec` when
  no `owner`/`repo` is given.

Only session-relative paths cross the tool/LLM boundary, so the same path works
in `file_read` and as `/workspace/<path>` in the sandbox. On the Kubernetes sidecar
backend the sandbox path is the shared volume itself: a write is immediately
visible to the file tools, and `persistChanges` is not applicable (the call is
rejected). The export/synchronize path in the diagram is the Dagger backend.

```mermaid
flowchart LR
    subgraph host["Host filesystem (source of truth)"]
        ROOT["layout root<br/>&lt;Root&gt;/&lt;session&gt;/&lt;owner&gt;/&lt;repo&gt;"]
        SDIR["store session dir<br/>&lt;BaseDir&gt;/&lt;session-hash&gt;/"]
        ROOT --- GIT[".git (live refs)"]
    end

    subgraph tools["tools"]
        CLONE["github_repo_clone"]
        GEDIT["github file_* (clone)"]
        FEDIT["file_read/write/list/glob/search"]
        EXEC["shell_exec<br/>owner + repo"]
        SEXEC["shell_exec<br/>no owner/repo"]
    end

    subgraph mw["middleware"]
        OFF["offload (upstream reduction)"]
        CTX["contextopt Backend"]
    end

    subgraph dagger["Dagger engine"]
        WSR["/workspace = clone"]
        WSS["/workspace = session"]
    end

    CLONE --> ROOT
    GEDIT --> ROOT
    ROOT -->|"Host().Directory"| WSR
    EXEC --> WSR
    FEDIT --> SDIR
    SEXEC -->|"Host().Directory"| WSS
    WSS --- SDIR
    OFF -->|"Store.Write outputs/trunc/..."| SDIR
    CTX -->|"Store.Put content/sha256/..."| SDIR
    WSR -->|"persistChanges=true (clone only)"| ROOT
    WSR -->|"false (default)"| DROP["throwaway layer"]
    SDIR -->|"preview + relative path"| MODEL["model context"]
    MODEL --> FEDIT
    MODEL --> SEXEC
```

Other `libs/`:

| Package | Purpose |
|---|---|
| `contentcomp` | deterministic compressor contracts (`Store`, `Compressor`, `Ref`, `MemoryStore`) — §6.3 |
| `costtrack` | cost-tracking facade — §7.2 |
| `counter` | token counting — §7.3 |
| `docid` | deterministic document base IDs and content hashes (xxh3): `ComputeBaseID(identifier)`, `ComputeContentHash(content)` |
| `modelsdev` | models.dev catalog + pricer — §7.3 |
| `otelmetrics` | OTel metrics scope — §7.5 |
| `promptenhance` | prompt rewriting with a small model (kilocode « Enhance Prompt »): `NewEnhancer(ctx, *Config)`, `Enhancer.Enhance/EnhanceInContext`; escapes `<context>`/`<draft>` delimiters and strips control chars from embedded content |
| `sparkhistory` | standalone read-only Spark History Server REST client (Resty v2.17.2): exported `Config`/`API`, raw SHS v1 DTOs, `SparkTimestamp`, typed `APIError` — §3.1 and §14.9 |
| `summarizer` | `Summarizer` interface + `SummarizerFunc` — §6.4 |

### 10.3 Egress enforcement (host-tunnel proxy)

`WithEgressPolicy(pol)` binds a working proxy and sets the proxy environment
variables in the container. The proxy is the real `egress.Proxy` running in the
**client process** (the MCP server), not a container image and not a second
policy engine. `EgressProxyService` starts it on `127.0.0.1:0` and exposes it to
containers through a Dagger host tunnel (`Host().Service` port forwarding) on
port `3128`, bound as `eino-egress`.

Enforcement therefore happens in Go, against the same `Policy` value the caller
configured: no policy is translated to a foreign ACL dialect, nothing is
compiled in-engine, and no proxy image has to be published. Proxies are cached
per policy fingerprint, so one listener and one goroutine serve every container
that shares an equivalent policy; `Client.Close()` stops them all.

The policy is only consulted by the Dagger backend. `Params.AllowLocalNetwork`
is declared in the shell API but has no execution-time consumer in this
repository, so it cannot widen or narrow egress; on Kubernetes the parameter is
rejected with `ErrUnsupportedBackendOption`, and egress is whatever the Pod's
`NetworkPolicy` allows for the whole Pod.

A nil policy is a strict no-op: no proxy, no service binding, no environment
variable. If a policy is set but the proxy cannot start, `Container()` returns
an error wrapping `ErrEgressProxyUnavailable` instead of silently returning an
unrestricted container.

```mermaid
flowchart LR
    subgraph client["MCP server process (host)"]
        POL["egress.Policy<br/>AllowHosts / AllowCIDRs<br/>AllowLocalNetwork / DefaultDeny"]
        PROXY["egress.Proxy<br/>http.Handler<br/>127.0.0.1:ephemeral"]
        CACHE["Client.proxies<br/>keyed by policy fingerprint"]
        POL --> PROXY
        PROXY --> CACHE
    end

    subgraph engine["Dagger engine"]
        TUNNEL["Host().Service<br/>PortForward 3128 -> ephemeral"]
        subgraph cont["container"]
            ENV["HTTP_PROXY / HTTPS_PROXY<br/>= http://eino-egress:3128<br/>NO_PROXY = eino-egress,localhost"]
            TOOL["curl / go / npm / pip"]
            RAW["nc / psql / kubectl"]
        end
    end

    CACHE --> TUNNEL
    TUNNEL -->|"alias eino-egress"| cont
    TOOL -->|"honors HTTP_PROXY"| TUNNEL
    TUNNEL --> PROXY
    PROXY -->|"Allows(host, ip) OK<br/>dial pinned IP"| NET["allowed destination"]
    PROXY -.->|"403 denied"| TOOL
    RAW == "BYPASSES the proxy<br/>(soft control)" ==> NET
```

The proxy is a **soft control**. `HTTP_PROXY` is a convention honored by HTTP
clients; raw TCP tools (`nc`, `psql`, `kubectl`, `ssh`, direct dialers) ignore
it and reach the network unfiltered. This was verified from inside a
policy-bound container: `nc -z -w 5 github.com 443` succeeded even though the
policy denied `github.com`. A hard guarantee requires operator-side
nftables/iptables or a Kubernetes `NetworkPolicy` on the engine.

**Shared blocked-IP semantics (SEC-006 foundation).** The proxy is no longer the
only consumer of the « local network is forbidden » rule:

| Symbol | Semantics |
|---|---|
| `egress.BlockedIPRanges` | the canonical `[]*net.IPNet` (RFC1918, loopback, link-local incl. `169.254.169.254`, IPv6 ULA/link-local, CGNAT `100.64/10`, unspecified and the other reserved blocks) |
| `egress.IsBlockedIP(ip)` | membership test on those ranges — the single source of truth for "is this destination local?" |
| `egress.ResolveAndValidateHost(ctx, resolver, host)` | resolves with the given (`nil` ⇒ system) resolver and returns `(ips, error)`, failing closed when **any** answer is blocked, so a split-horizon DNS answer cannot smuggle a private address |
| `egress.ResolveAndValidateHostFunc(ctx, lookup, host)` + `LookupIPFunc` | the injectable seam used by tests and by components that own their resolver |

`IsBlockedIP` is deliberately **narrower** than `Policy.Allows`: the proxy keeps
its own `isLocalIP` plus allowlists (an operator may legitimately allow a
private host through `AllowHosts`/`AllowCIDRs`), while `IsBlockedIP` is the
unconditional "never dial this" used by in-process clients. `web_fetch`
(§3.3) uses it twice — in the pre-flight check and in the dialer that connects to
the **validated IP**, so a rebinding DNS server cannot win the race between the
two.

The `dagger` cache presets (`CacheMountsForProfile`, `WithProfileCaches`) return
toolchain and package-manager paths outside `/workspace`, so a cache volume
never shadows part of the tree that `ExportWorkspace` copies back.

---

## 11. Middleware catalog — `components/middleware`

All are `adk.ChatModelAgentMiddleware` (embed `*adk.BaseChatModelAgentMiddleware`),
registered on `adk.ChatModelAgentConfig.Handlers`:

| Middleware | Hook(s) | Role |
|---|---|---|
| `safety` | `Wrap*ToolCall` ×4 | audit + CEL policy + dry-run/confirmed gate + host authorization (§4.3) |
| `contextopt` | `BeforeModelRewriteState` | rewrite `state.Messages` with the optimized history (§6.2) |
| `promptenhance` | `BeforeModelRewriteState` | rewrite the last user message via `libs/promptenhance`; when `AutoAccept=false`, returns an `InterruptError` (`InterruptInfo{Original, Enhanced}`) so the consumer can present the enhanced prompt and resume with a `Choice{Action: original\|enhanced\|modified\|skip_always, Text}` (`WithChoice(ctx, choice)`); idempotent via a marker; never mutates caller messages |
| `agentattr` | `BeforeAgent`, `BeforeModelRewriteState`, `Wrap*ToolCall` ×4 | threads `activity.WithAgentMeta(ctx, {Name, Model, Description})` so activity/log/otel events are attributed to the agent (`Config{AgentName required, Model, Description}`) |

---

## MCP servers

MCP servers, the approval service and their deployment live in
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform).

---

## 12. Component conventions (checklist)

Every new component/middleware/lib follows:

- `Config` struct with `validate` + `jsonschema` tags; `New...` applies defaults
  then calls `validate.Struct(cfg)`.
- `ctx context.Context` first parameter, threaded through.
- `emperror.dev/errors` for wrapping; sentinels compared with `errors.Is`.
- Compile-time interface check `var _ Iface = (*T)(nil)`.
- Table-driven `*_test.go` (no live external service; mocks/httptest/envtest).
- `README.md` (purpose, constructor snippet, wiring).
- Package comment `// Package xxx ...`.
- `check.go` + `check_test.go` with `Check(ctx, cfg) checkup.Results` probing
  connectivity/RBAC per instance.
- Prompts in `prompts/*.md` embedded with `//go:embed`.
- No license headers. Naming: `ToJSON`, `URL`, `OpenSearch`, `GitHub`, `ID`.
- Gates: `make test` (not bare `go test`), `make lint`,
  `bash scripts/check_components.sh`.

---

## 13. Summary

| Concern | Where | Mechanism |
|---|---|---|
| Approval / mutation safety | `libs/toolkit/safety`, `libs/toolkit/confirm`, `components/middleware/safety` | argv classifier (§4.5) for conditional gating; dry-run/confirmed gate + `ExecutionAuthorizer` (host-side) + per-tool second layer; fail closed; audited |
| Network egress / SSRF | `libs/toolkit/egress`, `components/tool/websearch`, `components/document/loader/github` | shared blocked-IP semantics, dial-the-validated-IP, redirect revalidation, host allowlist + per-host credentials |
| Credential hygiene | `libs/toolkit/redact`, `components/tool/grafana`, `components/model/copilot`, `components/tool/shell` (sidecar isolation) | error bodies redacted before truncation; credentials never reach the shell container |
| Tenant isolation | `components/memory` (+ `session`, `file`) | `ValidateIDSegment` before any I/O, `os.Root` confinement |
| Conversation history | `components/memory` (+ `session`, `runner`, `file`, `opensearch`) | `Memory`/`Conversation`, windowing (`SelectWindow`), markers, session turns, adk bridge |
| Context compaction | `components/middleware/contextopt`, `libs/contentcomp`, `libs/summarizer` | pure optimizer (trim/compress/prune/summarize), deterministic compressors, LLM summarizer |
| Cost saving & observability | `callbacks/activity`, `libs/costtrack`, `libs/counter`, `libs/modelsdev`, `callbacks/log`, `callbacks/oteltrace`, `libs/otelmetrics` | typed event bus + SSE/Prometheus/OTel, catalog pricing, complexity analysis |
| Long-term memory | `components/agent/memory` | retrieve → enrich → extract → store; maintainer; trace mode |
| Prompt quality | `components/middleware/promptenhance`, `libs/promptenhance` | small-model rewrite + human confirm interrupt |
| Agent attribution | `components/middleware/agentattr` | agent/model metadata into callback context |
| Workspace | `libs/toolkit/workspace`, `components/tool/github`, `components/tool/shell` | host clone is the source of truth; the Kubernetes sidecar shares the live volume, Dagger mounts a snapshot per exec; Dagger opt-in export excludes `.git` |

---

## 14. Implementation deep-dives

The sections above describe the concepts and the public API. This section
explains **how the implementation actually works** — the internal code paths and
algorithms — so a developer can read, modify, and debug the libraries.

### 14.1 Inside the safety gate: the preflight code path
(`components/middleware/safety/middleware.go`; the MCP handler in `webcenter-fr/go-mcp-platform` shares the same logic)

Per tool call:

1. **Parse args** → `map[string]any` (for the policy); the raw JSON string is kept
   for the gate.
2. **Policy** (`safety.Policy.Evaluate`): CEL expressions over `params` +
   `toolName`. First failure rejects and audits `PhaseRejected` with
   `PolicyPass=false`.
3. **Gate** (write tools only): `safety.ExtractGateParams(args)` JSON-unmarshals
   `{dryRun, confirmed}`. Then `safety.ShouldGateWithAuthorization`:
   - not a write tool → allow;
   - `dryRun` → allow (phase `dry-run`);
   - not `confirmed` → `ErrGateRequired`;
   - `confirmed` + no authorizer → `ErrExecutionNotAuthorized` (fail closed);
   - `confirmed` + authorizer denies → deny;
   - `confirmed` + authorizer allows → allow, and the ctx is marked
     `safety.WithExecutionAuthorized(ctx, toolName)` (phase `execute`).
4. **Execute**: `tool.InvokableRun(execCtx, args)`. The tool's own
   `confirm.RequireConfirmationCtx` re-checks
   `safety.ExecutionAuthorizedFor(ctx, toolName)` — a **second layer** that also
   protects direct (non-middleware) invocation.
5. **Audit**: a `safety.AuditEvent` (phase, args, result/error, `PolicyPass`,
   identity metadata) is written to the `AuditSink` (best-effort).

Because `shell_exec` and `pipe_exec` are no longer declared as write tools
(§4.5), step 3 skips them; they apply the same `GateExecution` helper
themselves, right after their blocklist check and before the first side effect.
The middleware remains the audit + policy layer for every call, and the ctx
grant it produces is consumed identically by the tool-side gate.

The ctx grant mechanism: `WithExecutionAuthorized` stores
`map[string]struct{}{toolName}` under an unexported ctx key;
`ExecutionAuthorizedFor` reads it (fail-closed on nil ctx / empty name). The
model cannot write to the ctx, so prompt injection cannot fabricate a grant.

### 14.2 Inside `SelectWindow`: the binary-search windowing
(`components/memory/conversation.go`)

`SelectWindow(msgs, count, budget, maxWindowTokens)` returns
`[last summary + following messages]` within a token budget:

1. `budget <= 0` → use `maxWindowTokens`; still `<= 0` → no cap.
2. `startIdx` = index of the last summary message (`LastSummaryIndex`), else 0.
   `window = msgs[startIdx:]`.
3. If `count(window) <= budget` → return as-is (fast path).
4. If `n == 1` → return (cannot trim further).
5. **Without a summary**: binary search for the leftmost `trimStart` such that
   `count(window[trimStart:]) <= budget`, always keeping the last message. If
   even the last message exceeds the budget, return just it.
6. **With a summary**: preserve `window[0]` (the summary) and the last message;
   binary search `trimStart` in `[1, n-1]`; if even `[summary, last]` exceeds the
   budget, return that minimal window.

The binary search makes trimming O(log N) token-count calls instead of O(N).

### 14.3 Inside the runner bridge: proxy + persist
(`components/memory/runner/runner.go`)

`runner.Run(cfg)` duplicates the adk event stream once (`schema.Pipe` +
`Copy(2)`) and runs two goroutines:

- **proxy** (streams to the client): reads `cfg.Iterator`
  (`adk.AsyncIterator[*adk.AgentEvent]`); for each event matching the
  `Predicate` (default: `Role(Assistant)`), forwards it to the returned
  `StreamReader` — token by token for streaming events (`proxyStream`), whole
  for non-streaming. Errors set the `incomplete` flag and are forwarded;
  `OnError` can build an ephemeral notice.
- **persist** (writes history): drains the second copy; skips
  nil/ephemeral/tool-call messages; `schema.ConcatMessages` reassembles the
  answer; if no assistant content → `turn.Discard()` (no dangling user); if
  `incomplete` → `memory.MarkIncomplete`; then `turn.CommitAssistant(msg)`.

The run is driven under `context.Background()` so a client disconnect does not
abort generation or persistence.

### 14.4 Inside `Optimize`: the compaction pipeline
(`components/middleware/contextopt/optimizer.go`)

`Optimize(ctx, msgs)` (cheapest-first), never mutating the input (clones only
changed messages):

1. `trimBeforeLastSummary` — drop everything before the last `IsSummary`
   message.
2. `runVolatileCheck` — warn-only scan for volatile tokens (ISO-8601, UUIDs,
   `*_id`) in the cached prefix; findings go to `VolatileObserver`.
3. `applyContentCompressors` — run each `contentcomp.Compressor` over tool
   outputs (skip pruned/compressed/empty); mark results with `CompressedMarkerKey`
   (idempotent).
4. `pruneToolOutputs` (if enabled) — walk backwards from the end; count user
   turns; protect the most recent `max(TailTurns, 2)` turns; stop at a summary or
   an already-pruned message; skip `ProtectedTools`; accumulate token estimates
   until `PruneProtectTokens` is exceeded, then mark those tool messages. If the
   pruned total `<= PruneMinimum`, do nothing. With `Backend` set, the original
   content is offloaded (`Backend.Put` → `Ref`) and the message keeps
   `PruneRefKey` (reversible via `RestorePruned`); otherwise the content is
   truncated to `ToolOutputMaxChars`. Pruned messages are marked `PruneMarkerKey`.
5. On overflow (`IsOverflow`) with a `Summarizer`: `selectTail` splits into a
   summarizable head and a verbatim tail (by `TailTurns` /
   `PreserveRecentTokens`, with `splitTurn` for a partial tail); the head is
   summarized (`Summarizer.Summarize(head, previousSummary)`) into an anchored
   `memory.NewSummaryMessage`; result = `[summary] + tail`.
6. `applyVerbositySteer` — append `VerbositySteer` to the end of the first
   system message (append-only, cache-safe).

### 14.5 Inside `jsoncrush`: hoisting `_defaults`
(`libs/contentcomp/jsoncrush`)

For a JSON array of objects, `Crush` produces a smaller equivalent array:

1. Parse the input; verify it is an array of objects.
2. Compute the keys present in **every** row (intersection), in sorted order.
3. Emit `_defaults`: an object with those common keys and their (identical)
   values.
4. Emit per-row objects containing only the keys whose value **differs** from
   `_defaults` (deviations).
5. Return the crushed form only if it is actually smaller; otherwise return the
   input unchanged (`changed=false`).
6. Idempotent: `IsCrushed` detects an already-crushed array (`_defaults`
   present), so `Compress(Compress(x)) == Compress(x)`.

With `WithStore`, near-unique high-entropy columns are offloaded behind
`contentcomp.Ref` handles (lossy but reversible). `Expand` / `ExpandWithStore`
reverse the transform.

### 14.6 Inside the activity `Handler`: callback → event
(`callbacks/activity/handler.go`)

The handler implements `callbacks.Handler` and translates component lifecycle
into `activity.Event`s on the `Bus`:

- **Model `OnStart`** → `step.started` + `text.started`; stashes the input
  messages in the ctx (for the token-counter fallback).
- **Model `OnEndWithStreamOutput`** → a goroutine drains the copied output
  stream: accumulates text (`text.delta` … `text.ended`), reasoning
  (`reasoning.started/delta/ended` with a `ReasoningID`), usage, and finish
  reason; on EOF emits `step.ended` (`StepEnded{Finish, Cost, Tokens,
  Estimated}`); on error emits `step.failed`. Cost comes from the `Pricer`; when
  usage is nil and a `TokenCounter` is set, tokens are estimated
  (`Estimated: true`).
- **Tool `OnStart` / `OnStartWithStreamInput`** → `tool.input.started`,
  `tool.input.delta`…, `tool.input.ended`, `tool.called` (a `CallID` is generated
  and stashed in the ctx for correlation).
- **Tool `OnEnd` / error** → `tool.success` / `tool.failed`.
- `Needed` (TimingChecker) skips the stream timings when the bus has no
  subscribers for the session (`SubscriberCounter`).

Session/agent attribution is read from the ctx (`activity.WithSession`,
`activity.WithAgentMeta` — set by `middleware/agentattr`); a single
`agent.switched` is emitted per transition.

### 14.7 Inside the pricer: the cost formula (`libs/modelsdev/pricer.go`)

`CatalogPricer.Cost(gatewayModel, tokens)`:

1. `Resolve(gatewayModel)` → `(provider, id)`; unknown → `ok=false` (never
   guesses).
2. `Catalog.Model(provider, id)` →
   `Model{Cost *Cost{Input, Output, CacheRead, CacheWrite}}` (USD per million
   tokens); nil cost → 0.
3. `Cost = Σ (tokens.type / 1e6) × cost.type` over `input`, `output`,
   `cache_read`, `cache_write`. Reasoning tokens are a subset of output (never
   priced separately).
4. `Savings = (cacheRead / 1e6) × max(0, cost.Input − cost.CacheRead)`
   (informational; not subtracted from the total).

### 14.8 Inside the memory agent: extractor + maintainer
(`components/agent/memory`)

- **Extractor**: builds a prompt from an embedded template (`prompts/*.md`) with
  the user content + assistant content (or a rendered run trace in trace mode),
  calls the model, extracts the first balanced JSON block
  (`strutil.ExtractJSONBlock`), unmarshals `[]ExtractionResult`, and keeps
  results with `Confidence >= 0.7`. Results are stored as `Entry` →
  `schema.Document` with deterministic IDs.
- **deterministicMemoryID** = `sha256(category + "\x00" + normalizedContent)[:32]`
  — re-learning an identical memory upserts (same ID) instead of duplicating.
- **Maintainer** (background, `MaintenanceInterval`): `groupBySimilarity`
  groups docs by category, then `clusterByTextOverlap` clusters within a
  category by Jaccard `textSimilarity` (threshold 0.8). `mergeGroup` asks the
  LLM to dedup (embedded `dedup_system.md`), falling back to a `"; "` join; the
  merged doc is stored and the originals deleted (`merged_from` metadata).
- **Retrieval**: `buildQuery` joins the last ≤2 user messages (truncated to
  `MaxQueryChars`); `store.Retrieve` (BM25/kNN) returns docs, filtered by
  `user_id` when scoped, capped at `MaxMemoriesPerRetrieve`; memories are
  injected as a marked system message (`NewMemoryContextMessage`) before the
  first system message (or prepended).

### 14.9 Inside `libs/sparkhistory`: bounded REST reads and quantile alignment

`Client.getJSON` is the single transport entry point: it derives a per-request
`context.WithTimeout`, applies validated path parameters and `url.Values`
query parameters, and calls Resty's `Get`. Resty buffers and closes the body
with the uncompressed limit enforced; on success `getJSON` unmarshals
`Response.Body()` itself with `goccy/go-json`, so an empty, HTML or malformed
success body becomes `ErrorKindDecode` rather than a zero-value success.

```mermaid
flowchart LR
    REQ["getJSON(operation, template,<br/>pathParams, query)"] --> CTX["context.WithTimeout"]
    CTX --> GET["Resty GET (normal buffered parse)"]
    GET -->|ErrResponseBodyTooLarge| BIG["ErrorKindResponseTooLarge"]
    GET -->|ErrAutoRedirectDisabled| RED["ErrorKindRedirect"]
    GET -->|transport / cancel| TRANS["ErrorKindTransport (cause preserved)"]
    GET -->|2xx| DEC["json.Unmarshal(Response.Body())"]
    GET -->|4xx/5xx| HTTP["ErrorKindHTTP + scrubbed 512-rune body"]
    DEC -->|invalid| DECERR["ErrorKindDecode (no payload echo)"]
    DEC -->|valid| OUT["raw DTO"]
```

The component never sees a decoded payload without bounds: `MaxResponseBytes`
is the hard memory guard, `MaxSQLNodes` / `MaxPlanCharacters` /
`MaxTextCharacters` cap presentation, and `MaxPlanCharacters` applies
independently to the full plan and to each AQE view. `splitAQEPlanViews` scans
raw lines for `== Initial Plan ==` / `== Final Plan ==` (optionally `+`/`-`
diff-prefixed), joins repeated sections of one kind in encounter order, and
leaves an absent view nil rather than substituting the full plan.

`quantilesFromDistribution` aligns SHS's `quantiles` array with each metric
array by index. A missing metric stays nil without a warning; a present metric
whose array is shorter keeps its aligned values and appends one warning naming
the metric. `positiveRatio` returns nil unless both operands exist and the
denominator is strictly positive, which keeps JSON free of `NaN`/`Inf` and
prevents a zero denominator from reading as "no skew".

### 14.10 Inside `workspace.Store`: confinement, atomicity, paging, GC

`Store` is the only writer of a session directory, which lets it make a small,
explicit set of guarantees.

**Session resolution and locking.** `resolveSession` reads the ADK session value
(`session_id` by default) and maps it through `Layout.SessionSegmentFor`: a
non-empty id becomes the first 16 hex characters of its SHA-256, an empty id
becomes `FallbackSessionSegment` and fails closed when `RequireSession` is set.
The segment is validated as a single path component before any join. Locks live
in a ref-counted map of `sync.RWMutex` (modelled on `memory/session`), so reads
and searches take `RLock`, writes/edit/delete/GC take `Lock`, and an entry is
dropped when the last reference is released — the map cannot grow. The map lock
is never held during filesystem I/O.

**Confinement.** Tool paths are normalized first (`normalizeRelPath`): absolute
Unix/Windows/UNC paths, backslashes, NUL bytes, `..` segments, `.git` and
`.workspace` are rejected. Each component is then `Lstat`ed and any symlink is
rejected. The actual read/write/rename **and every tree walk** (list, glob,
search, quota accounting) runs through `os.Root` opened on the session
directory, so even a component swapped for a symlink between check and use
cannot escape the root. Every root is closed with the operation.

**Atomic writes and quotas.** An overwrite writes to
`.workspace/tmp/<uuid>.tmp` with mode `0600`, `fsync`s, closes, then renames over
the target in the same directory; readers never observe a partial file and a
failed write leaves the previous content intact (the temp file is removed best
effort). Appends are a single `O_APPEND` write plus `fsync` under the exclusive
session lock, which is why concurrent appends produce exactly the expected byte
count, and an append is rejected when it would grow the file past
`MaxFileBytes`. Quotas (`MaxFileBytes`, `MaxSessionBytes`, `MaxFiles`) are
checked before the mutation, account for replacement of the existing target by
walking the session directory through the root (skipping `.git` and
`.workspace`), and are documented as best-effort guarantees for cooperating
writers of one store.

**Backend vs paged API.** `LsInfo`, `Read`, `GrepRaw` and `GlobInfo` implement
`adk/filesystem.Backend` and return `ErrResultTooLarge` rather than silently
truncating. `List`, `Glob` and `Search` are the bounded, model-facing variants:
`List` sorts `ReadDir` names, `Glob` walks lexically with `doublestar.Match` and
stops as soon as `offset+limit+1` matches exist, and `Search` walks files (skipping
symlinks, `.git`, `.workspace`, binaries, non-regular and oversized files),
merges overlapping context windows, and streams matches into a collector that
enforces `MaxPageEntries` and `MaxResultBytes`. An over-budget single match
clips its content on a UTF-8 boundary and sets `truncated`; a path is never
clipped. `context.Err()` is checked on every walked entry.

**Content addressing.** `Put` uses `contentcomp.ContentKey` (no duplicated
hashing), rejects anything but `sha256:<64 lowercase hex>`, maps it to
`content/sha256/<hex>` and skips the write when the file already exists, so it is
idempotent and safe under concurrency. Like every store write it accepts UTF-8
text only: NUL/binary content fails with `ErrBinaryContent` at write time, so a
reference accepted by `Put` is always recoverable. `Get` verifies `Ref.Size`
only when it is positive, because `contextopt.RestorePruned` rebuilds the ref
from the key alone.

**GC and lifecycle.** `StartGC` (or `StartGCWithInterval`) is a no-op for a zero
TTL or non-positive interval, sweeps immediate children of `BaseDir`, re-checks
staleness under the session write lock before `RemoveAll`, and stops on context
cancellation or `Close`. Every successful operation — reads included — touches
the session directory, so GC never depends on nested mtimes. `Close` is
idempotent, refuses new work with `ErrClosed`, cancels GC, waits for in-flight
operations (an operation gate held for reading vs `Close`'s write lock) and
removes only the temporary root it created itself.

**Why not distributed.** Atomic replacement and in-process locks cannot provide
cross-pod transactions or a hard shared quota: a PVC can be written by other
processes. Deployments get volume quotas, encryption and a TTL comfortably
longer than active sessions; multi-process correctness relies on atomic-write
and idempotence semantics only.
