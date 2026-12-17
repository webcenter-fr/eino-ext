package file

import (
	"context"

	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// GlobParams holds the parameters for the file_glob tool.
type GlobParams struct {
	Pattern    string `json:"pattern" validate:"required" jsonschema:"(required) Doublestar pattern relative to the session"`
	Path       string `json:"path,omitempty" validate:"omitempty" jsonschema:"(optional) Relative search root"`
	Offset     int    `json:"offset,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Matches to skip"`
	MaxResults int    `json:"maxResults,omitempty" validate:"omitempty,gte=1" jsonschema:"(optional) Page size; default 100"`
}

// GlobTool is the eino tool for the file_glob operation. It implements
// tool.InvokableTool.
type GlobTool struct {
	cfg       *Config
	invokable tool.InvokableTool
}

var _ tool.InvokableTool = (*GlobTool)(nil)

// Invoke validates the parameters and returns one page of matches.
func (t *GlobTool) Invoke(ctx context.Context, params *GlobParams) (string, error) {
	if err := validate.Struct(params); err != nil {
		return "", err
	}

	entries, hasMore, err := t.cfg.store.Glob(ctx, &filesystem.GlobInfoRequest{
		Pattern: params.Pattern,
		Path:    params.Path,
	}, params.Offset, params.MaxResults)
	if err != nil {
		return "", err
	}

	return marshalPage(&GlobOutput{
		Results:    toListEntries(entries),
		HasMore:    hasMore,
		NextOffset: pageNextOffset(params.Offset, len(entries), hasMore),
		Truncated:  hasMore,
	})
}

// NewGlobTool creates the file_glob tool against the given configuration.
func NewGlobTool(ctx context.Context, cfg *Config) (*GlobTool, error) {
	cfg, err := newConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	globTool := &GlobTool{cfg: cfg}
	t, err := utils.InferTool("file_glob", GlobDescription, globTool.Invoke)
	if err != nil {
		return nil, err
	}
	globTool.invokable = t
	return globTool, nil
}

// Info implements tool.InvokableTool.
func (t *GlobTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.invokable.Info(ctx)
}

// InvokableRun implements tool.InvokableTool.
func (t *GlobTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	return t.invokable.InvokableRun(ctx, args, opts...)
}
