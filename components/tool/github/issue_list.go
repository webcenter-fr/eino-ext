package github

import (
	"context"
	"fmt"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/google/go-github/v93/github"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
)

const issueListDescription = `
** General Purpose **
It lists issues in a GitHub repository.

** Output **
It returns a JSON array of objects, where each object represents an issue with the following fields:
- number: the issue number.
- title: the issue title.
- state: the issue state (open/closed).
- author: the issue author login.
- labels: the issue labels.
- createdAt: when the issue was created.
- updatedAt: when the issue was last updated.
- htmlURL: the issue URL on GitHub.
`

// IssueListParams defines the parameters for listing GitHub issues.
type IssueListParams struct {
	Instance string `json:"instance" validate:"required" jsonschema:"(required) The GitHub instance to connect to."`
	Owner    string `json:"owner" validate:"required" jsonschema:"(required) Repository owner."`
	Repo     string `json:"repo" validate:"required" jsonschema:"(required) Repository name."`
	State    string `json:"state,omitempty" jsonschema:"(optional) Filter by state: open, closed, all. Defaults to open."`
	Labels   string `json:"labels,omitempty" jsonschema:"(optional) Comma-separated label names."`
	Assignee string `json:"assignee,omitempty" jsonschema:"(optional) Filter by assignee login."`
	PerPage  int    `json:"perPage,omitempty" jsonschema:"(optional) Results per page. Defaults to 30, max 100."`
	MaxPages int    `json:"maxPages,omitempty" jsonschema:"(optional) Maximum number of pages to fetch. Defaults to 0, which loops over all pages."`
	Filter   string `json:"filter,omitempty" jsonschema:"(optional) Filter to keep only matching issues. Accepts either: a JSON object selector {\"<dot.path>\":\"<value>\", ...} — all keys must match (AND); use \"[]\" to match any array element; a value that is an array means IN; matching is type-coerced and case-insensitive (500 matches \"500\", true matches \"true\"); a bare key (no dots) matches any field with that name at any depth; or a Go RE2 regex on each issue JSON output (RE2 does NOT support lookahead/lookbehind/backreferences). Invalid regex or selector JSON returns an error."`
}

// IssueListOutput is the structured output for an issue list.
type IssueListOutput struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	State     string   `json:"state"`
	Author    string   `json:"author"`
	Labels    []string `json:"labels"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	HTMLURL   string   `json:"htmlURL"`
}

// IssueListTool is an eino tool for listing GitHub issues.
type IssueListTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns matching issues as JSON.
func (t *IssueListTool) Invoke(ctx context.Context, params *IssueListParams) (result string, err error) {
	if err := validateParams(params); err != nil {
		return "", err
	}

	m, err := filter.CompileMatcher(params.Filter)
	if err != nil {
		return "", errors.Wrap(err, "error when compiling filter")
	}

	c, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	state := params.State
	if state == "" {
		state = "open"
	}

	perPage := params.PerPage
	if perPage <= 0 || perPage > 100 {
		perPage = 30
	}

	opts := &github.IssueListByRepoOptions{
		State:    state,
		Labels:   labelList(params.Labels),
		Assignee: params.Assignee,
		ListOptions: github.ListOptions{
			PerPage: perPage,
		},
	}

	issues, err := paginateList(func(page int) ([]*github.Issue, *github.Response, error) {
		opts.ListOptions.Page = page
		return c.Issues.ListByRepo(ctx, params.Owner, params.Repo, opts)
	}, params.MaxPages)
	if err != nil {
		return "", errors.Wrap(err, "failed to list issues")
	}

	return filterMapMarshal(issues, m, func(item *github.Issue) IssueListOutput {
		labels := make([]string, 0, len(item.Labels))
		for _, l := range item.Labels {
			labels = append(labels, l.GetName())
		}
		author := ""
		if item.User != nil {
			author = item.User.GetLogin()
		}
		return IssueListOutput{
			Number:    item.GetNumber(),
			Title:     item.GetTitle(),
			State:     item.GetState(),
			Author:    author,
			Labels:    labels,
			CreatedAt: item.GetCreatedAt().String(),
			UpdatedAt: item.GetUpdatedAt().String(),
			HTMLURL:   item.GetHTMLURL(),
		}
	})
}

// NewIssueListTool creates a new IssueListTool.
func NewIssueListTool(ctx context.Context, configs Configs) (*IssueListTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	return newIssueListTool(ctx, base)
}

func newIssueListTool(ctx context.Context, base *baseTool) (*IssueListTool, error) {
	listTool := &IssueListTool{baseTool: base}
	t, err := utils.InferTool("github_issue_list", fmt.Sprintf("%s\n%s", issueListDescription, listOutputGuidance), listTool.Invoke, utils.WithSchemaModifier(base.instanceSchemaModifier()))
	if err != nil {
		return nil, err
	}
	listTool.InvokableTool = t

	return listTool, nil
}
