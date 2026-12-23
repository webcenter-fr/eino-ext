package copilot

import (
	"strings"

	"emperror.dev/errors"
)

// Capability is the resolved set of routing/capability facts for a model
// ID. It is the single source of truth for the five "supporting a model"
// decisions: endpoint routing, temperature, session token, reasoning efforts,
// and Fusion recognition. Exported so downstream applications can query
// model capabilities without duplicating the resolution logic.
type Capability struct {
	UsesResponses     bool     // prefer /responses over /chat/completions
	OmitTemperature   bool     // reasoning: never send temperature
	NeedsSessionToken bool     // acquire Copilot-Session-Token before the call
	ReasoningEfforts  []string // allowed reasoning_effort values (empty = unknown)
	Fusion            bool     // model ID is the Fusion routing sentinel
}

// SupportsTemperature reports whether the model accepts the temperature
// parameter. It is the inverse of OmitTemperature.
func (c Capability) SupportsTemperature() bool {
	return !c.OmitTemperature
}

// modelCapability is kept as an unexported alias for backward compatibility
// within the package.
type modelCapability = Capability

// capabilityRule is one row in the declarative fallback table used when the
// catalog is not cached. Exactly one of ID (exact, lowercase) or Prefix
// (case-insensitive prefix) is set.
type capabilityRule struct {
	ID                string
	Prefix            string
	UsesResponses     bool
	OmitTemperature   bool
	NeedsSessionToken bool
	ReasoningEfforts  []string
	Fusion            bool
	// Pin marks rules whose UsesResponses/NeedsSessionToken must override the
	// catalog's supported_endpoints (gpt-6*, gpt-5.6*): chat/completions works
	// for them even when the catalog lists only /responses (OpenCode v2 parity).
	Pin bool
}

// knownModelRules is the deterministic fallback for models the catalog does not
// (yet) list. Exact-ID rules (Fusion) are matched before any prefix rule; prefix
// rules are matched first-wins, so more specific prefixes must come first. New
// models are supported by adding a row here rather than by editing scattered
// regexps.
var knownModelRules = []capabilityRule{
	// GPT-6.x — chat/completions, no session token (OpenCode v2 parity), reasoning:
	// omit temperature. Pinned: wins over a catalog that lists only /responses.
	{Prefix: "gpt-6", UsesResponses: false, OmitTemperature: true, NeedsSessionToken: false, Pin: true,
		ReasoningEfforts: []string{"minimal", "low", "medium", "high", "xhigh"}},
	// GPT-5.6 — same as gpt-6, and must not be shadowed by any bare gpt-5 rule.
	{Prefix: "gpt-5.6", UsesResponses: false, OmitTemperature: true, NeedsSessionToken: false, Pin: true,
		ReasoningEfforts: []string{"minimal", "low", "medium", "high", "xhigh"}},
	// Grok — served only by /responses, but temperature is still accepted.
	{Prefix: "grok-", UsesResponses: true, OmitTemperature: false, NeedsSessionToken: true,
		ReasoningEfforts: []string{"low", "medium", "high"}},
	// MAI Code and Kimi — chat completions, reasoning, omit temperature.
	{Prefix: "mai-code-", UsesResponses: false, OmitTemperature: true, NeedsSessionToken: true},
	{Prefix: "kimi-", UsesResponses: false, OmitTemperature: true, NeedsSessionToken: true},
	// Fusion sentinel — exact match only so fusion-* variants stay unknown.
	{ID: "fusion", Fusion: true, NeedsSessionToken: true, OmitTemperature: true},
}

// lookupRule returns the declarative-table rule for id (lowercase): an exact ID
// match first, then the first matching prefix. ok is false when none match.
func lookupRule(id string) (capabilityRule, bool) {
	for _, r := range knownModelRules {
		if r.ID != "" && r.ID == id {
			return r, true
		}
	}
	for _, r := range knownModelRules {
		if r.Prefix != "" && strings.HasPrefix(id, r.Prefix) {
			return r, true
		}
	}
	return capabilityRule{}, false
}

// findCatalogModel returns the catalog entry for modelID (case- and
// whitespace-insensitive), or ok=false when the catalog is empty or the model
// is absent.
func findCatalogModel(modelID string, catalog []ModelInfo) (ModelInfo, bool) {
	needle := strings.TrimSpace(modelID)
	for i := range catalog {
		if strings.EqualFold(strings.TrimSpace(catalog[i].ID), needle) {
			return catalog[i], true
		}
	}
	return ModelInfo{}, false
}

// ResolveCapability returns the capability facts for modelID, consulted in
// order: the given catalog → knownModelRules table → legacy heuristic. It never
// panics on an empty catalog or a missing endpoint list. The returned
// Capability's ReasoningEfforts slice may alias the catalog entry; callers must
// not mutate it.
//
// For OmitTemperature, the catalog and table results are UNIONED (logical OR)
// rather than the catalog overriding the table. This prevents a catalog
// regression (e.g. a gpt-6 model listed with SupportsReasoning=false) from
// reintroducing the temperature 400 error that the table rule protects against.
//
// Pinned table rules (gpt-6*, gpt-5.6*) additionally override the catalog for
// UsesResponses and NeedsSessionToken: those models always use
// /chat/completions without a session token, even when the catalog lists only
// /responses (OpenCode v2 parity).
//
// Exported so downstream applications can query capabilities directly. Use
// CopilotModel.Capability to resolve against the client's cached catalog
// snapshot instead of supplying one.
func ResolveCapability(modelID string, catalog []ModelInfo) Capability {
	return resolveCapability(modelID, catalog)
}

// resolveCapability is the internal implementation of ResolveCapability.
func resolveCapability(modelID string, catalog []ModelInfo) modelCapability {
	id := strings.ToLower(strings.TrimSpace(modelID))

	// 1. Catalog: authoritative for endpoint routing and reasoning efforts
	//    when populated and the model advertises supported_endpoints.
	//    OmitTemperature is UNIONED with the table rule (see below) so a
	//    catalog regression cannot re-enable temperature for models the
	//    table knows must omit it.
	var catalogCap *modelCapability
	if mi, ok := findCatalogModel(modelID, catalog); ok && len(mi.SupportedEndpoints) > 0 {
		c := modelCapability{
			NeedsSessionToken: needsSessionToken(modelID),
			ReasoningEfforts:  mi.ReasoningEfforts,
			Fusion:            IsFusionModel(modelID),
		}
		for _, ep := range mi.SupportedEndpoints {
			if ep == "/responses" {
				c.UsesResponses = true
				break
			}
		}
		// The catalog carries no explicit temperature flag; a reasoning-capable
		// model is assumed to reject temperature, so reasoning implies
		// omission — except Grok, which accepts temperature even though it is a
		// reasoning model.
		c.OmitTemperature = mi.SupportsReasoning && !strings.HasPrefix(id, "grok-")
		catalogCap = &c
	}

	// 2. Declarative table: exact ID first, then first matching prefix.
	var tableRule *capabilityRule
	var tableCap *modelCapability
	if r, ok := lookupRule(id); ok {
		tableRule = &r
		c := ruleToCapability(r)
		tableCap = &c
	}

	// Union semantics: if both catalog and table have results, merge them.
	// OmitTemperature is OR'ed (either source saying "omit" wins). Other
	// fields prefer the catalog (authoritative) when present — except for
	// pinned table rules, which win for endpoint routing and session-token
	// requirement.
	if catalogCap != nil && tableCap != nil {
		merged := *catalogCap
		merged.OmitTemperature = catalogCap.OmitTemperature || tableCap.OmitTemperature
		if tableRule != nil && tableRule.Pin {
			// Pinned rules (gpt-6*, gpt-5.6*): table wins over the catalog for
			// endpoint routing and session-token requirement.
			merged.UsesResponses = tableCap.UsesResponses
			merged.NeedsSessionToken = tableCap.NeedsSessionToken
		}
		if len(merged.ReasoningEfforts) == 0 {
			merged.ReasoningEfforts = tableCap.ReasoningEfforts
		}
		return merged
	}
	if catalogCap != nil {
		return *catalogCap
	}
	if tableCap != nil {
		return *tableCap
	}

	// 3. Legacy heuristic fallback.
	return modelCapability{
		UsesResponses:     wouldUseResponses(modelID),
		OmitTemperature:   isReasoningModel(modelID),
		NeedsSessionToken: needsSessionToken(modelID),
		Fusion:            IsFusionModel(modelID),
	}
}

// ruleToCapability converts a table row into a resolved capability.
func ruleToCapability(r capabilityRule) modelCapability {
	return modelCapability{
		UsesResponses:     r.UsesResponses,
		OmitTemperature:   r.OmitTemperature,
		NeedsSessionToken: r.NeedsSessionToken,
		ReasoningEfforts:  r.ReasoningEfforts,
		Fusion:            r.Fusion,
	}
}

// capability resolves the capability facts for modelID against the cached
// catalog snapshot.
func (m *CopilotModel) capability(modelID string) modelCapability {
	return resolveCapability(modelID, m.getCachedModels())
}

// Capability resolves the capability facts for modelID against the cached
// catalog snapshot. Exported so downstream applications can query the
// capabilities of the models this client knows about.
func (m *CopilotModel) Capability(modelID string) Capability {
	return m.capability(modelID)
}

// catalogHasChatCompletions reports whether modelID is known to the catalog and
// advertises /chat/completions. When the model or its endpoint list is unknown
// the answer is true, so ForceChatCompletions is not silently disabled for
// models the catalog cannot vouch for.
func catalogHasChatCompletions(modelID string, catalog []ModelInfo) bool {
	mi, ok := findCatalogModel(modelID, catalog)
	if !ok || len(mi.SupportedEndpoints) == 0 {
		return true
	}
	for _, ep := range mi.SupportedEndpoints {
		if ep == "/chat/completions" {
			return true
		}
	}
	return false
}

// validateReasoningEffort rejects an explicit effort that the cached catalog
// advertises the model does not support, before any HTTP call. The catalog is
// authoritative only when present; absent, the check is skipped because the
// fallback-table effort lists are best-effort.
func (m *CopilotModel) validateReasoningEffort(modelID string, effort ReasoningEffort) error {
	if effort == "" {
		return nil
	}
	mi, ok := findCatalogModel(modelID, m.getCachedModels())
	if !ok || len(mi.ReasoningEfforts) == 0 {
		return nil
	}
	for _, e := range mi.ReasoningEfforts {
		if strings.EqualFold(e, string(effort)) {
			return nil
		}
	}
	return errors.Errorf("copilot: reasoning_effort %q not supported by model %q (supported: %v)", effort, modelID, mi.ReasoningEfforts)
}
