package copilot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
)

// TestErrorBodyRedaction asserts that a non-2xx response whose body echoes the
// credential (raw and "Bearer <token>" forms) yields an error and a log line
// that contain neither form, while the retained body stays bounded.
func TestErrorBodyRedaction(t *testing.T) {
	const token = "gho_SUPER_SECRET_TOKEN"

	// Echo the token back in both forms, wrapped in a long body so the
	// truncation path is exercised too.
	echo := strings.Repeat("padding ", 200) + " auth=Bearer " + token + " raw=" + token

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(echo))
	}))
	defer server.Close()

	m, err := newTestModel(server.URL, token)
	if err != nil {
		t.Fatalf("newTestModel: %v", err)
	}

	logger, hook := test.NewNullLogger()
	logger.SetLevel(logrus.DebugLevel)
	m.logger = logrus.NewEntry(logger)
	m.httpClient = server.Client()

	_, err = m.Generate(context.Background(), []*schema.Message{{Role: schema.User, Content: "hi"}})
	if err == nil {
		t.Fatal("expected an error from the 500 response")
	}

	if strings.Contains(err.Error(), token) {
		t.Errorf("returned error leaks the raw token: %v", err)
	}
	if strings.Contains(err.Error(), "Bearer "+token) {
		t.Errorf("returned error leaks the bearer form: %v", err)
	}

	for _, entry := range hook.AllEntries() {
		msg, fmtErr := entry.String()
		if fmtErr != nil {
			t.Fatalf("log entry: %v", fmtErr)
		}
		if strings.Contains(msg, token) {
			t.Fatalf("log line leaks the token: %s", msg)
		}
	}

	preview := redactErrorBody([]byte(echo), []string{token, "Bearer " + token})
	if strings.Contains(preview, token) {
		t.Fatalf("redactErrorBody leaks the token: %s", preview)
	}
	if len(preview) > 500+len("...") {
		t.Fatalf("redacted body must stay bounded, got %d bytes", len(preview))
	}
	if !strings.HasSuffix(preview, "...") {
		t.Fatalf("a truncated body must keep the truncation marker: %s", preview)
	}
}

// TestRedactErrorBodyKeepsShortBodies verifies the truncation marker is only
// added when the body is actually truncated.
func TestRedactErrorBodyKeepsShortBodies(t *testing.T) {
	got := redactErrorBody([]byte(`{"error":{"message":"bad request"}}`), nil)
	if strings.HasSuffix(got, "...") {
		t.Fatalf("a short body must not be marked as truncated: %s", got)
	}
	if !strings.Contains(got, "bad request") {
		t.Fatalf("the diagnostic content must be preserved: %s", got)
	}
}

// TestErrorSecretsCoversConfiguredTokens asserts every configured credential is
// part of the redaction set.
func TestErrorSecretsCoversConfiguredTokens(t *testing.T) {
	m := &CopilotModel{
		lockedToken: &copilotLockedToken{},
		cfg:         &Config{GitHubToken: "gh_pat_configured", CopilotToken: "copilot_configured"},
	}
	m.lockedToken.set("locked_bearer")

	secrets := strings.Join(m.errorSecrets(), "|")
	for _, want := range []string{"locked_bearer", "gh_pat_configured", "copilot_configured"} {
		if !strings.Contains(secrets, want) {
			t.Errorf("errorSecrets must include %q, got %q", want, secrets)
		}
	}
}
