package grafana

import (
	"context"
	"fmt"

	"github.com/goccy/go-json"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
)

// dashboardCandidateSearchLimit is the maximum number of dashboards Grafana
// returns from /api/search. It matches Grafana's own upper bound.
const dashboardCandidateSearchLimit = 5000

// dashboardNotFoundError enriches a dashboard 404 with close UIDs and titles so
// the agent can retry without asking the user for the exact UID first.
func (t *DashboardTool) dashboardNotFoundError(ctx context.Context, c *grafanaClient, uid string) error {
	const hint = "Call grafana_dashboard without `uid` and set `query` to search dashboards by title."

	body, err := c.SearchDashboards(ctx, &searchParams{
		Type:  "dash-db",
		Limit: dashboardCandidateSearchLimit,
	})
	if err != nil {
		return toolutil.NotFoundWithCandidatesError(
			"Grafana dashboard", uid, "", nil,
			"The candidate search failed.", hint,
		)
	}

	var hits []searchHit
	if err := json.Unmarshal(body, &hits); err != nil {
		return toolutil.NotFoundWithCandidatesError(
			"Grafana dashboard", uid, "", nil,
			"The candidate search returned an unreadable response.", hint,
		)
	}

	uids := make([]string, 0, len(hits))
	titles := make([]string, 0, len(hits))
	labelByUID := make(map[string]string, len(hits))
	labelsByTitle := make(map[string][]string, len(hits))
	for _, hit := range hits {
		if hit.UID == "" {
			continue
		}
		label := dashboardCandidateLabel(hit)
		labelByUID[hit.UID] = label
		uids = append(uids, hit.UID)
		if hit.Title != "" {
			labelsByTitle[hit.Title] = append(labelsByTitle[hit.Title], label)
			titles = append(titles, hit.Title)
		}
	}

	matches := make([]string, 0, toolutil.MaxCandidates)
	seen := make(map[string]struct{}, toolutil.MaxCandidates)
	add := func(label string) {
		if label == "" || len(matches) >= toolutil.MaxCandidates {
			return
		}
		if _, ok := seen[label]; ok {
			return
		}
		seen[label] = struct{}{}
		matches = append(matches, label)
	}

	for _, matchedUID := range toolutil.CloseMatches(uid, uids, toolutil.MaxCandidates) {
		add(labelByUID[matchedUID])
	}
	for _, matchedTitle := range toolutil.CloseMatches(uid, titles, toolutil.MaxCandidates) {
		for _, label := range labelsByTitle[matchedTitle] {
			add(label)
		}
	}

	if len(matches) > 0 {
		return toolutil.NotFoundWithCandidatesError(
			"Grafana dashboard", uid, "", matches, "",
			"Retry with the UID shown in parentheses or before the title; if several could match the intent, ask the user which one to use.",
		)
	}

	searched := fmt.Sprintf("No close match among %d dashboards.", len(uids))
	if len(hits) >= dashboardCandidateSearchLimit {
		searched += " The search stopped at the dashboard limit."
	}
	return toolutil.NotFoundWithCandidatesError("Grafana dashboard", uid, "", nil, searched, hint)
}

// dashboardCandidateLabel formats a search hit as "uid (title)".
func dashboardCandidateLabel(hit searchHit) string {
	if hit.Title == "" {
		return hit.UID
	}
	return fmt.Sprintf("%s (%s)", hit.UID, hit.Title)
}
