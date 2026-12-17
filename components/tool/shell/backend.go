package shell

import (
	"context"

	"emperror.dev/errors"

	daggerlib "github.com/webcenter-fr/eino-ext/libs/toolkit/dagger"
)

var (
	// ErrToolClosed is returned when a call is made after Close.
	ErrToolClosed = errors.Sentinel("shell tool is closed")
	// ErrOutputLimit is returned by RawExec when a stream exceeded the capture
	// limit, because silently truncating a trusted pipeline is never acceptable.
	ErrOutputLimit = errors.Sentinel("shell output limit exceeded")
	// ErrUnsupportedBackendOption is returned when a per-call option cannot be
	// honored by the selected backend.
	ErrUnsupportedBackendOption = errors.Sentinel("shell option is unsupported by the selected backend")
	// ErrSidecarNotReady is returned when the configured sidecar Pod or
	// container cannot accept an exec yet.
	ErrSidecarNotReady = errors.Sentinel("shell sidecar is not ready")
	// ErrSidecarSecurity is returned when the target Pod violates the sidecar
	// security contract (hardening, secrets, mounts, or fsGroup).
	ErrSidecarSecurity = errors.Sentinel("shell sidecar violates its security contract")
	// ErrWorkspaceNotWritable is returned when the sidecar cannot write to the
	// shared workspace, which is a deployment error rather than a command error.
	ErrWorkspaceNotWritable = errors.Sentinel("shell workspace is not writable")
)

// backend is the execution environment behind shell_exec. It is deliberately
// small and unexported: hosts select a backend through Config.Backend instead
// of implementing this SPI.
type backend interface {
	// Exec runs one command and returns its captured streams and exit status.
	Exec(ctx context.Context, req execRequest) (execResult, error)
	// Check probes the backend and returns a human-readable diagnostic.
	Check(ctx context.Context) (message string, err error)
	// Close releases backend resources. It is idempotent.
	Close() error
}

// backendFactory constructs the selected backend and its session manager. It is
// the private seam that lets tests exercise construction without a network.
type backendFactory func(ctx context.Context, cfg *Config) (backend, *sessionManager, error)

// newBackend builds the backend selected by the normalized configuration.
// It never falls back to another backend on error.
func newBackend(ctx context.Context, cfg *Config) (backend, *sessionManager, error) {
	switch ResolveBackend(cfg.Backend) {
	case BackendDagger:
		return newDaggerBackend(ctx, cfg)
	case BackendKubernetes:
		b, err := newKubernetesBackend(ctx, cfg)
		if err != nil {
			return nil, nil, err
		}
		return b, newSessionManager(nil, cfg), nil
	default:
		return nil, nil, errors.Errorf("unsupported shell backend %q", cfg.Backend)
	}
}

// daggerBackend executes commands in Dagger container snapshots.
type daggerBackend struct {
	client   *daggerlib.Client
	cfg      *Config
	sessions *sessionManager
}

// newDaggerBackend connects a Dagger client and returns the backend together
// with the session manager it owns, so the Tool can share cache bookkeeping.
func newDaggerBackend(ctx context.Context, cfg *Config) (backend, *sessionManager, error) {
	workdir := cfg.Workdir
	if workdir == "" && cfg.Workspace != nil {
		workdir = cfg.Workspace.Root
	}
	client, err := daggerlib.NewClient(ctx, &daggerlib.EngineConfig{
		RegistryAuth: cfg.RegistryAuth,
		Workdir:      workdir,
	})
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to create Dagger client")
	}

	sessions := newSessionManager(client, cfg)
	return &daggerBackend{client: client, cfg: cfg, sessions: sessions}, sessions, nil
}

// Exec runs the command in the cached session container and optionally exports
// its /workspace changes back to the host.
func (b *daggerBackend) Exec(ctx context.Context, req execRequest) (execResult, error) {
	ses, err := b.sessions.getOrCreate(ctx, req.Key)
	if err != nil {
		return execResult{ExitCode: -1}, errors.Wrap(err, "failed to get session container")
	}

	stdout, stderr, exitCode, err := b.sessions.exec(ctx, ses, req.WorkspacePath, req.Command, req.Stdin)
	result := execResult{
		Stdout:      []byte(stdout),
		Stderr:      []byte(stderr),
		ExitCode:    exitCode,
		StdoutTotal: int64(len(stdout)),
		StderrTotal: int64(len(stderr)),
	}
	if err != nil {
		return result, err
	}

	if req.PersistChanges {
		if err := b.sessions.export(ctx, ses, req.WorkspacePath); err != nil {
			return result, err
		}
	}
	return result, nil
}

// Check probes the Dagger engine with a trivial exec.
func (b *daggerBackend) Check(ctx context.Context) (string, error) {
	version, _ := b.client.Version(ctx)

	cont, err := b.client.Container(ctx, "alpine:3.20")
	if err != nil {
		return "", errors.Wrap(err, "failed to create probe container")
	}

	synced, err := cont.WithExec([]string{"echo", "ok"}).Sync(ctx)
	if err != nil {
		return "", errors.Wrap(err, "failed to run probe command")
	}

	stdout, err := synced.Stdout(ctx)
	if err != nil {
		return "", errors.Wrap(err, "failed to read probe output")
	}

	msg := "Dagger engine reachable, trivial exec succeeded"
	if version != "" {
		msg += ", engine version: " + version
	}
	return msg + ", stdout: " + stdout, nil
}

// Close releases the Dagger client. It is safe with a nil client.
func (b *daggerBackend) Close() error {
	if b == nil || b.client == nil {
		return nil
	}
	return b.client.Close()
}
