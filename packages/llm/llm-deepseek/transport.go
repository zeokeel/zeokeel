// Port of DSH packages/llm/llm-deepseek/src/transport.ts.
//
// Normalize HTTP and in-band Messages errors into provider-neutral failures.

package llmdeepseek

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// HTTPDoer is the HTTP transport the package sends through (Go-only; DSH
// uses the global fetch).
type HTTPDoer interface {
	Do(request *http.Request) (*http.Response, error)
}

// errRedirect is the failure of a redirected request (fetch `redirect: 'error'`).
var errRedirect = errors.New("fetch failed: unexpected redirect")

// defaultHTTPClient sends through http.DefaultTransport (which
// packages/util/http-proxy replaces with the proxy policy) and refuses
// redirects so credentials never leave the requested origin.
var defaultHTTPClient HTTPDoer = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect },
}

// noRedirect wraps a caller-supplied *http.Client so it refuses redirects too.
func httpClient(doer HTTPDoer) HTTPDoer {
	if doer == nil {
		return defaultHTTPClient
	}
	if client, ok := doer.(*http.Client); ok && client.CheckRedirect == nil {
		copied := *client
		copied.CheckRedirect = func(*http.Request, []*http.Request) error { return errRedirect }
		return &copied
	}
	return doer
}

// ProviderErrorDetail reads only the provider error fields used by bounded
// Files recovery: code, type, and message text.
func ProviderErrorDetail(raw any) string {
	envelope, _ := raw.(map[string]any)
	fields, ok := envelope["error"].(map[string]any)
	if !ok {
		return ""
	}
	parts := []string{}
	for _, key := range []string{"code", "type", "message"} {
		if text, ok := fields[key].(string); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

var numericRetryAfter = regexp.MustCompile(`^\d+(?:\.\d+)?$`)

// now is the wall clock (test hook).
var now = time.Now

// RetryAfterMs is the provider-requested wait, in milliseconds, for an HTTP
// retry: a positive delay for a numeric or HTTP-date Retry-After.
func RetryAfterMs(headers http.Header) *float64 {
	if headers == nil {
		return nil
	}
	values, present := headers[http.CanonicalHeaderKey("retry-after")]
	if !present || len(values) == 0 {
		return nil
	}
	retry := strings.Join(values, ", ")
	delay := math.NaN()
	if numericRetryAfter.MatchString(retry) {
		if seconds, err := strconv.ParseFloat(retry, 64); err == nil {
			delay = seconds * 1000
		}
	} else if at, err := http.ParseTime(retry); err == nil {
		delay = float64(at.UnixMilli() - now().UnixMilli())
	}
	if math.IsNaN(delay) || math.IsInf(delay, 0) || delay <= 0 {
		return nil
	}
	return &delay
}

// ProviderError classifies a provider error without trusting arbitrary
// response fields. raw is the decoded response or in-band error event; status
// is nil for an in-band stream error.
func ProviderError(raw any, status *int, headers http.Header) *llm.LlmError {
	envelope, _ := raw.(map[string]any)
	fields, _ := envelope["error"].(map[string]any)
	message, ok := fields["message"].(string)
	if !ok {
		label := "stream error"
		if status != nil {
			label = strconv.Itoa(*status)
		}
		message = fmt.Sprintf("DeepSeek Messages request failed (%s)", label)
	}
	errorType, _ := fields["type"].(string)
	code, _ := fields["code"].(string)
	detail := errorType + " " + code + " " + message
	is := func(value int) bool { return status != nil && *status == value }
	var failure string
	switch {
	case is(401) || is(403) || errorType == "authentication_error" || errorType == "permission_error":
		failure = "AUTH"
	case llm.IsQuotaExceededError(detail) || is(402):
		failure = "QUOTA"
	case is(429) || errorType == "rate_limit_error":
		failure = "RATE_LIMIT"
	case llm.IsContextWindowExceededError(detail):
		failure = llm.ContextWindowExceededCode
	case is(400) || is(413) || errorType == "invalid_request_error":
		failure = "INVALID_REQUEST"
	case (status != nil && *status >= 500) || errorType == "api_error" || errorType == "overloaded_error":
		failure = "SERVER"
	case status == nil:
		failure = "SERVER"
	default:
		failure = fmt.Sprintf("HTTP_%d", *status)
	}
	options := &llm.LlmErrorOptions{ProviderRetryAfterMs: RetryAfterMs(headers)}
	if status != nil {
		options.Status = ptr(*status)
	}
	for _, name := range []string{"request-id", "x-request-id", "x-deepseek-request-id"} {
		if id := headers.Get(name); id != "" {
			options.RequestID = llm.ProviderRequestID(id)
			break
		}
	}
	return llm.NewLlmError(message, failure, options)
}
