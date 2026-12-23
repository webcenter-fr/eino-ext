// Package github provides a document loader for GitHub source code repositories.
//
// The loader is a hardened wrapper around the eino URL loader: it only talks to
// an explicit HTTPS host allowlist (api.github.com, raw.githubusercontent.com
// and, optionally, one GitHub Enterprise Server host), rejects URL userinfo and
// non-443 ports, and attaches a per-host credential. Every redirect is
// revalidated, and the Authorization header is never carried to a host that is
// not on the allowlist (audit SEC-002 / CWE-918, CWE-522).
package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	urlloader "github.com/cloudwego/eino-ext/components/document/loader/url"
	"github.com/cloudwego/eino/components/document"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

const (
	// defaultTimeout bounds one download when the caller supplies no client.
	defaultTimeout = 60 * time.Second
	// maxRedirects is the redirect budget before the request is aborted.
	maxRedirects = 10
)

// defaultAllowedHosts are the GitHub hosts accepted by default. A GitHub
// Enterprise Server host must be added explicitly through GHESHost (or
// AllowedHosts).
var defaultAllowedHosts = []string{"api.github.com", "raw.githubusercontent.com"}

// LoaderConfig configures the GitHub document loader.
type LoaderConfig struct {
	// Token is the GitHub personal access token sent to the default GitHub
	// hosts. It is never serialized.
	Token string `json:"-"`

	// GHESHost is an optional GitHub Enterprise Server host (no scheme, no
	// path). It is added to the allowlist and receives GHESHostToken when set.
	GHESHost string `validate:"omitempty,hostname_rfc1123" jsonschema:"description=Optional GitHub Enterprise Server host (default: none)"`

	// GHESHostToken is the optional separate token for GHESHost, so a GHES
	// credential is never sent to github.com and vice versa.
	GHESHostToken string `json:"-"`

	// AllowedHosts replaces the default host allowlist. Empty means
	// api.github.com and raw.githubusercontent.com (plus GHESHost when set).
	AllowedHosts []string `validate:"omitempty,dive,hostname_rfc1123" jsonschema:"description=Explicit HTTPS hosts allowed to receive the request (default: api.github.com, raw.githubusercontent.com)"`

	// Client optionally supplies the HTTP client. When nil, a hardened client
	// is built: bounded timeout plus a redirect policy that revalidates every
	// destination and strips the credential on a host change.
	//
	// CAVEAT: with a custom client the initial request is still validated by
	// the RequestBuilder (host allowlist, per-host credential), but redirect
	// destinations are NOT revalidated — Go only strips Authorization on
	// cross-domain hops, so the credential cannot leak to another host, yet a
	// redirect could still be followed to a non-allowlisted destination.
	// Supply your own CheckRedirect (or reuse the default client) when that
	// matters.
	Client *http.Client `json:"-"`
}

// NewGithubLoader creates a GitHub document loader that sends token to the
// default GitHub hosts only. When token is empty it behaves as a plain,
// unauthenticated URL loader (still restricted to the host allowlist).
func NewGithubLoader(ctx context.Context, token string) (document.Loader, error) {
	return NewGithubLoaderWithConfig(ctx, &LoaderConfig{Token: token})
}

// NewGithubLoaderWithConfig creates a GitHub document loader from cfg.
func NewGithubLoaderWithConfig(ctx context.Context, cfg *LoaderConfig) (document.Loader, error) {
	if cfg == nil {
		cfg = &LoaderConfig{}
	}

	normalized := *cfg
	normalized.AllowedHosts = allowedHostList(cfg)
	if err := validate.Struct(&normalized); err != nil {
		return nil, fmt.Errorf("invalid GitHub loader config: %w", err)
	}

	allowed := make(map[string]bool, len(normalized.AllowedHosts))
	for _, host := range normalized.AllowedHosts {
		allowed[normalizeHost(host)] = true
	}
	ghesHost := normalizeHost(cfg.GHESHost)

	client := cfg.Client
	if client == nil {
		client = newHardenedClient(normalized, ghesHost, allowed)
	}

	return urlloader.NewLoader(ctx, &urlloader.LoaderConfig{
		Client:         client,
		RequestBuilder: newRequestBuilder(normalized, ghesHost, allowed),
	})
}

// newRequestBuilder builds the loader RequestBuilder. It validates every
// source URI against the allowlist BEFORE building the request and attaches
// only the credential bound to that host.
func newRequestBuilder(cfg LoaderConfig, ghesHost string, allowed map[string]bool) func(context.Context, document.Source, ...document.LoaderOption) (*http.Request, error) {
	return func(ctx context.Context, source document.Source, _ ...document.LoaderOption) (*http.Request, error) {
		u, err := url.Parse(source.URI)
		if err != nil {
			return nil, fmt.Errorf("invalid source URI: %w", err)
		}
		if err := validateSourceURL(u, allowed); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, fmt.Errorf("failed to build request: %w", err)
		}
		if token := tokenForHost(cfg, ghesHost, u.Hostname()); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, nil
	}
}

// allowedHostList returns the effective allowlist: the caller's AllowedHosts,
// or the defaults plus the configured GHES host.
func allowedHostList(cfg *LoaderConfig) []string {
	var hosts []string
	if len(cfg.AllowedHosts) > 0 {
		hosts = append(hosts, cfg.AllowedHosts...)
	} else {
		hosts = append(hosts, defaultAllowedHosts...)
	}
	if cfg.GHESHost != "" {
		hosts = append(hosts, cfg.GHESHost)
	}
	return hosts
}

// tokenForHost returns the credential bound to host: the GHES token for the
// configured GHES host, the default token for any other allowlisted host, and
// "" when no credential applies.
func tokenForHost(cfg LoaderConfig, ghesHost, host string) string {
	host = normalizeHost(host)
	if ghesHost != "" && host == ghesHost {
		return cfg.GHESHostToken
	}
	return cfg.Token
}

// normalizeHost lowercases host and strips one trailing dot.
func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// validateSourceURL rejects any URL that is not an allowlisted HTTPS GitHub
// endpoint. It is applied to the initial request and to every redirect target.
func validateSourceURL(u *url.URL, allowed map[string]bool) error {
	if u == nil {
		return errors.New("github loader: nil URL")
	}
	if u.Scheme != "https" {
		return fmt.Errorf("github loader: scheme %q is not allowed (https only)", u.Scheme)
	}
	if u.User != nil {
		return errors.New("github loader: URL userinfo is not allowed")
	}
	if port := u.Port(); port != "" && port != "443" {
		return fmt.Errorf("github loader: port %q is not allowed (443 only)", port)
	}
	host := normalizeHost(u.Hostname())
	if !allowed[host] {
		return fmt.Errorf("github loader: host %q is not in the allowlist", host)
	}
	return nil
}

// newHardenedClient builds the default client: a bounded timeout plus a
// redirect policy that never forwards the credential to an unlisted host.
func newHardenedClient(cfg LoaderConfig, ghesHost string, allowed map[string]bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()

	return &http.Client{
		Timeout:   defaultTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("github loader: stopped after %d redirects", maxRedirects)
			}
			if err := validateSourceURL(req.URL, allowed); err != nil {
				return err
			}
			// Same-host redirects keep the header (Go strips it only on
			// cross-hostname hops); a cross-host redirect is re-bound to the
			// destination's own credential, never the previous one.
			if len(via) > 0 && !strings.EqualFold(via[len(via)-1].URL.Hostname(), req.URL.Hostname()) {
				req.Header.Del("Authorization")
				if token := tokenForHost(cfg, ghesHost, req.URL.Hostname()); token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
			}
			return nil
		},
	}
}
