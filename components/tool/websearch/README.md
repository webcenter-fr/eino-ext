# Web Search & Web Fetch Tools

eino tools for SearXNG web search and URL fetching with HTML-to-Markdown
conversion and SSRF protection.

## Available Tools

| Tool Name | Description |
|---|---|
| `web_search` | Search the web via a SearXNG instance (self-hosted metasearch engine) |
| `web_fetch` | Fetch a URL and return content as Markdown, text, or HTML |

## Design

- **SearXNG backend** — `web_search` queries a SearXNG instance which aggregates
  results from Google, Bing, Brave, Wikipedia, and other engines. SearXNG provides
  a clean JSON API; the instance's own limiter is disabled in the recommended
  setup, but upstream engines can still rate-limit (see
  [Search engines](#search-engines)).
- **Retry** — Retries on transient errors (429, 503) with exponential backoff up
  to `MaxRetry` attempts.
- **SSRF protection** — The HTTP transport blocks connections to private IP
  ranges (loopback, link-local, private, 169.254.0.0/16). Can be disabled with
  `SkipSSRFCheck` for testing.
- **Cloudflare bypass** — `web_fetch` automatically retries with a fallback
  User-Agent if a Cloudflare challenge page is detected.
- **Format conversion** — `web_fetch` converts HTML to Markdown (via
  `html-to-markdown`), plain text (tag stripping), or returns raw HTML.
- **Body size limits** — Response bodies are capped at `MaxBodySize` (default
  5MB).
- **Engine coverage** — Which search engines are queried is decided by the
  SearXNG instance, not by this package. See [Search engines](#search-engines)
  for enabling Google, `google cse`, API-key engines and proxies.

## Prerequisites

### SearXNG Instance

`web_search` requires a SearXNG instance. The recommended way to run it is with
Docker Compose.

Create a `searxng` directory with the following files:

**`docker-compose.yml`**

```yaml
services:
  searxng:
    image: searxng/searxng:latest
    container_name: searxng
    ports:
      - "8080:8080"
    volumes:
      - ./searxng/settings.yml:/etc/searxng/settings.yml:ro
    restart: unless-stopped
```

**`searxng/settings.yml`**

```yaml
# Read the documentation before extending the defaults:
# https://docs.searxng.org/admin/settings/

use_default_settings: true

search:
  safe_search: 0
  autocomplete: ""
  formats:
    - html
    - json

server:
  # Shared secret for API authentication. Must match SearxngSecretKey
  # in the Go config. Generate with: openssl rand -hex 32
  secret_key: "CHANGE_ME_GENERATE_RANDOM_KEY"
  bind_address: "0.0.0.0"
  # Rate limiter disabled so the JSON API can handle burst queries.
  # Re-enable if the instance is exposed to the internet.
  limiter: false
  image_proxy: true

ui:
  static_use_hash: true

# Disable Redis for single-instance setups. Enable for multi-worker deployments.
redis:
  url: false

# Enable the Google engines. SearXNG ships `google` disabled because the HTML
# scraper is frequently blocked; `google cse` is enabled by default and
# declared here explicitly. See "Search engines" below.
engines:
  - name: google
    engine: google
    disabled: false
  - name: google cse
    engine: google_cse
    disabled: false
```

**Key settings:**

| Setting | Value | Purpose |
|---|---|---|
| `search.formats` | `[html, json]` | Enables the `/search?format=json` endpoint used by `web_search` |
| `server.limiter` | `false` | Disables rate limiting so programmatic queries are not throttled |
| `redis.url` | `false` | Single-instance mode; set to a Redis URL for multi-worker deployments |
| `server.secret_key` | random hex | Required; generate with `openssl rand -hex 32` |
| `engines` | `google`, `google cse` | Enables the Google HTML scraper (disabled upstream) and declares the Google CSE engine |

**Start the instance:**

```bash
docker compose up -d
```

**Verify it works:**

```bash
curl "http://localhost:8080/search?q=test&format=json"
```

See [SearXNG docs](https://docs.searxng.org) for production hardening, scaling,
and engine configuration.

## Search engines

`web_search` returns whatever the configured SearXNG instance aggregates.
Engine selection, API keys and proxies are configured **on the SearXNG side**
(in `settings.yml`), not in the Go `Config`.

With `use_default_settings: true`, an `engines:` entry overrides the default
engine with the same `name`; `disabled: false` enables an engine that SearXNG
ships disabled (see the
[settings documentation](https://docs.searxng.org/admin/settings/settings.html#use-default-settings)).

### Google engines

| SearXNG engine | `name` in `settings.yml` | Mechanism | API key | Default state |
|---|---|---|---|---|
| `google` | `google` | HTML scraping of `google.com/search` | No | disabled |
| `google_news` | `google news` | HTML scraping | No | enabled |
| `google_videos` | `google videos` | HTML scraping | No | enabled |
| `google_scholar` | `google scholar` | HTML scraping | No | enabled |
| `google_images` | `google images` | HTML scraping | No | disabled |
| `google_cse` | `google cse` | Programmable Search Element JSONP endpoint | No | enabled |
| `google_cse` (images) | `google cse images` | Same, image results | No | enabled |

The `settings.yml` above enables `google` (disabled upstream) and declares
`google cse` explicitly.

**`google` (HTML scraping)**

- No Google API key is involved: the engine scrapes the public search page.
- Google frequently answers with a CAPTCHA or `429` when queries come from
  datacenter IPs, which is why SearXNG ships the engine disabled. Route it
  through a proxy (see [Proxies](#proxies)) or rely on the other engines.
- Debug it with the `!go` bang in the SearXNG UI.

**`google cse` (Programmable Search Element)**

- Also keyless: SearXNG calls the CSE JSONP endpoint with a public `cx`
  (`partner-pub-8993703457585266:4862972284`, blackle.com) and a CSE token
  cached for one hour.
- This is **not** the official Custom Search JSON API. The endpoint is
  undocumented and can break without notice; results are capped at 5 pages of
  20.
- The `cx` and its quota are shared by every SearXNG instance, so heavy use is
  rate-limited. Do not rely on it as the only Google source.
- Debug it with the `!goc` bang.

### API-key engines

SearXNG also ships engines backed by official, keyed APIs. They are
`inactive: true` by default: set `inactive: false` and provide `api_key` to use
them.

| Engine (`engine:`) | Provider | Notes |
|---|---|---|
| `braveapi` | [Brave Search API](https://api-dashboard.search.brave.com/documentation/pricing) | $5 per 1,000 requests, $5 of free monthly credits (≈1,000 requests) |
| `kagi` | [Kagi](https://help.kagi.com/kagi/api/overview.html) | Paid plans only |
| `exaapi` | [Exa](https://exa.ai/docs/reference/search) | AI-oriented semantic search, free credits |
| `yandex_api` | [Yandex Search API](https://yandex.cloud/en/docs/search-api/) | Requires `api_key` and `folder_id` |
| `jina` | [Jina](https://jina.ai/api-dashboard/) | Reader/search, free key without signup |
| `core`, `astrophysics data system`, `springer nature` | Academic indexes | Free API keys |

Example with the Brave Search API:

```yaml
engines:
  - name: braveapi
    engine: braveapi
    api_key: "YOUR_BRAVE_SEARCH_API_KEY"
    inactive: false
```

### Google and Bing official APIs

SearXNG has **no engine for the Google Custom Search JSON API**. That API is
also [closed to new customers](https://developers.google.com/custom-search/v1/overview),
and existing customers must migrate before **January 1, 2027**. Pricing for
existing customers: 100 queries/day free, then $5 per 1,000 queries, capped at
10,000 queries/day. Google points to Vertex AI Search as the replacement.
Using it would require writing and maintaining a custom SearXNG engine.

Likewise, the Bing Web Search APIs were retired on August 11, 2025, so there is
no keyed `bing_api` engine: the `bing` engine is an HTML scraper.

### Proxies

When the SearXNG host IP is blocked or rate-limited by an engine, route the
outgoing requests through a proxy:

```yaml
outgoing:
  proxies:
    all://:
      - http://proxy.example.com:8080
```

Per-engine overrides are also supported with a `proxies:` key on the engine
entry, and `using_tor_proxy: true` routes all engines through Tor. These
settings only affect SearXNG; `web_fetch` uses the Go process environment
(`HTTP_PROXY` / `HTTPS_PROXY`).

## Configuration

```go
import "github.com/webcenter-fr/eino-ext/components/tool/websearch"

cfg := websearch.DefaultConfig()
cfg.SearxngURL = "http://localhost:8080" // Required for web_search
cfg.Timeout = 60 * time.Second

// Both tools at once
tools, err := websearch.NewAllTools(ctx, &cfg)
```

### Config options

| Field | Default | Description |
|---|---|---|
| `SearxngURL` | (required) | Base URL of a SearXNG instance (e.g. `https://searxng.example.com`) |
| `SearxngSecretKey` | (optional) | Shared secret matching `server.secret_key` in settings.yml; sent as `Authorization: Bearer <key>` |
| `Timeout` | 30s | HTTP request timeout |
| `MaxRetry` | 3 | Max retry attempts on transient errors |
| `UserAgent` | Chrome 143 | User-Agent header (used by web_fetch) |
| `MaxBodySize` | 5MB | Max response body size in bytes |
| `SkipSSRFCheck` | false | Disable SSRF protection (testing only) |
| `HTTPClient` | nil | Custom HTTP client (e.g. for `httptest`) |

## Usage

```go
tools, err := websearch.NewAllTools(ctx, &cfg)
if err != nil {
    return err
}

// Tools can be registered directly with a ToolsNode:
//   web_search(query="golang generics tutorial", numResults=5)
//   web_fetch(url="https://example.com", format="markdown")
```

### Individual tools

```go
searchTool, err := websearch.NewWebSearchTool(ctx, &cfg)
fetchTool, err := websearch.NewWebFetchTool(ctx, &cfg)
```

## Tool parameters

### web_search

| Parameter | Required | Description |
|---|---|---|
| `query` | Yes | Search query string |
| `numResults` | No | Number of results (default 10, max 20) |

### web_fetch

| Parameter | Required | Description |
|---|---|---|
| `url` | Yes | URL to fetch (http/https only) |
| `format` | No | Output format: `markdown`, `text`, or `html` (default `markdown`) |
| `timeout` | No | Per-request timeout in seconds (default 30, max 120) |

## Security

- URLs must use `http` or `https` scheme only.
- URLs with embedded credentials are rejected.
- All hostnames are resolved and every answer is checked against the shared
  blocked ranges (`egress.IsBlockedIP`: RFC1918, loopback, link-local incl.
  `169.254.169.254`, IPv6 ULA/link-local, CGNAT, unspecified, other reserved
  blocks) **before** connecting. Any blocked answer fails closed.
- **Dial-the-validated-IP.** The transport's `DialContext` resolves again and
  dials the pinned, validated address, so a DNS-rebinding server cannot move the
  connection into the local network between the pre-flight check and the dial.
- Redirects are revalidated on every hop (max 10): scheme, host and resolved IP.
- **Proxy policy.** An environment `HTTP(S)_PROXY` resolves the destination
  itself and defeats both checks, so with SSRF protection on a configured proxy
  is refused unless you set `Config.AllowProxy = true`. Only do that when the
  proxy enforces egress (`libs/toolkit/egress`).
- Response bodies are bounded by `MaxBodySize` to prevent memory exhaustion.
- `Config.HTTPClient` (bring your own transport) and `Config.SkipSSRFCheck`
  bypass these checks — with a custom client your transport owns SSRF
  protection; `SkipSSRFCheck` is for tests only.
- Host responsibilities: keep `SkipSSRFCheck` off in production, point
  `Config.Resolver` at the resolver that reflects your network topology, and do
  not combine an untrusted proxy with `AllowProxy`.
