package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/schema"
)

// fusionAutoPath is the undocumented endpoint that resolves the Fusion sentinel
// to a concrete model. Isolated here so a protocol change is a one-line edit.
const fusionAutoPath = "/auto"

// FusionTier is the Copilot Fusion effort level. It is distinct from
// ReasoningEffort: Fusion is a routing layer, not a model, and its tiers select
// how much compute the router spends.
type FusionTier string

//nolint:revive // FusionTier* consts share this block comment
const (
	// FusionTierStandard is the default Fusion tier.
	FusionTierStandard FusionTier = "standard"
	// FusionTierHigh spends more compute than standard.
	FusionTierHigh FusionTier = "high"
	// FusionTierMax spends the most compute.
	FusionTierMax FusionTier = "max"
)

// FusionModel is the model ID that selects Copilot Fusion. It is a routing
// sentinel, not a real model: it has no context window or temperature of its
// own.
const FusionModel = "fusion"

// IsFusionModel reports whether modelID selects Copilot Fusion (case-insensitive,
// surrounding whitespace trimmed). Matching is exact: fusion-* variants are
// treated as unknown rather than half-supported.
func IsFusionModel(modelID string) bool {
	return strings.EqualFold(strings.TrimSpace(modelID), FusionModel)
}

// fusionAutoTier maps the public FusionTier to the internal tier name used by
// the undocumented POST /auto endpoint. This is the single place to adjust if
// GitHub renames the internal tiers (see the package README).
var fusionAutoTier = map[FusionTier]string{
	FusionTierStandard: "balance",
	FusionTierHigh:     "hydrafusion",
	FusionTierMax:      "hydrafusion-max",
}

// fusionAutoRequest is POSTed to /auto to resolve the Fusion sentinel to a
// concrete model. The shape is reverse-engineered from third-party clients; the
// endpoint is undocumented and subject to change.
type fusionAutoRequest struct {
	Tier   string `json:"tier"`
	Fusion bool   `json:"fusion"`
	Prompt string `json:"prompt,omitempty"`
}

// resolveFusion resolves the Fusion sentinel to a concrete model via POST /auto,
// stores the returned session token, and returns the selected model ID. The
// result is cached and refreshed exactly like auto-mode resolution.
//
// It fails loudly: if /auto is unavailable or refuses, the error is surfaced
// with no silent fallback to a concrete model.
func (m *CopilotModel) resolveFusion(ctx context.Context, in []*schema.Message) (string, error) {
	if m.autoMu == nil {
		return "", errors.New("copilot: fusion resolution not initialized (nil autoMu)")
	}

	// Fast path: a cached, unexpired resolution already exists.
	if modelID, ok := m.cachedAutoModel(); ok {
		return modelID, nil
	}

	m.autoMu.Lock()
	defer m.autoMu.Unlock()

	// Re-check after acquiring the lock (double-checked locking).
	if modelID, ok := m.cachedAutoModelLocked(); ok {
		return modelID, nil
	}

	tier := fusionAutoTier[m.cfg.FusionTier]
	if tier == "" {
		tier = fusionAutoTier[FusionTierStandard]
	}

	sresp, err := m.acquireFusionAuto(ctx, tier, lastUserText(in))
	if err != nil {
		return "", errors.Wrap(err, "copilot: failed to resolve Fusion model")
	}

	// Cancel any existing refresh goroutine before starting a new one (same
	// rationale as ensureAutoModel).
	if m.cancelAutoRefresh != nil {
		m.cancelAutoRefresh()
	}
	m.applyAutoSession(sresp)
	m.cancelAutoRefresh = m.startAutoModelRefresh(ctx, sresp)
	return sresp.SelectedModel, nil
}

// acquireFusionAuto posts a Fusion request to POST /auto with the same header
// set as doSessionRequest and returns the session-shaped response. Non-200,
// undecodable bodies, and empty selected_model/session_token are loud errors.
func (m *CopilotModel) acquireFusionAuto(ctx context.Context, tier, prompt string) (*sessionResponse, error) {
	payload, err := json.Marshal(fusionAutoRequest{Tier: tier, Fusion: true, Prompt: prompt})
	if err != nil {
		return nil, errors.Wrap(err, "copilot: failed to marshal fusion request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+fusionAutoPath, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.Wrap(err, "copilot: failed to create fusion request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.lockedToken.get())
	req.Header.Set("User-Agent", userAgentHeader)
	req.Header.Set("Openai-Intent", copilotOpenAIIntent)
	req.Header.Set("Copilot-Integration-Id", integrationID)
	req.Header.Set("Editor-Version", editorVersion)
	req.Header.Set("X-GitHub-Api-Version", copilotAPIVersion)
	req.Header.Set("X-Interaction-Id", newUUID())
	req.Header.Set("X-Client-Machine-Id", m.clientMachineID)
	req.Header.Set("X-Initiator", "user")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "copilot: fusion request failed")
	}
	//nolint:errcheck // defer close in request path, error is irrelevant
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errors.Wrap(err, "copilot: failed to read fusion response body")
	}

	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf("copilot: fusion /auto returned status %d: %s", resp.StatusCode, redactErrorBody(respBody, m.errorSecrets()))
	}

	var sresp sessionResponse
	if err := json.Unmarshal(respBody, &sresp); err != nil {
		return nil, errors.Wrapf(err, "copilot: failed to decode fusion response (content-type %q, body: %s)", resp.Header.Get("Content-Type"), redactErrorBody(respBody, m.errorSecrets()))
	}
	if sresp.SelectedModel == "" {
		return nil, errors.New("copilot: fusion response returned empty selected_model")
	}
	if sresp.SessionToken == "" {
		return nil, errors.New("copilot: fusion response returned empty session_token")
	}

	return &sresp, nil
}

// lastUserText returns the content of the most recent user message, used as the
// Fusion router prompt hint. It returns "" when there is no user text.
func lastUserText(in []*schema.Message) string {
	for i := len(in) - 1; i >= 0; i-- {
		if in[i].Role == schema.User && in[i].Content != "" {
			return in[i].Content
		}
	}
	return ""
}
