package memory

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateIDSegment(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "simple", value: "user1"},
		{name: "uuid", value: "3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{name: "dotted but not traversal", value: "user.1"},
		{name: "spaces and unicode", value: "jean dupont ✓"},
		{name: "max length", value: strings.Repeat("a", MaxIDLength)},
		{name: "empty", value: "", wantErr: true},
		{name: "dot", value: ".", wantErr: true},
		{name: "dot dot", value: "..", wantErr: true},
		{name: "parent traversal", value: "../evil", wantErr: true},
		{name: "traversal in the middle", value: "a/../../b", wantErr: true},
		{name: "double dot without separator", value: "a..b", wantErr: true},
		{name: "forward slash", value: "a/b", wantErr: true},
		{name: "backslash", value: `a\b`, wantErr: true},
		{name: "absolute", value: "/etc", wantErr: true},
		{name: "nul byte", value: "a\x00b", wantErr: true},
		{name: "newline", value: "a\nb", wantErr: true},
		{name: "too long", value: strings.Repeat("a", MaxIDLength+1), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateIDSegment("userId", tt.value)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "userId")
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestValidateIDSegmentDefaultKind(t *testing.T) {
	err := ValidateIDSegment("", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id must not be empty")
}
