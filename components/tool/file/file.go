// Package file provides eino tools for local filesystem file operations
// within a session-scoped temporary directory. Tools include read, write,
// delete, copy, move, list, glob, and search.
//
// Usage:
//
//	cfg := &file.Config{Workdir: "/tmp/eino-files"}
//	tools, err := file.NewAllTools(ctx, cfg)
//
// Hosts that already own a shared workspace store inject it instead, so the
// same files are visible to the shell tool and the offload middleware:
//
//	store, err := workspace.NewStore(ctx, &workspace.Config{BaseDir: "/pvc/eino"})
//	tools, err := file.NewAllTools(ctx, &file.Config{Store: store})
package file

import (
	"context"

	"github.com/cloudwego/eino/components/tool"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

// FileSessionKey is the adk session-value key for the per-user-session
// file namespace.
const FileSessionKey = "file_session_id"

// legacySessionSegment is the on-disk namespace used when no session id is
// present in the legacy Workdir mode. It keeps existing file directories
// byte-compatible.
const legacySessionSegment = "session"

// newConfig applies defaults and validates the configuration, returning the
// validated config or an error. It resolves the effective Store exactly once so
// every tool of a family shares the same session locks and quotas.
func newConfig(ctx context.Context, cfg *Config) (*Config, error) {
	if cfg == nil {
		cfg = &Config{}
	}
	if cfg.MaxReadBytes == 0 {
		cfg.MaxReadBytes = fileutil.DefaultMaxReadBytes
	}
	if cfg.MaxWriteBytes == 0 {
		cfg.MaxWriteBytes = fileutil.DefaultMaxWriteBytes
	}
	if cfg.MaxCopyBytes == 0 {
		cfg.MaxCopyBytes = fileutil.DefaultMaxCopyBytes
	}
	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}
	if cfg.store != nil {
		return cfg, nil
	}
	if cfg.Store != nil {
		cfg.store = cfg.Store
		return cfg, nil
	}
	if err := fileutil.ValidateRootDir(cfg.Workdir); err != nil {
		return nil, err
	}
	store, err := workspace.NewStore(ctx, &workspace.Config{
		BaseDir:                cfg.Workdir,
		SessionKey:             FileSessionKey,
		RequireSession:         cfg.RequireSession,
		FallbackSessionSegment: legacySessionSegment,
		MaxReadBytes:           cfg.MaxReadBytes,
		MaxFileBytes:           int64(cfg.MaxWriteBytes),
		SessionTTL:             cfg.SessionTTL,
	})
	if err != nil {
		return nil, err
	}
	cfg.store = store
	return cfg, nil
}

// NewAllTools creates all file tools (read, write, delete, copy, move, list,
// glob, search) and returns them as a flat slice ready to be registered with an
// eino ToolsNode. The order is stable for compatibility.
func NewAllTools(ctx context.Context, cfg *Config) ([]tool.InvokableTool, error) {
	cfg, err := newConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	var tools []tool.InvokableTool
	for _, build := range []func() (tool.InvokableTool, error){
		func() (tool.InvokableTool, error) { return NewReadTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewWriteTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewDeleteTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewCopyTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewMoveTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewListTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewGlobTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewSearchTool(ctx, cfg) },
	} {
		created, err := build()
		if err != nil {
			return nil, err
		}
		tools = append(tools, created)
	}
	return tools, nil
}

// NewReadOnlyTools creates only the read-only file tools (read, list, glob,
// search).
func NewReadOnlyTools(ctx context.Context, cfg *Config) ([]tool.InvokableTool, error) {
	cfg, err := newConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	var tools []tool.InvokableTool
	for _, build := range []func() (tool.InvokableTool, error){
		func() (tool.InvokableTool, error) { return NewReadTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewListTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewGlobTool(ctx, cfg) },
		func() (tool.InvokableTool, error) { return NewSearchTool(ctx, cfg) },
	} {
		created, err := build()
		if err != nil {
			return nil, err
		}
		tools = append(tools, created)
	}
	return tools, nil
}

// WriteToolNames returns the tool names of all file write tools.
func WriteToolNames() []string {
	return []string{"file_write", "file_delete", "file_copy", "file_move"}
}
