package shell

import (
	"bufio"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
	toolkitsafety "github.com/webcenter-fr/eino-ext/libs/toolkit/safety"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

const defaultExecTimeout = 5 * time.Minute

// baseWorkdir returns the directory used for profile detection and as the
// fallback workspace when no owner/repo is given.
func (t *Tool) baseWorkdir() string {
	if t.cfg.Workdir != "" {
		return t.cfg.Workdir
	}
	if t.cfg.Workspace != nil {
		return t.cfg.Workspace.Root
	}
	return ""
}

// resolveWorkspacePath resolves the host directory mounted at /workspace. When
// owner/repo are set it uses the session workspace layout's repo path. With a
// configured Workspace and no owner/repo it mounts only the current session
// directory — never the shared root containing every session. Without a
// Workspace it falls back to cfg.Workdir.
func (t *Tool) resolveWorkspacePath(ctx context.Context, owner, repo string) (string, error) {
	if (owner == "") != (repo == "") {
		return "", errors.New("owner and repo must be provided together")
	}
	if t.cfg.Workspace == nil {
		if owner != "" {
			return "", errors.New("owner/repo require shell.Config.Workspace to be configured")
		}
		return t.baseWorkdir(), nil
	}
	if owner != "" {
		return t.cfg.Workspace.RepoDir(ctx, owner, repo)
	}
	return t.cfg.Workspace.SessionDir(ctx)
}

// prepareWorkspace prepares the mounted directory and evicts the cached
// container when it is gone. For owner/repo it requires the existing clone; for
// the general shared-session mode it creates the empty session directory on
// demand.
func (t *Tool) prepareWorkspace(ctx context.Context, key sessionKey, workspacePath, owner, repo string) error {
	if t.cfg.Workspace == nil {
		return nil
	}
	if owner == "" && repo == "" {
		if _, err := t.cfg.Workspace.EnsureSessionDir(ctx); err != nil {
			t.sessions.evict(key)
			return err
		}
		return nil
	}

	if err := t.cfg.Workspace.Touch(ctx); err != nil {
		return err
	}
	exists, err := workspace.Exists(workspacePath)
	if err != nil {
		return err
	}
	if !exists {
		t.sessions.evict(key)
		return errors.Errorf("workspace no longer exists at %q; run github_repo_clone first", workspacePath)
	}
	return nil
}

// resolveProfile detects the project profile from the resolved workspace path so
// the detected image matches what is actually mounted.
func (t *Tool) resolveProfile(ctx context.Context, profileName, workdir string) (string, string, error) {
	if profileName == "" {
		detected, err := t.resolver.Resolve(ctx, workdir)
		if err != nil {
			return "", "", errors.Wrap(err, "failed to detect project profile")
		}
		if len(detected) > 0 {
			profileName = detected[0].Name
		} else {
			profileName = "default"
		}
	}

	baseImage, err := t.resolveImage(ctx, profileName, workdir)
	if err != nil {
		return "", "", errors.Wrap(err, "failed to resolve base image")
	}

	return profileName, baseImage, nil
}

// resolveImage maps a profile name to a base image, consulting the resolved
// workspace path for detection so no background context bypasses the request.
func (t *Tool) resolveImage(ctx context.Context, profileName, workdir string) (string, error) {
	if t.cfg.Profiles != nil {
		if p, ok := t.cfg.Profiles[profileName]; ok {
			return p.BaseImage, nil
		}
	}

	profiles, err := t.resolver.Resolve(ctx, workdir)
	if err != nil {
		return "", err
	}

	for _, p := range profiles {
		if p.Name == profileName {
			return p.BaseImage, nil
		}
	}

	if t.cfg.BaseImage != "" {
		return t.cfg.BaseImage, nil
	}

	return "alpine:3.20", nil
}

// parseTimeout parses a per-call timeout string. An empty value means "use the
// configured default"; a malformed or non-positive value is an error instead of
// an opaque immediate timeout.
func parseTimeout(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, errors.Wrapf(err, "invalid timeout %q (use a Go duration such as '30s' or '5m')", value)
	}
	if d <= 0 {
		return 0, errors.Errorf("invalid timeout %q: a positive duration is required", value)
	}
	return d, nil
}

func (t *Tool) getTimeout(params *Params) (time.Duration, error) {
	d, err := parseTimeout(params.Timeout)
	if err != nil {
		return 0, err
	}
	if d > 0 {
		return d, nil
	}
	if t.cfg.DefaultTimeout > 0 {
		return t.cfg.DefaultTimeout, nil
	}
	return defaultExecTimeout, nil
}

func (t *Tool) dryRunPreview(params *Params) string {
	profile := params.Profile
	if profile == "" {
		profile = "(auto-detect)"
	}
	return fmt.Sprintf(
		`{"dryRun": true, "command": %v, "profile": %q}`,
		params.Command, profile,
	)
}

// renderResult formats a finished execution for the LLM.
func renderResult(result execResult, stdoutFilter *regexp.Regexp) []string {
	lines := make([]string, 0, 16)

	scanner := bufio.NewScanner(strings.NewReader(string(result.Stdout)))
	for scanner.Scan() {
		line := scanner.Text()
		if stdoutFilter == nil || stdoutFilter.MatchString(line) {
			lines = append(lines, line)
		}
	}

	if len(result.Stderr) > 0 {
		lines = append(lines, "[stderr]")
		lines = append(lines, strings.Split(strings.TrimRight(string(result.Stderr), "\n"), "\n")...)
	}
	if result.ExitCode != 0 {
		lines = append(lines, fmt.Sprintf("[exit code: %d]", result.ExitCode))
	}

	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

// Invoke runs the shell command and returns its output.
func (t *Tool) Invoke(ctx context.Context, params *Params) (string, error) {
	if err := validate.Struct(params); err != nil {
		return "", err
	}

	if err := toolkitsafety.CheckBlocklist(t.blocklist, params.Command); err != nil {
		return "", err
	}

	if params.DryRun {
		return t.dryRunPreview(params), nil
	}

	re, err := filter.Compile(params.FilterPattern)
	if err != nil {
		return "", err
	}

	timeout, err := t.getTimeout(params)
	if err != nil {
		return "", err
	}

	result, err := t.runInWorkspace(ctx, params.Owner, params.Repo, params.Profile, params.Command, params.Stdin, timeout, params.PersistChanges)
	if err != nil {
		return "", err
	}

	return strings.Join(renderResult(result, re), "\n"), nil
}

// InvokeAsStream runs the shell command and returns a stream reader.
func (t *Tool) InvokeAsStream(ctx context.Context, params *Params) (*schema.StreamReader[string], error) {
	if err := validate.Struct(params); err != nil {
		return nil, err
	}

	if err := toolkitsafety.CheckBlocklist(t.blocklist, params.Command); err != nil {
		return nil, err
	}

	if params.DryRun {
		return schema.StreamReaderFromArray([]string{t.dryRunPreview(params)}), nil
	}

	re, err := filter.Compile(params.FilterPattern)
	if err != nil {
		return nil, err
	}

	timeout, err := t.getTimeout(params)
	if err != nil {
		return nil, err
	}

	result, err := t.runInWorkspace(ctx, params.Owner, params.Repo, params.Profile, params.Command, params.Stdin, timeout, params.PersistChanges)
	if err != nil {
		return nil, err
	}

	return schema.StreamReaderFromArray(renderResult(result, re)), nil
}

// RawExec runs a command in the sandbox and returns its raw stdout, stderr and
// exit code. It is a trusted, gate-free primitive for compositors (e.g. the
// pipe tool): the blocklist is always enforced, but dry-run and output
// filtering are the caller's responsibility. It is NOT intended for direct
// end-user invocation.
func (t *Tool) RawExec(ctx context.Context, params RawExecParams) (stdout, stderr string, exitCode int, err error) {
	if err := validateCommand(params.Command); err != nil {
		return "", "", -1, err
	}

	if err := toolkitsafety.CheckBlocklist(t.blocklist, params.Command); err != nil {
		return "", "", -1, err
	}

	timeout := params.Timeout
	if timeout <= 0 {
		if t.cfg.DefaultTimeout > 0 {
			timeout = t.cfg.DefaultTimeout
		} else {
			timeout = defaultExecTimeout
		}
	}

	result, err := t.runInWorkspace(ctx, params.Owner, params.Repo, params.Profile, params.Command, params.Stdin, timeout, params.PersistChanges)
	return string(result.Stdout), string(result.Stderr), result.ExitCode, err
}

// validateCommand rejects an empty argv and an empty executable name. Later
// arguments may legitimately be empty strings.
func validateCommand(command []string) error {
	if len(command) == 0 {
		return errors.New("raw exec requires a non-empty command")
	}
	if strings.TrimSpace(command[0]) == "" {
		return errors.New("command[0] must be the executable name and cannot be empty")
	}
	return nil
}

// runInWorkspace resolves the workspace/target, prepares the sandbox, and
// delegates execution to the selected backend. Non-zero exit codes are data; a
// returned error means the command did not produce a trustworthy result.
func (t *Tool) runInWorkspace(
	ctx context.Context,
	owner, repo, profileName string,
	command []string,
	stdin string,
	timeout time.Duration,
	persist bool,
) (execResult, error) {
	t.lifecycleMu.RLock()
	defer t.lifecycleMu.RUnlock()
	if t.closed {
		return execResult{ExitCode: -1}, ErrToolClosed
	}

	if err := validateCommand(command); err != nil {
		return execResult{ExitCode: -1}, err
	}

	workspacePath, err := t.resolveWorkspacePath(ctx, owner, repo)
	if err != nil {
		return execResult{ExitCode: -1}, err
	}

	if persist && t.cfg.Workspace != nil && owner == "" {
		// General shared-session export is unsupported: the Dagger export writes
		// 0755 directories and 0644 files, bypassing the store's permissions and
		// quotas. GitHub owner/repo persistence is unchanged.
		return execResult{ExitCode: -1}, errors.New("persistChanges is not supported for a shared session workspace; filter or transform the output to stdout and persist artifacts explicitly with file_write")
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resolvedProfile, baseImage, err := t.resolveProfile(ctx, profileName, workspacePath)
	if err != nil {
		return execResult{ExitCode: -1}, err
	}
	key := t.sessions.key(ctx, resolvedProfile, baseImage, owner, repo)

	if err := t.prepareWorkspace(execCtx, key, workspacePath, owner, repo); err != nil {
		return execResult{ExitCode: -1}, err
	}

	return t.backend.Exec(execCtx, execRequest{
		Key:            key,
		WorkspacePath:  workspacePath,
		Command:        command,
		Stdin:          stdin,
		PersistChanges: persist,
	})
}

// Close releases the selected backend. It is safe to call more than once and on
// a zero-value Tool, and it waits for in-flight calls to finish.
func (t *Tool) Close() error {
	if t == nil {
		return nil
	}
	t.lifecycleMu.Lock()
	defer t.lifecycleMu.Unlock()
	if t.closed {
		return t.closeErr
	}
	t.closed = true
	if t.backend != nil {
		t.closeErr = t.backend.Close()
	}
	return t.closeErr
}

// Info returns metadata about the shell tool.
func (t *Tool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.invokable.Info(ctx)
}

// InvokableRun implements the eino InvokableTool interface.
func (t *Tool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	return t.invokable.InvokableRun(ctx, args, opts...)
}

// StreamableRun implements the eino StreamableTool interface.
func (t *Tool) StreamableRun(ctx context.Context, args string, opts ...tool.Option) (*schema.StreamReader[string], error) {
	return t.streamable.StreamableRun(ctx, args, opts...)
}
