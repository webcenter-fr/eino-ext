package shell

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"emperror.dev/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
)

// fakeExecutor scripts one remotecommand stream and records what it received.
type fakeExecutor struct {
	mu        sync.Mutex
	calls     int
	options   *corev1.PodExecOptions
	stdin     string
	stdout    []byte
	stderr    []byte
	streamErr error
	delay     time.Duration
	active    int
	maxActive int
	hook      func(call int, options *corev1.PodExecOptions) (stdout, stderr []byte, err error)
}

// recordOptions captures the exec request built by the backend.
func (f *fakeExecutor) recordOptions(options *corev1.PodExecOptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.options = options
}

func (f *fakeExecutor) Stream(options remotecommand.StreamOptions) error {
	return f.StreamWithContext(context.Background(), options)
}

func (f *fakeExecutor) StreamWithContext(ctx context.Context, options remotecommand.StreamOptions) error {
	f.mu.Lock()
	f.calls++
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()

	if options.Stdin != nil {
		data, err := io.ReadAll(options.Stdin)
		if err != nil {
			return err
		}
		f.mu.Lock()
		f.stdin = string(data)
		f.mu.Unlock()
	}

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	f.mu.Lock()
	call := f.calls
	hook := f.hook
	execOptions := f.options
	f.mu.Unlock()

	stdout, stderr, streamErr := f.stdout, f.stderr, f.streamErr
	if hook != nil {
		stdout, stderr, streamErr = hook(call, execOptions)
	}

	if _, err := options.Stdout.Write(stdout); err != nil {
		return err
	}
	if _, err := options.Stderr.Write(stderr); err != nil {
		return err
	}
	return streamErr
}

func (f *fakeExecutor) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// kubernetesFixture builds an executable backend against a fake clientset.
type kubernetesFixture struct {
	backend  *kubernetesBackend
	executor *fakeExecutor
	cfg      *Config
}

func newKubernetesFixture(t *testing.T, cfg *Config, objects ...runtime.Object) *kubernetesFixture {
	t.Helper()

	normalized, err := normalizeConfig(cfg)
	require.NoError(t, err)

	backend, err := newKubernetesBackend(context.Background(), normalized)
	require.NoError(t, err)

	executor := &fakeExecutor{stdout: []byte("hello\n")}
	backend.clientset = fake.NewSimpleClientset(objects...)
	backend.urlFor = func(options *corev1.PodExecOptions) (*url.URL, error) {
		executor.recordOptions(options)
		return url.Parse("https://example.test/api/v1/namespaces/ns/pods/pod/exec")
	}
	backend.newExecutor = func(*rest.Config, *url.URL) (remotecommand.Executor, error) {
		return executor, nil
	}

	return &kubernetesFixture{backend: backend, executor: executor, cfg: normalized}
}

// securePod is a Pod that satisfies the sidecar security contract.
func securePod() *corev1.Pod {
	fsGroup := int64(2000)

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "ns"},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: ptr(false),
			SecurityContext:              &corev1.PodSecurityContext{FSGroup: &fsGroup},
			Containers: []corev1.Container{
				{
					Name:            "agent",
					VolumeMounts:    []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}},
					SecurityContext: &corev1.SecurityContext{},
				},
				{
					Name:            "shell",
					VolumeMounts:    []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}},
					SecurityContext: hardenedSecurityContext(),
				},
			},
			Volumes: []corev1.Volume{{
				Name:         "workspace",
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
			}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "agent", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "shell", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		},
	}
}

// hardenedSecurityContext is the Kubernetes Restricted-profile shell container
// context.
func hardenedSecurityContext() *corev1.SecurityContext {
	nonRoot := true
	readOnly := true
	noEscalation := false
	privileged := false
	runAs := int64(1000)

	return &corev1.SecurityContext{
		RunAsNonRoot:             &nonRoot,
		RunAsUser:                &runAs,
		ReadOnlyRootFilesystem:   &readOnly,
		AllowPrivilegeEscalation: &noEscalation,
		Privileged:               &privileged,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

func ptr[T any](v T) *T {
	return &v
}

func kubernetesConfig(overrides func(*KubernetesConfig)) *Config {
	target := &KubernetesConfig{
		Namespace:  "ns",
		PodName:    "agent",
		RESTConfig: &rest.Config{Host: "https://example.test"},
	}
	if overrides != nil {
		overrides(target)
	}
	return &Config{
		Backend:    BackendKubernetes,
		Workdir:    "/workspace",
		Kubernetes: target,
	}
}

func TestKubernetesBackendExec(t *testing.T) {
	fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
	original := []string{"printf", "hello"}

	result, err := fixture.backend.Exec(context.Background(), execRequest{
		WorkspacePath: "/workspace",
		Command:       original,
		Stdin:         "piped",
	})
	require.NoError(t, err)
	assert.Equal(t, "hello\n", string(result.Stdout))
	assert.Equal(t, 0, result.ExitCode)
	require.NotNil(t, fixture.executor.options)
	assert.False(t, fixture.executor.options.TTY, "exec must not allocate a TTY")
	assert.Equal(t, "shell", fixture.executor.options.Container)
	assert.Equal(t, "piped", fixture.executor.stdin, "stdin must be forwarded")
	assert.Equal(t, []string{"/usr/bin/env", "--chdir=/workspace", "--", "printf", "hello"}, fixture.executor.options.Command)
	assert.Equal(t, []string{"printf", "hello"}, original, "the caller argv must not be mutated")
}

func TestKubernetesBackendExecExitCode(t *testing.T) {
	fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
	fixture.executor.streamErr = utilexec.CodeExitError{Err: errors.New("exit status 17"), Code: 17}
	fixture.executor.stdout = []byte("partial\n")

	result, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"fail"}})
	require.NoError(t, err, "a non-zero exit status is data, not an error")
	assert.Equal(t, 17, result.ExitCode)
	assert.Equal(t, "partial\n", string(result.Stdout))
}

func TestKubernetesBackendExecTransportError(t *testing.T) {
	fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
	fixture.executor.streamErr = errors.New("stream broken")
	fixture.executor.stdout = []byte("before\n")

	result, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"cat"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to exec")
	assert.Equal(t, "before\n", string(result.Stdout))
	assert.Equal(t, -1, result.ExitCode, "a transport failure must never look like a successful status")
	assert.Equal(t, 1, fixture.executor.callCount(), "a transport error must never be retried")
}

func TestKubernetesBackendExecTargetErrors(t *testing.T) {
	deleting := securePod()
	now := metav1.Now()
	deleting.DeletionTimestamp = &now

	pending := securePod()
	pending.Status.Phase = corev1.PodPending

	missingContainer := securePod()
	missingContainer.Spec.Containers = missingContainer.Spec.Containers[:1]

	notReady := securePod()
	notReady.Status.ContainerStatuses[1].Ready = false

	tests := []struct {
		name string
		pod  *corev1.Pod
	}{
		{name: "missing pod"},
		{name: "deleting pod", pod: deleting},
		{name: "pending pod", pod: pending},
		{name: "missing container", pod: missingContainer},
		{name: "not ready container", pod: notReady},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []runtime.Object
			if tt.pod != nil {
				objects = append(objects, tt.pod)
			}
			fixture := newKubernetesFixture(t, kubernetesConfig(nil), objects...)

			_, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"echo"}})
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrSidecarNotReady)
			assert.Zero(t, fixture.executor.callCount(), "the executor must not run for an invalid target")
		})
	}
}

func TestKubernetesBackendExecForbidden(t *testing.T) {
	pod := securePod()

	t.Run("get forbidden", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), pod)
		client := fake.NewSimpleClientset(pod)
		client.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "agent", errors.New("denied"))
		})
		fixture.backend.clientset = client

		_, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"echo"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get on pods")
		assert.Zero(t, fixture.executor.callCount())
	})

	t.Run("exec forbidden", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), pod)
		fixture.executor.streamErr = apierrors.NewForbidden(schema.GroupResource{Resource: "pods/exec"}, "agent", errors.New("denied"))

		_, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"echo"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "denied")
		assert.Equal(t, 1, fixture.executor.callCount(), "an exec failure must not be retried")
	})
}

func TestKubernetesBackendCaptureLimits(t *testing.T) {
	fixture := newKubernetesFixture(t, kubernetesConfig(func(k *KubernetesConfig) {
		k.MaxCaptureBytes = 65536
	}), securePod())
	fixture.executor.stdout = []byte(strings.Repeat("a", 100000))

	result, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"yes"}, CaptureLimit: 65536})
	require.NoError(t, err)
	assert.Len(t, result.Stdout, 65536, "capture must be bounded")
	assert.True(t, result.StdoutTruncated)
	assert.EqualValues(t, 100000, result.StdoutTotal, "the total must still be reported")
}

func TestKubernetesBackendSemaphore(t *testing.T) {
	t.Run("cancellation while waiting", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(func(k *KubernetesConfig) {
			k.MaxConcurrentExecs = 1
		}), securePod())
		fixture.executor.delay = 200 * time.Millisecond

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			_, _ = fixture.backend.Exec(context.Background(), execRequest{Command: []string{"sleep"}})
		}()

		require.Eventually(t, func() bool { return fixture.executor.callCount() == 1 }, time.Second, 5*time.Millisecond)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := fixture.backend.Exec(ctx, execRequest{Command: []string{"echo"}})
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
		<-firstDone

		// The slot is released, so a following call succeeds.
		_, err = fixture.backend.Exec(context.Background(), execRequest{Command: []string{"echo"}})
		require.NoError(t, err)
	})

	t.Run("concurrency never exceeds the limit", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(func(k *KubernetesConfig) {
			k.MaxConcurrentExecs = 2
		}), securePod())
		fixture.executor.delay = 20 * time.Millisecond

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"echo"}})
				assert.NoError(t, err)
			}()
		}
		wg.Wait()

		assert.Equal(t, 8, fixture.executor.callCount())
		assert.LessOrEqual(t, fixture.executor.maxActive, 2)
	})
}

func TestKubernetesBackendContextCancellationDuringStream(t *testing.T) {
	fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
	fixture.executor.delay = time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	result, err := fixture.backend.Exec(ctx, execRequest{Command: []string{"sleep"}})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "did not complete")
	assert.Equal(t, -1, result.ExitCode, "a cancelled exec must never look like a successful status")
}

func TestKubernetesBackendClose(t *testing.T) {
	fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
	assert.NoError(t, fixture.backend.Close())
	assert.NoError(t, fixture.backend.Close())
}

func TestCommandWithWorkdir(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "session"), 0o755))

	argv, err := commandWithWorkdir(root, root+"/session", []string{"ls"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/usr/bin/env", "--chdir=" + root + "/session", "--", "ls"}, argv)

	argv, err = commandWithWorkdir(root, "", []string{"ls"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ls"}, argv, "an empty workspace is not wrapped")

	_, err = commandWithWorkdir(root, "relative/path", []string{"ls"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absolute")

	_, err = commandWithWorkdir(root, root+"/../escape", []string{"ls"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes")

	symlinked := filepath.Join(root, "link")
	require.NoError(t, os.Symlink(root, symlinked))
	_, err = commandWithWorkdir(root, symlinked, []string{"ls"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")

	_, err = commandWithWorkdir(root, root+"/missing/nested", []string{"ls"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
}

func TestKubernetesBackendExecURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(server.Close)

	normalized, err := normalizeConfig(&Config{
		Backend: BackendKubernetes,
		Workdir: "/workspace",
		Kubernetes: &KubernetesConfig{
			Namespace:  "ns",
			PodName:    "agent",
			RESTConfig: &rest.Config{Host: server.URL},
		},
	})
	require.NoError(t, err)

	backend, err := newKubernetesBackend(context.Background(), normalized)
	require.NoError(t, err)

	execURL, err := backend.execURL(&corev1.PodExecOptions{
		Container: "shell",
		Command:   []string{"ls"},
		Stdin:     true,
		Stdout:    true,
		Stderr:    true,
	})
	require.NoError(t, err)

	assert.Equal(t, "/api/v1/namespaces/ns/pods/agent/exec", execURL.Path)
	query := execURL.Query()
	assert.Equal(t, "shell", query.Get("container"))
	assert.Equal(t, []string{"ls"}, query["command"])
	assert.Equal(t, "true", query.Get("stdin"))
	assert.Equal(t, "true", query.Get("stdout"))
	assert.Equal(t, "true", query.Get("stderr"))
	assert.NotEqual(t, "true", query.Get("tty"), "tty must not be requested")
}

func TestNewKubernetesBackendRequiresTarget(t *testing.T) {
	t.Run("nil sub-config", func(t *testing.T) {
		_, err := newKubernetesBackend(context.Background(), &Config{Backend: BackendKubernetes, Workdir: "/workspace"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Config.Kubernetes")
	})

	t.Run("unsafe workspace root", func(t *testing.T) {
		_, err := newKubernetesBackend(context.Background(), &Config{
			Backend:    BackendKubernetes,
			Workdir:    "/",
			Kubernetes: &KubernetesConfig{Namespace: "ns", PodName: "agent"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "workspace root")
	})
}

func TestValidateSidecarPodSecurity(t *testing.T) {
	fsGroupZero := int64(0)
	root := int64(0)
	escalation := true
	privileged := true
	sharePID := true
	automount := true

	tests := []struct {
		name   string
		mutate func(*corev1.Pod)
	}{
		{
			name:   "shared process namespace",
			mutate: func(p *corev1.Pod) { p.Spec.ShareProcessNamespace = &sharePID },
		},
		{
			name:   "automount token unset",
			mutate: func(p *corev1.Pod) { p.Spec.AutomountServiceAccountToken = nil },
		},
		{
			name:   "automount token enabled",
			mutate: func(p *corev1.Pod) { p.Spec.AutomountServiceAccountToken = &automount },
		},
		{
			name: "runAsNonRoot unset",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.RunAsNonRoot = nil
			},
		},
		{
			name: "runs as root",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.RunAsUser = &root
			},
		},
		{
			name: "privilege escalation allowed",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.AllowPrivilegeEscalation = &escalation
			},
		},
		{
			name: "privilege escalation unset",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.AllowPrivilegeEscalation = nil
			},
		},
		{
			name: "writable root filesystem",
			mutate: func(p *corev1.Pod) {
				writable := false
				p.Spec.Containers[1].SecurityContext.ReadOnlyRootFilesystem = &writable
			},
		},
		{
			name: "privileged container",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.Privileged = &privileged
			},
		},
		{
			name: "capabilities missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.Capabilities = nil
			},
		},
		{
			name: "capabilities not dropped",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.Capabilities = &corev1.Capabilities{Drop: []corev1.Capability{"NET_RAW"}}
			},
		},
		{
			name: "capabilities added",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.Capabilities.Add = []corev1.Capability{"SYS_ADMIN"}
			},
		},
		{
			name: "seccomp missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext.SeccompProfile = nil
			},
		},
		{
			name: "secret environment variable",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].Env = []corev1.EnvVar{{
					Name:      "TOKEN",
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-token"}, Key: "token"}},
				}}
			},
		},
		{
			name: "secret envFrom",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-token"}}}}
			},
		},
		{
			// SEC-008: a ConfigMap-backed env var is readable by a
			// model-directed printenv just like a Secret one.
			name: "configMap valueFrom",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].Env = []corev1.EnvVar{{
					Name:      "CONFIG",
					ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-config"}, Key: "value"}},
				}}
			},
		},
		{
			name: "configMap envFrom",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].EnvFrom = []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-config"}}}}
			},
		},
		{
			// SEC-008: an inline credential-looking value is exposed the same way.
			name: "inline credential-bearing env",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].Env = []corev1.EnvVar{{Name: "GITHUB_TOKEN", Value: "ghp_inline"}}
			},
		},
		{
			name: "secret volume mounted",
			mutate: func(p *corev1.Pod) {
				p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
					Name:         "agent-secret",
					VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "agent-token"}},
				})
				p.Spec.Containers[1].VolumeMounts = append(p.Spec.Containers[1].VolumeMounts, corev1.VolumeMount{Name: "agent-secret", MountPath: "/var/run/secrets/agent"})
			},
		},
		{
			name: "projected service-account token mounted",
			mutate: func(p *corev1.Pod) {
				p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
					Name: "kube-api-access",
					VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
						ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"},
					}}}},
				})
				p.Spec.Containers[1].VolumeMounts = append(p.Spec.Containers[1].VolumeMounts, corev1.VolumeMount{Name: "kube-api-access", MountPath: "/var/run/secrets/kubernetes.io/serviceaccount"})
			},
		},
		{
			name: "secret projected into a volume mounted",
			mutate: func(p *corev1.Pod) {
				p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
					Name: "projected-secrets",
					VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
						Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-token"}},
					}}}},
				})
				p.Spec.Containers[1].VolumeMounts = append(p.Spec.Containers[1].VolumeMounts, corev1.VolumeMount{Name: "projected-secrets", MountPath: "/var/run/secrets/agent"})
			},
		},
		{
			name: "hostPath workspace",
			mutate: func(p *corev1.Pod) {
				p.Spec.Volumes[0].EmptyDir = nil
				p.Spec.Volumes[0].HostPath = &corev1.HostPathVolumeSource{Path: "/var/run"}
			},
		},
		{
			name: "shell workspace mount missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].VolumeMounts = nil
			},
		},
		{
			name: "agent workspace mount missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[0].VolumeMounts = nil
			},
		},
		{
			name: "shell workspace read-only",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].VolumeMounts[0].ReadOnly = true
			},
		},
		{
			name: "agent workspace read-only",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[0].VolumeMounts[0].ReadOnly = true
			},
		},
		{
			name: "different volume names",
			mutate: func(p *corev1.Pod) {
				p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
					Name:         "agent-workspace",
					VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
				})
				p.Spec.Containers[0].VolumeMounts[0].Name = "agent-workspace"
			},
		},
		{
			name: "different subPath",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].VolumeMounts[0].SubPath = "shell"
			},
		},
		{
			name: "mount propagation",
			mutate: func(p *corev1.Pod) {
				propagation := corev1.MountPropagationBidirectional
				p.Spec.Containers[1].VolumeMounts[0].MountPropagation = &propagation
			},
		},
		{
			name: "fsGroup missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.SecurityContext = nil
			},
		},
		{
			name: "fsGroup zero",
			mutate: func(p *corev1.Pod) {
				p.Spec.SecurityContext.FSGroup = &fsGroupZero
			},
		},
		{
			name: "agent container missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers = p.Spec.Containers[1:]
			},
		},
		{
			name:   "host PID namespace",
			mutate: func(p *corev1.Pod) { p.Spec.HostPID = true },
		},
		{
			name:   "host IPC namespace",
			mutate: func(p *corev1.Pod) { p.Spec.HostIPC = true },
		},
		{
			name:   "host network namespace",
			mutate: func(p *corev1.Pod) { p.Spec.HostNetwork = true },
		},
		{
			name: "shell configMap volume",
			mutate: func(p *corev1.Pod) {
				addVolumeAndMount(p, 1, corev1.Volume{
					Name: "agent-config",
					VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: "agent-config"},
					}},
				}, "/etc/agent-config")
			},
		},
		{
			name: "shell CSI volume",
			mutate: func(p *corev1.Pod) {
				addVolumeAndMount(p, 1, corev1.Volume{
					Name:         "csi-secret",
					VolumeSource: corev1.VolumeSource{CSI: &corev1.CSIVolumeSource{Driver: "secrets-store.csi.k8s.io"}},
				}, "/mnt/secrets")
			},
		},
		{
			name: "shell projected configMap volume",
			mutate: func(p *corev1.Pod) {
				addVolumeAndMount(p, 1, corev1.Volume{
					Name: "projected-config",
					VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
						ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-config"}},
					}}}},
				}, "/projected")
			},
		},
		{
			name: "shell downwardAPI volume",
			mutate: func(p *corev1.Pod) {
				addVolumeAndMount(p, 1, corev1.Volume{
					Name:         "downward",
					VolumeSource: corev1.VolumeSource{DownwardAPI: &corev1.DownwardAPIVolumeSource{}},
				}, "/etc/podinfo")
			},
		},
		{
			name: "agent projected token under workspace",
			mutate: func(p *corev1.Pod) {
				addVolumeAndMount(p, 0, corev1.Volume{
					Name: "agent-token",
					VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
						ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"},
					}}}},
				}, "/workspace/.kube")
			},
		},
		{
			name: "agent secret under workspace",
			mutate: func(p *corev1.Pod) {
				addVolumeAndMount(p, 0, corev1.Volume{
					Name:         "agent-secret-nested",
					VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "agent-token"}},
				}, "/workspace/.secret")
			},
		},
		{
			name: "init container secret under workspace",
			mutate: func(p *corev1.Pod) {
				p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
					Name:         "init-secret",
					VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "agent-token"}},
				})
				p.Spec.InitContainers = []corev1.Container{{
					Name:         "setup",
					VolumeMounts: []corev1.VolumeMount{{Name: "init-secret", MountPath: "/workspace/init-secret"}},
				}}
			},
		},
		{
			name: "shell securityContext missing",
			mutate: func(p *corev1.Pod) {
				p.Spec.Containers[1].SecurityContext = nil
			},
		},
	}

	cfg := &KubernetesConfig{Namespace: "ns", PodName: "agent", Container: "shell", AgentContainer: "agent"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := securePod()
			tt.mutate(pod)

			_, err := validateSidecarPod(pod, cfg, "/workspace")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrSidecarSecurity)
		})
	}
}

// TestValidateSidecarPodAcceptsNonSensitiveEnv pins the SEC-008 boundary: a
// non-credential inline variable is allowed, only credential-bearing or
// ConfigMap/Secret-backed ones are rejected.
func TestValidateSidecarPodAcceptsNonSensitiveEnv(t *testing.T) {
	pod := securePod()
	pod.Spec.Containers[1].Env = []corev1.EnvVar{
		{Name: "LANG", Value: "C.UTF-8"},
		{Name: "PATH", Value: "/usr/local/bin:/usr/bin:/bin"},
	}

	cfg := &KubernetesConfig{Namespace: "ns", PodName: "agent", Container: "shell", AgentContainer: "agent"}
	container, err := validateSidecarPod(pod, cfg, "/workspace")
	require.NoError(t, err)
	assert.Equal(t, "shell", container.Name)
}

func TestValidateSidecarPodAcceptsSecurePod(t *testing.T) {
	cfg := &KubernetesConfig{Namespace: "ns", PodName: "agent", Container: "shell", AgentContainer: "agent"}

	container, err := validateSidecarPod(securePod(), cfg, "/workspace")
	require.NoError(t, err)
	assert.Equal(t, "shell", container.Name)
}

// addVolumeAndMount attaches a volume and mounts it in the given container
// index of the securePod fixture (0 = agent, 1 = shell).
func addVolumeAndMount(pod *corev1.Pod, containerIndex int, volume corev1.Volume, mountPath string) {
	pod.Spec.Volumes = append(pod.Spec.Volumes, volume)
	pod.Spec.Containers[containerIndex].VolumeMounts = append(
		pod.Spec.Containers[containerIndex].VolumeMounts,
		corev1.VolumeMount{Name: volume.Name, MountPath: mountPath},
	)
}

// TestValidateSidecarPodAcceptsAgentTokenOutsideWorkspace is the positive
// control: the agent keeps its projected service-account token outside the
// shared workspace and the shell keeps a private /tmp emptyDir, so the sidecar
// contract holds while the model still gets no token.
func TestValidateSidecarPodAcceptsAgentTokenOutsideWorkspace(t *testing.T) {
	pod := securePod()

	pod.Spec.Volumes = append(pod.Spec.Volumes,
		corev1.Volume{
			Name: "kube-api-access",
			VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
				ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
					Audience:          "https://kubernetes.default.svc",
					ExpirationSeconds: ptr(int64(3600)),
					Path:              "token",
				},
			}}}},
		},
		corev1.Volume{
			Name:         "shell-tmp",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		},
	)

	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      "kube-api-access",
		MountPath: "/var/run/secrets/kubernetes.io/serviceaccount",
		ReadOnly:  true,
	})
	pod.Spec.Containers[1].VolumeMounts = append(pod.Spec.Containers[1].VolumeMounts, corev1.VolumeMount{
		Name:      "shell-tmp",
		MountPath: "/tmp",
	})

	cfg := &KubernetesConfig{Namespace: "ns", PodName: "agent", Container: "shell", AgentContainer: "agent"}

	container, err := validateSidecarPod(pod, cfg, "/workspace")
	require.NoError(t, err)
	assert.Equal(t, "shell", container.Name)
}

func TestKubernetesBackendSecurityFailsBeforeExec(t *testing.T) {
	pod := securePod()
	pod.Spec.ShareProcessNamespace = ptr(true)

	fixture := newKubernetesFixture(t, kubernetesConfig(nil), pod)

	_, err := fixture.backend.Exec(context.Background(), execRequest{Command: []string{"ls"}})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrSidecarSecurity)
	assert.Zero(t, fixture.executor.callCount(), "an insecure Pod must never be executed in")
}

func TestKubernetesBackendCheckWritability(t *testing.T) {
	t.Run("writable workspace", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
		fixture.executor.hook = func(call int, options *corev1.PodExecOptions) ([]byte, []byte, error) {
			switch call {
			case 1:
				assert.Equal(t, []string{"/usr/bin/test", "-w", "/workspace"}, options.Command, "the probe must not be wrapped or shell-quoted")
				return nil, nil, nil
			case 2:
				assert.Equal(t, []string{"/usr/bin/env", "--chdir=/workspace", "--", "/bin/echo", "ok"}, options.Command, "the echo probe must exercise the real workspace-cwd wrapper")
				return []byte("ok\n"), nil, nil
			default:
				t.Fatalf("unexpected exec call %d", call)
				return nil, nil, nil
			}
		}

		message, err := fixture.backend.Check(context.Background())
		require.NoError(t, err)
		assert.Contains(t, message, "writable")
		assert.Equal(t, 2, fixture.executor.callCount())
	})

	t.Run("echo probe failure surfaces the sidecar error", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
		fixture.executor.hook = func(call int, options *corev1.PodExecOptions) ([]byte, []byte, error) {
			if call == 1 {
				return nil, nil, nil
			}
			// A missing /usr/bin/env (or any broken cwd wrapper) must fail
			// the health check with the command's status instead of a
			// misleading success.
			assert.Equal(t, []string{"/usr/bin/env", "--chdir=/workspace", "--", "/bin/echo", "ok"}, options.Command)
			return nil, nil, utilexec.CodeExitError{Err: errors.New("exit status 127"), Code: 127}
		}

		_, err := fixture.backend.Check(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrSidecarNotReady)
		assert.Contains(t, err.Error(), "127")
	})

	t.Run("unwritable workspace", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
		fixture.executor.hook = func(call int, _ *corev1.PodExecOptions) ([]byte, []byte, error) {
			if call != 1 {
				t.Fatalf("the echo probe must not run when writability fails")
			}
			return nil, []byte("touch: cannot touch '/workspace/x': Permission denied\n"), utilexec.CodeExitError{Err: errors.New("exit status 1"), Code: 1}
		}

		_, err := fixture.backend.Check(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrWorkspaceNotWritable)
		assert.Contains(t, err.Error(), "/workspace")
		assert.Contains(t, err.Error(), "fsGroup")
		assert.NotContains(t, err.Error(), "Permission denied", "arbitrary stderr must not leak into the error")
		assert.Equal(t, 1, fixture.executor.callCount())
	})

	t.Run("probe transport failure", func(t *testing.T) {
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), securePod())
		fixture.executor.hook = func(int, *corev1.PodExecOptions) ([]byte, []byte, error) {
			return nil, nil, errors.New("connection reset")
		}

		_, err := fixture.backend.Check(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to probe workspace writability")
		assert.NotErrorIs(t, err, ErrWorkspaceNotWritable, "a transport failure is not a permission failure")
		assert.Equal(t, 1, fixture.executor.callCount(), "a failed probe must not be retried")
	})

	t.Run("insecure pod", func(t *testing.T) {
		pod := securePod()
		pod.Spec.SecurityContext.FSGroup = nil
		fixture := newKubernetesFixture(t, kubernetesConfig(nil), pod)

		_, err := fixture.backend.Check(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrSidecarSecurity)
		assert.Zero(t, fixture.executor.callCount())
	})
}

func TestKubernetesBackendRawExecOutputLimit(t *testing.T) {
	cfg := kubernetesConfig(func(k *KubernetesConfig) { k.MaxCaptureBytes = 65536 })
	fixture := newKubernetesFixture(t, cfg, securePod())
	fixture.executor.stdout = []byte(strings.Repeat("a", 100000))

	factory, _, _ := newFakeFactory(fixture.backend)
	tool, err := newShellTool(context.Background(), fixture.cfg, factory)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	stdout, stderr, code, err := tool.RawExec(context.Background(), RawExecParams{Command: []string{"head"}})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrOutputLimit)
	assert.Len(t, stdout, 65536, "the captured prefix is still returned")
	assert.Empty(t, stderr)
	assert.Equal(t, -1, code, "a truncated pipeline result must not look successful")
	assert.Contains(t, err.Error(), "MaxCaptureBytes")
}
