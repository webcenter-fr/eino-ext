package sparkhistory

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"

	"emperror.dev/errors"
	"github.com/go-resty/resty/v2"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/redact"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/strutil"
)

// ErrorKind classifies a Spark History Server API failure.
type ErrorKind string

// Error kinds returned by the client.
const (
	ErrorKindHTTP             ErrorKind = "http"
	ErrorKindDecode           ErrorKind = "decode"
	ErrorKindTransport        ErrorKind = "transport"
	ErrorKindResponseTooLarge ErrorKind = "response-too-large"
	ErrorKindRedirect         ErrorKind = "redirect"
)

const (
	// maxErrorBodyCharacters caps a redacted remote error snippet.
	maxErrorBodyCharacters = 512
	// maxRawErrorBodyBytes bounds the bytes scrubbed from a remote error body.
	maxRawErrorBodyBytes = 4096
)

// APIError is a typed Spark History Server API error. Body is already redacted
// and capped, and is empty for authentication errors, decode failures and
// transport failures.
type APIError struct {
	Kind       ErrorKind
	Operation  string
	StatusCode int
	Body       string

	cause    error
	maxBytes int64
}

// Error renders an actionable, credential-free message.
func (e *APIError) Error() string {
	operation := e.Operation
	if operation == "" {
		operation = "Spark History Server request"
	}

	switch e.Kind {
	case ErrorKindHTTP:
		if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
			return fmt.Sprintf("%s: Spark History Server authentication or authorization failed (HTTP %d); verify the configured credentials and the server ACLs", operation, e.StatusCode)
		}
		if e.Body != "" {
			return fmt.Sprintf("%s: Spark History Server returned HTTP %d: %s", operation, e.StatusCode, e.Body)
		}
		return fmt.Sprintf("%s: Spark History Server returned HTTP %d", operation, e.StatusCode)
	case ErrorKindResponseTooLarge:
		if e.maxBytes > 0 {
			return fmt.Sprintf("%s: response body exceeds %d bytes; narrow the query or increase MaxResponseBytes within the allowed limit", operation, e.maxBytes)
		}
		return fmt.Sprintf("%s: response body exceeds the configured limit; narrow the query or increase MaxResponseBytes within the allowed limit", operation)
	case ErrorKindRedirect:
		return fmt.Sprintf("%s: Spark History Server redirected the request and redirects are not followed; correct the configured SHS URL or reverse-proxy prefix", operation)
	case ErrorKindDecode:
		if e.cause != nil {
			return fmt.Sprintf("%s: failed to decode the Spark History Server response: %s", operation, e.cause.Error())
		}
		return fmt.Sprintf("%s: failed to decode the Spark History Server response", operation)
	default:
		if e.cause != nil {
			return fmt.Sprintf("%s: request to the Spark History Server failed: %s", operation, e.cause.Error())
		}
		return fmt.Sprintf("%s: request to the Spark History Server failed", operation)
	}
}

// Unwrap returns the underlying cause so errors.Is/As keep working for
// cancellation, deadlines and Resty sentinels.
func (e *APIError) Unwrap() error {
	return e.cause
}

// IsHTTPStatus reports whether err is an APIError with the given HTTP status.
func IsHTTPStatus(err error, statusCode int) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Kind == ErrorKindHTTP && apiErr.StatusCode == statusCode
	}
	return false
}

// IsResponseBodyTooLarge reports whether err was caused by Resty's
// uncompressed response body limit.
func IsResponseBodyTooLarge(err error) bool {
	if errors.Is(err, resty.ErrResponseBodyTooLarge) {
		return true
	}
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Kind == ErrorKindResponseTooLarge
}

// scrubber removes configured secrets and common credential patterns from
// remote error text. It never removes the generic operation context.
type scrubber struct {
	secrets []string
}

func newScrubber(config Config) *scrubber {
	secrets := make([]string, 0, 4+2*len(config.Headers))
	if config.Username != "" {
		secrets = append(secrets, config.Username)
	}
	if config.Password != "" {
		secrets = append(secrets, config.Password)
	}
	if config.BearerToken != "" {
		secrets = append(secrets, config.BearerToken, "Bearer "+config.BearerToken)
	}
	if config.Username != "" || config.Password != "" {
		basic := basicAuthValue(config.Username, config.Password)
		secrets = append(secrets, basic, "Basic "+basic)
	}
	for _, value := range config.Headers {
		if value != "" {
			secrets = append(secrets, value)
		}
	}
	return &scrubber{secrets: secrets}
}

// sanitize redacts and caps text for inclusion in an error message.
func (s *scrubber) sanitize(text string) string {
	if text == "" {
		return ""
	}
	if len(text) > maxRawErrorBodyBytes {
		text = text[:maxRawErrorBodyBytes]
	}
	if s != nil {
		text = redact.Literals(redact.Text(text), s.secrets)
	} else {
		text = redact.Text(text)
	}
	return strutil.Truncate(text, maxErrorBodyCharacters, "...(truncated)")
}

// classifyRequestError maps a Resty transport failure to an APIError. The
// context cancellation/deadline cause is preserved through Unwrap.
func (c *Client) classifyRequestError(operation string, err error) *APIError {
	switch {
	case errors.Is(err, resty.ErrResponseBodyTooLarge):
		return &APIError{
			Kind:      ErrorKindResponseTooLarge,
			Operation: operation,
			cause:     err,
			maxBytes:  c.maxResponseBytes,
		}
	case errors.Is(err, resty.ErrAutoRedirectDisabled):
		return &APIError{Kind: ErrorKindRedirect, Operation: operation, cause: err}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return &APIError{Kind: ErrorKindTransport, Operation: operation, cause: err}
	default:
		return &APIError{Kind: ErrorKindTransport, Operation: operation, cause: err}
	}
}

// httpError builds an APIError from a non-2xx response. The raw body is capped
// before its string conversion so a large error body is never fully materialized
// as a string only to be truncated again by sanitize.
func (c *Client) httpError(operation string, statusCode int, body []byte) *APIError {
	apiErr := &APIError{Kind: ErrorKindHTTP, Operation: operation, StatusCode: statusCode}
	if statusCode != http.StatusUnauthorized && statusCode != http.StatusForbidden {
		if len(body) > maxRawErrorBodyBytes {
			body = body[:maxRawErrorBodyBytes]
		}
		apiErr.Body = c.scrub.sanitize(string(body))
	}
	return apiErr
}

// decodeError builds a decode APIError without echoing the payload.
func decodeError(operation string, cause error) *APIError {
	return &APIError{Kind: ErrorKindDecode, Operation: operation, cause: cause}
}

// basicAuthValue returns the base64 form of "username:password".
func basicAuthValue(username, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
}
