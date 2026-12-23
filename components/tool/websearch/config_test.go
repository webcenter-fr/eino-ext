package websearch

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withFakeLookup replaces the package DNS seam for the duration of the test and
// restores it afterwards. These tests must not run in parallel.
func withFakeLookup(t *testing.T, answers map[string][]string) {
	t.Helper()

	previous := lookupIPs
	t.Cleanup(func() { lookupIPs = previous })

	lookupIPs = func(_ context.Context, _ *net.Resolver, host string) ([]net.IP, error) {
		raw, ok := answers[host]
		if !ok {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		ips := make([]net.IP, 0, len(raw))
		for _, value := range raw {
			ips = append(ips, net.ParseIP(value))
		}
		return ips, nil
	}
}

// withFakeProxy makes the package believe an HTTP(S) proxy is configured.
func withFakeProxy(t *testing.T, proxyURL string) {
	t.Helper()

	previous := proxyFromEnvironment
	t.Cleanup(func() { proxyFromEnvironment = previous })

	proxyFromEnvironment = func(*http.Request) (*url.URL, error) {
		if proxyURL == "" {
			return nil, nil
		}
		return url.Parse(proxyURL)
	}
}

func TestCheckSSRFBlocksSpecialPurposeIPs(t *testing.T) {
	blocked := []string{
		"0.0.0.0", "::", "127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "fe80::1", "fd00::1", "100.64.0.1", "198.18.0.1",
		"192.0.0.9", "192.0.2.1", "198.51.100.1", "203.0.113.1", "224.0.0.1",
		"240.0.0.1", "255.255.255.255", "ff02::1", "::ffff:127.0.0.1",
	}
	for _, raw := range blocked {
		t.Run(raw, func(t *testing.T) {
			err := checkSSRF("http://" + bracketIPv6(raw) + "/x")
			require.Error(t, err, "%s must be blocked", raw)
			assert.Contains(t, err.Error(), "blocked access")
		})
	}

	allowed := []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"}
	for _, raw := range allowed {
		t.Run(raw, func(t *testing.T) {
			require.NoError(t, checkSSRF("https://"+bracketIPv6(raw)+"/x"), "%s must be allowed", raw)
		})
	}
}

// bracketIPv6 wraps IPv6 literals (including IPv4-mapped ones) in brackets so
// they form a valid URL host.
func bracketIPv6(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func TestSSRFSafeDialerFailsClosedOnRebinding(t *testing.T) {
	// Alternating public/private answers must fail: validating one answer and
	// dialing the hostname is what DNS rebinding exploits.
	withFakeLookup(t, map[string][]string{
		"rebind.test": {"8.8.8.8", "169.254.169.254"},
	})

	_, err := ssrfSafeDialer(context.Background(), "tcp", "rebind.test:443")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocked IP")
}

func TestSSRFSafeDialerDialsValidatedIP(t *testing.T) {
	// "public.test" is not resolvable by the system resolver: the dialer must
	// use the validated answer, and the dial error must name that IP (proving
	// the hostname was never re-resolved at dial time).
	withFakeLookup(t, map[string][]string{"public.test": {"1.1.1.1"}})

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	_, err := ssrfSafeDialer(ctx, "tcp", "public.test:9")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1.1.1.1", "the validated IP must be the dial target")
}

func TestSSRFSafeDialerBlocksLiteralIP(t *testing.T) {
	_, err := ssrfSafeDialer(context.Background(), "tcp", "169.254.169.254:80")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocked access")
}

func TestSSRFRedirectPolicy(t *testing.T) {
	withFakeLookup(t, map[string][]string{
		"public.example": {"8.8.8.8"},
		"rebind.example": {"8.8.8.8", "10.0.0.1"},
	})

	policy := ssrfRedirectPolicy(nil)
	via := []*http.Request{{URL: mustURL(t, "https://public.example/start")}}

	t.Run("public host is followed", func(t *testing.T) {
		req := &http.Request{URL: mustURL(t, "https://public.example/next")}
		require.NoError(t, policy(req, via))
	})

	t.Run("cloud metadata redirect is refused", func(t *testing.T) {
		req := &http.Request{URL: mustURL(t, "http://169.254.169.254/latest/meta-data")}
		require.Error(t, policy(req, via))
	})

	t.Run("internal redirect is refused", func(t *testing.T) {
		req := &http.Request{URL: mustURL(t, "https://rebind.example/x")}
		require.Error(t, policy(req, via))
	})

	t.Run("credentials in the redirect URL are refused", func(t *testing.T) {
		req := &http.Request{URL: mustURL(t, "https://user:pw@public.example/x")}
		require.Error(t, policy(req, via))
	})

	t.Run("redirect loop is bounded", func(t *testing.T) {
		many := make([]*http.Request, 10)
		for i := range many {
			many[i] = &http.Request{URL: mustURL(t, "https://public.example/x")}
		}
		req := &http.Request{URL: mustURL(t, "https://public.example/y")}
		require.Error(t, policy(req, many))
	})
}

func TestGetHTTPClientProxyPolicy(t *testing.T) {
	withFakeProxy(t, "http://proxy.internal:3128")
	withFakeLookup(t, map[string][]string{"proxy.internal": {"10.0.0.9"}})

	t.Run("proxy without AllowProxy is refused", func(t *testing.T) {
		client, err := getHTTPClient(&Config{Timeout: DefaultTimeout})
		require.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), "proxy is configured")
	})

	t.Run("AllowProxy builds a client that validates the proxy address", func(t *testing.T) {
		client, err := getHTTPClient(&Config{Timeout: DefaultTimeout, AllowProxy: true})
		require.NoError(t, err)
		require.NotNil(t, client)

		transport, ok := client.Transport.(*http.Transport)
		require.True(t, ok)
		require.NotNil(t, transport.DialContext)

		// The safe dialer validates the dialed address, which is the proxy:
		// 10.0.0.9 is private, so the connection is refused before any dial.
		_, err = transport.DialContext(context.Background(), "tcp", "proxy.internal:3128")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blocked IP")
	})
}

func TestGetHTTPClientInstallsSSRFGuards(t *testing.T) {
	withFakeProxy(t, "")

	client, err := getHTTPClient(&Config{Timeout: DefaultTimeout})
	require.NoError(t, err)
	require.NotNil(t, client.CheckRedirect, "redirects must be revalidated")

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.NotNil(t, transport.DialContext, "the SSRF-safe dialer must always be installed")

	// SkipSSRFCheck disables both guards (tests only).
	client, err = getHTTPClient(&Config{Timeout: DefaultTimeout, SkipSSRFCheck: true})
	require.NoError(t, err)
	assert.Nil(t, client.CheckRedirect)
	transport, ok = client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Nil(t, transport.DialContext)
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}
