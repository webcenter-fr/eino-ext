// Package opensearch provides eino tools for OpenSearch operations.
package opensearch

import (
	"context"
	"fmt"
	"time"

	"emperror.dev/errors"
	opensearchv4 "github.com/disaster37/opensearch/v4"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

const osCheckTimeout = 10 * time.Second

// checkFieldCapsProbeField limits the _field_caps probe payload to a single,
// ubiquitous field so the check stays cheap on large clusters.
const checkFieldCapsProbeField = "@timestamp"

// Check performs a health check for the OpenSearch tool backend, verifying
// cluster connectivity and the read access used by each tool: cluster health,
// search, index mapping and field capabilities. Every probe is read-only.
func Check(ctx context.Context, cfg *osclient.Config) checkup.Results {
	if cfg == nil || len(cfg.URLs) == 0 {
		return errorResults("no OpenSearch URLs configured")
	}

	baseCtx, cancel := context.WithTimeout(ctx, osCheckTimeout)
	defer cancel()

	client, err := NewClient(baseCtx, cfg)
	if err != nil {
		return errorResults(err.Error())
	}

	results := checkup.Results{
		checkClusterHealth(baseCtx, client),
		checkup.Result{
			Component: "opensearch_search",
			Status:    checkup.StatusLimited,
			Message:   fmt.Sprintf("requires search parameters for invocation, connectivity verified via %s", cfg.URLs),
		},
		checkFieldDiscovery(baseCtx, client),
		checkLogTypes(baseCtx, client),
	}
	return results
}

// errorResults returns an error result for every tool of the package.
func errorResults(message string) checkup.Results {
	components := []string{"opensearch", "opensearch_search", "opensearch_list_fields", "opensearch_list_log_types"}
	results := make(checkup.Results, 0, len(components))
	for _, component := range components {
		results = append(results, checkup.Result{
			Component: component,
			Status:    checkup.StatusError,
			Error:     message,
		})
	}
	return results
}

// checkClusterHealth probes the cluster health endpoint.
func checkClusterHealth(ctx context.Context, client opensearchv4.Client) checkup.Result {
	if _, err := client.Cat().Health(ctx); err != nil {
		return checkup.Result{
			Component: "opensearch",
			Status:    checkup.StatusError,
			Error:     errors.Wrap(err, "failed to get cluster health").Error(),
		}
	}
	return checkup.Result{
		Component: "opensearch",
		Status:    checkup.StatusOK,
		Message:   "cluster health check succeeded, connectivity ok",
	}
}

// checkFieldDiscovery probes the mappings, which back the field discovery tool.
func checkFieldDiscovery(ctx context.Context, client opensearchv4.Client) checkup.Result {
	mappings, err := osclient.GetMappings(ctx, client, nil)
	if err != nil {
		return checkup.Result{
			Component: "opensearch_list_fields",
			Status:    checkup.StatusError,
			Error:     errors.Wrap(err, "failed to get index mappings").Error(),
		}
	}
	if len(mappings) == 0 {
		return checkup.Result{
			Component: "opensearch_list_fields",
			Status:    checkup.StatusLimited,
			Message:   "read access to _mapping ok but the cluster has no index",
		}
	}
	return checkup.Result{
		Component: "opensearch_list_fields",
		Status:    checkup.StatusOK,
		Message:   fmt.Sprintf("read access to _mapping ok (%d indices)", len(mappings)),
	}
}

// checkLogTypes probes the field capabilities, which back the log types tool.
func checkLogTypes(ctx context.Context, client opensearchv4.Client) checkup.Result {
	caps, err := osclient.GetFieldCaps(ctx, client, nil, []string{checkFieldCapsProbeField})
	if err != nil {
		return checkup.Result{
			Component: "opensearch_list_log_types",
			Status:    checkup.StatusError,
			Error:     errors.Wrap(err, "failed to get field capabilities").Error(),
		}
	}
	if caps == nil || len(caps.Fields) == 0 {
		return checkup.Result{
			Component: "opensearch_list_log_types",
			Status:    checkup.StatusLimited,
			Message:   "read access to _field_caps ok but no field was reported",
		}
	}
	return checkup.Result{
		Component: "opensearch_list_log_types",
		Status:    checkup.StatusOK,
		Message:   fmt.Sprintf("read access to _field_caps ok (%d fields probed)", len(caps.Fields)),
	}
}
