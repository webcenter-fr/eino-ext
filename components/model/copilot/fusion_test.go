package copilot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
)

func TestIsFusionModel(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"fusion", true},
		{"Fusion", true},
		{"FUSION", true},
		{" Fusion ", true},
		{"fusion\t", true},
		{"", false},
		{"auto", false},
		{"fusion-lite", false},
		{"fusion-", false},
		{"gpt-6-sol", false},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := IsFusionModel(tt.input); got != tt.want {
				t.Errorf("IsFusionModel(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestFusionTierValidation(t *testing.T) {
	ctx := context.Background()
	for _, tier := range []FusionTier{FusionTierStandard, FusionTierHigh, FusionTierMax, ""} {
		if _, err := NewCopilotChatModel(ctx, &Config{CopilotToken: "t", BaseURL: "http://localhost:0", FusionTier: tier}); err != nil {
			t.Errorf("tier %q should be valid: %v", tier, err)
		}
	}
	if _, err := NewCopilotChatModel(ctx, &Config{CopilotToken: "t", BaseURL: "http://localhost:0", FusionTier: "fast"}); err == nil {
		t.Error(`tier "fast" should be rejected by validation`)
	}
}

// TestResolveFusionAuto drives the full Fusion flow against a mock /auto and
// /chat/completions server: it asserts the tier→autoTier mapping, that the
// request carries fusion:true, and that the selected model + session token
// propagate to the subsequent inference call. The Fusion flow selects a gpt-6*
// model, which is pinned to /chat/completions (OpenCode v2 parity); the
// propagated session token is sent as a harmless header.
func TestResolveFusionAuto(t *testing.T) {
	tests := []struct {
		tier     FusionTier
		wantTier string
	}{
		{FusionTierStandard, "balance"},
		{FusionTierHigh, "hydrafusion"},
		{FusionTierMax, "hydrafusion-max"},
		{"", "balance"}, // unset defaults to standard
	}
	for _, tt := range tests {
		name := string(tt.tier)
		if name == "" {
			name = "default"
		}
		t.Run(name, func(t *testing.T) {
			var gotTier string
			var gotFusion bool
			var gotSessionToken, gotChatModel string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, fusionAutoPath):
					var body fusionAutoRequest
					_ = json.NewDecoder(r.Body).Decode(&body)
					gotTier = body.Tier
					gotFusion = body.Fusion
					_ = json.NewEncoder(w).Encode(sessionResponse{
						SelectedModel: "gpt-6-sol",
						SessionToken:  "fusion-jwt",
						ExpiresAt:     time.Now().Add(time.Hour).Unix(),
					})
				case strings.HasSuffix(r.URL.Path, "/chat/completions"):
					gotSessionToken = r.Header.Get("Copilot-Session-Token")
					var body copilotChatRequest
					_ = json.NewDecoder(r.Body).Decode(&body)
					gotChatModel = body.Model
					_ = json.NewEncoder(w).Encode(copilotChatResponse{
						ID:      "chatcmpl-1",
						Object:  "chat.completion",
						Model:   body.Model,
						Choices: []copilotChatChoice{{Index: 0, Message: copilotMessage{Role: "assistant", Content: "hi"}}},
					})
				default:
					http.Error(w, "not found", http.StatusNotFound)
				}
			}))
			defer srv.Close()

			m, err := newTestModel(srv.URL, "test-token")
			if err != nil {
				t.Fatalf("newTestModel: %v", err)
			}
			defer cleanupAutoRefresh(m)
			m.cfg.Model = "fusion"
			m.cfg.FusionTier = tt.tier

			msg, err := m.Generate(context.Background(), []*schema.Message{{Role: schema.User, Content: "Hi"}})
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if msg.Content != "hi" {
				t.Errorf("content = %q, want %q", msg.Content, "hi")
			}
			if gotTier != tt.wantTier {
				t.Errorf("auto tier = %q, want %q", gotTier, tt.wantTier)
			}
			if !gotFusion {
				t.Error("expected fusion:true in /auto body")
			}
			if gotChatModel != "gpt-6-sol" {
				t.Errorf("chat model = %q, want gpt-6-sol", gotChatModel)
			}
			if gotSessionToken != "fusion-jwt" {
				t.Errorf("Copilot-Session-Token = %q, want fusion-jwt", gotSessionToken)
			}
		})
	}
}

func TestResolveFusionAutoRefused(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"non-200", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}},
		{"empty-selected-model", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(sessionResponse{SessionToken: "jwt", ExpiresAt: time.Now().Add(time.Hour).Unix()})
		}},
		{"empty-session-token", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(sessionResponse{SelectedModel: "gpt-6-sol", ExpiresAt: time.Now().Add(time.Hour).Unix()})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			m, err := newTestModel(srv.URL, "test-token")
			if err != nil {
				t.Fatalf("newTestModel: %v", err)
			}
			defer cleanupAutoRefresh(m)
			m.cfg.Model = "fusion"

			_, err = m.Generate(context.Background(), []*schema.Message{{Role: schema.User, Content: "Hi"}})
			if err == nil {
				t.Fatal("expected a loud error when /auto refuses")
			}
			if !strings.Contains(err.Error(), "failed to resolve Fusion model") {
				t.Errorf("expected 'failed to resolve Fusion model' in error, got %v", err)
			}
		})
	}
}

func TestGenerateFusionRoutesToSelectedModel(t *testing.T) {
	var autoCalled bool
	var chatModel string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, fusionAutoPath):
			autoCalled = true
			_ = json.NewEncoder(w).Encode(sessionResponse{
				SelectedModel: "gpt-4o",
				SessionToken:  "jwt",
				ExpiresAt:     time.Now().Add(time.Hour).Unix(),
			})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			var body copilotChatRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			chatModel = body.Model
			_ = json.NewEncoder(w).Encode(copilotChatResponse{
				ID:    "chat-1",
				Model: body.Model,
				Choices: []copilotChatChoice{{
					Message: copilotMessage{Role: "assistant", Content: "ok"},
				}},
			})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, "test-token")
	if err != nil {
		t.Fatalf("newTestModel: %v", err)
	}
	defer cleanupAutoRefresh(m)
	m.cfg.Model = "fusion"

	msg, err := m.Generate(context.Background(), []*schema.Message{{Role: schema.User, Content: "Hi"}})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !autoCalled {
		t.Error("expected /auto to be called for the Fusion sentinel")
	}
	if chatModel != "gpt-4o" {
		t.Errorf("chat request model = %q, want gpt-4o", chatModel)
	}
	if msg.Content != "ok" {
		t.Errorf("content = %q, want %q", msg.Content, "ok")
	}
}
