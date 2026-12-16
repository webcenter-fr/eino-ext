package sparkhistory

import "context"

// GetEnvironment returns the application environment with resource profiles.
func (c *Client) GetEnvironment(ctx context.Context, ref ApplicationRef) (ApplicationEnvironmentInfo, error) {
	if err := validateRef(ref); err != nil {
		return ApplicationEnvironmentInfo{}, err
	}

	path, params := appScopedPath(ref, pathApplicationEnvironment, nil)
	var out ApplicationEnvironmentInfo
	if err := c.getJSON(ctx, "get Spark application environment", path, params, nil, &out); err != nil {
		return ApplicationEnvironmentInfo{}, err
	}
	return out, nil
}
