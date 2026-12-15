package sparkhistory

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClientValidatesConfig(t *testing.T) {
	t.Parallel()

	tooManyHeaders := make(map[string]string, maxFixedHeaders+1)
	for i := 0; i <= maxFixedHeaders; i++ {
		tooManyHeaders[fmt.Sprintf("X-Header-%d", i)] = "value"
	}

	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "missing URL", cfg: Config{}},
		{name: "bad scheme", cfg: Config{URL: "ftp://example.com"}},
		{name: "userinfo", cfg: Config{URL: "https://user:pass@example.com"}},
		{name: "query", cfg: Config{URL: "https://example.com/shs?x=1"}},
		{name: "fragment", cfg: Config{URL: "https://example.com/shs#frag"}},
		{name: "api suffix", cfg: Config{URL: "https://example.com/api/v1"}},
		{name: "api suffix with prefix", cfg: Config{URL: "https://example.com/shs/api/v1"}},
		{name: "zero timeout", cfg: Config{URL: "https://example.com", Timeout: "0s"}},
		{name: "too large timeout", cfg: Config{URL: "https://example.com", Timeout: "6m"}},
		{name: "invalid timeout", cfg: Config{URL: "https://example.com", Timeout: "soon"}},
		{name: "response cap below minimum", cfg: Config{URL: "https://example.com", MaxResponseBytes: 1024}},
		{name: "response cap above maximum", cfg: Config{URL: "https://example.com", MaxResponseBytes: 1 << 27}},
		{name: "too many headers", cfg: Config{URL: "https://example.com", Headers: tooManyHeaders}},
		{name: "forbidden host header", cfg: Config{URL: "https://example.com", Headers: map[string]string{"Host": "evil"}}},
		{name: "forbidden length header", cfg: Config{URL: "https://example.com", Headers: map[string]string{"Content-Length": "10"}}},
		{name: "forbidden proxy auth", cfg: Config{URL: "https://example.com", Headers: map[string]string{"Proxy-Authorization": "Basic x"}}},
		{name: "header newline", cfg: Config{URL: "https://example.com", Headers: map[string]string{"X-Test": "a\nb"}}},
		{name: "invalid header name", cfg: Config{URL: "https://example.com", Headers: map[string]string{"Bad Header": "v"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewClient(context.Background(), tt.cfg)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "pass@example.com", "credentials must not be echoed")
		})
	}
}

func TestNewClientAppliesDefaults(t *testing.T) {
	t.Parallel()

	client, err := NewClient(context.Background(), Config{URL: "https://example.com/shs"})
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, client.timeout)
	assert.Equal(t, defaultMaxResponseBytes, client.maxResponseBytes)
	assert.False(t, client.restyClient.Debug, "Resty debug and CURL logging stay disabled")
	assert.Zero(t, client.restyClient.RetryCount)
}

func TestNormalizeBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{in: "http://example.com", want: "http://example.com/api/v1"},
		{in: "https://example.com/", want: "https://example.com/api/v1"},
		{in: "https://example.com/shs", want: "https://example.com/shs/api/v1"},
		{in: "https://example.com/shs/", want: "https://example.com/shs/api/v1"},
	}

	for _, tt := range tests {
		got, err := normalizeBaseURL(tt.in)
		require.NoError(t, err)
		assert.Equal(t, tt.want, got)
	}
}

func TestClientAuthPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		cfg        func(url string) Config
		wantAuth   string
		wantHeader string
	}{
		{
			name: "no credentials keeps Authorization header",
			cfg: func(url string) Config {
				return Config{URL: url, Headers: map[string]string{"Authorization": "Custom fixed", "X-Fixed": "fixed-value"}}
			},
			wantAuth:   "Custom fixed",
			wantHeader: "fixed-value",
		},
		{
			name: "basic auth",
			cfg: func(url string) Config {
				return Config{URL: url, Username: "user", Password: "pass"}
			},
			wantAuth: "Basic dXNlcjpwYXNz",
		},
		{
			name: "bearer overrides basic",
			cfg: func(url string) Config {
				return Config{URL: url, Username: "user", Password: "pass", BearerToken: "token"}
			},
			wantAuth: "Bearer token",
		},
		{
			name: "bearer overrides fixed header",
			cfg: func(url string) Config {
				return Config{URL: url, BearerToken: "token", Headers: map[string]string{"Authorization": "Custom fixed"}}
			},
			wantAuth: "Bearer token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			headers := make(chan http.Header, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				headers <- r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"spark":"3.5.6"}`))
			}))
			t.Cleanup(server.Close)

			client, err := NewClient(context.Background(), tt.cfg(server.URL))
			require.NoError(t, err)

			version, err := client.Version(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "3.5.6", version.Spark)

			got := <-headers
			assert.Equal(t, tt.wantAuth, got.Get("Authorization"))
			assert.Equal(t, tt.wantHeader, got.Get("X-Fixed"))
			assert.Equal(t, "application/json", got.Get("Accept"))
		})
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	var redirected atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/version", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other", http.StatusFound)
	})
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
		_, _ = w.Write([]byte(`{"spark":"redirected"}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL, BearerToken: "secret-token"})
	require.NoError(t, err)

	_, err = client.Version(context.Background())
	require.Error(t, err)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, ErrorKindRedirect, apiErr.Kind)
	assert.False(t, redirected.Load(), "redirect target must never be fetched")
	assert.NotContains(t, err.Error(), "secret-token")
}

func paddedJSONBody(size int) []byte {
	const prefix, suffix = `{"spark":"`, `"}`
	return []byte(prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix)
}

func TestClientResponseBodyLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		bodySize   int
		gzipBody   bool
		wantTooBig bool
	}{
		{name: "exact cap", bodySize: int(minResponseBytes)},
		{name: "cap plus one", bodySize: int(minResponseBytes) + 1, wantTooBig: true},
		{name: "gzip uncompressed over cap", bodySize: int(minResponseBytes) + 1024, gzipBody: true, wantTooBig: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body := paddedJSONBody(tt.bodySize)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if !tt.gzipBody {
					_, _ = w.Write(body)
					return
				}
				w.Header().Set("Content-Encoding", "gzip")
				writer := gzip.NewWriter(w)
				_, _ = writer.Write(body)
				_ = writer.Close()
			}))
			t.Cleanup(server.Close)

			client, err := NewClient(context.Background(), Config{URL: server.URL, MaxResponseBytes: minResponseBytes})
			require.NoError(t, err)

			_, err = client.Version(context.Background())
			if !tt.wantTooBig {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, IsResponseBodyTooLarge(err), "expected a response-too-large error, got %v", err)
			assert.Contains(t, err.Error(), fmt.Sprintf("%d bytes", minResponseBytes))
		})
	}
}

func TestClientErrorResponses(t *testing.T) {
	t.Parallel()

	const (
		bearer    = "BEARER-SENTINEL-123"
		headerVal = "HEADER-SENTINEL-456"
	)

	tests := []struct {
		name       string
		status     int
		body       string
		contains   []string
		notContain []string
	}{
		{
			name:     "404 includes sanitized body",
			status:   http.StatusNotFound,
			body:     "no such application",
			contains: []string{"HTTP 404", "no such application"},
		},
		{
			name:       "401 hides body",
			status:     http.StatusUnauthorized,
			body:       "token=" + bearer,
			contains:   []string{"HTTP 401", "authentication"},
			notContain: []string{bearer},
		},
		{
			name:       "403 hides body",
			status:     http.StatusForbidden,
			body:       "password=hunter2",
			contains:   []string{"HTTP 403", "authorization"},
			notContain: []string{"hunter2"},
		},
		{
			name:       "500 redacts echoed credentials",
			status:     http.StatusInternalServerError,
			body:       "Bearer " + bearer + " header " + headerVal + " jdbc:mysql://u:p@db/app?password=hunter2",
			contains:   []string{"HTTP 500"},
			notContain: []string{bearer, headerVal, "hunter2", "u:p@"},
		},
		{
			name:     "429 status reported",
			status:   http.StatusTooManyRequests,
			body:     "slow down",
			contains: []string{"HTTP 429"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)

			client, err := NewClient(context.Background(), Config{
				URL:         server.URL,
				BearerToken: bearer,
				Headers:     map[string]string{"X-Fixed": headerVal},
			})
			require.NoError(t, err)

			_, err = client.Version(context.Background())
			require.Error(t, err)
			assert.True(t, IsHTTPStatus(err, tt.status), "expected HTTP %d, got %v", tt.status, err)
			for _, want := range tt.contains {
				assert.Contains(t, err.Error(), want)
			}
			for _, notWant := range tt.notContain {
				assert.NotContains(t, err.Error(), notWant)
			}
		})
	}
}

func TestClientDecodeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"spark":`},
		{name: "HTML response", body: `<!DOCTYPE html><html><body>login</body></html>`},
		{name: "empty body", body: ""},
		{name: "wrong shape", body: `[1,2,3]`},
		{name: "invalid timestamp", body: `{"spark":"3.5.6"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.name == "invalid timestamp" {
					_, _ = w.Write([]byte(`{"id":"app","attempts":[{"startTime":"not-a-date"}]}`))
					return
				}
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)

			client, err := NewClient(context.Background(), Config{URL: server.URL})
			require.NoError(t, err)

			if tt.name == "invalid timestamp" {
				_, err = client.GetApplication(context.Background(), "app")
			} else {
				_, err = client.Version(context.Background())
			}
			require.Error(t, err)
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, ErrorKindDecode, apiErr.Kind)
		})
	}
}

func TestClientContextDeadlineAndCancellation(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	t.Cleanup(server.Close)

	t.Run("per-request timeout", func(t *testing.T) {
		client, err := NewClient(context.Background(), Config{URL: server.URL, Timeout: "20ms"})
		require.NoError(t, err)

		_, err = client.Version(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("canceled context", func(t *testing.T) {
		client, err := NewClient(context.Background(), Config{URL: server.URL})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err = client.Version(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestClientBasicAuthSecretsNeverAppearInErrors(t *testing.T) {
	t.Parallel()

	const (
		username = "user-sentinel"
		password = "pass-sentinel"
	)
	basic := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("echo Authorization: Basic " + basic + " user " + username + " pass " + password))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL, Username: username, Password: password})
	require.NoError(t, err)

	_, err = client.Version(context.Background())
	require.Error(t, err)
	for _, sentinel := range []string{username, password, basic, "Basic " + basic} {
		assert.NotContains(t, err.Error(), sentinel)
	}
}

func TestClientDoesNotRetry(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL})
	require.NoError(t, err)

	_, err = client.Version(context.Background())
	require.Error(t, err)
	assert.Equal(t, int32(1), calls.Load())
}

func TestClientRejectsOversizedErrorBody(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(strings.Repeat("x", int(minResponseBytes)+1)))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL, MaxResponseBytes: minResponseBytes})
	require.NoError(t, err)

	_, err = client.Version(context.Background())
	require.Error(t, err)
	assert.True(t, IsResponseBodyTooLarge(err))
}

func TestClientLargeErrorBodyIsCappedAndRedacted(t *testing.T) {
	t.Parallel()

	const secret = "BEARER-SENTINEL-XYZ"
	// An error body well beyond the raw snippet cap but below the response
	// body limit: it must be capped before redaction and never echoed in full.
	body := strings.Repeat("padding ", 1024) + "Bearer " + secret + " " + strings.Repeat("tail", 2048)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(context.Background(), Config{URL: server.URL, BearerToken: secret})
	require.NoError(t, err)

	_, err = client.Version(context.Background())
	require.Error(t, err)
	assert.True(t, IsHTTPStatus(err, http.StatusInternalServerError))
	assert.NotContains(t, err.Error(), secret)
	assert.NotContains(t, err.Error(), "tail", "content beyond the snippet window is dropped")
	// The snippet stays near the 512-rune cap: fixed message + at most 512
	// runes of body plus the truncation marker.
	assert.LessOrEqual(t, len([]rune(err.Error())), 512+128, "the rendered error stays near the snippet cap")
}

func TestClientTransportIsCloned(t *testing.T) {
	original, ok := http.DefaultTransport.(*http.Transport)
	require.True(t, ok)

	client, err := NewClient(context.Background(), Config{URL: "https://example.com", TLSSkipVerify: true})
	require.NoError(t, err)

	transport, ok := client.restyClient.GetClient().Transport.(*http.Transport)
	require.True(t, ok)
	require.NotNil(t, transport.TLSClientConfig)
	assert.True(t, transport.TLSClientConfig.InsecureSkipVerify)
	assert.NotSame(t, original, transport)

	// Transport.Clone lazily initializes the receiver's TLS config, but the
	// cloned TLS settings must never be shared with the global transport.
	if original.TLSClientConfig != nil {
		assert.NotSame(t, original.TLSClientConfig, transport.TLSClientConfig)
		assert.False(t, original.TLSClientConfig.InsecureSkipVerify)
	}
}
