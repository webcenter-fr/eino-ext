package github

import (
	"context"
	"crypto/tls"
	"net/http"
	"time"

	"emperror.dev/errors"
	"github.com/google/go-github/v93/github"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

const defaultTimeout = 30 * time.Second

// NewClient creates a new GitHub API client using the provided configuration.
func NewClient(ctx context.Context, cfg *Config) (*github.Client, error) {
	if cfg == nil {
		return nil, errors.New("config is nil")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}

	var httpClient *http.Client
	if cfg.TLSSkipVerify {
		httpClient = &http.Client{
			Timeout: cfg.Timeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
		}
	} else {
		httpClient = &http.Client{Timeout: cfg.Timeout}
	}
	opts := []github.ClientOptionsFunc{
		github.WithHTTPClient(httpClient),
		github.WithAuthToken(cfg.Token),
	}

	if cfg.BaseURL != "" {
		uploadURL := cfg.UploadURL
		if uploadURL == "" {
			uploadURL = cfg.BaseURL
		}
		opts = append(opts, github.WithEnterpriseURLs(cfg.BaseURL, uploadURL))
	}

	gh, err := github.NewClient(opts...)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create GitHub client")
	}

	return gh, nil
}

// BuildClients creates GitHub clients for all configurations present in the
// Configs map. It returns a map of instance names to their corresponding
// clients, or an error if any client creation fails.
func BuildClients(ctx context.Context, configs Configs) (map[string]*github.Client, error) {
	clients := make(map[string]*github.Client)

	for instanceName, cfg := range configs {
		cfg := cfg
		client, err := NewClient(ctx, &cfg)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create client for instance %s", instanceName)
		}
		clients[instanceName] = client
	}

	return clients, nil
}
