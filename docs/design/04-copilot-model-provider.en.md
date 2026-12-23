# Copilot model provider — Technical design

> **Scope:** `components/model/copilot` — the GitHub Copilot `model.ChatModel`
> (and embeddings model) that talks to the GitHub Copilot API: token exchange,
> base URL resolution, capability resolution, endpoint routing
> (`/chat/completions` vs `/responses`), model session tokens, auto-mode model
> resolution, Copilot Fusion, temperature/reasoning rules and error handling.
>
> **Companion documents:**
> - Component usage: [`components/model/copilot/README.md`](../../components/model/copilot/README.md)
> - Shared libraries: [`02-eino-ext-shared-libraries.en.md`](./02-eino-ext-shared-libraries.en.md)
> - Français : [`04-copilot-model-provider.fr.md`](./04-copilot-model-provider.fr.md)

---

## 1. Problem

The GitHub Copilot API is an OpenAI-compatible surface with three extra layers
that a plain OpenAI client does not model:

1. **Authentication indirection.** A GitHub credential must be turned into a
   short-lived Copilot bearer token (or used directly, depending on its prefix),
   and the API host depends on the subscription plan.
2. **Two inference endpoints with different bodies.** `/chat/completions`
   (`messages`) and `/responses` (`input`) are supported, but **not by every
   model**: the catalog's `supported_endpoints` decides. Sending a model to the
   wrong endpoint is a 400, and sending `temperature` to a reasoning model is
   also a 400.
3. **Model session tokens.** Premium models require a `Copilot-Session-Token`
   JWT obtained from `POST /models/session` with a `model_hints` list. The
   server rejects the session request when the hinted model is absent from its
   `available_models` list — which is exactly the case for the GPT-6.x family
   that is nevertheless reachable on `/chat/completions`.

The provider's job is to resolve all of that deterministically, per call, with a
single source of truth for the five "supporting a model" decisions: endpoint,
temperature, session token, reasoning efforts, and Fusion recognition.

## 2. Architecture

```mermaid
flowchart TB
    subgraph app["Application / adk"]
        CALL["Generate / Stream"]
    end

    subgraph provider["components/model/copilot"]
        NEW["NewCopilotChatModel"]
        AUTH["token.go<br/>DetectTokenKind · exchange · refresh"]
        CAP["model_capabilities.go<br/>resolveCapability"]
        SESS["session.go<br/>needsSessionToken · ensureSessionToken"]
        ROUTE["copilot_chat.go<br/>useResponsesAPI"]
        CHAT["copilot_chat.go + copilot_stream.go<br/>/chat/completions"]
        RESP["copilot_responses.go + copilot_responses_stream.go<br/>/responses"]
        FUS["fusion.go<br/>POST /auto"]
        AUTO["session.go<br/>ensureAutoModel"]
        MODELS["models.go<br/>GET /models"]
    end

    GH[("github.com<br/>/copilot_internal")]
    API[("api.*.githubcopilot.com")]

    CALL --> NEW
    NEW --> AUTH
    AUTH --> GH
    CALL --> CAP
    CAP --> MODELS
    CALL --> SESS
    SESS --> API
    CALL --> ROUTE
    ROUTE --> CHAT
    ROUTE --> RESP
    CALL --> AUTO
    CALL --> FUS
    CHAT --> API
    RESP --> API
    FUS --> API
    AUTO --> API
```

`CopilotModel` holds: the resolved `baseURL`, a thread-safe bearer token
(`lockedToken`) with an optional background refresh, a thread-safe session token
(`sessionToken`) with an optional refresh, a lazily populated model catalog
(`modelsCache`), the cached auto/Fusion resolution (`autoModel`), and a logger
that defaults to a discard logger so the model never panics on `nil`.

## 3. Authentication and base URL resolution

| Credential | Detected as | Behavior |
|---|---|---|
| `Config.CopilotToken` | — | Used directly as the bearer token; no exchange, no refresh. `BaseURL` defaults to `ResolveBaseURL(EnterpriseURL)`. |
| `gho_…` | `TokenKindCopilotOAuth` | Used directly as the bearer token; no exchange, no refresh. |
| `github_pat_…` | `TokenKindFineGrainedPAT` | Validated with `GET /copilot_internal/user`, then used **directly** as the Copilot bearer token (the exchange endpoint 403s for fine-grained PATs). Requires the "Copilot Requests" permission. |
| `ghp_…` / unknown | `TokenKindClassicPAT` | Exchanged at `POST /copilot_internal/v2/token` for a short-lived Copilot bearer token; a background refresh goroutine is started (refresh `refreshBufSecs = 60s` before expiry, minimum `refreshMinSecs = 1s`, exponential backoff `15s → 600s` with `±15s` jitter). |

Base URL resolution order (`ResolveBaseURL` / token exchange response):

1. an explicit `Config.BaseURL`;
2. the `endpoints.api` value returned by the token exchange;
3. `https://copilot-api.<EnterpriseURL>` when `EnterpriseURL` is set;
4. the default `https://api.individual.githubcopilot.com`.

`DetectPlan` derives a diagnostic `Plan` (`free`/`individual`/`business`/`enterprise`)
from the resolved host. It never drives routing.

## 4. Capability resolution

`Capability` is the exported, single source of truth:

```go
type Capability struct {
    UsesResponses     bool     // prefer /responses over /chat/completions
    OmitTemperature   bool     // reasoning: never send temperature
    NeedsSessionToken bool     // acquire Copilot-Session-Token before the call
    ReasoningEfforts  []string // allowed reasoning_effort values (empty = unknown)
    Fusion            bool     // model ID is the Fusion routing sentinel
}
```

`resolveCapability(modelID, catalog)` consults three layers, in order:

```mermaid
flowchart TB
    START["resolveCapability(modelID, catalog)"] --> C{"catalog entry with<br/>supported_endpoints?"}
    C -- yes --> CC["catalogCap:<br/>UsesResponses = /responses ∈ endpoints<br/>OmitTemperature = SupportsReasoning ∧ ¬grok<br/>NeedsSessionToken = needsSessionToken(id)<br/>ReasoningEfforts = catalog list"]
    C -- no --> T
    CC --> T{"knownModelRules match?<br/>(exact ID, then first prefix)"}
    T -- yes --> TC["tableCap = ruleToCapability(rule)"]
    T -- no --> H
    TC --> M{"catalogCap ≠ nil ∧ tableCap ≠ nil?"}
    M -- yes --> MERGE["merged = *catalogCap<br/>OmitTemperature = catalog ∨ table<br/>if rule.Pin: UsesResponses/NeedsSessionToken = table<br/>ReasoningEfforts = catalog, else table"]
    M -- "no, catalog only" --> RETC["return *catalogCap"]
    M -- "no, table only" --> RETT["return *tableCap"]
    H["legacy heuristic:<br/>wouldUseResponses · isReasoningModel · needsSessionToken · IsFusionModel"] --> RETH["return heuristic capability"]
    MERGE --> OUT["Capability"]
    RETC --> OUT
    RETT --> OUT
    RETH --> OUT
```

Two deliberate deviations from "the catalog always wins":

- **`OmitTemperature` is unioned (logical OR)** with the table rule, so a
  catalog regression (`SupportsReasoning: false` for a reasoning model) cannot
  re-enable `temperature` and reintroduce a 400.
- **Pinned rules win over the catalog** for `UsesResponses` and
  `NeedsSessionToken`. `capabilityRule.Pin` is set for the `gpt-6` and `gpt-5.6`
  prefixes: those families are known to work on `/chat/completions` without a
  session token, whatever `supported_endpoints` the catalog lists (OpenCode v2
  parity). `Pin` is internal to the fallback table and is **not** part of the
  exported `Capability` struct.

`knownModelRules` is the declarative fallback table (`gpt-6`, `gpt-5.6`, `grok-`,
`mai-code-`, `kimi-`, and the exact `fusion` sentinel). Prefix rules are
first-wins, so more specific prefixes must come first. New models are supported
by adding a row, not by editing scattered regexps.

## 5. Endpoint routing

```mermaid
flowchart LR
    RM["resolved model ID"] --> FUS{"IsFusionModel?"}
    FUS -- yes --> AUTOFLOW["/auto flow → concrete model"]
    FUS -- no --> CAPQ{"resolveCapability(modelID, cache).UsesResponses?"}
    CAPQ -- no --> CHAT["POST /chat/completions"]
    CAPQ -- yes --> FORCE{"ForceChatCompletions?"}
    FORCE -- "no" --> RESP["POST /responses"]
    FORCE -- "yes, catalog has /chat/completions" --> CHAT
    FORCE -- "yes, catalog responses-only" --> WARN["warn + POST /responses"]
```

Routing outcomes by family:

| Family | Endpoint | Session token |
|---|---|---|
| `gpt-6*`, `gpt-5.6*` | `/chat/completions` (pinned over the catalog) | not required |
| `gpt-5`, `gpt-5.4-nano`, `gpt-5.4-mini`, `gpt-5.5`, other `gpt-5.x` | `/responses` (except `gpt-5-mini*`, which prefers chat) | required |
| `grok-*` | `/responses` | required |
| `mai-code-*`, `kimi-*` | `/chat/completions` | required |
| Claude, Gemini, `gpt-4*` | `/chat/completions` | not required |
| `fusion` | `/auto` (never chat/responses directly) | required |

There is **no per-call fallback** between the two endpoints: routing is
deterministic. If `/chat/completions` rejects a `gpt-6*` model with the transient
"model not available for integrator" error, `sendChatRequest` retries twice with
backoff and closes idle connections between attempts; after exhaustion the error
is returned as-is.

## 6. Session token flow

```mermaid
sequenceDiagram
    participant App
    participant M as CopilotModel
    participant API as Copilot API

    App->>M: Generate(modelID)
    M->>M: needsSessionToken(modelID)?
    alt needs a token (gpt-5.x, grok, mai-code, kimi, fusion)
        M->>API: POST /models/session {"auto_mode":{"model_hints":[modelID]}}
        API-->>M: {session_token, expires_at, selected_model, available_models}
        M->>M: cache token + start refresh goroutine
        M->>API: inference call + Copilot-Session-Token header
    else GPT-6*/GPT-5.6*, Claude, Gemini
        Note over M: no-op: no session request, no header
        M->>API: POST /chat/completions
    end
```

`needsSessionToken` is the numeric guard plus the declarative table:

1. `N ≥ 6` → `false` (GPT-6+ work on `/chat/completions`, OpenCode v2 parity);
2. `N == 5` → `true`, unless a **pinned** table rule matches the ID
   (`gpt-5.6*` → `false`);
3. otherwise the matching table rule's `NeedsSessionToken`, else `false`.

Skipping the session request is what makes the GPT-6.x family usable: the
server-side rejection ("Requested model not available for session") happens
because `model_hints` names a model absent from `available_models`. No
client-side code validates against `available_models`:
`sessionResponse.AvailableModels` is **diagnostics-only** and is never used to
reject a model. `setCommonRequestHeaders` still sends `Copilot-Session-Token`
whenever one is set (pre-configured `Config.SessionToken`, or a token propagated
by auto/Fusion), which is harmless for the GPT-6 family.

## 7. Auto mode and Copilot Fusion

- **Auto** (`resolveModel` returns `auto`): `ensureAutoModel` calls
  `POST /models/session` with **empty** `model_hints` so the API picks a model
  from the caller's availability, then caches `selected_model` +
  `session_token` + `expires_at` and refreshes in the background. The resolved
  ID is injected with `model.WithModel` so routing and body building see a
  concrete model. Concurrent callers are serialized by `autoMu` (double-checked
  locking); a near-expiry resolution is re-resolved.
- **Fusion** (`fusion` sentinel): `resolveFusion` posts to the undocumented
  `POST /auto` with `{tier, fusion: true, prompt}` where the public
  `FusionTier` (`standard`/`high`/`max`, default `standard`) maps to the internal
  tier (`balance`/`hydrafusion`/`hydrafusion-max`). The response is stored with
  the same `autoModelResolution` machinery and refreshed identically. Fusion is
  recognized by exact ID only (`IsFusionModel`); `fusion-*` variants are treated
  as unknown models.

Both flows propagate the session token to the shared session-token field, so the
existing header logic picks it up unchanged. When they resolve to a `gpt-6*`
model, the pinned rule still routes the inference call to `/chat/completions`.

## 8. Temperature and reasoning

- `OmitTemperature` decides whether `temperature` is sent. GPT-5.x, GPT-6*,
  GPT-5.6*, MAI Code, Kimi, Claude, Gemini and Fusion all omit it; Grok and the
  `gpt-4*` family keep it. The union semantics of §4 protect the omission.
- `reasoning_effort` is sent on **both** endpoints (`reasoning_effort` in the
  chat body, the equivalent field on `/responses`) and is validated against the
  model's catalog `ReasoningEfforts` list before the HTTP call when the catalog
  is cached (`validateReasoningEffort`); when the catalog is absent, validation
  is skipped because fallback-table effort lists are best-effort. The table
  lists `minimal, low, medium, high, xhigh` for the GPT-6/GPT-5.6 rules.
- Images: `URL` > `Base64Data` > `FileID`. `FileID` maps to
  `input_image.file_id`, which exists **only** on `/responses`; a `FileID`-only
  image on any chat-routed model (including GPT-6*) fails fast with
  `copilot: image FileID requires the /responses endpoint`.

## 9. Error handling

| Case | Behavior |
|---|---|
| No credential | Construction error: "at least one of GitHubToken or CopilotToken must be set". |
| Exchange/validation 401/403 | Construction error wrapped with context; transient 5xx/network on the fine-grained PAT probe is logged and swallowed so the first API call surfaces the real error. |
| Session acquisition failure for a family that needs it | Hard error wrapped as `copilot: failed to acquire session token for model "<id>"` — no silent downgrade. |
| `/auto` refuses (non-200, empty `selected_model`, empty `session_token`) | Loud error (`copilot: failed to resolve Fusion model` / `... auto model`). |
| `model not available` on `/chat/completions` | 2 retries with `2s`/`4s` backoff and `CloseIdleConnections()` between attempts, then the error is returned. |
| Empty model ID | Rejected in `buildChatRequest`/`buildResponsesRequest` with guidance to use `Config.Model`, `model.WithModel`, `auto` or `fusion`. |
| Non-200 response | Error includes the status and a redacted, truncated (≤500 chars) body preview. |

## 10. Testing

Unit tests are in-package (`package copilot`) and use `httptest` mock servers:

- capability resolution matrices (`TestResolveCapability_*`, including the
  pinned `gpt-6*`/`gpt-5.6*` over a `/responses`-only catalog),
- routing (`TestUseResponsesAPI*`, `TestWouldUseResponses`),
- session requirement (`TestNeedsSessionToken`),
- end-to-end `Generate`/`Stream` against mock `/chat/completions` servers that
  fail the test if `POST /models/session` is hit or a session header is sent
  (`TestGenerate_GPT6Luna_ChatCompletionsNoSession`,
  `TestStream_GPT6_ChatCompletionsNoSession`),
- temperature omission in the marshalled body
  (`TestTemperatureOmittedInMarshalledBody`),
- auto and Fusion flows (`TestResolveFusionAuto`, `auto_model_test.go`),
- token handling and plan detection (`token_test.go`, `plan_test.go`).

Integration tests (`-tags=integration`) require real Copilot credentials, are
opt-in through `COPILOT_INTEGRATION=1`, and are excluded from `make test`.

## 11. Implementation deep-dives

- **`resolveCapability` (`model_capabilities.go`).** Lowercases/trims the ID
  once, builds `catalogCap` from `findCatalogModel` (case- and
  whitespace-insensitive lookup; skipped when `supported_endpoints` is empty),
  builds `tableCap` from `lookupRule`, then merges. `tableRule` is kept as a
  pointer to the matched rule so the merge branch can read `Pin`. The returned
  `ReasoningEfforts` slice may alias the catalog entry: callers must not mutate
  it.
- **`useResponsesAPI` (`copilot_chat.go`).** Short-circuits on Fusion, consults
  `resolveCapability` against the cached catalog, then applies
  `ForceChatCompletions` only when `catalogHasChatCompletions` allows it (unknown
  models return `true` so the flag is not silently disabled).
- **`needsSessionToken` (`session.go`).** Guards on `gptModelNumber` (regexp
  `^gpt-(\d+)`, so `gpt-6.1` → `6`) before the table lookup, which is why the
  `gpt-5.6` exception is expressed as "pinned rule inside the `N == 5`
  branch". `ensureSessionToken` short-circuits when no token is needed, returns
  early when `sessionMu` is nil (direct construction in tests), and uses
  double-checked locking around `sessionMu` so concurrent first calls issue a
  single session request.
- **`startSessionRefresh` / `startAutoModelRefresh`.** Sleep until
  `expires_at - now - 60s` (minimum `1s`), then refresh; on failure, retry with
  exponential backoff capped at `600s` plus `±15s` jitter. Each new resolution
  cancels the previous goroutine (`cancelSessionRefresh`,
  `cancelAutoRefresh`) so repeated resolutions cannot leak goroutines.
- **`setCommonRequestHeaders`.** Sets `X-Client-Machine-Id` always and
  `Copilot-Session-Token` only when the shared session token is non-empty — this
  is what makes a pre-configured token, an auto/Fusion token and the absence of a
  token (GPT-6*) all behave correctly without per-family branches.
- **Retry loop (`sendChatRequest`).** Marshals once, then loops up to three
  attempts; only `isModelNotAvailableError` is retried. `CloseIdleConnections()`
  between attempts forces a new TCP dial so a retry can land on a different
  backend instead of the same desynced one.
- **`Check` (`check.go`).** Reports the token path taken (exchange skipped for
  `CopilotToken`, direct bearer for fine-grained PATs, exchange otherwise), the
  resolved base URL and plan, then a `GET /models` probe — reusing exactly the
  same helpers as construction so a green check implies a constructible model.
