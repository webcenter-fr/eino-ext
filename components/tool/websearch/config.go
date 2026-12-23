package websearch

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"emperror.dev/errors"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/egress"
)

// DefaultConfig values for the websearch component.
const (
	DefaultTimeout     = 30 * time.Second
	DefaultMaxRetry    = 3
	DefaultUserAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
	DefaultMaxBodySize = 5 * 1024 * 1024 // 5MB
)

// Config holds the configuration for web search and web fetch tools.
type Config struct {
	// Timeout for HTTP requests. Defaults to 30s if zero.
	Timeout time.Duration `validate:"gte=0" jsonschema:"description=HTTP request timeout, defaults to 30s if zero"`
	// MaxRetry is the maximum number of retry attempts on transient errors.
	// Defaults to 3 if zero.
	MaxRetry int `validate:"gte=0" jsonschema:"description=Maximum retry attempts on transient errors, defaults to 3 if zero"`
	// UserAgent is the User-Agent header sent with requests.
	// Defaults to Chrome 143 on Windows if empty.
	UserAgent string `jsonschema:"description=User-Agent header sent with requests, defaults to Chrome 143 if empty"`
	// MaxBodySize is the maximum response body size in bytes.
	// Defaults to 5MB if zero.
	MaxBodySize int64 `validate:"gte=0" jsonschema:"description=Maximum response body size in bytes, defaults to 5MB if zero"`
	// DefaultFormat is the output format used when not specified in the request.
	// Must be one of: markdown, text, html. Defaults to markdown.
	DefaultFormat string `validate:"omitempty,oneof=markdown text html" jsonschema:"(optional, default markdown) Output format used when not specified in the request: markdown, text, or html."`
	// SearxngURL is the base URL of a SearXNG instance to use for
	// web_search. When set, queries are sent to SearXNG (which aggregates
	// results from Google, Bing, Brave, etc.) using a clean JSON API with
	// no tokens needed. When empty, web_search will return an error asking
	// the user to configure it. Set up a SearXNG instance following the
	// docs at https://docs.searxng.org.
	//
	// The value must be a valid absolute URL (e.g.
	// "https://searxng.example.com").
	SearxngURL string `validate:"omitempty,url" jsonschema:"description=Base URL of a SearXNG instance for web search, e.g. https://searxng.example.com"`
	// SearxngSecretKey is an optional shared secret used to authenticate
	// with the SearXNG instance. When set, it is sent as a Bearer token in
	// the Authorization header. Must match server.secret_key in the SearXNG
	// settings.yml. Leave empty if the instance does not require
	// authentication.
	SearxngSecretKey string `json:"-" jsonschema:"description=Optional shared secret for SearXNG authentication, sent as Bearer token"`
	// HTTPClient is an optional custom HTTP client. If nil, a default client
	// with the configured Timeout and SSRF-safe transport is used.
	// Useful for testing with custom transports (e.g. httptest.Server).
	//
	// CAVEAT: Setting a custom HTTPClient bypasses the built-in transport-level
	// SSRF checks (DNS rebinding defense at dial time). When using a custom
	// HTTPClient, ensure you implement equivalent SSRF protection in your own
	// transport, or rely solely on the pre-flight checkSSRF hostname resolution.
	HTTPClient *http.Client `json:"-" jsonschema:"-"`
	// AllowProxy trusts an environment HTTP(S)_PROXY to enforce destination
	// egress. Default false: when a proxy is configured and SSRF protection is
	// on, the client is not built, because the proxy would resolve the real
	// destination and defeat the pre-flight and dial-time checks.
	AllowProxy bool `jsonschema:"description=Trust the environment HTTP(S)_PROXY to enforce destination egress (only with an egress-enforcing proxy); default false disallows untrusted proxies when SSRF protection is on"`
	// Resolver overrides DNS resolution for the SSRF guard. Nil means the
	// package default resolver; tests inject a deterministic one.
	Resolver *net.Resolver `json:"-" validate:"-" jsonschema:"-"`
	// SkipSSRFCheck disables SSRF protection. Only set this for testing
	// against local servers.
	//
	// CAVEAT: When SkipSSRFCheck is true, both the pre-flight hostname
	// resolution check AND the dial-time transport check are disabled.
	// Never enable this in production.
	SkipSSRFCheck bool `jsonschema:"description=Disable SSRF protection, only for testing"`
}

// DefaultConfig returns a Config with safe default values.
func DefaultConfig() Config {
	return Config{
		Timeout:       DefaultTimeout,
		MaxRetry:      DefaultMaxRetry,
		UserAgent:     DefaultUserAgent,
		MaxBodySize:   DefaultMaxBodySize,
		DefaultFormat: "markdown",
	}
}

// applyDefaults fills in zero-valued fields with defaults from another Config.
func (c Config) applyDefaults(defaults Config) Config {
	if c.Timeout <= 0 {
		c.Timeout = defaults.Timeout
	}
	if c.MaxRetry <= 0 {
		c.MaxRetry = defaults.MaxRetry
	}
	if c.UserAgent == "" {
		c.UserAgent = defaults.UserAgent
	}
	if c.MaxBodySize <= 0 {
		c.MaxBodySize = defaults.MaxBodySize
	}
	if c.DefaultFormat == "" {
		c.DefaultFormat = defaults.DefaultFormat
	}
	return c
}

// dialResolver resolves hostnames for the SSRF guard. It is a package var so
// tests can inject a deterministic resolver.
var dialResolver = net.DefaultResolver

// lookupIPs resolves host to its raw DNS answers. It is a package-level seam so
// tests can supply deterministic answers without running a DNS server; the
// answers are always validated by resolveHost.
var lookupIPs = func(ctx context.Context, resolver *net.Resolver, host string) ([]net.IP, error) {
	addrs, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ips = append(ips, addr.IP)
	}
	return ips, nil
}

// resolveHost resolves host and returns its validated IPs: it fails closed when
// resolution fails, returns nothing, or when ANY answer is a blocked address.
func resolveHost(ctx context.Context, resolver *net.Resolver, host string) ([]net.IP, error) {
	return egress.ResolveAndValidateHostFunc(ctx, func(ctx context.Context, host string) ([]net.IP, error) {
		return lookupIPs(ctx, resolveWith(resolver), host)
	}, host)
}

// validateHostNotBlocked rejects host when it is a blocked IP literal or when
// any address it resolves to is blocked. It is the shared SSRF predicate of the
// pre-flight check, the redirect policy and the dialer.
func validateHostNotBlocked(ctx context.Context, resolver *net.Resolver, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		if egress.IsBlockedIP(ip) {
			return fmt.Errorf("blocked access to private IP address: %s", ip)
		}
		return nil
	}
	// resolveHost fails closed on resolution failure, on an empty answer and on
	// any blocked address.
	_, err := resolveHost(ctx, resolver, host)
	return err
}

// getHTTPClient returns the configured HTTP client, or builds one whose
// transport refuses to dial non-public destinations.
//
// When SSRF protection is enabled the dialer always validates the dialed
// address (also in proxy mode, where the dialed address is the proxy itself)
// and CheckRedirect revalidates every redirect destination, so a redirect to
// 169.254.169.254 or to an internal host fails before the connection is made.
func getHTTPClient(cfg *Config) (*http.Client, error) {
	if cfg.HTTPClient != nil {
		return cfg.HTTPClient, nil
	}

	if proxyConfigured() && !cfg.SkipSSRFCheck && !cfg.AllowProxy {
		return nil, errors.New(
			"an HTTP(S) proxy is configured; destination egress must be enforced by the proxy (see libs/toolkit/egress) — set Config.AllowProxy=true only with a trusted egress-enforcing proxy")
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
	}
	if !cfg.SkipSSRFCheck {
		transport.DialContext = ssrfSafeDialerFor(cfg.Resolver)
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   cfg.Timeout,
	}
	if !cfg.SkipSSRFCheck {
		client.CheckRedirect = ssrfRedirectPolicy(cfg.Resolver)
	}
	return client, nil
}

// proxyFromEnvironment resolves the proxy for a request. It is a package var so
// tests can simulate a proxy-configured environment: http.ProxyFromEnvironment
// caches the process environment on first use.
var proxyFromEnvironment = http.ProxyFromEnvironment

// proxyConfigured reports whether the environment selects an HTTP(S) proxy for
// outbound requests.
func proxyConfigured() bool {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com", nil)
	if err != nil {
		return false
	}
	return proxyForURL(req) != nil
}

// proxyForURL returns the proxy URL that would be used for the given request,
// or nil if no proxy is configured.
func proxyForURL(req *http.Request) *url.URL {
	u, _ := proxyFromEnvironment(req)
	return u
}

// ssrfRedirectPolicy revalidates every redirect destination: scheme, userinfo,
// and the resolved IPs (an IP-literal host is checked directly).
func ssrfRedirectPolicy(resolver *net.Resolver) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("web_fetch: too many redirects")
		}
		if _, err := validateFetchURL(req.URL.String()); err != nil {
			return err
		}
		host := req.URL.Hostname()
		if err := validateHostNotBlocked(req.Context(), resolver, host); err != nil {
			return fmt.Errorf("web_fetch: redirect target %q failed SSRF validation: %w", host, err)
		}
		return nil
	}
}

// ssrfSafeDialer is the default DialContext: it validates the destination and
// dials the validated IP (never the hostname), which closes the DNS-rebinding
// window between check and dial.
func ssrfSafeDialer(ctx context.Context, network, addr string) (net.Conn, error) {
	return ssrfSafeDialerFor(nil)(ctx, network, addr)
}

// ssrfSafeDialerFor builds a DialContext bound to resolver (nil means
// dialResolver).
func ssrfSafeDialerFor(resolver *net.Resolver) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			host, port = addr, ""
		}
		if ip := net.ParseIP(host); ip != nil {
			if err := validateHostNotBlocked(ctx, resolver, host); err != nil {
				return nil, err
			}
		} else {
			// Any blocked answer fails closed, which defeats DNS rebinding.
			ips, resolveErr := resolveHost(ctx, resolver, host)
			if resolveErr != nil {
				return nil, resolveErr
			}
			// Dial the validated IP, not the hostname; TLS SNI and the Host
			// header are derived from the URL by http.Transport.
			host = ips[0].String()
		}
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(host, port))
	}
}

// resolveWith returns resolver, or the package default when nil.
func resolveWith(resolver *net.Resolver) *net.Resolver {
	if resolver != nil {
		return resolver
	}
	return dialResolver
}
