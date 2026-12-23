package shell

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"emperror.dev/errors"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	//nolint:staticcheck // k8s.io/streaming/pkg/httpstream is not a direct dependency; adding it would require a go.mod change.
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/redact"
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
			return nil, errors.Wrap(err, "Kubernetes is the shell backend but no API configuration is available: provide Config.Kubernetes.RESTConfig, run with the in-cluster token/CA/namespace mounted, or select BackendDagger explicitly")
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
		result.ExitCode = -1
		return result, errors.Wrapf(ctxErr, "shell exec in pod %s/%s container %q did not complete", b.cfg.Namespace, b.cfg.PodName, b.cfg.Container)
	}

	result.ExitCode = -1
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

	if _, err := validateSidecarPod(pod, b.cfg, b.workspaceRoot); err != nil {
		return nil, err
	}
	return pod, nil
}

// validateSidecarPod enforces the sidecar trust contract: the Pod must be
// running with a ready shell container, the shell must be hardened, the two
// named containers must share one writable volume at the same absolute path,
// and the shell must not see agent secrets or the Kubernetes token.
//
// These are structural checks only; the no-side-effect writability probe runs in
// Check so a normal command pays for one API GET, not two execs.
func validateSidecarPod(pod *corev1.Pod, cfg *KubernetesConfig, workspaceRoot string) (*corev1.Container, error) {
	if pod.DeletionTimestamp != nil {
		return nil, errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar Pod %s/%s is being deleted", cfg.Namespace, cfg.PodName))
	}
	if pod.Status.Phase != corev1.PodRunning {
		return nil, errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar Pod %s/%s is in phase %q, want Running", cfg.Namespace, cfg.PodName, pod.Status.Phase))
	}

	if pod.Spec.ShareProcessNamespace != nil && *pod.Spec.ShareProcessNamespace {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s sets shareProcessNamespace=true; the shell sidecar would see the agent environment", cfg.Namespace, cfg.PodName))
	}
	if pod.Spec.HostPID {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s sets hostPID=true; a host PID namespace exposes /proc/<pid>/root and /proc/<pid>/environ, so model-directed commands could read the agent environment, credentials and Kubernetes token", cfg.Namespace, cfg.PodName))
	}
	if pod.Spec.HostIPC {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s sets hostIPC=true; a host IPC namespace is forbidden by the sidecar contract because it exposes host shared memory and message queues", cfg.Namespace, cfg.PodName))
	}
	if pod.Spec.HostNetwork {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s sets hostNetwork=true; a host network namespace is forbidden by the sidecar contract because it bypasses Pod egress controls and exposes host and metadata endpoints", cfg.Namespace, cfg.PodName))
	}
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s must set automountServiceAccountToken: false and mount a projected token only into the agent container", cfg.Namespace, cfg.PodName))
	}

	shell := findContainer(pod.Spec.Containers, cfg.Container)
	if shell == nil {
		return nil, errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar Pod %s/%s has no container named %q", cfg.Namespace, cfg.PodName, cfg.Container))
	}

	agent := findContainer(pod.Spec.Containers, cfg.AgentContainer)
	if cfg.AgentContainer == cfg.Container || agent == nil {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s must run a distinct agent container named %q that shares the workspace volume", cfg.Namespace, cfg.PodName, cfg.AgentContainer))
	}

	if err := checkNoVolumesUnderWorkspace(pod, workspaceRoot); err != nil {
		return nil, err
	}
	if err := checkShellHardening(shell, pod.Spec.SecurityContext); err != nil {
		return nil, err
	}
	if err := checkShellIsolation(pod, shell); err != nil {
		return nil, err
	}
	if pod.Spec.SecurityContext == nil || pod.Spec.SecurityContext.FSGroup == nil || *pod.Spec.SecurityContext.FSGroup == 0 {
		return nil, errors.Append(ErrSidecarSecurity, errors.Errorf("Pod %s/%s must set a non-zero securityContext.fsGroup so both containers can write %s", cfg.Namespace, cfg.PodName, workspaceRoot))
	}
	if err := checkSharedWorkspace(pod, shell, agent, workspaceRoot); err != nil {
		return nil, err
	}

	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != cfg.Container {
			continue
		}
		if !status.Ready {
			return nil, errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar container %q of pod %s/%s is not ready", cfg.Container, cfg.Namespace, cfg.PodName))
		}
		if status.State.Running == nil {
			return nil, errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar container %q of pod %s/%s is not running", cfg.Container, cfg.Namespace, cfg.PodName))
		}
		return shell, nil
	}

	return nil, errors.Append(ErrSidecarNotReady, errors.Errorf("shell sidecar container %q of pod %s/%s has no status yet", cfg.Container, cfg.Namespace, cfg.PodName))
}

// checkShellHardening enforces the Kubernetes Restricted-profile requirements on
// the shell container.
func checkShellHardening(shell *corev1.Container, podSecurity *corev1.PodSecurityContext) error {
	sc := shell.SecurityContext
	if sc == nil {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must define a securityContext", shell.Name))
	}
	if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must set runAsNonRoot: true", shell.Name))
	}
	if sc.RunAsUser != nil && *sc.RunAsUser == 0 {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not run as UID 0", shell.Name))
	}
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must set allowPrivilegeEscalation: false", shell.Name))
	}
	if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must set readOnlyRootFilesystem: true and use volumes for writable paths", shell.Name))
	}
	if sc.Privileged != nil && *sc.Privileged {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not be privileged", shell.Name))
	}
	if sc.Capabilities == nil || !dropsAllCapabilities(sc.Capabilities.Drop) {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must drop ALL capabilities", shell.Name))
	}
	if len(sc.Capabilities.Add) > 0 {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not add capabilities", shell.Name))
	}
	if !hasSeccompProfile(sc.SeccompProfile, podSecurity) {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must set seccompProfile.type to RuntimeDefault or Localhost", shell.Name))
	}
	return nil
}

// checkShellIsolation rejects agent secret material on the shell container.
//
// Beyond Secret volumes and Secret env references it also rejects ConfigMap
// env references and credential-looking inline values: a model-directed
// `printenv NAME` in a shell_exec/pipe_exec call would otherwise return the
// value to the LLM (SEC-008).
func checkShellIsolation(pod *corev1.Pod, shell *corev1.Container) error {
	for _, env := range shell.Env {
		if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not read Secret %q through an environment variable", shell.Name, env.ValueFrom.SecretKeyRef.Name))
		}
		if env.ValueFrom != nil && env.ValueFrom.ConfigMapKeyRef != nil {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not read ConfigMap %q through an environment variable", shell.Name, env.ValueFrom.ConfigMapKeyRef.Name))
		}
		if env.Value != "" && redact.IsSensitiveKey(env.Name) {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q: inline env %q looks credential-bearing; keep credentials in the agent container only", shell.Name, env.Name))
		}
	}
	for _, envFrom := range shell.EnvFrom {
		if envFrom.SecretRef != nil {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not import Secret %q with envFrom", shell.Name, envFrom.SecretRef.Name))
		}
		if envFrom.ConfigMapRef != nil {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not import ConfigMap %q with envFrom", shell.Name, envFrom.ConfigMapRef.Name))
		}
	}

	for _, mount := range shell.VolumeMounts {
		volume := findVolume(pod.Spec.Volumes, mount.Name)
		if volume == nil {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q mounts undefined volume %q", shell.Name, mount.Name))
		}
		switch {
		case volume.Secret != nil:
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not mount Secret volume %q", shell.Name, volume.Name))
		case volume.HostPath != nil:
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not mount hostPath volume %q", shell.Name, volume.Name))
		case volume.Projected != nil && projectsSecretOrToken(volume.Projected):
			return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must not mount projected volume %q carrying a Secret or the service-account token; mount it only into the agent container", shell.Name, volume.Name))
		case !allowsShellMount(volume):
			return errors.Append(ErrSidecarSecurity, errors.Errorf(
				"shell container %q mounts volume %q; the shell sidecar may mount only the shared workspace (emptyDir/PVC) and a private emptyDir scratch, never Secret, ConfigMap, projected, CSI, DownwardAPI or hostPath volumes",
				shell.Name, volume.Name,
			))
		}
	}
	return nil
}

// checkNoVolumesUnderWorkspace rejects any volume other than an emptyDir or a
// PVC mounted at or under the shared workspace root by any container. The shell
// reads that tree, so credential material mounted there by the agent, an init
// container or another container would be readable by model-directed commands.
func checkNoVolumesUnderWorkspace(pod *corev1.Pod, workspaceRoot string) error {
	cleanRoot := filepath.Clean(workspaceRoot)

	containers := make([]corev1.Container, 0, len(pod.Spec.InitContainers)+len(pod.Spec.Containers))
	containers = append(containers, pod.Spec.InitContainers...)
	containers = append(containers, pod.Spec.Containers...)

	for _, container := range containers {
		for _, mount := range container.VolumeMounts {
			if !fileutil.IsWithinPath(cleanRoot, filepath.Clean(mount.MountPath)) {
				continue
			}
			volume := findVolume(pod.Spec.Volumes, mount.Name)
			if volume == nil {
				return errors.Append(ErrSidecarSecurity, errors.Errorf("container %q mounts undefined volume %q at %s, under the shared workspace %s", container.Name, mount.Name, mount.MountPath, cleanRoot))
			}
			if allowsShellMount(volume) {
				continue
			}
			return errors.Append(ErrSidecarSecurity, errors.Errorf(
				"container %q mounts volume %q at %s, under the shared workspace %s; the shell sidecar reads that tree, so only emptyDir or PVC volumes may be mounted there, never Secret, ConfigMap, projected token, CSI or DownwardAPI volumes",
				container.Name, volume.Name, mount.MountPath, cleanRoot,
			))
		}
	}
	return nil
}

// allowsShellMount reports whether a volume source may be mounted where the
// shell sidecar can read it: the shared workspace and a private scratch
// directory are the only sanctioned sources.
func allowsShellMount(volume *corev1.Volume) bool {
	return volume.EmptyDir != nil || volume.PersistentVolumeClaim != nil
}

// checkSharedWorkspace enforces the same-volume/same-path mount contract that
// makes the workspace visible to both containers.
func checkSharedWorkspace(pod *corev1.Pod, shell, agent *corev1.Container, workspaceRoot string) error {
	shellMount := findMountAt(shell, workspaceRoot)
	agentMount := findMountAt(agent, workspaceRoot)

	if shellMount == nil {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must mount the shared workspace at %s", shell.Name, workspaceRoot))
	}
	if agentMount == nil {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("agent container %q must mount the shared workspace at %s", agent.Name, workspaceRoot))
	}
	if shellMount.Name != agentMount.Name {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("agent and shell containers must mount the same volume at %s, got %q and %q", workspaceRoot, agentMount.Name, shellMount.Name))
	}
	if effectiveSubPath(shellMount) != effectiveSubPath(agentMount) {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("agent and shell containers must use the same subPath for %s", workspaceRoot))
	}
	if shellMount.ReadOnly {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container %q must mount %s read-write", shell.Name, workspaceRoot))
	}
	if agentMount.ReadOnly {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("agent container %q must mount %s read-write", agent.Name, workspaceRoot))
	}
	for _, mount := range []corev1.VolumeMount{*shellMount, *agentMount} {
		if mount.MountPropagation != nil && *mount.MountPropagation != corev1.MountPropagationNone {
			return errors.Append(ErrSidecarSecurity, errors.Errorf("volume %q must not use mount propagation", mount.Name))
		}
	}

	volume := findVolume(pod.Spec.Volumes, shellMount.Name)
	if volume == nil {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("shell container mounts undefined volume %q", shellMount.Name))
	}
	if volume.EmptyDir == nil && volume.PersistentVolumeClaim == nil {
		return errors.Append(ErrSidecarSecurity, errors.Errorf("workspace volume %q must be an emptyDir or a PersistentVolumeClaim", volume.Name))
	}
	return nil
}

func findContainer(containers []corev1.Container, name string) *corev1.Container {
	for i := range containers {
		if containers[i].Name == name {
			return &containers[i]
		}
	}
	return nil
}

func findVolume(volumes []corev1.Volume, name string) *corev1.Volume {
	for i := range volumes {
		if volumes[i].Name == name {
			return &volumes[i]
		}
	}
	return nil
}

func findMountAt(container *corev1.Container, path string) *corev1.VolumeMount {
	clean := filepath.Clean(path)
	for i := range container.VolumeMounts {
		if filepath.Clean(container.VolumeMounts[i].MountPath) == clean {
			return &container.VolumeMounts[i]
		}
	}
	return nil
}

func effectiveSubPath(mount *corev1.VolumeMount) string {
	return mount.SubPath + "|" + mount.SubPathExpr
}

func dropsAllCapabilities(drop []corev1.Capability) bool {
	for _, capability := range drop {
		if string(capability) == "ALL" {
			return true
		}
	}
	return false
}

func hasSeccompProfile(container *corev1.SeccompProfile, podSecurity *corev1.PodSecurityContext) bool {
	profile := container
	if profile == nil && podSecurity != nil {
		profile = podSecurity.SeccompProfile
	}
	if profile == nil {
		return false
	}
	return profile.Type == corev1.SeccompProfileTypeRuntimeDefault || profile.Type == corev1.SeccompProfileTypeLocalhost
}

// projectsSecretOrToken reports whether a projected volume carries Secret
// material into the container, either as a projected Secret or as the
// service-account token. Both are agent-only material; the shell sidecar must
// never see them, so a Secret projected into a volume is rejected exactly like
// a plain Secret volume.
func projectsSecretOrToken(projected *corev1.ProjectedVolumeSource) bool {
	for _, source := range projected.Sources {
		if source.Secret != nil || source.ServiceAccountToken != nil {
			return true
		}
	}
	return false
}

// Check probes the target in a bounded, ordered sequence: structural
// validation, a no-side-effect writability probe, then a trivial exec.
func (b *kubernetesBackend) Check(ctx context.Context) (string, error) {
	if _, err := b.podForExec(ctx); err != nil {
		return "", err
	}

	probe, err := b.run(ctx, []string{"/usr/bin/test", "-w", b.workspaceRoot}, "", 4096)
	if err != nil {
		return "", errors.Wrapf(err, "failed to probe workspace writability at %s", b.workspaceRoot)
	}
	if probe.ExitCode != 0 {
		return "", errors.Append(
			ErrWorkspaceNotWritable,
			errors.Errorf(
				"workspace %s is not writable by the shell sidecar (test -w exited with status %d): set a non-zero Pod securityContext.fsGroup, fix the volume ownership or mode, and mount the same volume read-write at that exact path in both containers",
				b.workspaceRoot, probe.ExitCode,
			),
		)
	}

	// The echo probe goes through the same workspace-cwd wrapper as a real
	// command: a missing GNU env or a broken workspace mount then fails the
	// health check instead of passing while every real exec would fail.
	echo, err := b.Exec(ctx, execRequest{
		WorkspacePath: b.workspaceRoot,
		Command:       []string{"/bin/echo", "ok"},
		CaptureLimit:  4096,
	})
	if err != nil {
		return "", err
	}
	if echo.ExitCode != 0 {
		return "", errors.Append(ErrSidecarNotReady, errors.Errorf("the shell sidecar exited with status %d for the probe command", echo.ExitCode))
	}
	if strings.TrimSpace(string(echo.Stdout)) != "ok" {
		return "", errors.Append(ErrSidecarNotReady, errors.New("the shell sidecar did not return the expected probe output"))
	}

	return fmt.Sprintf(
		"Kubernetes sidecar reachable: pods/exec succeeded in pod %s/%s container %q and %s is writable",
		b.cfg.Namespace, b.cfg.PodName, b.cfg.Container, b.workspaceRoot,
	), nil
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
