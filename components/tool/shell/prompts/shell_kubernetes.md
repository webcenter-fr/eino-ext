
** Backend: Kubernetes sidecar container **
Commands run as a fixed, preinstalled non-root user in a sidecar container of the agent Pod. The image is chosen by the platform, not by this call: there is no `profile` selection, no `persistChanges`, and no per-call network override.

- The workspace is a shared volume mounted at the same absolute path in the agent and shell containers, so files you write with `file_write` are immediately visible here, and files created by a command are immediately visible to the file tools. There is no snapshot, export, or throwaway layer.
- The sidecar root filesystem is read-only by design: install tools in the image, not at runtime (`apt-get`, `pip`, `npm` will fail). Write only inside the workspace or the sidecar's scratch directory.
- The Pod has no Kubernetes token inside the shell container, and no agent environment variables are inherited.
- Concurrent commands from the agent and the sidecar are unsynchronized filesystem operations: no locking or conflict resolution is provided, so serialize workflows that must be ordered.
