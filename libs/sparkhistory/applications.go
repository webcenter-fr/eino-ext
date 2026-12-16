package sparkhistory

import (
	"context"
	"net/url"

	"emperror.dev/errors"
)

// Version returns the Spark version reported by GET /version.
func (c *Client) Version(ctx context.Context) (VersionInfo, error) {
	var out VersionInfo
	if err := c.getJSON(ctx, "get Spark History Server version", pathVersion, nil, nil, &out); err != nil {
		return VersionInfo{}, err
	}
	return out, nil
}

// ListApplications lists applications with native status/date/limit filtering.
func (c *Client) ListApplications(ctx context.Context, q ApplicationQuery) ([]ApplicationInfo, error) {
	status := q.Status
	if status != "" && status != "completed" && status != "running" {
		return nil, errors.New("invalid application status: must be completed or running")
	}
	if q.Limit < 0 {
		return nil, errors.New("invalid application limit: must be >= 0")
	}

	query := url.Values{}
	setString(query, "status", status)
	if err := setDateParam(query, "minDate", q.MinDate); err != nil {
		return nil, err
	}
	if err := setDateParam(query, "maxDate", q.MaxDate); err != nil {
		return nil, err
	}
	if err := setDateParam(query, "minEndDate", q.MinEndDate); err != nil {
		return nil, err
	}
	if err := setDateParam(query, "maxEndDate", q.MaxEndDate); err != nil {
		return nil, err
	}
	if err := validateDateRange("start date", q.MinDate, q.MaxDate); err != nil {
		return nil, err
	}
	if err := validateDateRange("end date", q.MinEndDate, q.MaxEndDate); err != nil {
		return nil, err
	}
	setPositiveInt(query, "limit", q.Limit)

	var out []ApplicationInfo
	if err := c.getJSON(ctx, "list Spark applications", pathApplications, nil, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetApplication returns one application with all its attempts.
func (c *Client) GetApplication(ctx context.Context, applicationID string) (ApplicationInfo, error) {
	if err := ValidateIdentifier("application ID", applicationID, true); err != nil {
		return ApplicationInfo{}, err
	}

	var out ApplicationInfo
	path, params := appScopedPath(ApplicationRef{ApplicationID: applicationID}, "", nil)
	if err := c.getJSON(ctx, "get Spark application", path, params, nil, &out); err != nil {
		return ApplicationInfo{}, err
	}
	return out, nil
}

func setDateParam(query url.Values, key, value string) error {
	formatted, err := FormatDateParam(value)
	if err != nil {
		return errors.Wrapf(err, "invalid %s", key)
	}
	setString(query, key, formatted)
	return nil
}
