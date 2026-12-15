package kubernetes

import (
	"context"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListGuidanceDescribesDiscoveryAndPagination(t *testing.T) {
	ctx := context.Background()

	listTool, err := NewListTool(ctx, Configs{})
	require.NoError(t, err)

	info, err := listTool.Info(ctx)
	require.NoError(t, err)

	assert.Contains(t, info.Desc, "Set `namespace` only when the name is confirmed")
	assert.Contains(t, info.Desc, "follow `paginateToken` yourself")
	assert.Contains(t, info.Desc, "stop at the first page")
}

func TestPaginateTokenCarriesNextPageNote(t *testing.T) {
	encoded, err := json.Marshal(paginateToken{PaginateToken: "token-1", Note: nextPageNote})
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, "token-1", decoded["paginateToken"])
	assert.Contains(t, decoded["note"], "More results available")
	assert.Contains(t, decoded["note"], "paginate.paginateToken")
}
