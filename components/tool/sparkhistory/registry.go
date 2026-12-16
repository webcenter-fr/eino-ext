package sparkhistory

import (
	"context"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"

	"github.com/webcenter-fr/eino-ext/components/middleware/safety"
)

type toolConstructor func(context.Context, Configs) (tool.InvokableTool, error)

// readOnlyConstructors is ordered by the stable tool name order.
var readOnlyConstructors = []toolConstructor{
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewInstanceListTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewApplicationListTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewApplicationDescribeTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewJobTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewStageListTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewStageDiagnoseTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewTaskListTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewExecutorListTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewSQLListTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewSQLDescribeTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewEnvironmentTool(ctx, configs)
	},
	func(ctx context.Context, configs Configs) (tool.InvokableTool, error) {
		return NewStreamingTool(ctx, configs)
	},
}

// writeConstructors lists all write/destructive Spark History Server tools.
// Every SHS request is a GET, so the list is empty.
var writeConstructors = []toolConstructor{}

func buildTools(ctx context.Context, configs Configs, constructors []toolConstructor) ([]tool.InvokableTool, error) {
	tools := make([]tool.InvokableTool, 0, len(constructors))
	for i, constructor := range constructors {
		created, err := constructor(ctx, configs)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create Spark History Server tool %d", i)
		}
		tools = append(tools, created)
	}
	return tools, nil
}

// NewAllTools creates all Spark History Server tools. Every current tool is
// read-only.
func NewAllTools(ctx context.Context, configs Configs) ([]tool.InvokableTool, error) {
	all := make([]toolConstructor, 0, len(readOnlyConstructors)+len(writeConstructors))
	all = append(all, readOnlyConstructors...)
	all = append(all, writeConstructors...)
	return buildTools(ctx, configs, all)
}

// NewReadOnlyTools creates only the read-only tools, which is the full set.
func NewReadOnlyTools(ctx context.Context, configs Configs) ([]tool.InvokableTool, error) {
	return buildTools(ctx, configs, readOnlyConstructors)
}

// WriteToolNames returns the names of all write tools. Spark History Server
// tools are read-only, so the returned slice is allocated but empty.
func WriteToolNames() []string {
	return []string{}
}

// ExtractWriteToolNames creates all write tools and extracts their names.
func ExtractWriteToolNames(ctx context.Context, configs Configs) ([]string, error) {
	tools, err := buildTools(ctx, configs, writeConstructors)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(tools))
	for i, created := range tools {
		info, infoErr := created.Info(ctx)
		if infoErr != nil {
			return nil, errors.Wrapf(infoErr, "failed to get info for Spark History Server write tool %d", i)
		}
		names[i] = info.Name
	}
	return names, nil
}

// NewAllToolsWithSafety creates all tools with safety middleware. The
// middleware has no write tool names to populate.
func NewAllToolsWithSafety(ctx context.Context, configs Configs, safetyCfg *safety.Config) ([]tool.InvokableTool, *safety.Middleware, error) {
	tools, err := NewAllTools(ctx, configs)
	if err != nil {
		return nil, nil, err
	}
	if safetyCfg == nil {
		safetyCfg = &safety.Config{}
	}
	if len(safetyCfg.WriteToolNames) == 0 {
		safetyCfg.WriteToolNames = WriteToolNames()
	}
	middleware, err := safety.New(safetyCfg)
	if err != nil {
		return nil, nil, err
	}
	return tools, middleware, nil
}

var (
	_ tool.InvokableTool = (*InstanceListTool)(nil)
	_ tool.InvokableTool = (*ApplicationListTool)(nil)
	_ tool.InvokableTool = (*ApplicationDescribeTool)(nil)
	_ tool.InvokableTool = (*JobTool)(nil)
	_ tool.InvokableTool = (*StageListTool)(nil)
	_ tool.InvokableTool = (*StageDiagnoseTool)(nil)
	_ tool.InvokableTool = (*TaskListTool)(nil)
	_ tool.InvokableTool = (*ExecutorListTool)(nil)
	_ tool.InvokableTool = (*SQLListTool)(nil)
	_ tool.InvokableTool = (*SQLDescribeTool)(nil)
	_ tool.InvokableTool = (*EnvironmentTool)(nil)
	_ tool.InvokableTool = (*StreamingTool)(nil)
)
