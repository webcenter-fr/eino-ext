package github

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/components/tool"

	"github.com/webcenter-fr/eino-ext/components/middleware/safety"
)

// toolConstructor is a function that creates a single GitHub tool from a shared baseTool.
type toolConstructor func(context.Context, *baseTool) (tool.InvokableTool, error)

// readOnlyConstructors lists all GitHub tools that execute without the
// safety middleware's dry-run/confirmed gate: read-only API tools, plus the
// local clone/pull, local file and branch-checkout tools.
//
// SEC-004 SECURITY MODEL — INTENTIONAL DESIGN, NOT AN OVERSIGHT (user-approved):
//
// The local-clone tools (github_repo_clone, github_repo_pull,
// github_file_write, github_file_edit, github_file_delete, github_file_copy,
// github_file_move, github_branch_checkout) DO mutate files, but only inside
// the session-scoped ephemeral clone at
// <CloneDir>/<session>/<owner>/<repo> — never a production system. That clone
// is session scratch shared with the shell tools, so mutating it carries the
// same trust level as a shell command writing to the workspace, and path
// containment (the clone path is fixed at tool creation, derived from the
// session, and validated per call) bounds the blast radius.
//
// github_commit_push is the single gated remote-persistence point: it is the
// only local action that publishes to GitHub, so it alone requires
// dry-run/confirmed + host authorization (see WriteToolNames).
//
// Therefore: do NOT add Confirmed/gate calls to those 8 tools, and do NOT move
// them into writeConstructors. Any tool that writes outside the session clone
// MUST be built from writeConstructors so this invariant keeps holding; the
// contract test TestLocalMutationToolsAreIntentionallyUngated pins it.
var readOnlyConstructors = []toolConstructor{
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newInstanceListTool(ctx, b.knownInstances)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newIssueListTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newIssueGetTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newPRListTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newPRGetTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newOrgRepoListTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newRepoSearchTool(ctx, b) },
	// Clone into the session-scoped temporary clone (never a production system).
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newRepoCloneTool(ctx, b) },
	// Fast-forward an existing session clone (no remote mutation).
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newRepoPullTool(ctx, b) },
	// File tools and branch checkout operate on the session clone under
	// <CloneDir>/<session>/<owner>/<repo> without the confirmation gate.
	// github_commit_push is the single gated action that persists local changes
	// to the remote (see the SEC-004 SECURITY MODEL note above).
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileReadTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileSearchTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileListTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileWriteTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileEditTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileDeleteTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileCopyTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newFileMoveTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newBranchCheckoutTool(ctx, b)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newStatusTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newDiffTool(ctx, b) },
}

// writeConstructors lists all gated write/destructive GitHub API tools.
var writeConstructors = []toolConstructor{
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newBranchCreateTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newReleaseCreateTool(ctx, b)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newIssueCreateTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newIssueCommentTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newPRCreateTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newPRCommentTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) { return newPRReviewTool(ctx, b) },
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newPRSuggestChangeTool(ctx, b)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newPRRequestReviewersTool(ctx, b)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newRepoSettingsUpdateTool(ctx, b)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newWebhookUpsertTool(ctx, b)
	},
	func(ctx context.Context, b *baseTool) (tool.InvokableTool, error) {
		return newCommitPushTool(ctx, b)
	},
}

// buildTools creates tools from the given constructors, sharing a single baseTool.
func buildTools(ctx context.Context, configs Configs, constructors []toolConstructor) ([]tool.InvokableTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}

	tools := make([]tool.InvokableTool, 0, len(constructors))
	for i, fn := range constructors {
		t, err := fn(ctx, base)
		if err != nil {
			return nil, fmt.Errorf("failed to create github tool %d: %w", i, err)
		}
		tools = append(tools, t)
	}
	return tools, nil
}

// NewAllTools creates all GitHub tools (read + write) for the given configurations
// and returns them as a flat slice ready to be registered with an eino ToolsNode.
func NewAllTools(ctx context.Context, configs Configs) ([]tool.InvokableTool, error) {
	return buildTools(ctx, configs, append(readOnlyConstructors, writeConstructors...))
}

// NewReadOnlyTools creates the non-gated GitHub tools (list, get, search,
// clone, pull, and local clone file tools) and returns them as a flat slice
// ready to be registered with an eino ToolsNode.
func NewReadOnlyTools(ctx context.Context, configs Configs) ([]tool.InvokableTool, error) {
	return buildTools(ctx, configs, readOnlyConstructors)
}

// WriteToolNames returns the tool names of all gated GitHub write tools.
// These names can be passed to the safety middleware's Config.WriteToolNames.
//
// Contract: every name listed here MUST honor dryRun=true as a no-side-effect
// preview. The safety gate treats dry-run as always-safe, so a tool that mutates
// during dry-run would let an unconfirmed model call bypass the gate.
func WriteToolNames() []string {
	return []string{
		"github_branch_create",
		"github_release_create",
		"github_issue_create",
		"github_issue_comment",
		"github_pr_create",
		"github_pr_comment",
		"github_pr_review",
		"github_pr_suggest_change",
		"github_pr_request_reviewers",
		"github_repo_settings_update",
		"github_webhook_upsert",
		"github_commit_push",
	}
}

// ExtractWriteToolNames creates all write tools from the given configs and
// extracts their tool names via Info().
func ExtractWriteToolNames(ctx context.Context, configs Configs) ([]string, error) {
	tools, err := buildTools(ctx, configs, writeConstructors)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(tools))
	for i, t := range tools {
		info, infoErr := t.Info(ctx)
		if infoErr != nil {
			return nil, fmt.Errorf("failed to get info for write tool %d: %w", i, infoErr)
		}
		names[i] = info.Name
	}
	return names, nil
}

// NewAllToolsWithSafety creates all GitHub tools (read + write) and returns them
// together with a pre-configured safety middleware.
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

	mw, err := safety.New(safetyCfg)
	if err != nil {
		return nil, nil, err
	}

	return tools, mw, nil
}

var (
	_ tool.InvokableTool = (*InstanceListTool)(nil)
	_ tool.InvokableTool = (*IssueListTool)(nil)
	_ tool.InvokableTool = (*IssueGetTool)(nil)
	_ tool.InvokableTool = (*PRListTool)(nil)
	_ tool.InvokableTool = (*PRGetTool)(nil)
	_ tool.InvokableTool = (*OrgRepoListTool)(nil)
	_ tool.InvokableTool = (*RepoSearchTool)(nil)
	_ tool.InvokableTool = (*RepoCloneTool)(nil)
	_ tool.InvokableTool = (*RepoPullTool)(nil)
	_ tool.InvokableTool = (*BranchCreateTool)(nil)
	_ tool.InvokableTool = (*ReleaseCreateTool)(nil)
	_ tool.InvokableTool = (*IssueCreateTool)(nil)
	_ tool.InvokableTool = (*IssueCommentTool)(nil)
	_ tool.InvokableTool = (*PRCreateTool)(nil)
	_ tool.InvokableTool = (*PRCommentTool)(nil)
	_ tool.InvokableTool = (*PRReviewTool)(nil)
	_ tool.InvokableTool = (*PRSuggestChangeTool)(nil)
	_ tool.InvokableTool = (*PRRequestReviewersTool)(nil)
	_ tool.InvokableTool = (*RepoSettingsUpdateTool)(nil)
	_ tool.InvokableTool = (*WebhookUpsertTool)(nil)
	_ tool.InvokableTool = (*FileReadTool)(nil)
	_ tool.InvokableTool = (*FileSearchTool)(nil)
	_ tool.InvokableTool = (*FileListTool)(nil)
	_ tool.InvokableTool = (*FileWriteTool)(nil)
	_ tool.InvokableTool = (*FileEditTool)(nil)
	_ tool.InvokableTool = (*FileDeleteTool)(nil)
	_ tool.InvokableTool = (*FileCopyTool)(nil)
	_ tool.InvokableTool = (*FileMoveTool)(nil)
	_ tool.InvokableTool = (*BranchCheckoutTool)(nil)
	_ tool.InvokableTool = (*StatusTool)(nil)
	_ tool.InvokableTool = (*DiffTool)(nil)
	_ tool.InvokableTool = (*CommitPushTool)(nil)
)
