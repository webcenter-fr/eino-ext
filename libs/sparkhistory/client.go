// Package sparkhistory provides a read-only client for the Apache Spark
// History Server v1 REST API.
//
// The client owns every HTTP concern: base-URL normalization, Resty
// configuration, authentication precedence, redirect and retry policy,
// per-request timeouts, the uncompressed response body limit, Spark timestamp
// decoding and typed errors. Every request is a GET to a fixed path built from
// validated identifiers; the package exposes no arbitrary URL or method.
package sparkhistory

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"emperror.dev/errors"
	"github.com/go-resty/resty/v2"
	"github.com/goccy/go-json"
	"golang.org/x/net/http/httpguts"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

const (
	defaultTimeout          = 30 * time.Second
	defaultMaxResponseBytes = int64(16 << 20)
	minResponseBytes        = int64(64 << 10)
	maxResponseBytes        = int64(64 << 20)
	maxTimeout              = 5 * time.Minute
	maxFixedHeaders         = 32
)

// Config is the connection configuration for one Spark History Server.
type Config struct {
	// URL is the SHS root URL with an http/https scheme and an optional
	// reverse-proxy prefix. It must not include /api/v1, a query, a fragment or
	// userinfo.
	URL string `validate:"required" jsonschema:"description=SHS root URL with http/https scheme and optional reverse-proxy prefix; no /api/v1 suffix, query, fragment, or userinfo"`
	// Username is the optional Basic auth username.
	Username string `json:"-" jsonschema:"-"`
	// Password is the optional Basic auth password.
	Password string `json:"-" jsonschema:"-"`
	// BearerToken is the optional bearer token. It takes precedence over Basic
	// auth and fixed Authorization headers.
	BearerToken string `json:"-" jsonschema:"-"`
	// Headers are fixed reverse-proxy headers. Authorization is overridden by
	// configured Basic/Bearer credentials.
	Headers map[string]string `json:"-" jsonschema:"-"`
	// TLSSkipVerify disables TLS certificate verification.
	TLSSkipVerify bool `json:"-" jsonschema:"-"`
	// Timeout is the per-request Go timeout. Defaults to 30s, maximum 5m.
	Timeout string `validate:"omitempty,duration" jsonschema:"description=Per-request Go timeout, default 30s, maximum 5m"`
	// MaxResponseBytes is the maximum uncompressed bytes buffered per response.
	MaxResponseBytes int64 `validate:"omitempty,gte=65536,lte=67108864" jsonschema:"description=Maximum uncompressed bytes buffered per SHS response, default 16777216"`
}

// ApplicationRef identifies an application and optionally one attempt.
type ApplicationRef struct {
	ApplicationID string
	AttemptID     string
}

// ApplicationQuery filters GET /applications.
type ApplicationQuery struct {
	Status     string
	MinDate    string
	MaxDate    string
	MinEndDate string
	MaxEndDate string
	Limit      int
}

// StageQuery filters GET /stages or GET /stages/{stageID}.
type StageQuery struct {
	StageID *int64
	Status  string
}

// TaskQuery pages and filters GET /taskList.
type TaskQuery struct {
	Offset int
	Length int
	SortBy string
	Status string
}

// SQLQuery pages GET /sql.
type SQLQuery struct {
	Offset int
	Length int
}

// API is the read-only Spark History Server client contract.
type API interface {
	Version(ctx context.Context) (VersionInfo, error)
	ListApplications(ctx context.Context, q ApplicationQuery) ([]ApplicationInfo, error)
	GetApplication(ctx context.Context, applicationID string) (ApplicationInfo, error)
	ListJobs(ctx context.Context, ref ApplicationRef, status string) ([]JobData, error)
	GetJob(ctx context.Context, ref ApplicationRef, jobID int64) (JobData, error)
	ListStages(ctx context.Context, ref ApplicationRef, q StageQuery) ([]StageData, error)
	GetStageAttempt(ctx context.Context, ref ApplicationRef, stageID, stageAttemptID int64, withSummaries bool, quantiles string) (StageData, error)
	GetTaskSummary(ctx context.Context, ref ApplicationRef, stageID, stageAttemptID int64, quantiles string) (TaskMetricDistributions, error)
	ListTasks(ctx context.Context, ref ApplicationRef, stageID, stageAttemptID int64, q TaskQuery) ([]TaskData, error)
	ListExecutors(ctx context.Context, ref ApplicationRef, activeOnly bool) ([]ExecutorSummary, error)
	ListSQLExecutions(ctx context.Context, ref ApplicationRef, q SQLQuery) ([]SQLExecutionData, error)
	GetSQLExecution(ctx context.Context, ref ApplicationRef, executionID int64, details, planDescription bool) (SQLExecutionData, error)
	GetEnvironment(ctx context.Context, ref ApplicationRef) (ApplicationEnvironmentInfo, error)
	GetStreamingStatistics(ctx context.Context, ref ApplicationRef) (StreamingStatistics, error)
	ListStreamingBatches(ctx context.Context, ref ApplicationRef, status string) ([]StreamingBatchInfo, error)
	ListStreamingReceivers(ctx context.Context, ref ApplicationRef) ([]StreamingReceiverInfo, error)
}

// Client is the Resty-backed read-only implementation of API.
type Client struct {
	restyClient      *resty.Client
	timeout          time.Duration
	maxResponseBytes int64
	scrub            *scrubber
}

var _ API = (*Client)(nil)

// NewClient creates a Spark History Server client. Defaults are applied to a
// copy of config before validation, so the caller's value is never mutated.
func NewClient(ctx context.Context, config Config) (*Client, error) {
	config = applyConfigDefaults(config)
	if err := validate.Struct(&config); err != nil {
		return nil, errors.Wrap(err, "invalid Spark History Server config")
	}

	baseURL, err := normalizeBaseURL(config.URL)
	if err != nil {
		return nil, err
	}

	timeout, err := parseTimeout(config.Timeout)
	if err != nil {
		return nil, err
	}

	if err := validateHeaders(config.Headers); err != nil {
		return nil, err
	}

	restyClient := resty.NewWithClient(&http.Client{Transport: cloneDefaultTransport(config.TLSSkipVerify)})
	restyClient.
		SetBaseURL(baseURL).
		SetTimeout(timeout).
		SetRetryCount(0).
		SetRedirectPolicy(resty.NoRedirectPolicy()).
		SetResponseBodyLimit(int(config.MaxResponseBytes)).
		SetDebug(false)

	for _, name := range sortedHeaderNames(config.Headers) {
		restyClient.SetHeader(name, config.Headers[name])
	}
	restyClient.SetHeader("Accept", "application/json")

	if config.Username != "" || config.Password != "" {
		restyClient.SetBasicAuth(config.Username, config.Password)
	}
	if config.BearerToken != "" {
		restyClient.SetAuthToken(config.BearerToken)
	}

	return &Client{
		restyClient:      restyClient,
		timeout:          timeout,
		maxResponseBytes: config.MaxResponseBytes,
		scrub:            newScrubber(config),
	}, nil
}

func applyConfigDefaults(config Config) Config {
	if config.Timeout == "" {
		config.Timeout = defaultTimeout.String()
	}
	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = defaultMaxResponseBytes
	}
	return config
}

func parseTimeout(value string) (time.Duration, error) {
	timeout, err := time.ParseDuration(value)
	if err != nil {
		return 0, errors.Wrap(err, "invalid Spark History Server timeout")
	}
	if timeout <= 0 || timeout > maxTimeout {
		return 0, errors.Errorf("invalid Spark History Server timeout: must be greater than 0 and at most %s", maxTimeout)
	}
	return timeout, nil
}

// normalizeBaseURL validates the configured root and appends /api/v1. The raw
// URL is never echoed in an error because it may contain userinfo.
func normalizeBaseURL(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("invalid Spark History Server URL: a non-empty URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("invalid Spark History Server URL: it cannot be parsed")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("invalid Spark History Server URL: scheme must be http or https")
	}
	if parsed.Host == "" {
		return "", errors.New("invalid Spark History Server URL: a host is required")
	}
	if parsed.User != nil {
		return "", errors.New("invalid Spark History Server URL: credentials must not be embedded in the URL")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("invalid Spark History Server URL: query strings and fragments are not allowed")
	}

	path := strings.TrimRight(parsed.Path, "/")
	if strings.HasSuffix(path, "/api/v1") {
		return "", errors.New("invalid Spark History Server URL: use the SHS root without /api/v1")
	}
	parsed.Path = path + "/api/v1"
	parsed.RawPath = ""
	return parsed.String(), nil
}

var forbiddenHeaders = map[string]struct{}{
	"Host":                {},
	"Content-Length":      {},
	"Transfer-Encoding":   {},
	"Connection":          {},
	"Proxy-Connection":    {},
	"Proxy-Authorization": {},
	"Upgrade":             {},
	"Trailer":             {},
}

// validateHeaders rejects unsafe fixed headers before any request. Error
// messages never format header values.
func validateHeaders(headers map[string]string) error {
	if len(headers) > maxFixedHeaders {
		return errors.Errorf("invalid Spark History Server headers: at most %d fixed headers are allowed", maxFixedHeaders)
	}
	for name, value := range headers {
		if !httpguts.ValidHeaderFieldName(name) {
			return errors.Errorf("invalid Spark History Server header name %q", name)
		}
		if _, forbidden := forbiddenHeaders[http.CanonicalHeaderKey(name)]; forbidden {
			return errors.Errorf("invalid Spark History Server header %q: this header is not allowed", name)
		}
		if !httpguts.ValidHeaderFieldValue(value) {
			return errors.Errorf("invalid Spark History Server header %q: the value contains forbidden characters", name)
		}
	}
	return nil
}

func sortedHeaderNames(headers map[string]string) []string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// cloneDefaultTransport clones the process-wide default transport so TLS
// settings never mutate http.DefaultTransport.
func cloneDefaultTransport(skipVerify bool) *http.Transport {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		transport = &http.Transport{}
	}
	clone := transport.Clone()
	if !skipVerify {
		return clone
	}
	if clone.TLSClientConfig == nil {
		clone.TLSClientConfig = &tls.Config{}
	} else {
		clone.TLSClientConfig = clone.TLSClientConfig.Clone()
	}
	// The host explicitly opts out of certificate verification for a private
	// SHS deployment.
	clone.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // explicit host configuration
	return clone
}

// getJSON issues one GET request and decodes its JSON body. Resty buffers and
// closes the response body, so the uncompressed response limit is enforced;
// DoNotParseResponse, SetOutput, SetResult and SetError are deliberately unused.
func (c *Client) getJSON(ctx context.Context, operation, pathTemplate string, pathParams map[string]string, query url.Values, out any) error {
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	request := c.restyClient.R().SetContext(reqCtx)
	if len(pathParams) > 0 {
		request.SetPathParams(pathParams)
	}
	if len(query) > 0 {
		request.SetQueryParamsFromValues(query)
	}

	response, err := request.Get(pathTemplate)
	if err != nil {
		return c.classifyRequestError(operation, err)
	}
	if response == nil {
		return &APIError{Kind: ErrorKindTransport, Operation: operation, cause: errors.New("empty response")}
	}
	if !response.IsSuccess() {
		return c.httpError(operation, response.StatusCode(), response.Body())
	}

	body := response.Body()
	if len(strings.TrimSpace(string(body))) == 0 {
		return decodeError(operation, errors.New("empty response body"))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return decodeError(operation, err)
	}
	return nil
}
