package sparkhistory

import (
	"context"
	"net/url"
)

// GetStreamingStatistics returns DStreams statistics.
func (c *Client) GetStreamingStatistics(ctx context.Context, ref ApplicationRef) (StreamingStatistics, error) {
	if err := validateRef(ref); err != nil {
		return StreamingStatistics{}, err
	}

	path, params := appScopedPath(ref, pathApplicationStreaming, nil)
	var out StreamingStatistics
	if err := c.getJSON(ctx, "get Spark streaming statistics", path, params, nil, &out); err != nil {
		return StreamingStatistics{}, err
	}
	return out, nil
}

// ListStreamingBatches returns DStreams batches, optionally filtered by native
// status.
func (c *Client) ListStreamingBatches(ctx context.Context, ref ApplicationRef, status string) ([]StreamingBatchInfo, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}

	query := url.Values{}
	setString(query, "status", status)

	path, params := appScopedPath(ref, pathApplicationBatches, nil)
	var out []StreamingBatchInfo
	if err := c.getJSON(ctx, "list Spark streaming batches", path, params, query, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListStreamingReceivers returns DStreams receivers.
func (c *Client) ListStreamingReceivers(ctx context.Context, ref ApplicationRef) ([]StreamingReceiverInfo, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}

	path, params := appScopedPath(ref, pathApplicationReceivers, nil)
	var out []StreamingReceiverInfo
	if err := c.getJSON(ctx, "list Spark streaming receivers", path, params, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
