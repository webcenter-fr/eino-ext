package sparkhistory

import (
	"context"
	"net/url"
	"strconv"

	"emperror.dev/errors"
)

// ListSQLExecutions returns one SHS SQL execution page without plans or nodes.
func (c *Client) ListSQLExecutions(ctx context.Context, ref ApplicationRef, q SQLQuery) ([]SQLExecutionData, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	if q.Offset < 0 {
		return nil, errors.Errorf("invalid SQL offset: must be >= 0")
	}
	if q.Length < 0 {
		return nil, errors.Errorf("invalid SQL length: must be >= 0")
	}

	query := url.Values{}
	query.Set("details", "false")
	query.Set("planDescription", "false")
	query.Set("offset", strconv.Itoa(q.Offset))
	setPositiveInt(query, "length", q.Length)

	path, params := appScopedPath(ref, pathApplicationSQL, nil)
	var out []SQLExecutionData
	if err := c.getJSON(ctx, "list Spark SQL executions", path, params, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSQLExecution returns one SQL execution. When details and planDescription
// are requested, SHS includes the physical plan graph.
func (c *Client) GetSQLExecution(ctx context.Context, ref ApplicationRef, executionID int64, details, planDescription bool) (SQLExecutionData, error) {
	if err := validateRef(ref); err != nil {
		return SQLExecutionData{}, err
	}
	if err := validateNumericID("SQL execution ID", executionID); err != nil {
		return SQLExecutionData{}, err
	}

	query := url.Values{}
	setBool(query, "details", details)
	setBool(query, "planDescription", planDescription)

	path, params := appScopedPath(ref, "/sql/{executionID}", map[string]string{"executionID": formatID(executionID)})
	var out SQLExecutionData
	if err := c.getJSON(ctx, "get Spark SQL execution", path, params, query, &out); err != nil {
		return SQLExecutionData{}, err
	}
	return out, nil
}
