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

	if _, err := options.Stdout.Write(f.stdout); err != nil {
		return err
	}
	if _, err := options.Stderr.Write(f.stderr); err != nil {
		return err
	}
	return f.streamErr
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

	_, err := fixture.backend.Exec(ctx, execRequest{Command: []string{"sleep"}})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "did not complete")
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
