# `components/tool/shell`

An eino tool that executes argv-style shell commands in an isolated backend and
returns bounded, framed output. It implements both `tool.InvokableTool` and
`tool.StreamableTool` as one tool named `shell_exec`.

Two backends share that contract:

| Backend | Selection | Runs in | Best for |
|---|---|---|---|
| **Kubernetes sidecar (default)** | `Backend` empty or `shell.BackendKubernetes` | one pre-deployed sidecar container of the agent Pod, through `pods/exec` | platform-managed agents on Kubernetes with a fixed, preinstalled, non-root tool image |
| Dagger (explicit opt-in) | `shell.BackendDagger` | Dagger container snapshots built from an OCI image per project profile | dynamic per-profile images, disposable per-call filesystems, non-Kubernetes use |

An empty `Backend` resolves to `DefaultBackend` (Kubernetes) through
`ResolveBackend`. The tool **fails closed**: it never falls back to Dagger when
the Kubernetes target, the in-cluster configuration, or the security preflight
is missing or invalid.

## Kubernetes backend (default, recommended)

In a hardened Pod the zero-value config is enough: the target comes from the
environment the kubelet already provides and the workspace defaults to
`/workspace`.

```go
cfg := &shell.Config{}
// POD_NAMESPACE         -> Config.Kubernetes.Namespace
// POD_NAME / HOSTNAME   -> Config.Kubernetes.PodName
// SHELL_CONTAINER_NAME  -> Config.Kubernetes.Container      (default "shell")
// AGENT_CONTAINER_NAME  -> Config.Kubernetes.AgentContainer (default "agent")
// Workdir    defaults to "/workspace"
// MaxCaptureBytes defaults to 1 MiB, MaxConcurrentExecs to 4

shellTool, err := shell.NewShellTool(ctx, cfg)
```

Out of cluster, provide the API configuration and the target explicitly:

```go
cfg := &shell.Config{
    Backend: shell.BackendKubernetes,
    Workdir: "/workspace",
    Kubernetes: &shell.KubernetesConfig{
        Namespace:      "agents",
        PodName:        "agent-0",
        Container:      "shell",
        AgentContainer: "agent",
        RESTConfig:     restConfig, // nil => rest.InClusterConfig()
        Clientset:      clientset,  // optional, for a custom transport or tests
    },
}
```

A missing target fails construction with an explicit migration hint; there is
no silent Dagger fallback.

### Storage: the same volume at the same absolute path

`Config.Workdir` (or `Config.Workspace.Root`) is the shared mount root. The
**same named volume must be mounted read-write at the identical absolute path
and effective `subPath` in both the agent and shell containers** — normally
`/workspace` in both. Access modes constrain nodes and Pods, never individual
containers:

| Volume type | Works for agent + sidecar in one Pod? | Requires | Survives container restart? | Survives Pod deletion? |
|---|---|---|---|---|
| `emptyDir` | **Yes** | same named volume, same absolute path, writable ownership (`fsGroup`), optional `sizeLimit` | yes | **no** |
| `emptyDir{medium: Memory}` | **Yes** | same as `emptyDir` plus a strict size limit; tmpfs writes count against the writer's memory | yes | **no** |
| PVC `ReadWriteOncePod` | **Yes** | Kubernetes 1.29+ semantics and a CSI driver that supports RWOP | yes | yes, if the PV/PVC is retained |
| PVC `ReadWriteOnce` | **Yes** | a provisioner supporting RWO; every container in the mounting Pod shares it | yes | yes, if retained and reattachable |
| PVC `ReadWriteMany` | Yes, but **unnecessary** for this topology | multi-node provisioner | yes | yes |
| `hostPath` | **Forbidden** | — | — | — |

`ReadWriteMany` is only needed when multiple Pods **on different nodes** write
concurrently. It does not make same-Pod sharing work and is not a substitute for
mount or permission configuration. Access modes also control attachment, not
write protection once mounted.

### `fsGroup` and writability

A hardened non-root sidecar with a read-only root filesystem cannot write a
`root:root 0755` volume. The Pod must set a **non-zero** `securityContext.fsGroup`
shared by both containers, and the volume ownership/mode must match:

```yaml
spec:
  securityContext:
    fsGroup: 2000
    fsGroupChangePolicy: OnRootMismatch   # avoids recursive chown at every mount
```

`fsGroupChangePolicy` only applies to volume types with `fsGroup`-controlled
ownership (`emptyDir`, `secret` and `configMap` are unaffected). A root-owned or
unwritable PVC is a **deployment error, not a library error**; do not rely on a
world-writable directory.

`shell.Check` verifies this without writing anything: it runs
`/usr/bin/test -w <workspace>` in the sidecar. A non-zero status becomes
`ErrWorkspaceNotWritable` naming the path, the status, and the `fsGroup`/ownership
remediation — with no stderr or secret values leaked.

### Agent-private paths are not shared

The agent container's own image rootfs and its private `/tmp` are **not** part of
the shared volume, so the sidecar can never see them. Write shared artifacts to
the mount (`/workspace`). If the agent needs scratch space, mount a separate
agent-only `emptyDir`; the sidecar's own `/tmp` must likewise be a separate
sidecar-only `emptyDir`.

Agent and sidecar writes are unsynchronized POSIX operations: the volume
supplies no locking, transaction, or conflict resolution. Serialize workflows
that must be ordered (`pipe` already serializes its steps).

### Required Pod contract

`validateSidecarPod` runs on every exec and fails closed with
`ErrSidecarSecurity`/`ErrSidecarNotReady` when the Pod does not satisfy:

- Pod `Running`, not deleting, readiness reports the shell container ready;
- no host namespaces: `shareProcessNamespace`, `hostPID`, `hostIPC` and
  `hostNetwork` must all be unset or `false` (a host or shared PID namespace
  exposes `/proc/<pid>/root` and `/proc/<pid>/environ`, hence the agent
  environment, credentials and token; host IPC/network are host namespaces that
  bypass the sidecar contract and Pod egress controls);
- `automountServiceAccountToken: false` at Pod level, with the projected
  token/CA mounted **only** into the agent container;
- shell container: `runAsNonRoot: true`, non-zero UID, `allowPrivilegeEscalation:
  false`, `readOnlyRootFilesystem: true`, `privileged: false`,
  `capabilities.drop: ["ALL"]`, no added capabilities, `seccompProfile.type:
  RuntimeDefault` (or a reviewed `Localhost` profile);
- no `Secret` env value, no `secretRef` `envFrom`;
- the shell may mount **only** `emptyDir` and PVC volumes: the shared workspace
  plus a private scratch directory (normally `/tmp`). Every other source —
  `Secret`, `ConfigMap`, any `projected` volume (including a Secret or the
  service-account token projected into it), `CSI`, `DownwardAPI`, `hostPath`,
  NFS, `ephemeral`, `image` — is rejected;
- no container (agent, init, or sidecar) may mount a non-`emptyDir`/PVC volume at
  or under the shared workspace root. The shell reads that whole tree, so a
  token, Secret, ConfigMap or CSI volume mounted there by any container would be
  readable by model-directed commands. The agent's projected
  service-account-token mount at `/var/run/secrets/kubernetes.io/serviceaccount`
  is outside the workspace and stays valid;
- a non-zero Pod `fsGroup`;
- both containers mounting one `emptyDir` or PVC volume at the same absolute
  path with the same `subPath`, read-write, and without mount propagation.

### RBAC and identity

The agent needs exactly these namespaced permissions, and the shell process
receives **no** Kubernetes token:

```yaml
rules:
  - apiGroups: [""]
    resources: ["pods"]
    resourceNames: ["agent-0"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods/exec"]
    resourceNames: ["agent-0"]
    verbs: ["create"]
```

The model can never choose a namespace, Pod, container, image, or identity:
the target is administrator configuration and `pods/exec` never accepts those
from the command.

### Network and tenancy limits

A same-Pod sidecar isolates the agent's **environment and filesystem** from
model-directed commands. It does **not** isolate the network namespace, the Pod
identity, loopback services, or other directories of a shared volume:

- one Pod is one shell trust domain (one tenant/principal, not mutually hostile
  sessions); use separate Pods and volumes for mutually untrusted tenants;
- no unauthenticated privileged agent API may listen on loopback, because the
  sidecar shares the Pod network;
- ordinary `NetworkPolicy` sees the Pod, not the container: when the agent needs
  broad egress and the shell must have none, use separate Pods or explicit
  Dagger;
- workspace session directories are identifiers, not authorization boundaries.

### Image

Build one small image per release: a pinned `debian:trixie-slim` base with GNU
`coreutils` (the `env --chdir` wrapper needs it), `findutils`, `grep`, `sed`,
`gawk`, `bash`, `jq`, `ripgrep`, `git`, `curl`, `ca-certificates`, and
`python3`; a numeric non-root user, fixed `HOME`, read-only rootfs, a small
`/tmp` `emptyDir`. Do not include cloud CLIs in the minimal variant. Deploy by
immutable digest. The image, chart, sidecar, NetworkPolicy, and RBAC live in
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform).

## Dagger backend (explicit opt-in)

```go
cfg := &shell.Config{
    Backend: shell.BackendDagger,
    Workdir: "/path/to/project",
}
shellTool, err := shell.NewShellTool(ctx, cfg)
```

The Dagger backend keeps its previous behavior: profile detection selects an OCI
image, a session container snapshot is cached per
`{session, profile, baseImage, owner, repo}`, container writes are throwaway
unless a GitHub clone call sets `persistChanges: true`, and `NetworkPolicy`
attaches the in-process egress proxy. `BaseImage`, `Profiles`,
`NetworkPolicy`, `CacheKey`, `RegistryAuth`, and `SessionIdleTTL` are accepted
here and rejected on Kubernetes.

`NetworkPolicy` is a **soft** control: `HTTP_PROXY` is honored by HTTP clients,
but raw TCP tools (`nc`, `psql`, `ssh`, direct dialers) ignore it. A hard
guarantee requires operator-side nftables or a `NetworkPolicy` on the engine.
`allowLocalNetwork` is accepted by config but is not consumed at execution time
in this repository.

## Workspace-aware execution (both backends)

```go
store, err := workspace.NewStore(ctx, &workspace.Config{BaseDir: "/pvc/eino"})
cfg := &shell.Config{Workspace: store.Layout()}
```

1. **With `owner` and `repo`** (GitHub clone mode) the sandbox works in
   `<root>/<session>/<owner>/<repo>`; a missing clone fails with a
   `github_repo_clone` hint.
2. **Without `owner`/`repo`** it works in `<root>/<session>` only — never the
   shared root that contains every session. The directory is created on demand.

On Kubernetes the sandbox path maps 1:1 to the agent's view of the shared
volume. On Dagger the host directory is mounted at `/workspace` and writes are
throwaway by default:

```json
{"command": ["go", "mod", "tidy"], "owner": "my-org", "repo": "my-repo", "persistChanges": true}
```

`persistChanges` is Dagger-only. Kubernetes writes are live, so the parameter is
rejected with `ErrUnsupportedBackendOption` rather than silently ignored. In
general shared-session mode Dagger also refuses it, because the export writes
`0755`/`0644` and would bypass store permissions.

## Parameters

- `command`: argv array (required). No implicit shell: `|`, `>`, `&&`, `$VAR`
  are not interpreted.
- `stdin`: optional text piped to the command.
- `profile`: optional image/profile override (**Dagger only**).
- `owner` / `repo`: optional workspace target (provided together).
- `persistChanges`: export sandbox changes back to the host (**Dagger only**).
- `filterPattern`: Go RE2 regex applied to stdout lines.
- `timeout`: Go duration string; must be positive.
- `dryRun`: preview without executing (no backend call).
- `allowLocalNetwork`: **Dagger only**; rejected on Kubernetes.

## Output and limits

Output is one formatter shared by `Invoke` and stream replay: stdout (filtered),
then `[stderr]` and the stderr lines, then `[exit code: N]` when the command
failed. A non-zero exit status is data, not a Go error.

Limits are per stream and independent:

| Setting | Kubernetes default | Dagger default |
|---|---|---|
| `MaxOutputBytes` (presented) | 64 KiB | unlimited |
| `MaxOutputLines` (presented) | 500 | unlimited |
| `Config.Kubernetes.MaxCaptureBytes` (retained while draining) | 1 MiB (max 10 MiB) | n/a |

Truncation is explicit: `[stdout truncated: showing 500 of 20000 lines and 65536
of 614400 bytes; refine the command (head, jq, rg) or filterPattern]` and
`[stdout capture truncated: retained ...]`. Invalid UTF-8 and NUL bytes are
replaced and marked `[stdout contained invalid UTF-8 or NUL bytes; ...]`; binary
output is not a byte-exact round trip. Kubernetes `Invoke`/stream output is
passed through `redact.Text`; `RawExec` never redacts and never truncates
silently — it returns the captured bytes with `ErrOutputLimit` instead.

## Security

- Command blocklist (defaults **plus** `Config.Blocklist`) is enforced on
  `Invoke`, `InvokeAsStream`, and `RawExec`. It is defense-in-depth, not a
  sandbox boundary.
- Kubernetes: fixed target, fail-closed security preflight, read-only rootfs,
  no token, no secrets, no hostPath; the only writable paths are the shared
  workspace and the sidecar's own scratch volume.
- **The model therefore gets no Kubernetes token.** The sidecar has no
  service-account token, no Secret, no ConfigMap and no projected volume, so a
  model-directed command cannot use the Pod's identity to `kubectl`-edit the
  current Deployment, read a Secret, or escalate inside the cluster. This is a
  static contract on the Pod spec: ambient cloud/node identity (instance roles,
  metadata endpoints, provider CSI secret drivers reachable from the shell) is
  **not** removed by it and still requires platform-side egress and identity
  controls.
- Dagger: session containers are keyed per session/profile/image/owner/repo and
  evicted on sweep, failed session creation, or `SessionIdleTTL` (default 1h).
- Workspace files are untrusted data: the tool never sources, imports, or
  executes a workspace file. A hostile workspace cannot change what runs; only
  the explicit argv runs.
- `shell_exec` is not a write tool (`WriteToolNames()` returns nil): the
  narrowly targeted sandbox is the mutation boundary. No model-directed exec in
  the agent container, the host, or an arbitrary production Pod is exposed.

## Profiles and factories

- `NewShellToolsForProfiles` returns one tool per detected profile when Dagger
  is explicit; on Kubernetes it returns exactly one entry keyed `default` and
  does not run profile detection, because the sidecar image is fixed.
- `NewAllToolsWithSafety` returns the tool plus the safety middleware.

## Migration from the previous default

```go
// Before (implicit Dagger):
cfg := &shell.Config{Workdir: "/path/to/project"}

// After: either provide the Kubernetes target and shared volume ...
cfg := &shell.Config{Workdir: "/workspace"}

// ... or keep Dagger explicitly:
cfg := &shell.Config{Backend: shell.BackendDagger, Workdir: "/path/to/project"}
```

See the top entry in `BREAKING_CHANGE.md`. Rollback is the explicit
`BackendDagger` selection; there is no automatic fallback in either direction.

## Manual verification

Unit tests use fakes and need neither Dagger nor a cluster. Real backends are
covered by opt-in tests:

```bash
EINO_DAGGER_E2E=1 EINO_DAGGER_WORKDIR=/path/to/project \
  go test ./components/tool/shell -run TestDaggerLatencyBaselineE2E -v

EINO_K8S_SHELL_E2E=1 EINO_K8S_SHELL_NAMESPACE=agents EINO_K8S_SHELL_POD=agent-0 \
  EINO_K8S_SHELL_CONTAINER=shell EINO_K8S_SHELL_WORKDIR=/workspace \
  go test ./components/tool/shell -run TestKubernetesSidecarE2E -v
```

Both log first-call and warm p50 timings instead of asserting thresholds. The
Dagger workspace mount/export path is additionally covered by:

```bash
EINO_DAGGER_E2E=1 go test ./libs/toolkit/dagger -run TestDaggerWorkspaceE2E -v
```
