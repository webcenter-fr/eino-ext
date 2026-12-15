package kubernetes

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/disaster37/operator-sdk-extra/v2/pkg/helper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestIsMissingNamespace(t *testing.T) {
	namespaceErr := apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "defaultt")
	assert.True(t, isMissingNamespace(namespaceErr))

	resourceErr := apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, "app-config")
	assert.False(t, isMissingNamespace(resourceErr))

	assert.False(t, isMissingNamespace(nil))
}

func TestBuildCandidateSearch(t *testing.T) {
	t.Run("caps the number of candidates", func(t *testing.T) {
		entries := make([]candidateEntry, 0, 30)
		for i := 0; i < 30; i++ {
			entries = append(entries, candidateEntry{name: fmt.Sprintf("cap-%02d", i)})
		}

		search := buildCandidateSearch("cap", "", entries, len(entries), true)
		assert.Len(t, search.matches, toolutil.MaxCandidates)
		assert.Equal(t, 30, search.searched)
		assert.True(t, search.complete)
	})

	t.Run("qualifies names when no namespace was given", func(t *testing.T) {
		entries := []candidateEntry{
			{name: "nginx", namespace: "default"},
			{name: "nginx", namespace: "web"},
		}

		search := buildCandidateSearch("ngnix", "", entries, len(entries), true)
		assert.Equal(t, []string{"default/nginx", "web/nginx"}, search.matches)
	})

	t.Run("keeps bare names when a namespace scopes the search", func(t *testing.T) {
		entries := []candidateEntry{{name: "nginx", namespace: "default"}}

		search := buildCandidateSearch("ngnix", "default", entries, len(entries), true)
		assert.Equal(t, []string{"nginx"}, search.matches)
	})
}

func TestResourceScope(t *testing.T) {
	assert.Equal(t, "", resourceScope(resolveResult{Scoped: false}, ""))
	assert.Equal(t, ` in namespace "default"`, resourceScope(resolveResult{Scoped: true}, "default"))
	assert.Equal(t, " (no namespace specified)", resourceScope(resolveResult{Scoped: true}, ""))
}

func (t *ToolTestSuite) TestDescribeNotFoundCandidates() {
	ctx := context.Background()
	suffix := strings.ToLower(helper.RandomString(8))
	existing := "alpha-" + suffix + "-config"
	sibling := "alpha-" + suffix + "-config-prod"
	unrelated := "beta-" + suffix + "-secondary"
	require.NoError(t.T(), t.createConfigMap(ctx, existing))
	require.NoError(t.T(), t.createConfigMap(ctx, unrelated))

	describeTool, err := NewDescribeTool(ctx, Configs{"test": &ClusterConfig{Config: t.cfg}})
	require.NoError(t.T(), err)

	run := func(name, namespace string) error {
		_, err := describeTool.InvokableRun(ctx, fmt.Sprintf(
			`{"cluster":"test","kind":"ConfigMap","name":%q,"namespace":%q}`, name, namespace,
		))
		return err
	}

	t.T().Run("single close candidate", func(t *testing.T) {
		err := run("alpha-"+suffix+"-confg", "default")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Close matches:")
		assert.Contains(t, err.Error(), existing)
		assert.NotContains(t, err.Error(), unrelated)
	})

	require.NoError(t.T(), t.createConfigMap(ctx, sibling))

	t.T().Run("several close candidates", func(t *testing.T) {
		err := run("alpha-"+suffix+"-conf", "default")
		require.Error(t, err)
		assert.Contains(t, err.Error(), existing)
		assert.Contains(t, err.Error(), sibling)
	})

	t.T().Run("no close candidate", func(t *testing.T) {
		err := run("unrelated-"+suffix, "default")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "No close match among")
		assert.Contains(t, err.Error(), `kubernetes_list with kind "ConfigMap"`)
	})

	t.T().Run("missing namespace with a close namespace", func(t *testing.T) {
		err := run(existing, "defaultt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Namespace "defaultt" not found`)
		assert.Contains(t, err.Error(), "Close matches:")
		assert.Contains(t, err.Error(), "default")
	})
}

func (t *ToolTestSuite) TestListMissingNamespaceCandidates() {
	ctx := context.Background()

	listTool, err := NewListTool(ctx, Configs{"test": &ClusterConfig{Config: t.cfg}})
	require.NoError(t.T(), err)

	_, err = listTool.InvokableRun(ctx, `{"cluster":"test","kind":"ConfigMap","namespace":"defaultt"}`)
	require.Error(t.T(), err)
	assert.Contains(t.T(), err.Error(), `Namespace "defaultt" not found`)
	assert.Contains(t.T(), err.Error(), "Close matches:")
	assert.Contains(t.T(), err.Error(), "default")
}

func (t *ToolTestSuite) TestPodExecDryRunNotFoundCandidates() {
	ctx := context.Background()
	suffix := strings.ToLower(helper.RandomString(8))
	podName := "cand-pod-" + suffix

	require.NoError(t.T(), t.k8sClient.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "main", Image: "busybox"}},
		},
	}))

	execTool, err := NewPodExecTool(ctx, Configs{"test": &ClusterConfig{Config: t.cfg}})
	require.NoError(t.T(), err)

	preview, err := execTool.InvokableRun(ctx, fmt.Sprintf(
		`{"cluster":"test","namespace":"default","name":%q,"command":["ls"],"dryRun":true}`, podName,
	))
	require.NoError(t.T(), err)
	assert.Contains(t.T(), preview, `"dryRun": true`)

	_, err = execTool.InvokableRun(ctx, fmt.Sprintf(
		`{"cluster":"test","namespace":"default","name":%q,"command":["ls"],"dryRun":true}`, podName+"-x",
	))
	require.Error(t.T(), err)
	assert.Contains(t.T(), err.Error(), "Close matches:")
	assert.Contains(t.T(), err.Error(), podName)
}

func (t *ToolTestSuite) TestPodLogNotFoundCandidates() {
	ctx := context.Background()
	suffix := strings.ToLower(helper.RandomString(8))
	podName := "cand-logs-" + suffix

	require.NoError(t.T(), t.k8sClient.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "main", Image: "busybox"}},
		},
	}))

	logTool, err := NewPodLogTool(ctx, Configs{"test": &ClusterConfig{Config: t.cfg}})
	require.NoError(t.T(), err)

	_, err = logTool.InvokableRun(ctx, fmt.Sprintf(
		`{"cluster":"test","namespace":"default","name":%q}`, podName+"-x",
	))
	require.Error(t.T(), err)
	assert.Contains(t.T(), err.Error(), "Close matches:")
	assert.Contains(t.T(), err.Error(), podName)

	_, err = logTool.InvokableRun(ctx, fmt.Sprintf(
		`{"cluster":"test","namespace":"defaultt","name":%q}`, podName,
	))
	require.Error(t.T(), err)
	assert.Contains(t.T(), err.Error(), `Namespace "defaultt" not found`)
}

func (t *ToolTestSuite) createConfigMap(ctx context.Context, name string) error {
	return t.k8sClient.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
	})
}
