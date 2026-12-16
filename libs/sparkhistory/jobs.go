package sparkhistory

import (
	"context"
	"net/url"
)

// ListJobs lists jobs, optionally filtered by native status.
func (c *Client) ListJobs(ctx context.Context, ref ApplicationRef, status string) ([]JobData, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}

	query := url.Values{}
	setString(query, "status", status)

	path, params := appScopedPath(ref, pathApplicationJobs, nil)
	var out []JobData
	if err := c.getJSON(ctx, "list Spark jobs", path, params, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetJob returns one job by numeric ID.
func (c *Client) GetJob(ctx context.Context, ref ApplicationRef, jobID int64) (JobData, error) {
	if err := validateRef(ref); err != nil {
		return JobData{}, err
	}
	if err := validateNumericID("job ID", jobID); err != nil {
		return JobData{}, err
	}

	path, params := appScopedPath(ref, "/jobs/{jobID}", map[string]string{"jobID": formatID(jobID)})
	var out JobData
	if err := c.getJSON(ctx, "get Spark job", path, params, nil, &out); err != nil {
		return JobData{}, err
	}
	return out, nil
}
