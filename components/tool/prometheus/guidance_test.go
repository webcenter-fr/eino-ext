package prometheus

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListGuidanceDescribesNoPagination(t *testing.T) {
	ctx := context.Background()
	configs := Configs{"test": {Address: "http://localhost:9090"}}

	targetTool, err := NewTargetListTool(ctx, configs)
	require.NoError(t, err)
	targetInfo, err := targetTool.Info(ctx)
	require.NoError(t, err)
	assert.Contains(t, targetInfo.Desc, "There is no pagination on these tools")

	metricTool, err := NewMetricTool(ctx, configs)
	require.NoError(t, err)
	metricInfo, err := metricTool.Info(ctx)
	require.NoError(t, err)
	assert.Contains(t, metricInfo.Desc, "There is no pagination on these tools")
}
