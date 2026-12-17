# `components/tool/shell`

An eino shell tool backed by the Dagger engine. It gives LLM agents a secure,
sandboxed shell inside an OCI base image (golang, node, python, etc.) with
shared caching across agents. It implements both `tool.InvokableTool` and
`tool.StreamableTool`.

## Usage

```go
cfg := &shell.Config{
    Workdir: "/path/to/project",
}
shellTool, err := shell.NewShellTool(ctx, cfg)

// With safety middleware:
tools, mw, err := shell.NewAllToolsWithSafety(ctx, cfg, nil)
```

## Workspace-aware execution

The shell can share a session workspace with the file tools, the offload
middleware and `contextopt`:

```go
store, err := workspace.NewStore(ctx, &workspace.Config{BaseDir: "/pvc/eino"})
cfg := &shell.Config{Workspace: store.Layout()}
```

Two behaviors follow from `Workspace`:

1. **With `owner` and `repo`** (GitHub clone mode) the container mounts
   `<root>/<session>/<owner>/<repo>` at `/workspace`; a missing clone fails with
   a `github_repo_clone` hint and evicts the cached container.
2. **Without `owner`/`repo`** (general shared-session mode) the container mounts
   **only** `<root>/<session>` at `/workspace`, never the shared root that
   contains every session. The directory is created on demand, so an empty
   session still gets a mount.

With `Workspace == nil`, the tool keeps mounting `Config.Workdir`, so existing
hosts are unchanged.

```json
{
  "command": ["go", "build", "./..."],
  "owner": "my-org",
  "repo": "my-repo"
}
```

### Container writes are throwaway by default

Dagger mounts a snapshot of the host directory. Container writes do **not**
reach the host unless the call sets `persistChanges: true`:

```json
{
  "command": ["go", "mod", "tidy"],
  "owner": "my-org",
  "repo": "my-repo",
  "persistChanges": true
}
```

On persistence, the tool exports `/workspace` to a temporary directory and
syncs the non-`.git` entries back onto the host workspace. Deletions are
propagated. The live `.git` directory is **never** exported back, so container
`git` commands cannot corrupt the refs that `github_commit_push` later pushes.

Without `persistChanges`, the exec is a throwaway sandbox run.

### Persistence is GitHub-only

In general shared-session mode (`Workspace` set, no `owner`/`repo`),
`persistChanges: true` fails closed before any container work:

```text
persistChanges is not supported for a shared session workspace; filter or
transform the output to stdout and persist artifacts explicitly with file_write
```

The Dagger export writes `0755` directories and `0644` files, which would bypass
the store's permissions and quotas. Filter or transform the output to stdout and
persist host artifacts explicitly with `file_write` instead. GitHub `owner/repo`
persistence is unchanged.

## Parameters

- `command`: the command to execute as an array of strings.
- `stdin`: optional text piped to the command's standard input.
- `profile`: optional profile override.
- `owner` / `repo`: optional session workspace target (must be provided
  together).
- `persistChanges`: export container `/workspace` changes back to the host
  (default false).
- `filterPattern`: optional Go RE2 regex applied to each output line.
- `timeout`: optional duration string (e.g. `30s`, `5m`).
- `dryRun`: return a preview without executing.

## Security

- Command blocklist prevents destructive commands (`rm`, `kill`, etc.) and is
  enforced on `Invoke`, `InvokeAsStream`, and `RawExec`.
- Egress network policy restricts outbound traffic.
- No confirmation gate: commands execute directly in the disposable sandbox
  (`shell_exec` is not a write tool). `dryRun=true` still returns a preview.
- Cached containers are keyed by `{session, profile, baseImage, owner, repo}`,
  so two sessions never share a container; the workspace is re-mounted on every
  exec, and entries are evicted when the session/repo directory is swept, when
  creating a shared session fails, or after `SessionIdleTTL` (default 1h).
- Profile detection and image resolution use the resolved session/repo path (the
  request context, never a background one), so the detected toolchain matches
  what is actually mounted.
- Workspace files are untrusted data. The shell never treats their content as
  instructions, and `filterPattern` output is still passed through the blocklist
  and egress policy.

## Path mapping

Session-relative paths used by the file tools map directly into the sandbox:

| Tool / middleware view | Sandbox view |
|---|---|
| `outputs/trunc/kubernetes_pod_log/ab12.txt` | `/workspace/outputs/trunc/kubernetes_pod_log/ab12.txt` |
| `plans/plan.md` | `/workspace/plans/plan.md` |
| `content/sha256/<hex>` | `/workspace/content/sha256/<hex>` |

So a pipeline can `grep`, `jq` or `awk` an offloaded artifact with shell
commands, then `file_write` the reduced result. The shell `stdin` parameter can
also feed text to `grep`/`jq` without a file.

## Composability

`RawExec` is a trusted, gate-free primitive that runs a command and returns raw
stdout/stderr/exit code. It always enforces the blocklist and is intended for
compositors such as the pipe tool, not direct end users.

`pipe` needs no code change: its zero-value `owner`/`repo` now resolves to the
current session directory when its shell has a `Workspace`, so pipelines operate
on the same files as `file_read`.

## Manual Dagger verification

The real mount/export path is covered by an opt-in test:

```bash
EINO_DAGGER_E2E=1 go test ./libs/toolkit/dagger -run TestDaggerWorkspaceE2E -v
```

Manual check: write a file on the host, run `go build` in the sandbox, run
`go mod tidy` with `persistChanges: true`, then confirm `.git` is untouched and
`github_status` sees the change.
