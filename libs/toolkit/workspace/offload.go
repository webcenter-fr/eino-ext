package workspace

import (
	"context"
	"path"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/reduction"
	"github.com/google/uuid"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// DefaultMaxInlineBytes is the default tool-result size above which the offload
// middleware spills the full result to the session workspace.
const DefaultMaxInlineBytes = 32 * 1024

// readFileToolName is the tool the model uses to retrieve an offloaded
// artifact. It matches the file component's read tool.
const readFileToolName = "file_read"

// DefaultOffloadExcludedTools returns a fresh slice of the discovery tools that
// must never be offloaded: offloading a large file_read page recursively would
// produce a path to a path instead of the content.
func DefaultOffloadExcludedTools() []string {
	return []string{"file_read", "file_list", "file_glob", "file_search"}
}

// OffloadConfig configures NewOffloadMiddleware.
type OffloadConfig struct {
	// Store receives the offloaded artifacts and supplies the session namespace.
	Store *Store `validate:"required" json:"-" jsonschema:"-"`

	// MaxInlineBytes is the inline text threshold; the default is 32768.
	MaxInlineBytes int `validate:"omitempty,gte=1024" jsonschema:"description=Inline text threshold in bytes; default 32768"`

	// ExcludedTools names additional tools that must never be offloaded, such as
	// sensitive producers.
	ExcludedTools []string `validate:"omitempty,dive,required" jsonschema:"description=Additional tool names never offloaded, including sensitive producers"`
}

// NewOffloadMiddleware builds the session offload middleware as a thin factory
// over upstream reduction.New: small results pass through unchanged, large
// results are written to outputs/trunc/<tool>/<hash>.txt in the current session,
// and the model receives a bounded preview plus that relative path. The
// historical clear phase is disabled; contextopt owns history compaction.
func NewOffloadMiddleware(ctx context.Context, cfg *OffloadConfig) (adk.ChatModelAgentMiddleware, error) {
	if cfg == nil {
		return nil, errors.New("workspace: offload config must not be nil")
	}
	if err := validate.Struct(cfg); err != nil {
		return nil, errors.Wrap(err, "invalid workspace offload configuration")
	}
	inline := cfg.MaxInlineBytes
	if inline == 0 {
		inline = DefaultMaxInlineBytes
	}
	if int64(inline) > cfg.Store.maxFileBytes() {
		return nil, errors.Errorf("workspace: MaxInlineBytes (%d) must not exceed the store MaxFileBytes (%d)", inline, cfg.Store.maxFileBytes())
	}

	excluded := DefaultOffloadExcludedTools()
	for _, name := range cfg.ExcludedTools {
		if !containsString(excluded, name) {
			excluded = append(excluded, name)
		}
	}

	return reduction.New(ctx, &reduction.Config{
		Backend:           cfg.Store,
		SkipClear:         true,
		ReadFileToolName:  readFileToolName,
		MaxLengthForTrunc: inline,
		TruncExcludeTools: excluded,
		GenTruncOffloadFilePath: func(_ context.Context, detail *reduction.ToolDetail) (string, error) {
			return offloadFilePath(detail)
		},
	})
}

// offloadFilePath derives a deterministic session-relative artifact path from
// the tool name and call id. Both raw values feed the hash so sanitising the
// tool-name segment cannot collide two different tools.
func offloadFilePath(detail *reduction.ToolDetail) (string, error) {
	if detail == nil || detail.ToolContext == nil {
		return "", errors.New("workspace: offload path requires the tool call context")
	}
	toolName := detail.ToolContext.Name
	callID := detail.ToolContext.CallID
	if callID == "" {
		callID = uuid.NewString()
	}

	rel := path.Join(
		"outputs",
		"trunc",
		fileutil.SanitizePathSegment(toolName, "tool"),
		fileutil.SessionDirName(toolName+"\x00"+callID)+".txt",
	)
	if _, err := normalizeRelPath(rel, false); err != nil {
		return "", errors.Wrap(err, "generated offload path")
	}
	return rel, nil
}

// containsString reports whether values contains s.
func containsString(values []string, s string) bool {
	for _, v := range values {
		if v == s {
			return true
		}
	}
	return false
}
