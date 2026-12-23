package copilot

import (
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/sirupsen/logrus"
)

// fakeCatalog returns a /models catalog snapshot covering the new model
// families so resolveCapability's catalog-first path can be exercised.
func fakeCatalog() []ModelInfo {
	return []ModelInfo{
		{ID: "gpt-6-sol", SupportedEndpoints: []string{"/responses"}, SupportsReasoning: true, ReasoningEfforts: []string{"low", "medium", "high"}},
		{ID: "grok-4.7", SupportedEndpoints: []string{"/responses"}, SupportsReasoning: true},
		{ID: "claude-sonnet-5.5", SupportedEndpoints: []string{"/chat/completions"}, SupportsReasoning: true},
		{ID: "gemini-3.8-flash", SupportedEndpoints: []string{"/chat/completions"}, SupportsReasoning: true},
		{ID: "gpt-4o", SupportedEndpoints: []string{"/chat/completions"}, SupportsReasoning: false},
		{ID: "fusion", SupportedEndpoints: []string{"/chat/completions"}, SupportsReasoning: true},
	}
}

// assertCapability compares the four boolean capability decisions (reasoning
// effort lists are intentionally not compared; they are catalog-specific).
func assertCapability(t *testing.T, got, want modelCapability) {
	t.Helper()
	if got.UsesResponses != want.UsesResponses {
		t.Errorf("UsesResponses = %v, want %v", got.UsesResponses, want.UsesResponses)
	}
	if got.OmitTemperature != want.OmitTemperature {
		t.Errorf("OmitTemperature = %v, want %v", got.OmitTemperature, want.OmitTemperature)
	}
	if got.NeedsSessionToken != want.NeedsSessionToken {
		t.Errorf("NeedsSessionToken = %v, want %v", got.NeedsSessionToken, want.NeedsSessionToken)
	}
	if got.Fusion != want.Fusion {
		t.Errorf("Fusion = %v, want %v", got.Fusion, want.Fusion)
	}
}

func TestResolveCapability_NoCatalog(t *testing.T) {
	tests := []struct {
		model string
		want  modelCapability
	}{
		// GPT-6.x / GPT-5.6 — chat/completions, no session token, omit
		// temperature (pinned table rules).
		{"gpt-6-sol", modelCapability{OmitTemperature: true}},
		{"gpt-6-astra", modelCapability{OmitTemperature: true}},
		{"gpt-6-luna", modelCapability{OmitTemperature: true}},
		{"gpt-6.1-sol", modelCapability{OmitTemperature: true}},
		{"gpt-6.1-terra", modelCapability{OmitTemperature: true}},
		{"gpt-6.2-astra", modelCapability{OmitTemperature: true}},
		{"gpt-6.2-sol", modelCapability{OmitTemperature: true}},
		{"gpt-5.6-luna", modelCapability{OmitTemperature: true}},
		{"gpt-5.6-sol", modelCapability{OmitTemperature: true}},
		{"gpt-5.6-terra", modelCapability{OmitTemperature: true}},
		// Case/trim variants.
		{"GPT-6-SOL", modelCapability{OmitTemperature: true}},
		{" gpt-6-sol ", modelCapability{OmitTemperature: true}},
		// Grok — responses-only, temperature kept (table).
		{"grok-4.5", modelCapability{UsesResponses: true, OmitTemperature: false, NeedsSessionToken: true}},
		{"grok-4.6", modelCapability{UsesResponses: true, OmitTemperature: false, NeedsSessionToken: true}},
		{"grok-4.7", modelCapability{UsesResponses: true, OmitTemperature: false, NeedsSessionToken: true}},
		// MAI Code / Kimi — chat, omit temperature, session token (table).
		{"mai-code-1.1-flash", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
		{"mai-code-2", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
		{"mai-code-2-flash", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
		{"kimi-k3", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
		{"kimi-k2.7-code", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
		// Fusion — sentinel (exact, case-insensitive, trimmed).
		{"fusion", modelCapability{Fusion: true, OmitTemperature: true, NeedsSessionToken: true}},
		{" Fusion ", modelCapability{Fusion: true, OmitTemperature: true, NeedsSessionToken: true}},
		{"FUSION", modelCapability{Fusion: true, OmitTemperature: true, NeedsSessionToken: true}},
		// fusion-* is NOT Fusion (exact match only) → heuristic → nothing.
		{"fusion-lite", modelCapability{}},
		// Claude / Gemini — chat, omit temperature, no session token (heuristic).
		{"claude-sonnet-5.5", modelCapability{OmitTemperature: true}},
		{"claude-opus-5.5", modelCapability{OmitTemperature: true}},
		{"claude-haiku-5.5", modelCapability{OmitTemperature: true}},
		{"claude-fable-5", modelCapability{OmitTemperature: true}},
		{"claude-3.5-sonnet", modelCapability{OmitTemperature: true}},
		{"gemini-3.7-flash", modelCapability{OmitTemperature: true}},
		{"gemini-3.8-flash", modelCapability{OmitTemperature: true}},
		{"gemini-4-argon", modelCapability{OmitTemperature: true}},
		{"gemini-2.5-flash", modelCapability{OmitTemperature: true}},
		// Legacy GPT-5 (heuristic).
		{"gpt-5", modelCapability{UsesResponses: true, OmitTemperature: true, NeedsSessionToken: true}},
		{"gpt-5.4-nano", modelCapability{UsesResponses: true, OmitTemperature: true, NeedsSessionToken: true}},
		{"gpt-5-mini", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
		// GPT-4 / unknown / empty → nothing.
		{"gpt-4o", modelCapability{}},
		{"gpt-4.1", modelCapability{}},
		{"some-unknown-model", modelCapability{}},
		{"", modelCapability{}},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assertCapability(t, resolveCapability(tt.model, nil), tt.want)
		})
	}
}

func TestResolveCapability_WithCatalog(t *testing.T) {
	cat := fakeCatalog()
	tests := []struct {
		model string
		want  modelCapability
	}{
		// Pinned table rule wins: gpt-6-sol lists only /responses in the
		// catalog, but gpt-6* is pinned to /chat/completions with no session
		// token (OpenCode v2 parity).
		{"gpt-6-sol", modelCapability{OmitTemperature: true}},
		// Grok in the catalog is reasoning, but temperature is still accepted:
		// the catalog path keeps temperature, consistent with the table.
		{"grok-4.7", modelCapability{UsesResponses: true, OmitTemperature: false, NeedsSessionToken: true}},
		// Chat-only Claude/Gemini.
		{"claude-sonnet-5.5", modelCapability{OmitTemperature: true}},
		{"gemini-3.8-flash", modelCapability{OmitTemperature: true}},
		// Non-reasoning GPT-4o: temperature kept.
		{"gpt-4o", modelCapability{}},
		// Fusion recognised even when the catalog lists it.
		{"fusion", modelCapability{OmitTemperature: true, NeedsSessionToken: true, Fusion: true}},
		// Not in the catalog → table/heuristic.
		{"gpt-5", modelCapability{UsesResponses: true, OmitTemperature: true, NeedsSessionToken: true}},
		{"kimi-k3", modelCapability{OmitTemperature: true, NeedsSessionToken: true}},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assertCapability(t, resolveCapability(tt.model, cat), tt.want)
		})
	}
}

func TestResolveCapability_CatalogMissingEndpoints(t *testing.T) {
	// A catalog entry with no supported_endpoints means "unknown endpoint
	// preference": resolveCapability must fall through to the table.
	cat := []ModelInfo{{ID: "gpt-6-sol", SupportsReasoning: true}}
	assertCapability(t, resolveCapability("gpt-6-sol", cat),
		modelCapability{OmitTemperature: true})
}

func TestResolveCapability_CaseInsensitiveCatalog(t *testing.T) {
	cat := []ModelInfo{{ID: "GPT-6-SOL", SupportedEndpoints: []string{"/responses"}, SupportsReasoning: true}}
	assertCapability(t, resolveCapability("gpt-6-sol", cat),
		modelCapability{OmitTemperature: true})
}

func TestCatalogHasChatCompletions(t *testing.T) {
	cat := fakeCatalog()
	tests := []struct {
		model string
		want  bool
	}{
		{"gpt-6-sol", false},     // responses-only in the catalog
		{"grok-4.7", false},      // responses-only in the catalog
		{"gpt-4o", true},         // chat in the catalog
		{"not-in-catalog", true}, // unknown → do not override ForceChatCompletions
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := catalogHasChatCompletions(tt.model, cat); got != tt.want {
				t.Errorf("catalogHasChatCompletions(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
	if got := catalogHasChatCompletions("gpt-6-sol", nil); !got {
		t.Error("empty catalog should report true (unknown)")
	}
}

func TestValidateReasoningEffort(t *testing.T) {
	m := &CopilotModel{modelsMu: &sync.RWMutex{}}
	m.setModelsCache([]ModelInfo{
		{ID: "gpt-6-sol", SupportedEndpoints: []string{"/responses"}, ReasoningEfforts: []string{"low", "medium"}},
	})

	if err := m.validateReasoningEffort("gpt-6-sol", ReasoningEffortLow); err != nil {
		t.Errorf("low should be allowed: %v", err)
	}
	if err := m.validateReasoningEffort("gpt-6-sol", ReasoningEffortHigh); err == nil {
		t.Error("high should be rejected for gpt-6-sol")
	}
	if err := m.validateReasoningEffort("gpt-6-sol", ""); err != nil {
		t.Errorf("empty effort should skip validation: %v", err)
	}
	if err := m.validateReasoningEffort("gpt-4o", ReasoningEffortHigh); err != nil {
		t.Errorf("model absent from catalog should skip validation: %v", err)
	}
}

// TestTemperatureOmittedInMarshalledBody asserts the plan's acceptance item
// "no model ever receives temperature when the resolved capability says
// OmitTemperature" by inspecting the marshalled request body (not just the
// request struct), for both the chat and responses request paths.
func TestTemperatureOmittedInMarshalledBody(t *testing.T) {
	temp := float32(0.7)
	cat := []ModelInfo{
		{ID: "gpt-6-sol", SupportedEndpoints: []string{"/responses"}, SupportsReasoning: true},
		{ID: "grok-4.7", SupportedEndpoints: []string{"/responses"}, SupportsReasoning: true},
		{ID: "gpt-4o", SupportedEndpoints: []string{"/chat/completions"}, SupportsReasoning: false},
	}
	in := []*schema.Message{{Role: schema.User, Content: "hi"}}

	newModel := func(modelID string) *CopilotModel {
		m := &CopilotModel{cfg: &Config{Model: modelID, Temperature: &temp}, modelsMu: &sync.RWMutex{}}
		m.setModelsCache(cat)
		return m
	}

	// Reasoning model (gpt-6-sol, catalog-proven): temperature omitted.
	req, err := newModel("gpt-6-sol").buildChatRequest(in, false)
	if err != nil {
		t.Fatalf("buildChatRequest gpt-6-sol: %v", err)
	}
	if b, _ := json.Marshal(req); strings.Contains(string(b), `"temperature"`) {
		t.Errorf("gpt-6-sol chat body must omit temperature, got %s", b)
	}

	// Reasoning model (gpt-6-luna, pinned to chat): temperature omitted.
	req, err = newModel("gpt-6-luna").buildChatRequest(in, false)
	if err != nil {
		t.Fatalf("buildChatRequest gpt-6-luna: %v", err)
	}
	if b, _ := json.Marshal(req); strings.Contains(string(b), `"temperature"`) {
		t.Errorf("gpt-6-luna chat body must omit temperature, got %s", b)
	}

	// Non-reasoning model (gpt-4o): temperature kept.
	req, err = newModel("gpt-4o").buildChatRequest(in, false)
	if err != nil {
		t.Fatalf("buildChatRequest gpt-4o: %v", err)
	}
	if b, _ := json.Marshal(req); !strings.Contains(string(b), `"temperature"`) {
		t.Errorf("gpt-4o chat body must include temperature, got %s", b)
	}

	// Grok via the catalog path: temperature kept (accepted by Grok).
	respReq, err := newModel("grok-4.7").buildResponsesRequest(in)
	if err != nil {
		t.Fatalf("buildResponsesRequest grok-4.7: %v", err)
	}
	if b, _ := json.Marshal(respReq); !strings.Contains(string(b), `"temperature"`) {
		t.Errorf("grok-4.7 responses body must include temperature (keep), got %s", b)
	}

	// Reasoning model via the responses path: temperature omitted.
	respReq, err = newModel("gpt-6-sol").buildResponsesRequest(in)
	if err != nil {
		t.Fatalf("buildResponsesRequest gpt-6-sol: %v", err)
	}
	if b, _ := json.Marshal(respReq); strings.Contains(string(b), `"temperature"`) {
		t.Errorf("gpt-6-sol responses body must omit temperature, got %s", b)
	}
}

func TestResolveCapability_Exported(t *testing.T) {
	// The exported ResolveCapability must match the internal resolveCapability.
	cat := []ModelInfo{
		{ID: "gpt-6-luna", SupportedEndpoints: []string{"/responses"}, SupportsReasoning: true, ReasoningEfforts: []string{"minimal", "low", "medium", "high", "xhigh"}},
	}

	got := ResolveCapability("gpt-6-luna", cat)
	if !got.OmitTemperature {
		t.Error("expected OmitTemperature=true for gpt-6-luna")
	}
	if got.SupportsTemperature() {
		t.Error("expected SupportsTemperature()=false for gpt-6-luna")
	}
	if got.UsesResponses {
		t.Error("expected UsesResponses=false for gpt-6-luna (pin overrides catalog)")
	}
	if got.NeedsSessionToken {
		t.Error("expected NeedsSessionToken=false for gpt-6-luna (pin overrides catalog)")
	}

	// Without catalog, the table rule still applies.
	got = ResolveCapability("gpt-6-luna", nil)
	if !got.OmitTemperature {
		t.Error("expected OmitTemperature=true for gpt-6-luna (table fallback)")
	}
	if got.UsesResponses || got.NeedsSessionToken {
		t.Errorf("expected chat/no-session for gpt-6-luna (table fallback), got %+v", got)
	}
}

func TestResolveCapability_UnionSemantics(t *testing.T) {
	// When the catalog says a gpt-6 model does NOT support reasoning
	// (catalog regression) but the table rule says OmitTemperature=true,
	// the union must still omit temperature — the table protects against
	// catalog regressions.
	cat := []ModelInfo{
		{
			ID:                 "gpt-6-luna",
			SupportedEndpoints: []string{"/responses"},
			SupportsReasoning:  false, // catalog regression: says no reasoning
		},
	}

	got := ResolveCapability("gpt-6-luna", cat)
	if !got.OmitTemperature {
		t.Error("union semantics: table OmitTemperature=true must win over catalog OmitTemperature=false for gpt-6-luna")
	}
	// The pin also overrides the catalog's /responses-only endpoint list.
	if got.UsesResponses {
		t.Error("pin: table UsesResponses=false must win over the catalog's /responses for gpt-6-luna")
	}
	if got.NeedsSessionToken {
		t.Error("pin: table NeedsSessionToken=false must win for gpt-6-luna")
	}

	// Conversely, when the catalog says reasoning=true but the model is grok
	// (table says OmitTemperature=false), the catalog path already handles
	// the grok exception. Verify grok still keeps temperature.
	cat2 := []ModelInfo{
		{
			ID:                 "grok-4.7",
			SupportedEndpoints: []string{"/responses"},
			SupportsReasoning:  true,
		},
	}
	got2 := ResolveCapability("grok-4.7", cat2)
	if got2.OmitTemperature {
		t.Error("grok-4.7 must keep temperature (catalog grok exception)")
	}
}

func TestCapability_SupportsTemperature(t *testing.T) {
	c := Capability{OmitTemperature: true}
	if c.SupportsTemperature() {
		t.Error("OmitTemperature=true → SupportsTemperature() must be false")
	}
	c2 := Capability{OmitTemperature: false}
	if !c2.SupportsTemperature() {
		t.Error("OmitTemperature=false → SupportsTemperature() must be true")
	}
}

// TestResolveCapability_GPT6PinnedOverCatalog covers plan §5.2 item 1: the
// pinned gpt-6* table rule must override the catalog for endpoint routing and
// session-token requirement, whatever supported_endpoints the catalog lists.
func TestResolveCapability_GPT6PinnedOverCatalog(t *testing.T) {
	tests := []struct {
		name    string
		catalog []ModelInfo
	}{
		{
			name: "responses-only catalog",
			catalog: []ModelInfo{{
				ID:                 "gpt-6-luna",
				SupportedEndpoints: []string{"/responses"},
				SupportsReasoning:  true,
			}},
		},
		{
			name: "both endpoints in catalog",
			catalog: []ModelInfo{{
				ID:                 "gpt-6-luna",
				SupportedEndpoints: []string{"/responses", "/chat/completions"},
				SupportsReasoning:  true,
			}},
		},
		{
			name:    "no catalog",
			catalog: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCapability(t, resolveCapability("gpt-6-luna", tt.catalog),
				modelCapability{OmitTemperature: true})
		})
	}

	// The pin also applies to the gpt-5.6 prefix, which would otherwise be
	// shadowed by the N==5 heuristics.
	got := resolveCapability("gpt-5.6-luna", []ModelInfo{{
		ID:                 "gpt-5.6-luna",
		SupportedEndpoints: []string{"/responses"},
		SupportsReasoning:  true,
	}})
	assertCapability(t, got, modelCapability{OmitTemperature: true})
}

// TestUseResponsesAPI_GPT6 covers plan §5.2 item 4: gpt-6* never routes to
// /responses, even when the cached catalog says /responses only, while gpt-5.x
// keeps its responses routing (regression guard).
func TestUseResponsesAPI_GPT6(t *testing.T) {
	newModel := func(force bool) *CopilotModel {
		l := logrus.New()
		l.SetOutput(io.Discard)
		return &CopilotModel{
			cfg:      &Config{Model: "gpt-6-luna", ForceChatCompletions: force},
			modelsMu: &sync.RWMutex{},
			logger:   logrus.NewEntry(l),
		}
	}

	// Empty cache → pinned table rule → /chat/completions.
	if got := newModel(false).useResponsesAPI("gpt-6-luna"); got {
		t.Error("useResponsesAPI(gpt-6-luna) with empty cache = true, want false")
	}

	// /responses-only catalog entry → the pin still wins.
	m := newModel(false)
	m.setModelsCache([]ModelInfo{{ID: "gpt-6-luna", SupportedEndpoints: []string{"/responses"}}})
	if got := m.useResponsesAPI("gpt-6-luna"); got {
		t.Error("useResponsesAPI(gpt-6-luna) with /responses-only catalog = true, want false (pin)")
	}

	// Catalog listing both endpoints → the pin still wins.
	m.setModelsCache([]ModelInfo{{ID: "gpt-6-luna", SupportedEndpoints: []string{"/responses", "/chat/completions"}}})
	if got := m.useResponsesAPI("gpt-6-luna"); got {
		t.Error("useResponsesAPI(gpt-6-luna) with both endpoints = true, want false (pin)")
	}

	// Regression guard: gpt-5.4-nano is Responses-only and must stay there.
	m557 := newModel(false)
	m557.setModelsCache([]ModelInfo{{ID: "gpt-5.4-nano", SupportedEndpoints: []string{"/responses"}}})
	if got := m557.useResponsesAPI("gpt-5.4-nano"); !got {
		t.Error("useResponsesAPI(gpt-5.4-nano) with /responses-only catalog = false, want true")
	}

	// ForceChatCompletions + a catalog-known chat model → /chat/completions.
	mForce := newModel(true)
	mForce.setModelsCache([]ModelInfo{{ID: "gpt-5", SupportedEndpoints: []string{"/chat/completions"}}})
	if got := mForce.useResponsesAPI("gpt-5"); got {
		t.Error("useResponsesAPI(gpt-5) with ForceChatCompletions = true, want false")
	}
}
