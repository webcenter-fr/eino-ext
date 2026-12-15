package kubernetes

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/confirm"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const podExecDescription = `
** General Purpose **
It executes a command in a specific pod in a specified Kubernetes cluster.

The command output can be filtered using a regex pattern, and the number of output lines can be limited using the maxLines parameter.

** IMPORTANT RULES **
Never use this tool to execute commands that may have side effects any where, such as creating, modifying or deleting resources. It should only be used for read-only commands, such as "cat /etc/os-release" or "ls /app". Always ensure that the command being executed does not violate the security policies of the cluster.

Additionally, commands matching a known destructive pattern (e.g., 'rm', 'kill', 'shutdown') are automatically blocked.

** Output **
It return a Raw string representing the command output of the pod. Each output line is separated by a newline character.

`

// PodExecParams defines the parameters for the PodExec function.
type PodExecParams struct {
	Cluster       string   `json:"cluster" validate:"required" jsonschema:"(required) The cluster to connect to."`
	Namespace     string   `json:"namespace" validate:"required" jsonschema:"(required) The namespace of the pod."`
	Name          string   `json:"name" validate:"required" jsonschema:"(required) The pod name."`
	Container     string   `json:"container,omitempty" validate:"omitempty" jsonschema:"(optional) The container name. If not specified, the command will be executed in the first container."`
	Command       []string `json:"command" validate:"required,min=1" jsonschema:"(required) The command to execute as an array of strings. Example: [\"ls\", \"-la\", \"/app\"]."`
	FilterPattern string   `json:"filterPattern,omitempty" validate:"omitempty" jsonschema:"(optional) A Go RE2 regex applied on each output line. Only matching lines are returned. RE2 does NOT support lookahead (?=...)/(?!...), lookbehind (?<=...)/(?<!...), or backreferences — such patterns return an error. Example: 'error|panic'. Invalid regex returns an error."`
	DryRun        bool     `json:"dryRun,omitempty" jsonschema:"(optional) If true, preview the command without executing it. Show the result to the user and ask for confirmation."`
	Confirmed     bool     `json:"confirmed,omitempty" jsonschema:"(optional) Must be true to actually execute the command. Set this after ensuring the command is safe and read-only."`
}

// PodExecTool is a tool that executes a command in a specific pod in a specified Kubernetes cluster.
// Implements both tool.InvokableTool (blocking) and tool.StreamableTool (streaming).
type PodExecTool struct {
	base       *baseTool
	invokable  tool.InvokableTool
	streamable tool.StreamableTool
	blocklist  []*regexp.Regexp
}

// DefaultBlocklist contains regex patterns for destructive commands that are
// blocked by default. Users may copy and extend this list when building custom
// blocklists.
var DefaultBlocklist = []string{
	`\brm\b`,
	`\brmdir\b`,
	`\bkill\b`,
	`\bkillall\b`,
	`\bpkill\b`,
	`\bshutdown\b`,
	`\breboot\b`,
	`\bhalt\b`,
	`\bpoweroff\b`,
	`\bdd\b`,
	`\bmkfs\w*`,
	`\bmkswap\b`,
	`\bmount\b`,
	`\bumount\b`,
	`\bswapon\b`,
	`\bswapoff\b`,
	`\bchmod\s+.*(--recursive|-R)\s+/`,
	`\bchown\s+.*(--recursive|-R)\s+/`,
	`\bchroot\b`,
	`\binsmod\b`,
	`\bmodprobe\b`,
	`\biptables\b`,
	`\bsystemctl\s+stop\b`,
	`\bsystemctl\s+disable\b`,
	`\bsystemctl\s+mask\b`,
	`>.*/dev/`,
	// Shell/script bypass vectors
	`\b(?:/usr/bin/|/bin/)?(?:ba|da|z)?sh\b`,
	`\b(?:/usr/bin/|/bin/)?(?:ba|da|z)?sh\s+-c\b`,
	`\b(?:/usr/bin/|/bin/)?python(?:3)?\s+-c\b`,
	`\b(?:/usr/bin/|/bin/)?python(?:3)?\s+-m\b`,
	`\b(?:/usr/bin/|/bin/)?perl\s+-e\b`,
	`\b(?:/usr/bin/|/bin/)?ruby\s+-e\b`,
	`\b(?:/usr/bin/|/bin/)?node\s+-e\b`,
	`\b(?:/usr/bin/|/bin/)?php\s+-r\b`,
	`\b(?:/usr/bin/|/bin/)?env\s+`,
	`\b(?:/usr/bin/|/bin/)?busybox\b`,
	`\b(?:/usr/bin/|/bin/)?toybox\b`,
	// Extended blocklist: additional escape vectors
	`\beval\b`,
	`\bsource\b`,
	`^\s*\.\s+`,
	`\bg?awk\b`,
	`\bnawk\b`,
	`\btar\s+.*--to-command`,
	`\bxargs\b`,
	`\binstall\b`,
	`\bcpio\b`,
	`\bscreen\b`,
	`\btmux\b`,
	`\bscript\b`,
	`\bexpect\b`,
	`\btee\b`,
	`\b(?:/usr/bin/|/bin/)?execlineb\b`,
	`\bopenssl\s+enc\b`,
}

func compileBlocklist(patterns []string) ([]*regexp.Regexp, error) {
	result := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid blocklist pattern %q", p)
		}
		result = append(result, re)
	}
	return result, nil
}

// checkBlocklist validates the command against the configured blocklist patterns.
func (t *PodExecTool) checkBlocklist(command []string) error {
	cmdStr := strings.Join(command, " ")
	for _, re := range t.blocklist {
		if re.MatchString(cmdStr) {
			return errors.Errorf("command %q is blocked by security policy (matches blocklist pattern %q)", cmdStr, re.String())
		}
	}
	return nil
}

// dryRunPreview returns a human-readable preview of the exec command that would
// be run, without actually executing it.
func (t *PodExecTool) dryRunPreview(params *PodExecParams) string {
	container := params.Container
	if container == "" {
		container = "(first container)"
	}
	return fmt.Sprintf(
		`{"dryRun": true, "cluster": %q, "namespace": %q, "pod": %q, "container": %q, "command": %v}`,
		params.Cluster, params.Namespace, params.Name, container, params.Command,
	)
}

// checkDryRunTarget verifies that the target pod exists before returning a
// dry-run preview. Only dry runs call it: the candidate search is read-only and
// must never run for an actual exec.
func (t *PodExecTool) checkDryRunTarget(ctx context.Context, params *PodExecParams) error {
	c, err := t.base.clientset(params.Cluster)
	if err != nil {
		return err
	}
	if _, err := c.CoreV1().Pods(params.Namespace).Get(ctx, params.Name, metav1.GetOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return t.base.missingResourceError(ctx, params.Cluster, podResource, params.Namespace, params.Name, err)
		}
		return errors.Wrap(err, "failed to get pod")
	}
	return nil
}

// Invoke executes a command in a pod and returns the output as a single string (non-streaming).
func (t *PodExecTool) Invoke(ctx context.Context, params *PodExecParams) (string, error) {
	// Validate params and check blocklist (applies to both dry-run and real exec).
	if err := validate.Struct(params); err != nil {
		return "", err
	}
	if err := t.checkBlocklist(params.Command); err != nil {
		return "", err
	}

	// Check namespace is allowed.
	if err := t.base.checkNamespace(params.Cluster, params.Namespace); err != nil {
		return "", err
	}

	// Dry-run: verify the target and return a preview without executing.
	if params.DryRun {
		if err := t.checkDryRunTarget(ctx, params); err != nil {
			return "", err
		}
		return t.dryRunPreview(params), nil
	}

	if err := confirm.RequireConfirmationCtx(ctx, "kubernetes_pod_exec", params.DryRun, params.Confirmed); err != nil {
		return "", err
	}

	config, err := t.base.restConfig(params.Cluster)
	if err != nil {
		return "", err
	}

	re, err := filter.Compile(params.FilterPattern)
	if err != nil {
		return "", err
	}

	c, err := t.base.clientset(params.Cluster)
	if err != nil {
		return "", err
	}

	req := c.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(params.Name).
		Namespace(params.Namespace).
		SubResource("exec")

	parameterCodec := runtime.NewParameterCodec(scheme.Scheme)
	req.VersionedParams(&corev1.PodExecOptions{
		Command:   params.Command,
		Container: params.Container,
		Stdin:     false,
		Stdout:    true,
		Stderr:    true,
		TTY:       false,
	}, parameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(config, "POST", req.URL())
	if err != nil {
		return "", errors.Wrap(err, "failed to create SPDY executor")
	}

	ctx, cancel := withTimeout(ctx, t.base.getExecTimeout(params.Cluster))
	defer cancel()

	var stdout, stderr bytes.Buffer
	err = exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  nil,
		Stdout: &stdout,
		Stderr: &stderr,
		Tty:    false,
	})
	if err != nil {
		return "", errors.Wrap(err, "error in Stream")
	}

	bufStdout := bufio.NewScanner(&stdout)
	var logs []string
	for bufStdout.Scan() {
		if re == nil || re.MatchString(bufStdout.Text()) {
			logs = append(logs, bufStdout.Text())
		}
	}
	if err := bufStdout.Err(); err != nil {
		return "", errors.Wrap(err, "error reading pod logs")
	}

	if stderr.Len() > 0 {
		logs = append(logs, stderr.String())
	}

	return strings.Join(logs, "\n"), nil
}

// InvokeAsStream executes a command in a pod and returns the output line-by-line as a schema.StreamReader[string].
func (t *PodExecTool) InvokeAsStream(ctx context.Context, params *PodExecParams) (*schema.StreamReader[string], error) {
	// Validate params and check blocklist (applies to both dry-run and real exec).
	if err := validate.Struct(params); err != nil {
		return nil, err
	}
	if err := t.checkBlocklist(params.Command); err != nil {
		return nil, err
	}

	// Check namespace is allowed.
	if err := t.base.checkNamespace(params.Cluster, params.Namespace); err != nil {
		return nil, err
	}

	// Dry-run: verify the target and return a preview stream without executing.
	if params.DryRun {
		if err := t.checkDryRunTarget(ctx, params); err != nil {
			return nil, err
		}
		sr, sw := schema.Pipe[string](1)
		sw.Send(t.dryRunPreview(params), nil)
		sw.Close()
		return sr, nil
	}

	if err := confirm.RequireConfirmationCtx(ctx, "kubernetes_pod_exec", params.DryRun, params.Confirmed); err != nil {
		return nil, err
	}

	config, err := t.base.restConfig(params.Cluster)
	if err != nil {
		return nil, err
	}

	re, err := filter.Compile(params.FilterPattern)
	if err != nil {
		return nil, err
	}

	c, err := t.base.clientset(params.Cluster)
	if err != nil {
		return nil, err
	}

	req := c.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(params.Name).
		Namespace(params.Namespace).
		SubResource("exec")

	parameterCodec := runtime.NewParameterCodec(scheme.Scheme)
	req.VersionedParams(&corev1.PodExecOptions{
		Command:   params.Command,
		Container: params.Container,
		Stdin:     false,
		Stdout:    true,
		Stderr:    true,
		TTY:       false,
	}, parameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(config, "POST", req.URL())
	if err != nil {
		return nil, errors.Wrap(err, "failed to create SPDY executor")
	}

	// execCtx must outlive this function: InvokeAsStream returns the stream
	// reader to the caller and the SPDY connection (DNS/TLS/upgrade) is set up
	// asynchronously in the goroutine below. Canceling here would abort the
	// in-flight request ("...lookup ...: operation was canceled"), so cancel
	// is deferred to the goroutine that owns execCtx.
	execCtx, cancel := withTimeout(ctx, t.base.getExecTimeout(params.Cluster))

	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()

	go func() {
		defer cancel()
		execErr := exec.StreamWithContext(execCtx, remotecommand.StreamOptions{
			Stdin:  nil,
			Stdout: stdoutW,
			Stderr: stderrW,
			Tty:    false,
		})
		if execErr != nil {
			_ = stdoutW.CloseWithError(execErr)
			_ = stderrW.CloseWithError(execErr)
		} else {
			_ = stdoutW.Close()
			_ = stderrW.Close()
		}
	}()

	sr, sw := schema.Pipe[string](100)

	go func() {
		defer sw.Close()

		// Stream one chunk per output line, with the line separator
		// preserved. Downstream consumers (eino's stream concat, safety
		// middleware audit collection) concatenate chunks without inserting
		// separators, so a trailing "\n" on every chunk is what keeps
		// multi-line output readable for the LLM and in the audit trail.
		scannerStdout := bufio.NewScanner(stdoutR)
		for scannerStdout.Scan() {
			line := scannerStdout.Text()
			if re == nil || re.MatchString(line) {
				if closed := sw.Send(line+"\n", nil); closed {
					return
				}
			}
		}
		if scanErr := scannerStdout.Err(); scanErr != nil {
			sw.Send("", errors.Wrap(scanErr, "error reading pod exec stream"))
		}

		stderrScanner := bufio.NewScanner(stderrR)
		for stderrScanner.Scan() {
			if closed := sw.Send(stderrScanner.Text()+"\n", nil); closed {
				return
			}
		}
	}()

	return sr, nil
}

// Info returns tool information by delegating to the embedded invokable tool.
func (t *PodExecTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.invokable.Info(ctx)
}

// InvokableRun executes the tool in non-streaming mode.
func (t *PodExecTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	return t.invokable.InvokableRun(ctx, args, opts...)
}

// StreamableRun executes the tool in streaming mode.
func (t *PodExecTool) StreamableRun(ctx context.Context, args string, opts ...tool.Option) (*schema.StreamReader[string], error) {
	return t.streamable.StreamableRun(ctx, args, opts...)
}

// NewPodExecTool creates a new PodExecTool that supports both invokable and streamable modes.
func NewPodExecTool(ctx context.Context, configs Configs) (*PodExecTool, error) {
	clientsets, err := BuildClientSets(ctx, configs, nil)
	if err != nil {
		return nil, err
	}
	dynamics, err := BuildClientDynamics(ctx, configs, nil)
	if err != nil {
		return nil, err
	}

	bl, err := compileBlocklist(DefaultBlocklist)
	if err != nil {
		return nil, err
	}

	podExecTool := &PodExecTool{
		base: &baseTool{
			configs:              configs,
			clientsets:           clientsets,
			dynamics:             dynamics,
			clients:              make(map[string]client.Client),
			knownClusters:        configs.GetClusterNames(),
			disallowedNamespaces: buildDisallowedNamespaces(configs),
		},
		blocklist: bl,
	}

	// Wire the non-streaming (invokable) path.
	invokable, err := utils.InferTool("kubernetes_pod_exec", podExecDescription, podExecTool.Invoke)
	if err != nil {
		return nil, err
	}
	podExecTool.invokable = invokable

	// Wire the streaming path.
	streamable, err := utils.InferStreamTool("kubernetes_pod_exec", podExecDescription, podExecTool.InvokeAsStream)
	if err != nil {
		return nil, err
	}
	podExecTool.streamable = streamable

	return podExecTool, nil
}
