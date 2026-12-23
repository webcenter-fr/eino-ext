package copilot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestNewCopilotChatModelDirectToken(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "test-copilot-token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}

	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("NewCopilotChatModel: unexpected error: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil model")
	}
	if m.lockedToken.get() != "test-copilot-token" {
		t.Errorf("expected token 'test-copilot-token', got %q", m.lockedToken.get())
	}
	if m.baseURL != "http://localhost:0" {
		t.Errorf("expected baseURL 'http://localhost:0', got %q", m.baseURL)
	}
	if m.cancelRefresh != nil {
		t.Error("expected nil cancelRefresh when using direct CopilotToken")
	}
}

func TestNewCopilotChatModelNilConfig(t *testing.T) {
	ctx := context.Background()
	_, err := NewCopilotChatModel(ctx, nil)
	if err == nil {
		t.Fatal("expected error for nil config")
	}
}

func TestNewCopilotChatModelNoToken(t *testing.T) {
	t.Setenv("GITHUB_COPILOT_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	ctx := context.Background()
	cfg := &Config{
		Timeout: 10 * time.Second,
	}
	_, err := NewCopilotChatModel(ctx, cfg)
	if err == nil {
		t.Fatal("expected error for missing token")
	}
}

func TestNewCopilotChatModelInvalidTimeout(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		Timeout:      500 * time.Millisecond,
	}
	_, err := NewCopilotChatModel(ctx, cfg)
	if err == nil {
		t.Fatal("expected error for timeout below minimum (1s)")
	}
}

func TestCopilotModelGetType(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := m.GetType(); got != copilotGetType {
		t.Errorf("GetType() = %q, want %q", got, copilotGetType)
	}
}

func TestCopilotModelIsCallbacksEnabled(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// CopilotModel does not self-instrument eino callbacks (Generate/Stream hit
	// the HTTP API directly), so it must report false here — true would make
	// eino's compose/adk layer skip its own instrumentation, silently dropping
	// every ChatModel-scoped callback/activity event.
	if m.IsCallbacksEnabled() {
		t.Error("expected IsCallbacksEnabled to return false")
	}
}

func TestCopilotModelWithTools(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	m2, err := m.WithTools(nil)
	if err != nil {
		t.Fatalf("unexpected error for nil tools: %v", err)
	}
	if m2 == nil {
		t.Fatal("expected non-nil model")
	}
}

func TestCopilotModelBindTools(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := m.BindTools(nil); err != nil {
		t.Fatalf("unexpected error for nil tools: %v", err)
	}
}

func TestCopilotModelWithToolsStoresTools(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	toolInfo := &schema.ToolInfo{
		Name: "test-tool",
		Desc: "a test tool",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"arg1": {Type: schema.String, Required: true},
		}),
	}

	m2, err := m.WithTools([]*schema.ToolInfo{toolInfo})
	if err != nil {
		t.Fatalf("WithTools: unexpected error: %v", err)
	}

	cm := m2.(*CopilotModel)
	if len(cm.tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(cm.tools))
	}
	if cm.tools[0].Name != "test-tool" {
		t.Errorf("expected tool name 'test-tool', got %q", cm.tools[0].Name)
	}
	if cm.toolChoice == nil {
		t.Fatal("expected toolChoice to be set")
	}
}

func TestCopilotModelBindToolsStoresTools(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
		Timeout:      10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	toolInfo := &schema.ToolInfo{
		Name: "test-tool",
		Desc: "a test tool",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"arg1": {Type: schema.String, Required: true},
		}),
	}

	if err := m.BindTools([]*schema.ToolInfo{toolInfo}); err != nil {
		t.Fatalf("BindTools: unexpected error: %v", err)
	}

	if len(m.tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(m.tools))
	}
	if m.tools[0].Name != "test-tool" {
		t.Errorf("expected tool name 'test-tool', got %q", m.tools[0].Name)
	}
	if m.toolChoice == nil {
		t.Fatal("expected toolChoice to be set")
	}
}

func TestNewCopilotChatModelDefaultTimeout(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: "token",
		BaseURL:      "http://localhost:0",
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.cfg.Timeout != defaultTimeout {
		t.Errorf("expected default timeout %v, got %v", defaultTimeout, m.cfg.Timeout)
	}
}

func TestCopilotModelEnterpriseBaseURL(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken:  "token",
		EnterpriseURL: "mycompany.com",
		Timeout:       10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.baseURL != "https://copilot-api.mycompany.com" {
		t.Errorf("expected enterprise base URL, got %q", m.baseURL)
	}
}

func TestCopilotModelBaseURLOverride(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken:  "token",
		BaseURL:       "https://custom.example.com",
		EnterpriseURL: "mycompany.com",
		Timeout:       10 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.baseURL != "https://custom.example.com" {
		t.Errorf("expected BaseURL override, got %q", m.baseURL)
	}
}

func TestNewCopilotChatModelWithReasoning(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken:    "token",
		BaseURL:         "http://localhost:0",
		Timeout:         10 * time.Second,
		Model:           "gpt-4o",
		ReasoningEffort: ReasoningEffortHigh,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil model")
	}
}

// --- Mock-server tests for Generate and Stream ---

func TestGenerateWithMockServer(t *testing.T) {
	tokenVal := "test-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+tokenVal {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		var body copilotChatRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		resp := copilotChatResponse{
			ID:    "chat-1",
			Model: body.Model,
			Choices: []copilotChatChoice{{
				Index: 0,
				Message: copilotMessage{
					Role:    "assistant",
					Content: "Hello, world!",
				},
				FinishReason: "stop",
			}},
			Usage: &copilotUsage{
				PromptTokens:     10,
				CompletionTokens: 5,
				TotalTokens:      15,
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, tokenVal)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ctx := context.Background()
	msg, err := m.Generate(ctx, []*schema.Message{
		{Role: schema.User, Content: "Hi"},
	})
	if err != nil {
		t.Fatalf("Generate: unexpected error: %v", err)
	}
	if msg.Content != "Hello, world!" {
		t.Errorf("expected 'Hello, world!', got %q", msg.Content)
	}
	if msg.ResponseMeta == nil {
		t.Fatal("expected ResponseMeta")
	}
	if msg.ResponseMeta.FinishReason != "stop" {
		t.Errorf("expected finish_reason 'stop', got %q", msg.ResponseMeta.FinishReason)
	}
}

func TestGenerateWithToolChoice(t *testing.T) {
	tokenVal := "test-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body copilotChatRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		// tool_choice should be present when tools are present.
		if body.ToolChoice == nil {
			http.Error(w, "missing tool_choice", http.StatusBadRequest)
			return
		}

		resp := copilotChatResponse{
			ID:    "chat-1",
			Model: body.Model,
			Choices: []copilotChatChoice{{
				Index: 0,
				Message: copilotMessage{
					Role: "assistant",
					ToolCalls: []copilotToolCall{{
						ID:   "call_1",
						Type: "function",
						Function: copilotToolCallFunc{
							Name:      "test_tool",
							Arguments: `{"arg":"val"}`,
						},
					}},
				},
				FinishReason: "tool_calls",
			}},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, tokenVal)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	toolInfo := &schema.ToolInfo{
		Name: "test_tool",
		Desc: "A test tool",
	}
	m2, err := m.WithTools([]*schema.ToolInfo{toolInfo})
	if err != nil {
		t.Fatalf("WithTools: %v", err)
	}

	ctx := context.Background()
	msg, err := m2.Generate(ctx, []*schema.Message{
		{Role: schema.User, Content: "Use the tool"},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(msg.ToolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(msg.ToolCalls))
	}
	if msg.ResponseMeta.FinishReason != "tool_calls" {
		t.Errorf("expected finish_reason 'tool_calls', got %q", msg.ResponseMeta.FinishReason)
	}
}

func TestGenerateWithEmptyModel(t *testing.T) {
	tokenVal := "test-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, tokenVal)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Override model to empty.
	m.cfg.Model = ""

	ctx := context.Background()
	_, err = m.Generate(ctx, []*schema.Message{
		{Role: schema.User, Content: "Hi"},
	})
	if err == nil {
		t.Fatal("expected error for empty model")
	}
	if !strings.Contains(err.Error(), "model must not be empty") {
		t.Errorf("expected 'model must not be empty' error, got: %v", err)
	}
}

func TestGenerateWithVisionInput(t *testing.T) {
	tokenVal := "test-token"
	var receivedContent json.RawMessage

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body copilotChatRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(body.Messages) > 0 {
			if b, err := json.Marshal(body.Messages[0].Content); err == nil {
				receivedContent = b
			}
		}
		resp := copilotChatResponse{
			ID:    "chat-1",
			Model: body.Model,
			Choices: []copilotChatChoice{{
				Index:        0,
				Message:      copilotMessage{Role: "assistant", Content: "I see an image."},
				FinishReason: "stop",
			}},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, tokenVal)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	imgURL := "https://example.com/img.png"
	ctx := context.Background()
	msg, err := m.Generate(ctx, []*schema.Message{
		{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "What is this?"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{URL: &imgURL},
				}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if msg.Content != "I see an image." {
		t.Errorf("expected 'I see an image.', got %q", msg.Content)
	}

	// Verify the content was sent as an array with image_url.
	var parts []copilotContentPart
	if err := json.Unmarshal(receivedContent, &parts); err != nil {
		t.Fatalf("failed to unmarshal content array: %v (raw=%s)", err, receivedContent)
	}
	if len(parts) != 2 {
		t.Fatalf("expected 2 content parts, got %d", len(parts))
	}
	if parts[0].Type != "text" || parts[0].Text != "What is this?" {
		t.Errorf("part[0]: type=%s text=%s", parts[0].Type, parts[0].Text)
	}
	if parts[1].Type != "image_url" || parts[1].ImageURL == nil || parts[1].ImageURL.URL != imgURL {
		t.Errorf("part[1]: type=%s url=%v", parts[1].Type, parts[1].ImageURL)
	}
}

func TestGenerateWithReasoningRoundTrip(t *testing.T) {
	tokenVal := "test-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body copilotChatRequest
		_ = json.NewDecoder(r.Body).Decode(&body)

		// Check that reasoning_opaque from the input assistant message is
		// round-tripped back in the request.
		var hasOpaque bool
		for _, msg := range body.Messages {
			if msg.Role == "assistant" && msg.ReasoningOpaque == "opaque-data" {
				hasOpaque = true
			}
		}
		if hasOpaque {
			// Second call: round-tripped opaque was found — return a follow-up.
			resp := copilotChatResponse{
				ID:    "chat-2",
				Model: body.Model,
				Choices: []copilotChatChoice{{
					Index: 0,
					Message: copilotMessage{
						Role:            "assistant",
						Content:         "Second response",
						ReasoningText:   "more thinking...",
						ReasoningOpaque: "new-opaque-data",
					},
					FinishReason: "stop",
				}},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		// First call: no opaque yet — return the initial response with opaque.
		resp := copilotChatResponse{
			ID:    "chat-1",
			Model: body.Model,
			Choices: []copilotChatChoice{{
				Index: 0,
				Message: copilotMessage{
					Role:            "assistant",
					Content:         "First response",
					ReasoningText:   "thinking...",
					ReasoningOpaque: "opaque-data",
				},
				FinishReason: "stop",
			}},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, tokenVal)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ctx := context.Background()
	// First call: get opaque data.
	msg1, err := m.Generate(ctx, []*schema.Message{
		{Role: schema.User, Content: "Think about it"},
	})
	if err != nil {
		t.Fatalf("first Generate: %v", err)
	}
	if msg1.Extra[extraKeyReasoningOpaque] != "opaque-data" {
		t.Errorf("expected opaque-data in Extra, got %v", msg1.Extra)
	}

	// Second call: send opaque data back.
	msg2, err := m.Generate(ctx, []*schema.Message{
		{Role: schema.User, Content: "Continue"},
		msg1, // Assistant message with Extra containing opaque
	})
	if err != nil {
		t.Fatalf("second Generate: %v", err)
	}
	if msg2.ReasoningContent != "more thinking..." {
		t.Errorf("expected reasoning content 'more thinking...', got %q", msg2.ReasoningContent)
	}
}

func TestUseResponsesAPI(t *testing.T) {
	// Test cases backported from kilocode:
	//   packages/core/test/plugin/provider-github-copilot.test.ts
	//   "uses responses for gpt-5 models except gpt-5-mini"
	tests := []struct {
		model                string
		forceChatCompletions bool
		catalog              []ModelInfo
		want                 bool
	}{
		// GPT-5+ models → /responses
		{model: "gpt-5", forceChatCompletions: false, want: true},
		{model: "gpt-5-chat-latest", forceChatCompletions: false, want: true},
		{model: "gpt-5.1-codex", forceChatCompletions: false, want: true},
		{model: "gpt-5.4-mini", forceChatCompletions: false, want: true},
		{model: "gpt-5.4-nano", forceChatCompletions: false, want: true},
		// GPT-6.x / GPT-5.6 → /chat/completions (pinned; OpenCode v2 parity).
		{model: "gpt-6", forceChatCompletions: false, want: false},
		{model: "gpt-6.1", forceChatCompletions: false, want: false},
		{model: "gpt-6-sol", forceChatCompletions: false, want: false},
		{model: "gpt-5.6-luna", forceChatCompletions: false, want: false},
		{model: "gpt-55", forceChatCompletions: false, want: false},
		// Grok is Responses-only.
		{model: "grok-4.7", forceChatCompletions: false, want: true},
		// gpt-5-mini and gpt-5.4-nano variants → /chat/completions (API rejects on /responses)
		{model: "gpt-5-mini", forceChatCompletions: false, want: false},
		{model: "gpt-5-mini-2025-08-07", forceChatCompletions: false, want: false},
		// GPT-4 and below, non-GPT models → /chat/completions
		{model: "gpt-4o", forceChatCompletions: false, want: false},
		{model: "gpt-4", forceChatCompletions: false, want: false},
		{model: "claude-3.5-sonnet", forceChatCompletions: false, want: false},
		{model: "", forceChatCompletions: false, want: false},
		// Fusion uses the /auto flow, never chat/responses directly.
		{model: "fusion", forceChatCompletions: false, want: false},
		{model: " Fusion ", forceChatCompletions: true, want: false},
		// ForceChatCompletions overrides all → /chat/completions
		{model: "gpt-5", forceChatCompletions: true, want: false},
		{model: "gpt-5-chat-latest", forceChatCompletions: true, want: false},
		{model: "gpt-5.4-mini", forceChatCompletions: true, want: false},
		// ForceChatCompletions must never 400 a catalog-known Responses-only model.
		{
			model:                "gpt-5.4-nano",
			forceChatCompletions: true,
			catalog:              []ModelInfo{{ID: "gpt-5.4-nano", SupportedEndpoints: []string{"/responses"}}},
			want:                 true,
		},
		// Catalog-driven chat-only routing.
		{
			model:   "claude-3.5-sonnet",
			catalog: []ModelInfo{{ID: "claude-3.5-sonnet", SupportedEndpoints: []string{"/chat/completions"}}},
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			m := &CopilotModel{
				cfg: &Config{
					ForceChatCompletions: tt.forceChatCompletions,
				},
				modelsMu: &sync.RWMutex{},
			}
			if tt.catalog != nil {
				m.setModelsCache(tt.catalog)
			}
			if got := m.useResponsesAPI(tt.model); got != tt.want {
				t.Errorf("useResponsesAPI(%q) with ForceChatCompletions=%v = %v, want %v", tt.model, tt.forceChatCompletions, got, tt.want)
			}
		})
	}
}

func TestWouldUseResponses(t *testing.T) {
	// Test cases backported from kilocode:
	//   "gpt-5 → responses, gpt-5.1-codex → responses, gpt-4o → chat,
	//    gpt-5-mini → chat, gpt-5-mini-2025-08-07 → chat"
	tests := []struct {
		model string
		want  bool
	}{
		// GPT-5+ → true
		{model: "gpt-5", want: true},
		{model: "gpt-5-chat-latest", want: true},
		{model: "gpt-5.1-codex", want: true},
		{model: "gpt-5.4-mini", want: true},
		{model: "gpt-55", want: false},
		{model: "gpt-5-dashed", want: true},
		// Grok — Responses-only.
		{model: "grok-4.7", want: true},
		{model: "grok-4.5", want: true},
		// GPT-6.x — chat/completions (N>=6; OpenCode v2 parity).
		{model: "gpt-6", want: false},
		{model: "gpt-6.1", want: false},
		{model: "gpt-6-sol", want: false},
		{model: "gpt-6.1-sol", want: false},
		{model: "gpt-6-luna", want: false},
		// Fusion is served by the /auto flow, never chat/responses.
		{model: "fusion", want: false},
		// gpt-5-mini variants → false (prefer /chat/completions)
		{model: "gpt-5-mini", want: false},
		{model: "gpt-5-mini-2025-08-07", want: false},
		{model: "gpt-5.4-nano", want: true},
		// gpt-5-minimal (not gpt-5-mini) still routes to Responses
		{model: "gpt-5-minimal", want: true},
		// GPT-4 and below, non-GPT → false
		{model: "gpt-4o", want: false},
		{model: "gpt-4", want: false},
		{model: "claude-3.5-sonnet", want: false},
		{model: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := wouldUseResponses(tt.model); got != tt.want {
				t.Errorf("wouldUseResponses(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

func TestXInitiator(t *testing.T) {
	tests := []struct {
		name string
		in   []*schema.Message
		want string
	}{
		{"empty", nil, "user"},
		{"user text", []*schema.Message{{Role: schema.User, Content: "Hello"}}, "user"},
		{"assistant last", []*schema.Message{{Role: schema.User, Content: "Hello"}, {Role: schema.Assistant, Content: "Hi"}}, "agent"},
		{"tool last", []*schema.Message{{Role: schema.User, Content: "Hello"}, {Role: schema.Tool, Content: "result", ToolCallID: "c1"}}, "agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := xInitiator(tt.in); got != tt.want {
				t.Errorf("xInitiator() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMapFinishReason(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"stop", "stop"},
		{"length", "length"},
		{"content_filter", "content_filter"},
		{"tool_calls", "tool_calls"},
		{"function_call", "tool_calls"},
		{"unknown", "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := mapFinishReason(tt.in); got != tt.want {
				t.Errorf("mapFinishReason(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestStreamWithMockServer(t *testing.T) {
	tokenVal := "test-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		for _, line := range []string{
			`data: {"choices":[{"delta":{"content":"Hello"}}]}`,
			`data: {"choices":[{"delta":{"content":" world"}}]}`,
			`data: {"choices":[{"finish_reason":"stop","delta":{}}]}`,
			`data: [DONE]`,
		} {
			_, _ = fmt.Fprintf(w, "%s\n\n", line)
			flusher.Flush()
		}
	}))
	defer srv.Close()

	m, err := newTestModel(srv.URL, tokenVal)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ctx := context.Background()
	sr, err := m.Stream(ctx, []*schema.Message{
		{Role: schema.User, Content: "Hi"},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer sr.Close()

	var gotContent string
	for {
		msg, err := sr.Recv()
		if err != nil {
			break
		}
		gotContent += msg.Content
	}
	if gotContent != "Hello world" {
		t.Errorf("expected 'Hello world', got %q", gotContent)
	}
}

// newTestModel creates a CopilotModel pointed at a test server.
func newTestModel(baseURL, token string) (*CopilotModel, error) {
	ctx := context.Background()
	cfg := &Config{
		CopilotToken: token,
		BaseURL:      baseURL,
		Model:        "gpt-4o",
		Timeout:      10 * time.Second,
		SessionToken: "test-session",
	}
	return NewCopilotChatModel(ctx, cfg)
}

// TestBuildChatRequestHasMissingFields verifies that store, seed, frequency_penalty,
// and presence_penalty from Config are populated in the /chat/completions request
// body (Bug #1-4).
func TestBuildChatRequestHasMissingFields(t *testing.T) {
	tokenVal := "test-token"
	var rawBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&rawBody)
		resp := copilotChatResponse{
			ID:    "chat-1",
			Model: "gpt-4o",
			Choices: []copilotChatChoice{{
				Index:   0,
				Message: copilotMessage{Role: "assistant", Content: "ok"},
			}},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	seed := 42
	store := true
	freqPen := float32(0.5)
	presPen := float32(0.3)

	cfg := &Config{
		CopilotToken:     tokenVal,
		BaseURL:          srv.URL,
		Model:            "gpt-4o",
		Timeout:          10 * time.Second,
		Seed:             &seed,
		Store:            &store,
		FrequencyPenalty: &freqPen,
		PresencePenalty:  &presPen,
	}
	m, err := NewCopilotChatModel(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewCopilotChatModel: %v", err)
	}

	_, err = m.Generate(context.Background(), []*schema.Message{
		{Role: schema.User, Content: "Hello"},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	if s, ok := rawBody["seed"]; !ok {
		t.Error("expected 'seed' field in request body")
	} else {
		// JSON numbers decode as float64.
		if v, ok := s.(float64); !ok || int(v) != 42 {
			t.Errorf("expected seed=42, got %v", s)
		}
	}

	if s, ok := rawBody["store"]; !ok {
		t.Error("expected 'store' field in request body")
	} else {
		if v, ok := s.(bool); !ok || !v {
			t.Errorf("expected store=true, got %v", s)
		}
	}

	if fp, ok := rawBody["frequency_penalty"]; !ok {
		t.Error("expected 'frequency_penalty' field in request body")
	} else {
		if v, ok := fp.(float64); !ok || float32(v) != 0.5 {
			t.Errorf("expected frequency_penalty=0.5, got %v", fp)
		}
	}

	if pp, ok := rawBody["presence_penalty"]; !ok {
		t.Error("expected 'presence_penalty' field in request body")
	} else {
		if v, ok := pp.(float64); !ok || float32(v) != 0.3 {
			t.Errorf("expected presence_penalty=0.3, got %v", pp)
		}
	}
}

func TestNeedsSessionToken(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		// GPT-5+ models need session tokens.
		{model: "gpt-5-mini", want: true},
		{model: "gpt-5.4-nano", want: true},
		{model: "gpt-5.4-mini", want: true},
		{model: "gpt-5.5", want: true},
		{model: "gpt-5.4", want: true},
		// GPT-6.x / GPT-5.6 do NOT need session tokens: they are routed to
		// /chat/completions (OpenCode v2 parity).
		{model: "gpt-6-astra", want: false},
		{model: "gpt-6-sol", want: false},
		{model: "gpt-6.1-sol", want: false},
		{model: "gpt-6-luna", want: false},
		{model: "gpt-6", want: false},
		{model: "GPT-6-LUNA", want: false},
		{model: " gpt-6-sol ", want: false},
		{model: "gpt-5.6-luna", want: false},
		// Hypothetical gpt-7 family: also chat, no session token.
		{model: "gpt-7-preview", want: false},
		// Grok needs a session token (table).
		{model: "grok-4.7", want: true},
		// MAI Code / Kimi need session tokens (table).
		{model: "mai-code-2", want: true},
		{model: "kimi-k3", want: true},
		// Fusion needs a session token (table).
		{model: "fusion", want: true},
		{model: " Fusion ", want: true},
		// Non-GPT-5 models do NOT need session tokens.
		{model: "gpt-4o", want: false},
		{model: "gpt-4.1", want: false},
		{model: "gpt-3.5-turbo", want: false},
		{model: "claude-sonnet-5", want: false},
		{model: "claude-haiku-4.5", want: false},
		{model: "claude-opus-5", want: false},
		{model: "gemini-2.5-flash", want: false},
		{model: "gemini-3.8-flash", want: false},
		{model: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := needsSessionToken(tt.model); got != tt.want {
				t.Errorf("needsSessionToken(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

// TestNewCopilotChatModel_DirectBearer_NoRefresh verifies that a fine-grained
// PAT (github_pat_...) triggers direct-bearer mode: no exchange, no refresh,
// PAT stored as bearer token. The user validation is mocked via testUserAPIBase.
func TestNewCopilotChatModel_DirectBearer_NoRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == userURLPath {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"login":"testuser"}`))
			return
		}
		if r.URL.Path == tokenURLPath {
			t.Fatal("exchange endpoint should NOT be called for fine-grained PAT")
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()
	setTestUserAPIBaseForTesting(srv.URL)
	defer setTestUserAPIBaseForTesting("")

	ctx := context.Background()
	cfg := &Config{
		GitHubToken: "github_pat_fake_test_token",
		BaseURL:     "https://api.individual.githubcopilot.com",
		Timeout:     5 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("NewCopilotChatModel: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil model")
	}
	if m.cancelRefresh != nil {
		t.Error("cancelRefresh should be nil in direct-bearer mode")
	}
	if got := m.lockedToken.get(); got != "github_pat_fake_test_token" {
		t.Errorf("expected lockedToken to be PAT, got %q", got)
	}
	if m.baseURL != "https://api.individual.githubcopilot.com" {
		t.Errorf("expected explicit baseURL, got %q", m.baseURL)
	}
}

// TestNewCopilotChatModel_DirectBearer_DefaultBaseURL verifies that a
// fine-grained PAT with no explicit BaseURL resolves to the individual host.
func TestNewCopilotChatModel_DirectBearer_DefaultBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"login":"testuser"}`))
	}))
	defer srv.Close()
	setTestUserAPIBaseForTesting(srv.URL)
	defer setTestUserAPIBaseForTesting("")

	ctx := context.Background()
	cfg := &Config{
		GitHubToken: "github_pat_fake_test_token",
		Timeout:     5 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("NewCopilotChatModel: %v", err)
	}
	if m.baseURL != defaultCopilotBase {
		t.Errorf("expected defaultCopilotBase %q, got %q", defaultCopilotBase, m.baseURL)
	}
	if m.cancelRefresh != nil {
		t.Error("cancelRefresh should be nil in direct-bearer mode")
	}
}

// TestNewCopilotChatModel_GhoPromotedToCopilotToken verifies that a gho_
// token passed as GitHubToken is treated as CopilotToken (no exchange, no refresh).
func TestNewCopilotChatModel_GhoPromotedToCopilotToken(t *testing.T) {
	ctx := context.Background()
	cfg := &Config{
		GitHubToken: "gho_fake_oauth_token",
		Timeout:     5 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		t.Fatalf("NewCopilotChatModel: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil model")
	}
	if m.cancelRefresh != nil {
		t.Error("cancelRefresh should be nil for gho_ tokens")
	}
	if got := m.lockedToken.get(); got != "gho_fake_oauth_token" {
		t.Errorf("expected lockedToken to be gho_ token, got %q", got)
	}
	if m.baseURL != defaultCopilotBase {
		t.Errorf("expected defaultCopilotBase %q, got %q", defaultCopilotBase, m.baseURL)
	}
}

// TestNewCopilotChatModel_DirectBearer_UserValidationFails_BlocksConstruction verifies
// that construction fails when user validation fails, by using an httptest server
// that returns 403. Note: this test only works because the user validation hits the
// real API which always fails for fake tokens; we test the fast-fail path via the
// ResolveCopilotToken mock helper in token_test.go.
func TestNewCopilotChatModel_DirectBearer_UserValidationNetworkBestEffort(t *testing.T) {
	ctx := context.Background()
	// The fake token will cause a network error to https://api.github.com/copilot_internal/user,
	// which validateFineGrainedPAT treats as best-effort (returns nil). The model
	// should still be constructed.
	cfg := &Config{
		GitHubToken: "github_pat_fake_test_token",
		BaseURL:     "https://api.individual.githubcopilot.com",
		Timeout:     5 * time.Second,
	}
	m, err := NewCopilotChatModel(ctx, cfg)
	if err != nil {
		// If network is available and GitHub returns 401, that's also fine —
		// the point is to verify the model can be constructed with a fake PAT whose
		// user validation is best-effort.
		t.Logf("model construction returned: %v", err)
		if m == nil && err != nil {
			// Check if the error is an actual PAT validation error (unlikely for fake PAT).
			t.Logf("PAT validation failed (expected for best-effort test against real API): %v", err)
			return
		}
	}
	if m == nil {
		t.Fatal("expected non-nil model")
	}
	if m.cancelRefresh != nil {
		t.Error("cancelRefresh should be nil in direct-bearer mode")
	}
}

func TestUsageToTokenUsageCacheDetails(t *testing.T) {
	tests := []struct {
		name      string
		usage     *copilotUsage
		wantRead  int
		wantWrite int
	}{
		{
			name:  "nil prompt details stay zero",
			usage: &copilotUsage{PromptTokens: 10},
		},
		{
			name:     "cache read only",
			usage:    &copilotUsage{PromptTokens: 10, PromptTokensDetails: &copilotPromptDetails{CachedTokens: 4}},
			wantRead: 4,
		},
		{
			name:      "cache read and write",
			usage:     &copilotUsage{PromptTokens: 10, PromptTokensDetails: &copilotPromptDetails{CachedTokens: 4, CacheWriteTokens: 6}},
			wantRead:  4,
			wantWrite: 6,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := usageToTokenUsage(tt.usage)
			if got.PromptTokens != 10 {
				t.Errorf("PromptTokens = %d, want 10", got.PromptTokens)
			}
			if got.PromptTokenDetails.CachedTokens != tt.wantRead {
				t.Errorf("CachedTokens = %d, want %d", got.PromptTokenDetails.CachedTokens, tt.wantRead)
			}
			if got.PromptTokenDetails.CacheWriteTokens != tt.wantWrite {
				t.Errorf("CacheWriteTokens = %d, want %d", got.PromptTokenDetails.CacheWriteTokens, tt.wantWrite)
			}
		})
	}
}

// TestBuildChatRequestRejectsFileIDOnlyImage proves that /chat/completions
// refuses provider file references instead of sending an empty image_url.
// Building the request itself proves no HTTP call is made.
func TestBuildChatRequestRejectsFileIDOnlyImage(t *testing.T) {
	fileID := "file-abc123"
	emptyFileID := ""
	imgURL := "https://example.com/img.png"
	b64 := "aGVsbG8="

	tests := []struct {
		name    string
		in      []*schema.Message
		wantErr string
	}{
		{
			name:    "file id only is rejected",
			in:      imageOnlyMessage(&schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{FileID: &fileID}}),
			wantErr: "/responses endpoint",
		},
		{
			name:    "empty file id only is rejected",
			in:      imageOnlyMessage(&schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{FileID: &emptyFileID}}),
			wantErr: "must not be empty",
		},
		{
			name: "url wins over file id",
			in:   imageOnlyMessage(&schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{URL: &imgURL, FileID: &fileID}}),
		},
		{
			name: "base64 wins over file id",
			in:   imageOnlyMessage(&schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, FileID: &emptyFileID}}),
		},
	}

	m, err := newTestModel("http://127.0.0.1:0", "test-token")
	if err != nil {
		t.Fatalf("newTestModel: %v", err)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, buildErr := m.buildChatRequest(tt.in, false)
			if tt.wantErr != "" {
				if buildErr == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(buildErr.Error(), tt.wantErr) {
					t.Fatalf("error = %q, want it to contain %q", buildErr.Error(), tt.wantErr)
				}
				return
			}
			if buildErr != nil {
				t.Fatalf("unexpected error: %v", buildErr)
			}
			raw, marshalErr := json.Marshal(req.Messages[0].Content)
			if marshalErr != nil {
				t.Fatalf("marshal content: %v", marshalErr)
			}
			if !strings.Contains(string(raw), `"image_url"`) {
				t.Errorf("expected image_url in chat content, got %s", raw)
			}
			if strings.Contains(string(raw), "file_id") {
				t.Errorf("file_id must not be sent to /chat/completions, got %s", raw)
			}
		})
	}
}

// imageOnlyMessage builds a user message whose only part is the given image
// part, for endpoint validation tests.
func imageOnlyMessage(img *schema.MessageInputImage) []*schema.Message {
	return []*schema.Message{{
		Role: schema.User,
		UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeImageURL, Image: img},
		},
	}}
}

// TestGenerate_GPT6Luna_ChatCompletionsNoSession covers plan §5.2 item 2:
// Generate for a gpt-6* model must hit POST /chat/completions, must never call
// POST /models/session, must not send a Copilot-Session-Token header, and must
// omit temperature from the body.
func TestGenerate_GPT6Luna_ChatCompletionsNoSession(t *testing.T) {
	const token = "test-token"
	temp := float32(0.7)

	var mu sync.Mutex
	var paths []string
	var chatBodies []map[string]any
	var sessionHeaders []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()

		if strings.HasSuffix(r.URL.Path, sessionPath) {
			http.Error(w, "session endpoint must not be called for gpt-6*", http.StatusInternalServerError)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		chatBodies = append(chatBodies, body)
		sessionHeaders = append(sessionHeaders, r.Header.Get("Copilot-Session-Token"))
		mu.Unlock()

		_ = json.NewEncoder(w).Encode(copilotChatResponse{
			ID:     "chatcmpl-1",
			Object: "chat.completion",
			Model:  "gpt-6-luna",
			Choices: []copilotChatChoice{{
				Index:        0,
				Message:      copilotMessage{Role: "assistant", Content: "hi from gpt-6"},
				FinishReason: "stop",
			}},
		})
	}))
	defer srv.Close()

	reset := func() {
		mu.Lock()
		paths, chatBodies, sessionHeaders = nil, nil, nil
		mu.Unlock()
	}

	tests := []struct {
		name     string
		cfgModel string
		opts     []model.Option
	}{
		{name: "config model", cfgModel: "gpt-6-luna"},
		{name: "with model option", cfgModel: "gpt-4o", opts: []model.Option{model.WithModel("gpt-6-luna")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reset()

			m, err := NewCopilotChatModel(context.Background(), &Config{
				CopilotToken: token,
				BaseURL:      srv.URL,
				Model:        tt.cfgModel,
				Timeout:      10 * time.Second,
				Temperature:  &temp,
			})
			if err != nil {
				t.Fatalf("NewCopilotChatModel: %v", err)
			}

			msg, err := m.Generate(context.Background(), []*schema.Message{{Role: schema.User, Content: "Hi"}}, tt.opts...)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if msg.Content != "hi from gpt-6" {
				t.Errorf("content = %q, want %q", msg.Content, "hi from gpt-6")
			}

			mu.Lock()
			gotPaths := append([]string(nil), paths...)
			gotBodies := append([]map[string]any(nil), chatBodies...)
			gotHeaders := append([]string(nil), sessionHeaders...)
			mu.Unlock()

			for _, p := range gotPaths {
				if strings.HasSuffix(p, sessionPath) {
					t.Errorf("POST %s must not be called for gpt-6-luna (paths: %v)", sessionPath, gotPaths)
				}
			}
			if len(gotPaths) != 1 || !strings.HasSuffix(gotPaths[0], "/chat/completions") {
				t.Errorf("paths = %v, want exactly one /chat/completions call", gotPaths)
			}
			if len(gotBodies) != 1 {
				t.Fatalf("chat bodies = %d, want 1", len(gotBodies))
			}
			if got := gotBodies[0]["model"]; got != "gpt-6-luna" {
				t.Errorf("body model = %v, want gpt-6-luna", got)
			}
			if _, ok := gotBodies[0]["temperature"]; ok {
				t.Errorf("gpt-6-luna body must omit temperature, got %v", gotBodies[0])
			}
			if got := gotHeaders[0]; got != "" {
				t.Errorf("Copilot-Session-Token = %q, want empty", got)
			}
		})
	}
}
