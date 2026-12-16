package sparkhistory

import (
	"context"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
)

const instanceListDescription = `
** General Purpose **
It lists all the Spark History Server (SHS) instances where it can connect.

** Output **
It returns a JSON string array of configured instance names. Every other
sparkhistory tool requires one of these names in its 'instance' parameter.

** Discovering work **
Use exact application IDs when you already know them: application names are not
unique, and duplicate names remain distinct by ID. When you do not know an ID,
list applications by name substring, exact ID, status or date range, then
describe the selected application.
`

// InstanceListTool lists configured SHS instances. It implements
// tool.InvokableTool and performs no remote call.
type InstanceListTool struct {
	knownInstances []string
	tool.InvokableTool
}

// InstanceListParams has no fields.
type InstanceListParams struct{}

// Invoke returns the sorted instance names as a JSON string array.
func (t *InstanceListTool) Invoke(ctx context.Context, params *InstanceListParams) (string, error) {
	return marshalJSON(t.knownInstances)
}

// NewInstanceListTool creates a new InstanceListTool.
func NewInstanceListTool(ctx context.Context, configs Configs) (*InstanceListTool, error) {
	instanceListTool := &InstanceListTool{knownInstances: configs.GetInstanceNames()}

	invokable, err := utils.InferTool(toolNameInstanceList, instanceListDescription, instanceListTool.Invoke,
		utils.WithUnmarshalArguments(toolutil.EmptyJSONUnmarshaler[*InstanceListParams]()))
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_instance_list")
	}
	instanceListTool.InvokableTool = invokable
	return instanceListTool, nil
}
