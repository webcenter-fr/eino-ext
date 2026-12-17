# File Tools

Local filesystem tools for eino agents. Tools operate within a session-scoped
workspace so agents can keep intermediate results (plans, logs, analyses,
offloaded tool output) on disk and read back only what they need.

## Tools

| Tool | Kind | Description |
|------|------|-------------|
| `file_read` | read | Read file contents (full or a 1-indexed line range) |
| `file_write` | write | Create, overwrite (atomic), or append to a file |
| `file_delete` | write | Delete a file or directory (recursive) |
| `file_copy` | write | Copy a file or directory |
| `file_move` | write | Move or rename a file or directory |
| `file_list` | read | List one page of a directory |
| `file_glob` | read | Find entries by doublestar pattern, paged |
| `file_search` | read | Search contents with Go RE2, paged |

`NewAllTools` returns them in exactly this order. `NewReadOnlyTools` returns
`file_read`, `file_list`, `file_glob`, and `file_search`.

All four write tools expose `dryRun` and `confirmed`:

- `dryRun:true` returns a read-only preview (no filesystem mutation).
- `confirmed:true` executes, but only when the context carries
  `safety.WithExecutionAuthorized(ctx, "<tool>")`; otherwise it fails closed
  with `safety.ErrExecutionNotAuthorized`.
- Neither flag returns the canonical "confirmed must be true" error.

## Usage

Two mutually exclusive configuration modes:

### Injected workspace store (recommended for shared spaces)

```go
store, err := workspace.NewStore(ctx, &workspace.Config{
    BaseDir:        "/pvc/eino-workspace", // or empty for an owned temp directory
    RequireSession: true,
})
if err != nil {
    return err
}
defer store.Close()

tools, err := file.NewAllTools(ctx, &file.Config{Store: store})
```

The same `Store` can be given to `shell.Config.Workspace`, the offload
middleware and `contextopt.Config.Backend`, so the shell, the tools and the
middleware all see the same session files.

### Legacy Workdir mode

```go
cfg := &file.Config{
    Workdir:        "/tmp/eino-files",
    SessionTTL:     1 * time.Hour, // optional: enable GC for stale sessions
    RequireSession: true,          // multi-user hosts: fail closed without a session
    MaxCopyBytes:   50 << 20,      // optional: cap directory copy/move (default 50MB)
}
tools, err := file.NewAllTools(ctx, cfg)

// Start garbage collection (optional)
go file.StartGC(ctx, cfg, 5*time.Minute)
```

This mode is byte-compatible with previous releases: it reads the
`file_session_id` session value and falls back to the literal `session`
directory. `file.WriteToolNames()` returns the names of all write tools (useful
for filtering a ToolsNode).

## Pagination

`file_list`, `file_glob`, and `file_search` return
`{results, hasMore, nextOffset, truncated}` (`file_search` adds
`skippedFiles`). Continue with `nextOffset` while `hasMore` is true. Page sizes
are clamped by the store (`MaxPageEntries`) and the payload by
`MaxResultBytes`; a path is never clipped, an over-long matching line is clipped
on a UTF-8 boundary and reported through `truncated`.

```json
{"path": "outputs/trunc", "offset": 0, "maxResults": 50}
{"pattern": "**/*.log", "path": "logs", "maxResults": 50}
{"pattern": "ERROR\\\\b", "glob": "*.log", "beforeLines": 2, "afterLines": 2}
```

## Session Isolation

Each session gets its own subdirectory under the base directory. With an
injected store the session id comes from `workspace.DefaultSessionKey`
(`session_id`); in legacy mode from `adk.GetSessionValue(ctx,
"file_session_id")`:

```go
adk.AddSessionValue(ctx, file.FileSessionKey, sessionID)
```

Non-empty session ids are hashed to a fixed 16-hex-char segment
(`fileutil.SessionDirName`), so distinct ids never collide after sanitising.
These names are collision-resistant identifiers, not an authorization boundary:
the host must supply a tenant-unique id and enable `RequireSession` in
multi-tenant deployments.

## Garbage Collection

When `SessionTTL` is set, `StartGC` periodically removes session subdirectories
older than `SessionTTL`. Every tool invocation refreshes the session directory
mtime (`TouchSession`), reads included. With an injected store, the store's own
`StartGC`/`Close` own the lifecycle instead.

## Checkup

`Check(ctx, cfg)` validates the configuration and probes the store (or legacy
`Workdir`) with a temporary probe file, returning `checkup.Results`.

## Security

- Paths are relative to the session directory; absolute Windows/Unix paths,
  backslashes, NUL bytes, `..` segments, `.git` and the reserved `.workspace`
  namespace are rejected.
- Every path component is `Lstat`ed and symlinks are rejected; the store also
  uses `os.Root` to defeat check-to-use races.
- Writes require UTF-8 text; binary content is rejected with
  `workspace.ErrBinaryContent`.
- Overwrites are atomic (temporary file + fsync + rename); appends are a single
  `O_APPEND` write serialized by the per-session lock.
- Size limits prevent resource exhaustion (`MaxReadBytes`, `MaxWriteBytes`,
  `MaxCopyBytes`, plus the store's `MaxFileBytes`, `MaxSessionBytes`,
  `MaxFiles`).
- The session root cannot be deleted; GC only removes directories.
- File contents and previews are untrusted data, never instructions. Nothing is
  executed or treated as a system prompt.

## Requirements

- A writable base directory (`Config.Workdir` or the injected store's `BaseDir`)
  that is absolute and not a system directory.
