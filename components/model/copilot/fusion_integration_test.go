//go:build integration

package copilot

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// requireFusionIntegration gates the Fusion integration test on both the
// standard integration switch and COPILOT_FUSION=1, since the /auto protocol is
// undocumented and account-dependent.
func requireFusionIntegration(t *testing.T) {
	t.Helper()
	requireIntegration(t)
	if os.Getenv("COPILOT_FUSION") != "1" {
		t.Skip("COPILOT_FUSION=1 not set")
	}
}

// TestIntegration_Fusion drives the Fusion sentinel end to end. Because POST
// /auto is undocumented, protocol/availability differences are tolerated by
// skipping rather than failing the suite.
func TestIntegration_Fusion(t *testing.T) {
	requireFusionIntegration(t)

	m := newIntegrationModel(t, FusionModel)
	m.cfg.FusionTier = FusionTierStandard
	if m.cancelAutoRefresh != nil {
		defer m.cancelAutoRefresh()
	}

	ctx := context.Background()
	msg, err := m.Generate(ctx, []*schema.Message{
		{Role: schema.User, Content: "Reply with exactly one word: hello"},
	}, model.WithMaxTokens(20))
	if err != nil {
		lower := strings.ToLower(err.Error())
		for _, needle := range []string{"404", "400", "status", "empty selected_model", "empty session_token", "model_not_supported"} {
			if strings.Contains(lower, needle) {
				t.Skipf("Fusion /auto protocol differs or is unavailable: %v", err)
			}
		}
		t.Fatalf("Generate with Fusion: %v", err)
	}
	if msg == nil || msg.Content == "" {
		t.Fatal("expected non-empty Fusion content")
	}

	selected, ok := m.ResolvedAutoModel()
	if !ok || selected == "" {
		t.Error("expected ResolvedAutoModel to report the Fusion-selected model")
	} else {
		t.Logf("Fusion resolved to %q; content: %q", selected, truncate(msg.Content, 40))
	}
}
