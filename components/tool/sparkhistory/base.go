// Package sparkhistory provides read-only eino tools for the Apache Spark
// History Server.
package sparkhistory

import (
	"context"

	"emperror.dev/errors"
	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// Tool names, in stable registry order.
const (
	toolNameInstanceList        = "sparkhistory_instance_list"
	toolNameApplicationList     = "sparkhistory_application_list"
	toolNameApplicationDescribe = "sparkhistory_application_describe"
	toolNameJob                 = "sparkhistory_job"
	toolNameStageList           = "sparkhistory_stage_list"
	toolNameStageDiagnose       = "sparkhistory_stage_diagnose"
	toolNameTaskList            = "sparkhistory_task_list"
	toolNameExecutorList        = "sparkhistory_executor_list"
	toolNameSQLList             = "sparkhistory_sql_list"
	toolNameSQLDescribe         = "sparkhistory_sql_describe"
	toolNameEnvironment         = "sparkhistory_environment"
	toolNameStreaming           = "sparkhistory_streaming"
)

// baseTool holds one library client per configured instance plus the
// normalized component configuration. All HTTP behavior lives in
// libs/sparkhistory.
type baseTool struct {
	clients        map[string]sparkhistoryclient.API
	configs        Configs
	knownInstances []string
}

// client returns the library client for a configured instance name.
func (b *baseTool) client(instance string) (sparkhistoryclient.API, error) {
	client, ok := b.clients[instance]
	if !ok {
		return nil, instanceNotFoundError(instance, b.knownInstances)
	}
	return client, nil
}

// config returns the normalized component configuration for an instance name.
func (b *baseTool) config(instance string) Config {
	return b.configs[instance]
}

func newBaseTool(ctx context.Context, configs Configs) (*baseTool, error) {
	if len(configs) == 0 {
		return nil, errors.New("no Spark History Server instances configured")
	}

	normalized := make(Configs, len(configs))
	for name, config := range configs {
		config = applyConfigDefaults(config)
		if err := validate.Struct(&config); err != nil {
			return nil, errors.Wrapf(err, "invalid config for Spark History Server instance %q", name)
		}
		normalized[name] = config
	}

	clients, err := buildClients(ctx, normalized)
	if err != nil {
		return nil, err
	}

	return &baseTool{
		clients:        clients,
		configs:        normalized,
		knownInstances: normalized.GetInstanceNames(),
	}, nil
}

// buildClients constructs library clients in sorted instance order so a
// configuration error is deterministic.
func buildClients(ctx context.Context, configs Configs) (map[string]sparkhistoryclient.API, error) {
	clients := make(map[string]sparkhistoryclient.API, len(configs))
	for _, name := range configs.GetInstanceNames() {
		client, err := sparkhistoryclient.NewClient(ctx, configs[name].Config)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create client for Spark History Server instance %q", name)
		}
		clients[name] = client
	}
	return clients, nil
}

func instanceNotFoundError(instance string, known []string) error {
	return toolutil.NotFoundError("Spark History Server instance", instance, known)
}
