package shell

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"emperror.dev/errors"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
)

// executorFactory builds a remotecommand executor for one exec URL.
type executorFactory func(config *rest.Config, execURL *url.URL) (remotecommand.Executor, error)

// execURLFactory builds the pods/exec URL for one PodExecOptions value.
type execURLFactory func(options *corev1.PodExecOptions) (*url.URL, error)

// kubernetesBackend executes commands in one administrator-configured sidecar
// container of one administrator-configured Pod through pods/exec.
type kubernetesBackend struct {
	cfg           *KubernetesConfig
	workspaceRoot string
	clientset     kubernetes.Interface
	restConfig    *rest.Config
	newExecutor   executorFactory
	urlFor        execURLFactory
	semaphore     chan struct{}
}

// newKubernetesBackend validates the target and builds the API client. It never
// creates Pods, and it never falls back to another backend.
func newKubernetesBackend(ctx context.Context, cfg *Config) (*kubernetesBackend, error) {
	if cfg.Kubernetes == nil {
		return nil, errors.New("the Kubernetes shell backend requires Config.Kubernetes")
	}

	workspaceRoot := cfg.Workdir
	if workspaceRoot == "" && cfg.Workspace != nil {
		workspaceRoot = cfg.Workspace.Root
	}
	if err := fileutil.ValidateRootDir(workspaceRoot); err != nil {
		return nil, errors.Wrap(err, "invalid Kubernetes workspace root")
	}

	restConfig := cfg.Kubernetes.RESTConfig
	if restConfig != nil {
		restConfig = rest.CopyConfig(restConfig)
	} else {
		inCluster, err := rest.InClusterConfig()
		if err != nil {
			return nil, errors.Wrap(err, errors.New("Kubernetes is the shell backend but no API configuration is available: provide Config.Kubernetes.RESTConfig, run with the in-cluster token/CA/namespace mounted, or select BackendDagger explicitly").Error())
		}
		restConfig = inCluster
	}

	clientset := cfg.Kubernetes.Clientset
	if clientset == nil {
		created, err := kubernetes.NewForConfig(restConfig)
		if err != nil {
			return nil, errors.Wrap(err, "failed to create the Kubernetes client for the shell sidecar")
		}
		clientset = created
	}

	concurrency := cfg.Kubernetes.MaxConcurrentExecs
	if concurrency <= 0 {
		concurrency = defaultKubernetesMaxConcurrentExec
	}

	b := &kubernetesBackend{
		cfg:           cfg.Kubernetes,
		workspaceRoot: workspaceRoot,
		clientset:     clientset,
		restConfig:    restConfig,
		newExecutor:   defaultExecutorFactory,
		semaphore:     make(chan struct{}, concurrency),
	}
	b.urlFor = b.execURL
	return b, nil
}

// defaultExecutorFactory builds a WebSocket-first executor with a SPDY fallback
// restricted to upgrade/proxy negotiation failures, as kubectl does.
func defaultExecutorFactory(config *rest.Config, execURL *url.URL) (remotecommand.Executor, error) {
	websocketExec, err := remotecommand.NewWebSocketExecutor(config, http.MethodGet, execURL.String())
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the WebSocket executor")
	}

	spdyExec, err := remotecommand.NewSPDYExecutor(config, http.MethodPost, execURL)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the SPDY executor")
	}

	exec, err := remotecommand.NewFallbackExecutor(websocketExec, spdyExec, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the exec fallback executor")
	}
	return exec, nil
}

// Exec runs one command in the sidecar container.
func (b *kubernetesBackend) Exec(ctx context.Context, req execRequest) (execResult, error) {
	argv, err := commandWithWorkdir(b.workspaceRoot, req.WorkspacePath, req.Command)
	if err != nil {
		return execResult{ExitCode: -1}, err
	}
	return b.run(ctx, argv, req.Stdin, req.CaptureLimit)
}

// run acquires a concurrency slot, validates the target, and streams the
// command. Non-zero exit statuses are returned as data, never retried.
func (b *kubernetesBackend) run(ctx context.Context, argv []string, stdin string, captureLimit int) (execResult, error) {
	select {
	case b.semaphore <- struct{}{}:
	case <-ctx.Done():
		return execResult{ExitCode: -1}, errors.Wrap(ctx.Err(), "waiting for a free sidecar exec slot")
	}
	defer func() { <-b.semaphore }()

	if _, err := b.podForExec(ctx); err != nil {
		return execResult{ExitCode: -1}, err
	}

	if captureLimit <= 0 {
		captureLimit = defaultKubernetesMaxCaptureBytes
	}

	options := &corev1.PodExecOptions{
		Container: b.cfg.Container,
		Command:   argv,
		Stdin:     true,
		Stdout:    true,
		Stderr:    true,
		TTY:       false,
	}

	execURL, err := b.urlFor(options)
	if err != nil {
		return execResult{ExitCode: -1}, errors.Wrap(err, "failed to build the pods/exec URL")
	}

	executor, err := b.newExecutor(b.restConfig, execURL)
	if err != nil {
		return execResult{ExitCode: -1}, errors.Wrap(err, "failed to create the pods/exec executor")
	}

	stdout := &boundedBuffer{limit: captureLimit}
	stderr := &boundedBuffer{limit: captureLimit}

	streamErr := executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  strings.NewReader(stdin),
		Stdout: stdout,
		Stderr: stderr,
		Tty:    false,
	})

	result := execResult{
		Stdout:          stdout.Bytes(),
		Stderr:          stderr.Bytes(),
		StdoutTotal:     stdout.total,
		StderrTotal:     stderr.total,
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
	}
	if streamErr == nil {
		return result, nil
	}

	var exitErr utilexec.ExitError
	if errors.As(streamErr, &exitErr) {
		result.ExitCode = exitErr.ExitStatus()
		return result, nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, errors.Wrapf(ctxErr, "shell exec in pod %s/%s container %q did not complete", b.cfg.Namespace, b.cfg.PodName, b.cfg.Container)
	}

	return result, errors.Wrapf(streamErr, "failed to exec in pod %s/%s container %q", b.cfg.Namespace, b.cfg.PodName, b.cfg.Container)
}

// execURL builds the pods/exec URL for the configured target.
func (b *kubernetesBackend) execURL(options *corev1.PodExecOptions) (*url.URL, error) {
	req := b.clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(b.cfg.PodName).
		Namespace(b.cfg.Namespace).
		SubResource("exec")

	req.VersionedParams(options, runtime.NewParameterCodec(scheme.Scheme))
	return req.URL(), nil
}

// podForExec fetches the target Pod and validates it before any exec.
func (b *kubernetesBackend) podForExec(ctx context.Context) (*corev1.Pod, error) {
	pod, err := b.clientset.CoreV1().Pods(b.cfg.Namespace).Get(ctx, b.cfg.PodName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.Append(
				ErrSidecarNotReady,
				errors.Wrapf(err, "shell sidecar Pod %s/%s does not exist", b.cfg.Namespace, b.cfg.PodName),
			)
		}
		if apierrors.IsForbidden(err) {
			return nil, errors.Wrapf(err, "not allowed to get pod %s/%s; the agent needs get on pods with resourceNames [%s]", b.cfg.Namespace, b.cfg.PodName, b.cfg.PodName)
		}
		return nil, errors.Wrapf(err, "failed to get shell sidecar Pod %s/%s", b.cfg.Namespace, b.cfg.PodName)
	}

	if err := b.checkReady(pod); err != nil {
		return nil, err
	}
	return pod, nil
}

// checkReady reports whether the Pod and its shell container can accept an exec.
func (b *kubernetesBackend) checkReady(pod *corev1.Pod) error {
	if pod.DeletionTimestamp != nil {
		return errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar Pod %s/%s is being deleted", b.cfg.Namespace, b.cfg.PodName))
	}
	if pod.Status.Phase != corev1.PodRunning {
		return errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar Pod %s/%s is in phase %q, want Running", b.cfg.Namespace, b.cfg.PodName, pod.Status.Phase))
	}

	found := false
	for _, container := range pod.Spec.Containers {
		if container.Name == b.cfg.Container {
			found = true
			break
		}
	}
	if !found {
		return errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar Pod %s/%s has no container named %q", b.cfg.Namespace, b.cfg.PodName, b.cfg.Container))
	}

	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != b.cfg.Container {
			continue
		}
		if !status.Ready {
			return errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar container %q of pod %s/%s is not ready", b.cfg.Container, b.cfg.Namespace, b.cfg.PodName))
		}
		if state := status.State.Running; state == nil {
			return errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar container %q of pod %s/%s is not running", b.cfg.Container, b.cfg.Namespace, b.cfg.PodName))
		}
		return nil
	}

	return errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar container %q of pod %s/%s has no status yet", b.cfg.Container, b.cfg.Namespace, b.cfg.PodName))
}

// Check probes the sidecar with a trivial exec.
func (b *kubernetesBackend) Check(ctx context.Context) (string, error) {
	result, err := b.run(ctx, []string{"/bin/echo", "ok"}, "", 0)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", errors.Append(
			ErrSidecarNotReady,
			errors.Errorf("the shell sidecar exited with status %d for the probe command", result.ExitCode),
		)
	}
	if strings.TrimSpace(string(result.Stdout)) != "ok" {
		return "", errors.Append(
			ErrSidecarNotReady,
			errors.New("the shell sidecar did not return the expected probe output"),
		)
	}
	return "Kubernetes sidecar reachable: pods/exec succeeded in the configured container", nil
}

// Close releases backend resources. Executors and streams are per call, so there
// is nothing persistent to close.
func (b *kubernetesBackend) Close() error {
	return nil
}

// commandWithWorkdir prefixes an argv with the GNU coreutils chdir wrapper,
// because pods/exec has no working-directory option. It never inserts shell
// syntax, never evaluates workspace content, and never mutates the caller argv.
func commandWithWorkdir(root, workdir string, command []string) ([]string, error) {
	argv := make([]string, 0, len(command)+3)

	if workdir == "" {
		return append(argv, command...), nil
	}
	if !filepath.IsAbs(workdir) {
		return nil, errors.Errorf("workspace path %q must be absolute", workdir)
	}
	if root != "" && !fileutil.IsWithinPath(root, workdir) {
		return nil, errors.Errorf("workspace path %q escapes the configured workspace root %q", workdir, root)
	}
	if _, err := fileutil.ResolveSymlinkSafe(root, workdir, false); err != nil {
		return nil, errors.Wrapf(err, "workspace path %q is not safe to use as a working directory", workdir)
	}

	argv = append(argv, "/usr/bin/env", "--chdir="+workdir, "--")
	return append(argv, command...), nil
}
