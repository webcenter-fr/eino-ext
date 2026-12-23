package copilot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// TestAPIErrorMessagesIncludeModel asserts that every per-request API error
// message (chat completions, responses, and their streaming variants) names the
// model ID, so callers can diagnose routing/availability issues even without a
// logger attached.
func TestAPIErrorMessagesIncludeModel(t *testing.T) {
	newErrServer := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"boom","code":"bad_request"}}`))
		}))
	}

	msgs := []*schema.Message{{Role: schema.User, Content: "hi"}}
	ctx := context.Background()

	tests := []struct {
		name  string
		model string
		call  func(*CopilotModel) error
	}{
		{
			name:  "chat completions non-stream",
			model: "gpt-4o", // routed to /chat/completions
			call: func(m *CopilotModel) error {
				_, err := m.Generate(ctx, msgs)
				return err
			},
		},
		{
			name:  "chat completions stream",
			model: "gpt-4o",
			call: func(m *CopilotModel) error {
				sr, err := m.Stream(ctx, msgs)
				if err == nil {
					sr.Close()
				}
				return err
			},
		},
		{
			name:  "responses non-stream",
			model: "gpt-5", // heuristic routes to /responses
			call: func(m *CopilotModel) error {
				_, err := m.Generate(ctx, msgs)
				return err
			},
		},
		{
			name:  "responses stream",
			model: "gpt-5",
			call: func(m *CopilotModel) error {
				sr, err := m.Stream(ctx, msgs)
				if err == nil {
					sr.Close()
				}
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newErrServer()
			defer srv.Close()

			m, err := newTestModel(srv.URL, "test-token")
			if err != nil {
				t.Fatalf("newTestModel: %v", err)
			}
			m.cfg.Model = tt.model

			err = tt.call(m)
			if err == nil {
				t.Fatal("expected an error from the 400 response")
			}
			if want := `model "` + tt.model + `"`; !strings.Contains(err.Error(), want) {
				t.Errorf("error must include %s, got: %v", want, err)
			}
		})
	}
}
