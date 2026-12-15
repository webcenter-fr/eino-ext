package github

import (
	"context"
)

func (s *GitHubToolTestSuite) TestListGuidanceDescribesPagination() {
	ctx := context.Background()

	issueListTool, err := NewIssueListTool(ctx, s.configs())
	s.Require().NoError(err)

	info, err := issueListTool.Info(ctx)
	s.Require().NoError(err)
	s.Contains(info.Desc, "fetch every page by default")
	s.Contains(info.Desc, "`maxPages`")
	s.Contains(info.Desc, "`perPage` only controls the request batch size")
}
