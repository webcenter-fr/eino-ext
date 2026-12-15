package toolutil

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloseMatches(t *testing.T) {
	known := []string{"nginx", "nginx-prod", "web", "kube-system", "default", "monitoring"}

	tests := []struct {
		name     string
		request  string
		limit    int
		expected []string
	}{
		{
			name:     "typo is corrected",
			request:  "ngnix",
			expected: []string{"nginx"},
		},
		{
			name:     "transposed letters are corrected",
			request:  "monitroing",
			expected: []string{"monitoring"},
		},
		{
			name:     "prefix matches",
			request:  "kube",
			expected: []string{"kube-system"},
		},
		{
			name:     "containment matches and shortest ranks first",
			request:  "ngin",
			expected: []string{"nginx", "nginx-prod"},
		},
		{
			name:     "exact match ranks first",
			request:  "nginx",
			expected: []string{"nginx", "nginx-prod"},
		},
		{
			name:     "no match",
			request:  "postgres",
			expected: nil,
		},
		{
			name:     "one-character request matches nothing",
			request:  "n",
			expected: nil,
		},
		{
			name:     "two-character request matches nothing",
			request:  "ng",
			expected: nil,
		},
		{
			name:     "limit is applied",
			request:  "ngin",
			limit:    1,
			expected: []string{"nginx"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, CloseMatches(tt.request, known, tt.limit))
		})
	}
}

func TestCloseMatchesCapsAtMaxCandidates(t *testing.T) {
	known := make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		known = append(known, fmt.Sprintf("app-config-%02d", i))
	}

	matches := CloseMatches("app-config", known, 100)
	require.Len(t, matches, MaxCandidates, "candidate list must be capped")
}

func TestCloseMatchesDeduplicates(t *testing.T) {
	matches := CloseMatches("nginx", []string{"nginx", "NGINX", " nginx "}, 0)
	assert.Equal(t, []string{"nginx"}, matches)
}

func TestNotFoundWithCandidatesError(t *testing.T) {
	t.Run("with candidates", func(t *testing.T) {
		err := NotFoundWithCandidatesError(
			"ConfigMap", "app-confg", ` in namespace "default"`,
			[]string{"app-config", "app-config-prod"}, "",
			"Retry with the exact name.",
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `ConfigMap "app-confg" not found in namespace "default".`)
		assert.Contains(t, err.Error(), "Close matches: app-config, app-config-prod.")
		assert.Contains(t, err.Error(), "Retry with the exact name.")
	})

	t.Run("without candidates", func(t *testing.T) {
		err := NotFoundWithCandidatesError(
			"Namespace", "prod", "",
			nil, "No close match among 7 namespaces.",
			`Call kubernetes_list with kind "Namespace".`,
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `Namespace "prod" not found.`)
		assert.Contains(t, err.Error(), "No close match among 7 namespaces.")
		assert.False(t, strings.Contains(err.Error(), "Close matches"))
	})
}

func TestEditDistance(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"nginx", "nginx", 0},
		{"ngnix", "nginx", 1},           // transposition
		{"monitroing", "monitoring", 1}, // transposition
		{"kube", "kubee", 1},
		{"abc", "xyz", 3},
	}
	for _, tt := range tests {
		t.Run(tt.a+"_"+tt.b, func(t *testing.T) {
			assert.Equal(t, tt.want, editDistance([]rune(tt.a), []rune(tt.b)))
		})
	}
}
