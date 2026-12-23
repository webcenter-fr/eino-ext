package github

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/document"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testToken = "ghp_test_token_value"
const testGHESToken = "ghes_token_value"

// recordingTransport records every request it is asked to send and returns a
// minimal HTML body so the URL loader's parser succeeds.
type recordingTransport struct {
	mu       sync.Mutex
	requests []*http.Request
	auth     []string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.auth = append(r.auth, req.Header.Get("Authorization"))
	r.mu.Unlock()

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader("<html><body>ok</body></html>")),
		Request:    req,
	}, nil
}

func (r *recordingTransport) received() (int, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests), append([]string(nil), r.auth...)
}

func newRecordingLoader(t *testing.T, cfg *LoaderConfig) (document.Loader, *recordingTransport) {
	t.Helper()

	transport := &recordingTransport{}
	if cfg == nil {
		cfg = &LoaderConfig{}
	}
	cfg.Client = &http.Client{Transport: transport}

	loader, err := NewGithubLoaderWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	return loader, transport
}

func TestNewGithubLoaderRejectsDisallowedHost(t *testing.T) {
	t.Parallel()

	l, transport := newRecordingLoader(t, &LoaderConfig{Token: testToken})

	_, err := l.Load(context.Background(), document.Source{URI: "https://attacker.example/x"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "allowlist")

	count, _ := transport.received()
	assert.Zero(t, count, "no request may leave the process")
}

func TestNewGithubLoaderRejectsUserInfo(t *testing.T) {
	t.Parallel()

	allowed := map[string]bool{"api.github.com": true}
	err := validateSourceURL(mustParse(t, "https://user:pass@api.github.com/repos/o/r"), allowed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "userinfo")
}

func TestNewGithubLoaderRejectsPlainHTTP(t *testing.T) {
	t.Parallel()

	allowed := map[string]bool{"api.github.com": true}
	err := validateSourceURL(mustParse(t, "http://api.github.com/repos/o/r"), allowed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https")
}

func TestNewGithubLoaderRejectsNonStandardPort(t *testing.T) {
	t.Parallel()

	allowed := map[string]bool{"api.github.com": true}
	err := validateSourceURL(mustParse(t, "https://api.github.com:8443/repos/o/r"), allowed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port")

	require.NoError(t, validateSourceURL(mustParse(t, "https://api.github.com:443/repos/o/r"), allowed))
}

func TestRequestBuilderSendsTokenToAllowedHostsOnly(t *testing.T) {
	t.Parallel()

	cfg := LoaderConfig{Token: testToken}
	allowed := map[string]bool{"api.github.com": true, "raw.githubusercontent.com": true}
	builder := newRequestBuilder(cfg, "", allowed)

	for _, uri := range []string{
		"https://api.github.com/repos/owner/repo",
		"https://raw.githubusercontent.com/owner/repo/main/README.md",
	} {
		req, err := builder(context.Background(), document.Source{URI: uri})
		require.NoError(t, err)
		assert.Equal(t, "Bearer "+testToken, req.Header.Get("Authorization"), uri)
	}

	_, err := builder(context.Background(), document.Source{URI: "https://attacker.example/x"})
	require.Error(t, err)
}

func TestRequestBuilderUsesPerHostToken(t *testing.T) {
	t.Parallel()

	cfg := LoaderConfig{Token: testToken, GHESHost: "ghes.internal.example", GHESHostToken: testGHESToken}
	allowed := map[string]bool{
		"api.github.com":        true,
		"ghes.internal.example": true,
	}
	builder := newRequestBuilder(cfg, "ghes.internal.example", allowed)

	req, err := builder(context.Background(), document.Source{URI: "https://ghes.internal.example/api/v3/repos/o/r"})
	require.NoError(t, err)
	assert.Equal(t, "Bearer "+testGHESToken, req.Header.Get("Authorization"))

	req, err = builder(context.Background(), document.Source{URI: "https://api.github.com/repos/o/r"})
	require.NoError(t, err)
	assert.Equal(t, "Bearer "+testToken, req.Header.Get("Authorization"))
}

func TestEmptyTokenSendsNoAuthorization(t *testing.T) {
	t.Parallel()

	l, transport := newRecordingLoader(t, nil)

	_, err := l.Load(context.Background(), document.Source{
		URI: "https://raw.githubusercontent.com/owner/repo/main/README.md",
	})
	require.NoError(t, err)

	count, auth := transport.received()
	require.Equal(t, 1, count)
	assert.Empty(t, auth[0], "an empty token must never produce an Authorization header")
}

func TestHardenedClientRedirectPolicy(t *testing.T) {
	t.Parallel()

	cfg := LoaderConfig{Token: testToken, GHESHost: "ghes.internal.example", GHESHostToken: testGHESToken}
	allowed := map[string]bool{
		"api.github.com":            true,
		"raw.githubusercontent.com": true,
		"ghes.internal.example":     true,
	}
	client := newHardenedClient(cfg, "ghes.internal.example", allowed)
	require.NotNil(t, client.CheckRedirect)

	newReq := func(rawURL, authorization string) *http.Request {
		req := &http.Request{URL: mustParse(t, rawURL), Header: make(http.Header)}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		return req
	}

	t.Run("redirect to a disallowed host is refused", func(t *testing.T) {
		via := []*http.Request{newReq("https://api.github.com/repos/o/r", "Bearer "+testToken)}
		req := newReq("https://evil.example/x", "Bearer "+testToken)
		err := client.CheckRedirect(req, via)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "allowlist")
	})

	t.Run("redirect to another allowed host is rebound to its own token", func(t *testing.T) {
		via := []*http.Request{newReq("https://api.github.com/repos/o/r", "Bearer "+testToken)}
		req := newReq("https://ghes.internal.example/api/v3/repos/o/r", "Bearer "+testToken)
		require.NoError(t, client.CheckRedirect(req, via))
		assert.Equal(t, "Bearer "+testGHESToken, req.Header.Get("Authorization"))
	})

	t.Run("redirect to an allowed host without a token drops the header", func(t *testing.T) {
		via := []*http.Request{newReq("https://ghes.internal.example/x", "Bearer "+testGHESToken)}
		req := newReq("https://raw.githubusercontent.com/owner/repo/main/README.md", "Bearer "+testGHESToken)
		require.NoError(t, client.CheckRedirect(req, via))
		assert.Equal(t, "Bearer "+testToken, req.Header.Get("Authorization"))
	})

	t.Run("same-host redirect keeps working", func(t *testing.T) {
		via := []*http.Request{newReq("https://api.github.com/a", "Bearer "+testToken)}
		req := newReq("https://api.github.com/b", "Bearer "+testToken)
		require.NoError(t, client.CheckRedirect(req, via))
		assert.Equal(t, "Bearer "+testToken, req.Header.Get("Authorization"))
	})

	t.Run("redirect budget is bounded", func(t *testing.T) {
		via := make([]*http.Request, maxRedirects)
		for i := range via {
			via[i] = newReq("https://api.github.com/x", "Bearer "+testToken)
		}
		err := client.CheckRedirect(newReq("https://api.github.com/y", ""), via)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redirects")
	})
}

func TestNewGithubLoaderWithConfigValidatesConfig(t *testing.T) {
	t.Parallel()

	_, err := NewGithubLoaderWithConfig(context.Background(), &LoaderConfig{
		AllowedHosts: []string{"not a host"},
	})
	require.Error(t, err)
}

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}
