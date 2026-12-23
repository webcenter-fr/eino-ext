# memory — Conversation history persistence

`memory` defines the core `Memory` and `Conversation` interfaces for persisting
and retrieving LLM conversation histories, plus marker utilities for metadata
annotation (summary, incomplete, ephemeral).

## Interfaces

```go
type Memory interface {
    GetConversation(userId, id string, createIfNotExist bool) (Conversation, error)
    ListConversations(userId string) ([]string, error)
    DeleteConversation(userId, id string) error
}

type Conversation interface {
    Append(msg *schema.Message) error
    GetFullMessages() []*schema.Message
    GetMessages(lastSummaryIdx int) []*schema.Message
    AppendSummary(summary *schema.Message) error
    LastSummaryIndex() int
    GetWindow(budget int) ([]*schema.Message, error)
    CountTokens() int
    Load() error
    Save() error
}
```

## Markers

Messages can carry metadata markers via their `Extra` map:

- `SummaryMarkerKey` — marks a message as a conversation summary.
- `IncompleteMarkerKey` — marks a message as incomplete (e.g. interrupted
  streaming).
- `EphemeralMarkerKey` — marks a message that should not be persisted.

Helper functions: `IsSummary`, `NewSummaryMessage`, `MarkIncomplete`,
`IsIncomplete`, `NewEphemeralMessage`, `IsEphemeral`.

## Sub-packages

### [`file`](./file) — File-based JSONL implementation

Implements `Memory`/`Conversation` backed by JSONL files. Supports token-budgeted
windowing with binary-search trimming and per-file locking.

### [`session`](./session) — Turn lifecycle manager

Provides the cross-request lifecycle on top of any `Memory` store: per-session
locking, turn lifecycle (`BeginTurn → Condense → Window → CommitAssistant/Discard`),
and optional summarization-based condensation with configurable thresholds.

### [`runner`](./runner) — ADK Runner bridge

Bridges an ADK `Runner.Run` to the session turn lifecycle: splits the agent event
stream into client streaming and persistence copies, with incomplete/ephemeral
message handling and no-dangling-user guarantee.

## Usage

```go
import (
    "github.com/webcenter-fr/eino-ext/components/memory"
    "github.com/webcenter-fr/eino-ext/components/memory/file"
    "github.com/webcenter-fr/eino-ext/components/memory/session"
)

mem, _ := file.NewFileMemory(file.FileMemoryConfig{
    Dir: "/var/eino/conversations",
})

sm, _ := session.NewSessionManager(session.Config{
    Memory: mem,
})

turn, _ := sm.BeginTurn("user-123", "conv-456", userMsg)
defer turn.Discard() // rollback on error

window, _ := turn.Window(4000)
turn.CommitAssistant(assistantMsg)
```

## Security

Ids come from untrusted callers (an HTTP API, an LLM tool argument), yet they are
used as path segments and document keys. Every `Memory` implementation MUST call
`memory.ValidateIDSegment(kind, value)` **before any filesystem or network
access**:

```go
// Rejects: "", ".", "..", any ".." substring, '/', '\', absolute paths,
// NUL/control characters, and values longer than memory.MaxIDLength (128 bytes).
if err := memory.ValidateIDSegment("userId", userId); err != nil {
    return err
}
```

`components/memory/session` already validates both ids in `BeginTurn`,
`ListConversations` and `DeleteConversation`, so a store reached through the
session manager is protected even if the store itself forgot to validate.

### `FileMemory` confinement

- `FileMemoryConfig.Dir` is validated with `fileutil.ValidateRootDir` (no relative
  path, no `..`, no system directory) and opened once with `os.OpenRoot`.
- Every operation goes through that `*os.Root` (`Stat`, `MkdirAll`, `WriteFile`,
  `OpenFile`, `ReadFile`, `Remove`, `fs.ReadDir(root.FS(), userDir)`), so a
  symlink planted inside a tenant directory cannot escape the root.
- Conversation paths are **root-relative** (`<userId>/<id>.jsonl`); the
  activities sidecar is `<userId>/<id>.jsonl.activities`.
- Files are created `0600` in directories created `0750`.

Two tenants therefore cannot read, list, append to or delete each other's
conversations, even through traversal or symlink attempts; see
`TestRejectMaliciousIDs`, `TestTwoTenantIsolation` and
`TestSymlinkEscapeIsBlocked`.
