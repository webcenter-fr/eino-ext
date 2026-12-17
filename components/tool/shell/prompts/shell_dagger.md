
** Backend: Dagger container snapshots (explicit opt-in) **
Each session keeps a Dagger container snapshot built from an OCI base image selected by the detected project profile (golang, node, python, …). The `profile` parameter overrides that image.

- The container runs as root, so you can install tools once with apt-get, pip, npm or go install and reuse them in later calls of the same session.
- Container writes are throwaway: they do not change the host files unless the call targets a GitHub clone (`owner`/`repo`) and sets `persistChanges: true`. In general shared-session mode `persistChanges` is refused — filter or transform the output to stdout, then persist the reduced result explicitly with `file_write`.
- `allowLocalNetwork: true` overrides the Dagger egress policy for one call, but that policy is a soft control: tools that ignore proxy environment variables bypass it.
