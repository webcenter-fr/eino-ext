package sparkhistory

import (
	"context"
	"net/url"
	"strconv"

	"emperror.dev/errors"
)

// ListStages lists all stage attempts, or all attempts of one stage when
// StageQuery.StageID is set. Summaries and task distributions are suppressed.
func (c *Client) ListStages(ctx context.Context, ref ApplicationRef, q StageQuery) ([]StageData, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}

	query := url.Values{}
	query.Set("details", "false")
	query.Set("withSummaries", "false")
	setString(query, "status", q.Status)

	path, params := appScopedPath(ref, pathApplicationStages, nil)
	if q.StageID != nil {
		if err := validateNumericID("stage ID", *q.StageID); err != nil {
			return nil, err
		}
		path, params = appScopedPath(ref, "/stages/{stageID}", map[string]string{"stageID": formatID(*q.StageID)})
	}

	var out []StageData
	if err := c.getJSON(ctx, "list Spark stages", path, params, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetStageAttempt returns one stage attempt, optionally with task summaries and
// the requested quantile distribution.
func (c *Client) GetStageAttempt(ctx context.Context, ref ApplicationRef, stageID, stageAttemptID int64, withSummaries bool, quantiles string) (StageData, error) {
	if err := validateRef(ref); err != nil {
		return StageData{}, err
	}
	if err := validateNumericID("stage ID", stageID); err != nil {
		return StageData{}, err
	}
	if err := validateNumericID("stage attempt ID", stageAttemptID); err != nil {
		return StageData{}, err
	}

	query := url.Values{}
	query.Set("details", "false")
	setBool(query, "withSummaries", withSummaries)
	setString(query, "quantiles", quantiles)

	path, params := stageAttemptPath(ref, stageID, stageAttemptID, "")
	var out StageData
	if err := c.getJSON(ctx, "get Spark stage attempt", path, params, query, &out); err != nil {
		return StageData{}, err
	}
	return out, nil
}

// GetTaskSummary returns the SHS-computed task metric distributions for one
// stage attempt.
func (c *Client) GetTaskSummary(ctx context.Context, ref ApplicationRef, stageID, stageAttemptID int64, quantiles string) (TaskMetricDistributions, error) {
	if err := validateRef(ref); err != nil {
		return TaskMetricDistributions{}, err
	}
	if err := validateNumericID("stage ID", stageID); err != nil {
		return TaskMetricDistributions{}, err
	}
	if err := validateNumericID("stage attempt ID", stageAttemptID); err != nil {
		return TaskMetricDistributions{}, err
	}

	query := url.Values{}
	setString(query, "quantiles", quantiles)

	path, params := stageAttemptPath(ref, stageID, stageAttemptID, "/taskSummary")
	var out TaskMetricDistributions
	if err := c.getJSON(ctx, "get Spark task summary", path, params, query, &out); err != nil {
		return TaskMetricDistributions{}, err
	}
	return out, nil
}

// ListTasks returns one SHS-sorted and SHS-filtered task page.
func (c *Client) ListTasks(ctx context.Context, ref ApplicationRef, stageID, stageAttemptID int64, q TaskQuery) ([]TaskData, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	if err := validateNumericID("stage ID", stageID); err != nil {
		return nil, err
	}
	if err := validateNumericID("stage attempt ID", stageAttemptID); err != nil {
		return nil, err
	}
	if q.Offset < 0 {
		return nil, errors.Errorf("invalid task offset: must be >= 0")
	}
	if q.Length < 0 {
		return nil, errors.Errorf("invalid task length: must be >= 0")
	}

	query := url.Values{}
	query.Set("offset", strconv.Itoa(q.Offset))
	setPositiveInt(query, "length", q.Length)
	setString(query, "sortBy", q.SortBy)
	setString(query, "status", q.Status)

	path, params := stageAttemptPath(ref, stageID, stageAttemptID, "/taskList")
	var out []TaskData
	if err := c.getJSON(ctx, "list Spark tasks", path, params, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}
