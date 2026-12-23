# GitHub document loader

`github` wraps the URL document loader with an explicit HTTPS **host allowlist**
and optional per-host Bearer token authentication, so a GitHub personal access
token can never be sent to a host chosen by the document URI (audit SEC-002).

## Usage

```go
import "github.com/webcenter-fr/eino-ext/components/document/loader/github"

loader, err := github.NewGithubLoader(ctx, "ghp_xxx")   // default GitHub hosts only
docs, err := loader.Load(ctx, document.Source{
    URI: "https://raw.githubusercontent.com/owner/repo/main/docs/README.md",
})
```

When the token is empty, the loader behaves as a plain, unauthenticated URL
loader (still restricted to the allowlist).

GitHub Enterprise Server, a custom allowlist or a custom client:

```go
loader, err := github.NewGithubLoaderWithConfig(ctx, &github.LoaderConfig{
    Token:         "ghp_xxx",         // sent to api.github.com / raw.githubusercontent.com
    GHESHost:      "ghes.example.com",// added to the allowlist
    GHESHostToken: "ghes_token",      // sent to GHESHost only
    // AllowedHosts: []string{"raw.githubusercontent.com"}, // replaces the defaults
    // Client: myHTTPClient,                               // you then own the transport
})
```

## Security

| Rule | Behaviour |
|---|---|
| Scheme | `https` only |
| Host | must be in the allowlist (`api.github.com`, `raw.githubusercontent.com`, plus `GHESHost`/`AllowedHosts`) |
| Userinfo | URLs such as `https://user@host/…` are rejected |
| Port | must be 443 (empty or explicit) |
| Credentials | one token **per host**: `tokenForHost` returns `GHESHostToken` for the GHES host and `Token` for the GitHub hosts, never the wrong one |
| Redirects | `CheckRedirect` revalidates every destination with the same rules, caps the chain at 10 hops, and **rebinds** the credential to the new host (dropping it when the host left the allowlist) |
| Timeout | 60 s when no `Client` is supplied |

`LoaderConfig` is validated with `libs/toolkit/validate.Struct` after defaults
(`GHESHost`/`AllowedHosts` must be RFC 1123 hostnames).

Host responsibilities: keep tokens least-privilege (read-only for a loader), use
`GHESHostToken` rather than sending a github.com PAT to an enterprise host, and
supply `Client` only if that client enforces its own egress policy — SSRF and
allowlist enforcement live in the loader's own client.
