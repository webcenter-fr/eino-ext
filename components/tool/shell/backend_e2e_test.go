package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// e2eEchoSamples is the number of warm executions measured by each latency
// probe. Both probes only log timings: a shared cluster or laptop makes a
// timing threshold flaky.
const e2eEchoSamples = 30

// TestKubernetesSidecarE2E exercises a real sidecar. It is skipped unless
// EINO_K8S_SHELL_E2E=1 and the target is provided:
//
//	EINO_K8S_SHELL_NAMESPACE, EINO_K8S_SHELL_POD, EINO_K8S_SHELL_CONTAINER,
//	EINO_K8S_SHELL_WORKDIR
//
// The Pod must already satisfy the sidecar security contract. KUBECONFIG is
// used when set, otherwise the in-cluster configuration is required.
func TestKubernetesSidecarE2E(t *testing.T) {
	if os.Getenv("EINO_K8S_SHELL_E2E") != "1" {
		t.Skip("set EINO_K8S_SHELL_E2E=1 and the EINO_K8S_SHELL_* target variables to run")
	}

	namespace := os.Getenv("EINO_K8S_SHELL_NAMESPACE")
	pod := os.Getenv("EINO_K8S_SHELL_POD")
	workdir := os.Getenv("EINO_K8S_SHELL_WORKDIR")
	container := envOr("EINO_K8S_SHELL_CONTAINER", defaultKubernetesContainer)
	if namespace == "" || pod == "" || workdir == "" {
		t.Fatal("EINO_K8S_SHELL_NAMESPACE, EINO_K8S_SHELL_POD and EINO_K8S_SHELL_WORKDIR are required")
	}

	tool, err := NewShellTool(context.Background(), &Config{
		Backend: BackendKubernetes,
		Workdir: workdir,
		Kubernetes: &KubernetesConfig{
			Namespace:      namespace,
			PodName:        pod,
			Container:      container,
			AgentContainer: envOr("AGENT_CONTAINER_NAME", defaultAgentContainer),
			RESTConfig:     e2eRESTConfig(t),
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	t.Run("health check", func(t *testing.T) {
		message, err := tool.backend.Check(context.Background())
		require.NoError(t, err)
		t.Log(message)
	})

	t.Run("stdin is forwarded", func(t *testing.T) {
		out, err := tool.Invoke(context.Background(), &Params{
			Command: []string{"/bin/cat"},
			Stdin:   "piped through stdin",
		})
		require.NoError(t, err)
		assert.Contains(t, out, "piped through stdin")
	})

	t.Run("stderr and non-zero status are data", func(t *testing.T) {
		stdout, stderr, code, err := tool.RawExec(context.Background(), RawExecParams{
			Command: []string{"/bin/cat", filepath.Join(workdir, "e2e-does-not-exist")},
		})
		require.NoError(t, err, "a failing command is not a transport failure")
		assert.NotZero(t, code)
		assert.NotEmpty(t, stderr)
		assert.Empty(t, stdout)
	})

	t.Run("shared file visibility", func(t *testing.T) {
		name := fmt.Sprintf("e2e-%d.txt", time.Now().UnixNano())
		path := filepath.Join(workdir, name)

		if err := os.WriteFile(path, []byte("written by the agent"), 0o600); err != nil {
			t.Skipf("the agent view of %s is not this volume: %v", workdir, err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })

		out, err := tool.Invoke(context.Background(), &Params{
			Command: []string{"/bin/cat", path},
		})
		require.NoError(t, err)
		assert.Contains(t, out, "written by the agent")
	})

	t.Run("large output exceeds the capture limit", func(t *testing.T) {
		_, _, code, err := tool.RawExec(context.Background(), RawExecParams{
			Command: []string{"/usr/bin/head", "-c", "2097152", "/dev/zero"},
		})
		require.ErrorIs(t, err, ErrOutputLimit, "2 MiB exceeds the 1 MiB default capture")
		assert.Equal(t, -1, code)
	})

	t.Run("warm latency", func(t *testing.T) {
		start := time.Now()
		_, _, code, err := tool.RawExec(context.Background(), RawExecParams{Command: []string{"/bin/echo", "first"}})
		require.NoError(t, err)
		require.Zero(t, code)
		first := time.Since(start)

		samples := make([]time.Duration, 0, e2eEchoSamples)
		for i := 0; i < e2eEchoSamples; i++ {
			started := time.Now()
			_, _, code, err := tool.RawExec(context.Background(), RawExecParams{Command: []string{"/bin/echo", "warm"}})
			require.NoError(t, err)
			require.Zero(t, code)
			samples = append(samples, time.Since(started))
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })

		t.Logf("kubernetes sidecar: first=%s p50=%s (n=%d)", first, samples[len(samples)/2], len(samples))
	})
}

// TestDaggerLatencyBaselineE2E runs the same first-plus-warm echo sequence on
// Dagger so both numbers come from the same process and environment. It is
// skipped unless EINO_DAGGER_E2E=1 and EINO_DAGGER_WORKDIR are set.
func TestDaggerLatencyBaselineE2E(t *testing.T) {
	if os.Getenv("EINO_DAGGER_E2E") != "1" {
		t.Skip("set EINO_DAGGER_E2E=1 and EINO_DAGGER_WORKDIR to run")
	}

	workdir := os.Getenv("EINO_DAGGER_WORKDIR")
	if workdir == "" {
		t.Fatal("EINO_DAGGER_WORKDIR is required")
	}

	tool, err := NewShellTool(context.Background(), &Config{
		Backend:   BackendDagger,
		BaseImage: envOr("EINO_DAGGER_IMAGE", "alpine:3.20"),
		Workdir:   workdir,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tool.Close() })

	start := time.Now()
	_, _, code, err := tool.RawExec(context.Background(), RawExecParams{Command: []string{"echo", "first"}})
	require.NoError(t, err)
	require.Zero(t, code)
	first := time.Since(start)

	samples := make([]time.Duration, 0, e2eEchoSamples)
	for i := 0; i < e2eEchoSamples; i++ {
		started := time.Now()
		_, _, code, err := tool.RawExec(context.Background(), RawExecParams{Command: []string{"echo", "warm"}})
		require.NoError(t, err)
		require.Zero(t, code)
		samples = append(samples, time.Since(started))
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })

	t.Logf("dagger baseline: first=%s p50=%s (n=%d)", first, samples[len(samples)/2], len(samples))
}

// e2eRESTConfig builds the API client configuration from KUBECONFIG or the
// in-cluster environment.
func e2eRESTConfig(t *testing.T) *rest.Config {
	t.Helper()

	if kubeconfig := os.Getenv("KUBECONFIG"); kubeconfig != "" {
		cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
		require.NoError(t, err, "failed to load KUBECONFIG")
		return cfg
	}

	cfg, err := rest.InClusterConfig()
	require.NoError(t, err, "no KUBECONFIG and no in-cluster configuration")
	return cfg
}
