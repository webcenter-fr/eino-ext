package sparkhistory

import "context"

// ListExecutors returns active executors (/executors) or active plus dead
// executors (/allexecutors).
func (c *Client) ListExecutors(ctx context.Context, ref ApplicationRef, activeOnly bool) ([]ExecutorSummary, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}

	suffix := pathApplicationAllExecutors
	if activeOnly {
		suffix = pathApplicationExecutors
	}
	path, params := appScopedPath(ref, suffix, nil)

	var out []ExecutorSummary
	if err := c.getJSON(ctx, "list Spark executors", path, params, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
