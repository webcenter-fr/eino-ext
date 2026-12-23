# Technical design documents

This directory holds the **technical design documents** for eino and eino-ext.
They are written in a technical style, in **English and French**, and use
**mermaid** diagrams for schemas and flows.

## Documents

| Document | English | Français | Covers |
|---|---|---|---|
| eino framework & adk | [`01-eino-framework-and-adk.en.md`](./01-eino-framework-and-adk.en.md) | [`01-eino-framework-and-adk.fr.md`](./01-eino-framework-and-adk.fr.md) | The eino framework (`v0.9.24`): component abstractions, `schema.Message`, identifying thinking / tool calls / final answer, streaming, `compose` orchestration, the `adk` subpackage (Agent, Runner, ChatModelAgent, middleware, callbacks), and the eino callback system. |
| eino-ext shared libraries | [`02-eino-ext-shared-libraries.en.md`](./02-eino-ext-shared-libraries.en.md) | [`02-eino-ext-shared-libraries.fr.md`](./02-eino-ext-shared-libraries.fr.md) | The eino-ext building blocks: safety / approval / mutation machinery, conversation memory (history), context compaction, cost saving & observability, the long-term memory agent, the callbacks, and `libs/` helpers. |
| OpenSearch logs discovery & pre-filtering | [`03-opensearch-logs-discovery.en.md`](./03-opensearch-logs-discovery.en.md) | [`03-opensearch-logs-discovery.fr.md`](./03-opensearch-logs-discovery.fr.md) | The `components/tool/opensearch` log tools: field discovery (`_mapping` + `_field_caps`, `indexed` / `filterable` / `aggregatable`), log types discovery (ECS `event.dataset` + `service.type`), noise-reducing log search (message normalization, de-duplication, strong/weak/info signals), target index configuration vs per-call override, and the LLM pre-filtering guidance. |
| Copilot model provider | [`04-copilot-model-provider.en.md`](./04-copilot-model-provider.en.md) | [`04-copilot-model-provider.fr.md`](./04-copilot-model-provider.fr.md) | The `components/model/copilot` provider: credential detection and token exchange, base URL / plan resolution, capability resolution (catalog → pinned fallback table → heuristic, with `OmitTemperature` union and `Pin` semantics), endpoint routing (`/chat/completions` vs `/responses`, GPT-6\*/GPT-5.6\* pinned to chat), model session-token flow and its GPT-6 exemption, auto-mode and Copilot Fusion resolution, temperature / `reasoning_effort` rules, error handling and retries. |

## Related projects

MCP servers, the approval service and their deployment live in
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform).

## Conventions

- **Bilingual:** every design doc exists in English (`*.en.md`) and French
  (`*.fr.md`). The English version is the reference; keep both in sync.
- **Diagrams:** use mermaid (` ```mermaid ` blocks) for architectures, flows,
  sequences, and class diagrams.
- **Code:** identifiers, type names, and code blocks stay in English in both
  versions; only prose and diagram labels are translated.
- **Placement:** design docs live here, in `docs/design/`. Component-level usage
  docs stay in each package's `README.md`.
- **Implementation depth:** each doc ends with an *implementation deep-dives*
  section (EN: `## Implementation deep-dives`, FR: `## Plongées dans
  l'implémentation`) that explains the internal mechanics behind the concepts —
  the code paths, algorithms, and data flow a developer needs to read, modify,
  and debug the code.

## Keeping docs in sync

When you add or change a component, middleware, callback, or lib covered by these
documents, update the matching design doc (both languages) in the same change.
