package file

import (
	"context"

	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// SearchParams holds the parameters for the file_search tool.
type SearchParams struct {
	Pattern         string `json:"pattern" validate:"required" jsonschema:"(required) Go RE2 pattern"`
	Path            string `json:"path,omitempty" validate:"omitempty" jsonschema:"(optional) Relative search root"`
	Glob            string `json:"glob,omitempty" validate:"omitempty" jsonschema:"(optional) Glob filter on the file path"`
	FileType        string `json:"fileType,omitempty" validate:"omitempty" jsonschema:"(optional) File extension filter, e.g. go or .yaml"`
	CaseInsensitive bool   `json:"caseInsensitive,omitempty" jsonschema:"(optional) Case-insensitive matching"`
	Multiline       bool   `json:"multiline,omitempty" jsonschema:"(optional) Allow the pattern to span lines"`
	BeforeLines     int    `json:"beforeLines,omitempty" validate:"omitempty,gte=0,lte=100" jsonschema:"(optional) Context lines before each match"`
	AfterLines      int    `json:"afterLines,omitempty" validate:"omitempty,gte=0,lte=100" jsonschema:"(optional) Context lines after each match"`
	Offset          int    `json:"offset,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Matches to skip"`
	MaxResults      int    `json:"maxResults,omitempty" validate:"omitempty,gte=1" jsonschema:"(optional) Page size; default 100"`
}

// SearchTool is the eino tool for the file_search operation. It implements
// tool.InvokableTool.
type SearchTool struct {
	cfg       *Config
	invokable tool.InvokableTool
}

var _ tool.InvokableTool = (*SearchTool)(nil)

// Invoke validates the parameters and returns one page of content matches.
func (t *SearchTool) Invoke(ctx context.Context, params *SearchParams) (string, error) {
	if err := validate.Struct(params); err != nil {
		return "", err
	}

	matches, hasMore, truncated, skipped, err := t.cfg.store.Search(ctx, &filesystem.GrepRequest{
		Pattern:         params.Pattern,
		Path:            params.Path,
		Glob:            params.Glob,
		FileType:        params.FileType,
		CaseInsensitive: params.CaseInsensitive,
		EnableMultiline: params.Multiline,
		BeforeLines:     params.BeforeLines,
		AfterLines:      params.AfterLines,
	}, params.Offset, params.MaxResults)
	if err != nil {
		return "", err
	}

	return marshalPage(&SearchOutput{
		Results:      toSearchMatches(matches),
		HasMore:      hasMore,
		NextOffset:   pageNextOffset(params.Offset, len(matches), hasMore),
		Truncated:    truncated,
		SkippedFiles: skipped,
	})
}

// NewSearchTool creates the file_search tool against the given configuration.
func NewSearchTool(ctx context.Context, cfg *Config) (*SearchTool, error) {
	cfg, err := newConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	searchTool := &SearchTool{cfg: cfg}
	t, err := utils.InferTool("file_search", SearchDescription, searchTool.Invoke)
	if err != nil {
		return nil, err
	}
	searchTool.invokable = t
	return searchTool, nil
}

// Info implements tool.InvokableTool.
func (t *SearchTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.invokable.Info(ctx)
}

// InvokableRun implements tool.InvokableTool.
func (t *SearchTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	return t.invokable.InvokableRun(ctx, args, opts...)
}
