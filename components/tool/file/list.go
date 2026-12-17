package file

import (
	"context"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// ListParams holds the parameters for the file_list tool.
type ListParams struct {
	Path       string `json:"path,omitempty" validate:"omitempty" jsonschema:"(optional) Relative directory; default session root"`
	Offset     int    `json:"offset,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Entries to skip"`
	MaxResults int    `json:"maxResults,omitempty" validate:"omitempty,gte=1" jsonschema:"(optional) Page size; default 100"`
}

// ListTool is the eino tool for the file_list operation. It implements
// tool.InvokableTool.
type ListTool struct {
	cfg       *Config
	invokable tool.InvokableTool
}

var _ tool.InvokableTool = (*ListTool)(nil)

// Invoke validates the parameters and lists one page of the directory.
func (t *ListTool) Invoke(ctx context.Context, params *ListParams) (string, error) {
	if err := validate.Struct(params); err != nil {
		return "", err
	}

	entries, hasMore, err := t.cfg.store.List(ctx, params.Path, params.Offset, params.MaxResults)
	if err != nil {
		return "", err
	}

	return marshalPage(&ListOutput{
		Results:    toListEntries(entries),
		HasMore:    hasMore,
		NextOffset: pageNextOffset(params.Offset, len(entries), hasMore),
		Truncated:  hasMore,
	})
}

// NewListTool creates the file_list tool against the given configuration.
func NewListTool(ctx context.Context, cfg *Config) (*ListTool, error) {
	cfg, err := newConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	listTool := &ListTool{cfg: cfg}
	t, err := utils.InferTool("file_list", ListDescription, listTool.Invoke)
	if err != nil {
		return nil, err
	}
	listTool.invokable = t
	return listTool, nil
}

// Info implements tool.InvokableTool.
func (t *ListTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.invokable.Info(ctx)
}

// InvokableRun implements tool.InvokableTool.
func (t *ListTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	return t.invokable.InvokableRun(ctx, args, opts...)
}
