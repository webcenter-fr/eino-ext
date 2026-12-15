package alertmanager

import (
	"context"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAlertListGuidanceDescribesPagination(t *testing.T) {
	ctx := context.Background()

	alertTool, err := NewAlertTool(ctx, Configs{"test": {Address: "http://localhost:9093"}})
	require.NoError(t, err)

	info, err := alertTool.Info(ctx)
	require.NoError(t, err)
	assert.Contains(t, info.Desc, "Use `paginate.pageSize`")
	assert.Contains(t, info.Desc, "carries `paginateToken`")
}

func TestNextPageTokenCarriesNote(t *testing.T) {
	raw := nextPageToken(1, 3)
	require.NotNil(t, raw)

	var token alertPaginateToken
	require.NoError(t, json.Unmarshal(raw, &token))
	assert.Equal(t, 1, token.PaginateToken)
	assert.Contains(t, token.Note, "More results available")
	assert.Contains(t, token.Note, "paginate.paginateToken")

	assert.Nil(t, nextPageToken(3, 3))
}
