# `libs/toolkit/workspace`

Session-scoped filesystem for tools, agents and middleware. Two layers live
here:

- **`Layout`** — the historical path resolver shared by the GitHub clone tools
  and the Dagger shell tool (`<Root>/<session>/<owner>/<repo>`), with touch, GC
  and stat helpers.
- **`Store`** — a secure, session-scoped artifact store implementing
  `adk/filesystem.Backend` and `contentcomp.Store`, with atomic text writes,
  bounded paged reads/list/glob/grep, quotas, permissions, TTL cleanup and
  explicit session deletion.

The host filesystem is the single source of truth: the shell tool mounts a
session directory into a container and only writes container changes back on an
explicit opt-in (GitHub `owner/repo` mode only).

## Layouts

```
<Root>/<sessionSegment>/<owner>/<repo>
```

- An empty session id maps to `FallbackSessionSegment` (literal `default` when
  the field is empty, so direct struct literals keep the historical path).
- A non-empty session id is hashed with `fileutil.SessionDirName`
  (16 hex chars). These names are collision-resistant identifiers, not a
  uniqueness proof and never an authorization boundary.
- `owner` and `repo` are sanitized with `fileutil.SanitizePathSegment`.

```go
layout, err := workspace.NewLayout(&workspace.Layout{
    Root:           "/var/lib/eino/workspaces",
    SessionKey:     github.CloneSessionKey, // share the GitHub session namespace
    RequireSession: true,
})
if err != nil {
    return err
}

repoDir, err := layout.RepoDir(ctx, "owner", "repo") // <Root>/<session>/<owner>/<repo>
err = layout.Touch(ctx)                              // refresh the session mtime
layout.StartGC(ctx, time.Hour, 5*time.Minute)        // sweep idle sessions
exists, err := workspace.Exists(repoDir)             // stat-and-evict helper
dir, err := layout.EnsureSessionDir(ctx)             // creates Root/session (0700)
```

`ResolvePath(root, relPath, createDirs)` validates a relative path under a
workspace root and rejects symlinks at every component.

## Store

```go
cfg := workspace.DefaultConfig()
cfg.BaseDir = "/pvc/eino-workspace" // or leave empty for an owned temp directory

store, err := workspace.NewStore(ctx, &cfg)
if err != nil {
    return err
}
defer store.Close()
store.StartGC(ctx)
```

### Configuration

| Field | Default | Meaning |
|---|---|---|
| `BaseDir` | `EINO_WORKSPACE_BASE_DIR`, else an owned temp dir | Absolute workspace base |
| `SessionKey` | `session_id` | ADK session-value key |
| `RequireSession` | `true` in `DefaultConfig` | Fail closed without a session |
| `FallbackSessionSegment` | `default` | Optional-session namespace |
| `MaxReadBytes` | 1 MiB | Cap of `ReadFile` before truncation |
| `MaxFileBytes` | 64 MiB | One stored artifact (an append counts the resulting size) |
| `MaxSessionBytes` | 256 MiB | Best-effort session byte quota |
| `MaxFiles` | 10 000 | Best-effort file quota and traversal cap |
| `MaxPageEntries` | 1 000 | Entries/matches per page |
| `MaxResultBytes` | 1 MiB | Model-facing payload per page |
| `MaxSearchFileBytes` | 10 MiB | Files above this are not scanned |
| `SessionTTL` | 24 h | Idle lifetime; zero disables GC |
| `GCInterval` | 1 h | GC period when TTL is enabled |

Base path precedence is explicit `BaseDir` > `EINO_WORKSPACE_BASE_DIR` > one
new `os.MkdirTemp("", "eino-ext-workspace-")`. `NewStore(nil)` starts from
`DefaultConfig`; a non-nil config is copied, zero limits/key/segment are
defaulted, but `RequireSession` and a zero `SessionTTL` are preserved.
`validate.Struct` runs after defaults and before any filesystem access.

Construct the store **once** and inject it into the file tools,
`shell.Config.Workspace` (`store.Layout()`), the offload middleware and
`contextopt.Config.Backend`. Separately constructed stores intentionally do not
share files.

### Directory contract

```
<BaseDir>/
  <session-hash>/                 # 0700
    plans/                        # convention, created on demand
    logs/                         # convention
    analysis/                     # convention
    outputs/
      trunc/<tool>/<call-hash>.txt
    content/sha256/<full-sha256>  # contentcomp.Put
    .workspace/tmp/               # atomic-write temporaries, hidden from tools
    <owner>/<repo>/               # Layout.RepoDirFor, when used
```

Only paths relative to the session root cross the tool/LLM boundary. The same
path is available to `file_read` and, inside a shared shell sandbox, as
`/workspace/outputs/trunc/...`.

### Operations

```go
res, err := store.ReadFile(ctx, "logs/app.log", 0, 0)   // bounded, line ranges
n, err := store.WriteFile(ctx, "plans/plan.md", text, false) // atomic overwrite
n, err = store.WriteFile(ctx, "logs/run.log", line, true)    // serialized append
err = store.Edit(ctx, &filesystem.EditRequest{...})          // literal replace
entries, hasMore, err := store.List(ctx, "outputs", 0, 100)
matches, hasMore, truncated, skipped, err := store.Search(ctx, &filesystem.GrepRequest{...}, 0, 100)
ref, err := store.Put(ctx, original)                          // content-addressed
original, err = store.Get(ctx, ref)                           // exact restore
err = store.DeleteSessionFor(ctx, sessionID)                  // admin cleanup
```

`LsInfo`, `Read`, `GrepRaw` and `GlobInfo` implement `filesystem.Backend` and
return `ErrResultTooLarge` instead of silently truncating; the paged `List`,
`Glob` and `Search` methods are the bounded model-facing API. A missing
session, path, or glob/search root is reported as `ErrNotFound`, and `Put`
rejects NUL/binary content with `ErrBinaryContent` so every accepted
reference stays reversible. Tree walks (list, glob, search, quota accounting)
descend through `os.Root`, so a directory swapped for a symlink mid-walk can
never redirect a listing outside the session.

### Lifecycle

- `StartGC` uses the configured TTL/interval; zero TTL is a no-op.
  `StartGCWithInterval` treats a non-positive interval as a no-op. GC takes the
  per-session write lock before removing a stale directory.
- `Close` is idempotent, refuses new operations with `ErrClosed`, cancels GC,
  waits for in-flight work and removes only an auto-created temp root.
- `CheckStore(ctx, store)` probes the base directory with a temporary file;
  `Check(ctx, layout)` remains for the legacy layout.
- Every successful operation touches the session directory, so GC never depends
  on nested mtimes.

## Offload middleware

```go
mw, err := workspace.NewOffloadMiddleware(ctx, &workspace.OffloadConfig{
    Store:          store,
    MaxInlineBytes: 32 * 1024,
    ExcludedTools:  []string{"sensitive_tool"},
})
```

This is a thin factory over upstream `adk/middlewares/reduction`: results below
the threshold pass through byte-identically, larger ones are written to
`outputs/trunc/<tool>/<hash>.txt` in the current session and the model receives
a bounded preview plus that relative path for `file_read`. `file_read`,
`file_list`, `file_glob` and `file_search` are excluded by default so discovery
results are never offloaded recursively. The historical clear phase stays
disabled (`SkipClear`); `contextopt` owns history compaction.

## Security model

- Tool-facing paths are relative slash paths; absolute Unix/Windows paths,
  UNC paths, backslashes, NUL bytes, `..` segments, `.git` and `.workspace` are
  rejected. Empty/`.` is accepted only as a directory/search root.
- Every component is `Lstat`ed and symlinks are rejected; operations run through
  `os.Root`, which keeps confinement even if a same-session actor swaps a path
  component between check and use.
- Directories are `0700` and artifacts `0600`; writes must be UTF-8 text.
- Quotas are **best effort**: they are guarantees for cooperating writers using
  one `Store`, not for external writers, other pods or Dagger exports. A shared
  PVC needs volume quotas and a retention policy.
- Session hashes are namespace identifiers, not authorization. The host must
  supply a tenant-unique conversation id and enable `RequireSession` in
  multi-tenant deployments.
- File contents are untrusted data. Nothing is executed, sourced or treated as
  an instruction; a shell command always needs a separate explicit tool call.
- Permissions and TTL are not encryption: exclude sensitive producers from
  automatic offload and encrypt the volume if required. Error messages never
  contain artifact content, and model-facing output never contains a host path.
- Multiple stores/pods are supported only through atomic-write and idempotent
  semantics; append atomicity and quota precision depend on the backing
  filesystem, and there are no distributed locks or transactions.

## Checkup

`Check(ctx, layout)` validates the root and session resolution (including
fail-closed `RequireSession`); `CheckStore(ctx, store)` validates the store base
directory without requiring an ADK session.
