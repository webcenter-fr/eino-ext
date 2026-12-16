package sparkhistory

import (
	"time"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
)

const (
	defaultMaxPlanCharacters = 200_000
	defaultMaxTextCharacters = 4_000
	defaultMaxSQLNodes       = 500
	sparkHistoryCheckTimeout = 10 * time.Second
)

// Configs maps a host-configured instance name to its configuration.
type Configs map[string]Config

// Config holds one Spark History Server instance plus the LLM output limits.
// Connection and transport fields come from libs/sparkhistory.
type Config struct {
	sparkhistoryclient.Config

	// MaxPlanCharacters is the maximum runes per physical-plan view.
	MaxPlanCharacters int `validate:"omitempty,gte=1000,lte=1000000" jsonschema:"description=Maximum runes per physical-plan view, default 200000"`
	// MaxTextCharacters is the maximum runes for error/config/metric text.
	MaxTextCharacters int `validate:"omitempty,gte=100,lte=100000" jsonschema:"description=Maximum runes for error/config/metric text, default 4000"`
	// MaxSQLNodes is the maximum SQL graph nodes returned per execution.
	MaxSQLNodes int `validate:"omitempty,gte=1,lte=5000" jsonschema:"description=Maximum SQL graph nodes returned per execution, default 500"`
}

// GetConfig returns the configuration for an instance name.
func (c Configs) GetConfig(instanceName string) Config {
	return c[instanceName]
}

// GetInstanceNames returns the sorted instance names.
func (c Configs) GetInstanceNames() []string {
	return toolutil.SortedKeys(c)
}

// applyConfigDefaults sets only the component's presentation defaults; the
// library owns transport defaults.
func applyConfigDefaults(config Config) Config {
	if config.MaxPlanCharacters == 0 {
		config.MaxPlanCharacters = defaultMaxPlanCharacters
	}
	if config.MaxTextCharacters == 0 {
		config.MaxTextCharacters = defaultMaxTextCharacters
	}
	if config.MaxSQLNodes == 0 {
		config.MaxSQLNodes = defaultMaxSQLNodes
	}
	return config
}
