// Port of DSH packages/web/web-fetch-http/src/provider.ts.
//
// Bounded HTTP(S) retrieval for `ctx.web`: validates URLs, follows only
// same-origin redirects, enforces time and size limits, classifies and
// decodes text, and leaves presentation to `@deepseek-ai/dsh-tool-web`.
// Requests carry no browser cookies or ambient credentials.

package webfetchhttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

// HttpFetchLimits are the resolved provider limits (the plugin's schemastery
// Config supplies defaults).
type HttpFetchLimits struct {
	// MaxResponseBytes is the maximum response body size in bytes.
	MaxResponseBytes float64
	// MaxBodyChars is the maximum decoded body length in characters (UTF-16
	// code units, as DSH `string.length`).
	MaxBodyChars float64
	// TimeoutMs is the default fetch timeout in milliseconds.
	TimeoutMs float64
	// MaxRedirects is the maximum number of (same-origin) redirect hops.
	MaxRedirects int
	// UserAgent is the `User-Agent` header sent on every request.
	UserAgent string
}

// LocalFetchProviderID is the stable id this provider registers under.
const LocalFetchProviderID = "http"

// description is the picker description: what this provider suits and what
// it costs or cannot do.
var description = packageDescription()

// HttpFetchProvider is the anonymous HTTP(S) fetch provider.
type HttpFetchProvider struct {
	limits HttpFetchLimits
	client *http.Client
}

var _ web.WebFetchProvider = (*HttpFetchProvider)(nil)
var _ web.Described = (*HttpFetchProvider)(nil)

// NewHttpFetchProvider builds the provider over resolved limits. Requests go
// through the process default transport (http.DefaultTransport, read per
// request), which applies the installed proxy policy (DSH: undici's global
// dispatcher).
func NewHttpFetchProvider(limits HttpFetchLimits) *HttpFetchProvider {
	return &HttpFetchProvider{limits: limits, client: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// ID implements web.WebFetchProvider.
func (*HttpFetchProvider) ID() string { return LocalFetchProviderID }

// Description implements web.Described.
func (*HttpFetchProvider) Description() web.LocalizedText { return description }

// Available: no credentials to check — an anonymous fetcher is always usable.
func (*HttpFetchProvider) Available() bool { return true }

// Fetch implements web.WebFetchProvider.
func (p *HttpFetchProvider) Fetch(signal context.Context, request web.WebFetchRequest) (web.WebFetchResult, error) {
	if signal == nil {
		signal = context.Background()
	}
	if signal.Err() != nil {
		return web.WebFetchResult{}, webError("web fetch aborted", "WEB_ABORTED", nil)
	}
	// One signal stops both the request and body read. The deadline's
	// TimeoutReason later distinguishes this provider's timeout from caller or
	// outer-deadline cancellation.
	d, err := timeout.NewDeadline(signal, p.limits.TimeoutMs, "WEB_FETCH_TIMEOUT")
	if err != nil {
		return web.WebFetchResult{}, err
	}
	defer d.Dispose()
	return p.followAndRead(request.URL, d.Signal)
}

// followAndRead follows same-origin redirects up to the hop cap, then reads
// the final response.
func (p *HttpFetchProvider) followAndRead(initialURL string, signal context.Context) (web.WebFetchResult, error) {
	currentURL, err := ValidateFetchURL(initialURL)
	if err != nil {
		return web.WebFetchResult{}, err
	}
	redirectsFollowed := 0
	for {
		response, err := p.requestOnce(currentURL, signal)
		if err != nil {
			return web.WebFetchResult{}, err
		}
		if !isRedirectStatus(response.StatusCode) {
			return p.readBody(response, currentURL, signal)
		}
		// Enforce the redirect budget before validating the next hop.
		if redirectsFollowed >= p.limits.MaxRedirects {
			response.Body.Close()
			return web.WebFetchResult{}, webError(fmt.Sprintf("exceeded the maximum of %d redirects", p.limits.MaxRedirects), "WEB_REDIRECT_BLOCKED", nil)
		}
		location, ok := response.Header["Location"]
		if !ok || len(location) == 0 {
			// A redirect status with no Location is not a usable resource.
			// Close the (possibly streaming) body so no socket leaks.
			response.Body.Close()
			return web.WebFetchResult{}, webError(fmt.Sprintf("redirect response (HTTP %d) without a Location header", response.StatusCode), "WEB_PROVIDER_ERROR", nil)
		}
		// Re-validate the target against the same transport hygiene a direct
		// request gets: a redirect must not be a back door to a credentialed,
		// non-http(s), or over-long URL.
		validated, err := redirectTarget(location[0], currentURL)
		response.Body.Close()
		if err != nil {
			return web.WebFetchResult{}, err
		}
		currentURL = validated
		redirectsFollowed++
	}
}

func redirectTarget(location string, current *url.URL) (*url.URL, error) {
	target, err := resolveRedirect(location, current)
	if err != nil {
		return nil, err
	}
	validated, err := ValidateFetchURL(target.String())
	if err != nil {
		return nil, err
	}
	if !IsSameOrigin(validated, current) {
		return nil, webError(fmt.Sprintf("cross-origin redirect to %s is not followed automatically; retry against that URL directly", origin(validated)), "WEB_REDIRECT_BLOCKED", nil)
	}
	return validated, nil
}

// requestOnce sends one GET through the process-wide transport, which
// applies the installed proxy policy.
func (p *HttpFetchProvider) requestOnce(u *url.URL, signal context.Context) (*http.Response, error) {
	request, err := http.NewRequestWithContext(signal, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, translateAbortOrNetwork(err, signal)
	}
	request.Header.Set("User-Agent", p.limits.UserAgent)
	request.Header.Set("Accept", "text/html,application/xhtml+xml,text/*;q=0.9,application/json;q=0.8")
	response, err := p.client.Do(request)
	if err != nil {
		return nil, translateAbortOrNetwork(err, signal)
	}
	return response, nil
}

// readBody reads, byte-caps, classifies, and decodes the final response body.
func (p *HttpFetchProvider) readBody(response *http.Response, finalURL *url.URL, signal context.Context) (web.WebFetchResult, error) {
	contentType, hasContentType := headerValue(response.Header, "Content-Type")
	kind := ""
	if hasContentType {
		kind = ClassifyContentType(contentType)
	}
	if kind == "" {
		response.Body.Close()
		shown := contentType
		if !hasContentType {
			shown = "unknown"
		}
		return web.WebFetchResult{}, webError(fmt.Sprintf("unsupported content type %q", shown), "WEB_UNSUPPORTED_CONTENT_TYPE", nil)
	}
	// Reject unsupported declarations before reading, releasing the response stream.
	charset, declared := ParseCharset(contentType)
	decoder, err := DecoderForCharset(charset, declared)
	if err != nil {
		response.Body.Close()
		return web.WebFetchResult{}, err
	}
	data, truncatedByBytes, err := p.readCapped(response, signal)
	if err != nil {
		return web.WebFetchResult{}, err
	}
	// Only a real byte-cap truncation permits an incomplete UTF-8 suffix.
	decoded, err := decoder.Decode(data, decoder.Fatal && truncatedByBytes)
	if err != nil {
		return web.WebFetchResult{}, webError("response body is not valid UTF-8 for the malformed charset declaration", "WEB_UNSUPPORTED_CONTENT_TYPE", err)
	}
	content, truncatedByChars := cutChars(decoded, p.limits.MaxBodyChars)
	return web.WebFetchResult{
		URL:        finalURL.String(),
		StatusCode: response.StatusCode,
		Body:       web.WebFetchBody{Kind: kind, Content: content},
		Truncated:  truncatedByBytes || truncatedByChars,
	}, nil
}

// readCapped reads the response stream up to MaxResponseBytes. A
// Content-Length over the cap rejects immediately with WEB_FETCH_TOO_LARGE; a
// stream that grows past the cap is cut short (truncatedByBytes) rather than
// rejected, so a server that under-reports still yields a bounded usable body.
func (p *HttpFetchProvider) readCapped(response *http.Response, signal context.Context) ([]byte, bool, error) {
	defer response.Body.Close()
	if declared, ok := headerValue(response.Header, "Content-Length"); ok {
		length := jsNumber(declared)
		if !math.IsNaN(length) && !math.IsInf(length, 0) && length > p.limits.MaxResponseBytes {
			return nil, false, webError(fmt.Sprintf("response exceeds the maximum of %s bytes", formatNumber(p.limits.MaxResponseBytes)), "WEB_FETCH_TOO_LARGE", nil)
		}
	}
	maxBytes := int64(p.limits.MaxResponseBytes)
	var data []byte
	buffer := make([]byte, 32*1024)
	for {
		n, err := response.Body.Read(buffer)
		if n > 0 {
			remaining := maxBytes - int64(len(data))
			// Only DROPPED bytes count as truncation: a chunk that exactly
			// fills the remaining capacity keeps all its bytes and the read
			// goes on to observe EOF.
			if int64(n) > remaining {
				data = append(data, buffer[:remaining]...)
				return data, true, nil
			}
			data = append(data, buffer[:n]...)
		}
		if errors.Is(err, io.EOF) {
			return data, false, nil
		}
		if err != nil {
			return nil, false, translateAbortOrNetwork(err, signal)
		}
	}
}

func headerValue(header http.Header, name string) (string, bool) {
	values, ok := header[http.CanonicalHeaderKey(name)]
	if !ok || len(values) == 0 {
		return "", false
	}
	// Fetch `headers.get` joins repeated values with ", ".
	return strings.Join(values, ", "), true
}

// jsNumber is JS `Number(string)` for a header value.
func jsNumber(value string) float64 {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return math.NaN()
	}
	return parsed
}

func formatNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

// cutChars keeps at most limit UTF-16 code units of s. A surrogate pair that
// would straddle the cut is dropped whole (Go strings cannot hold the lone
// high surrogate JS would keep).
func cutChars(s string, limit float64) (string, bool) {
	units := 0.0
	for i, r := range s {
		size := float64(utf16.RuneLen(r))
		if units+size > limit {
			return s[:i], true
		}
		units += size
	}
	return s, false
}

// isRedirectStatus: HTTP redirect status codes that carry a `Location`.
func isRedirectStatus(status int) bool {
	return status == 301 || status == 302 || status == 303 || status == 307 || status == 308
}

// resolveRedirect resolves a (possibly relative) Location against the
// current URL.
func resolveRedirect(location string, base *url.URL) (*url.URL, error) {
	reference, err := url.Parse(location)
	if err != nil {
		return nil, webError(fmt.Sprintf("invalid redirect Location %q", location), "WEB_PROVIDER_ERROR", err)
	}
	return base.ResolveReference(reference), nil
}

// translateAbortOrNetwork translates a request or body-read error into a
// WebError, classified by the deadline signal rather than the error value:
// our TimeoutReason means our timeout fired (WEB_FETCH_TIMEOUT); any other
// cancellation is WEB_ABORTED; an error with the signal not cancelled is a
// transport failure, classified by ClassifyTransportFailure.
func translateAbortOrNetwork(err error, signal context.Context) *web.WebError {
	if reason := timeout.TimeoutOf(signal, "WEB_FETCH_TIMEOUT"); reason != nil {
		return webError("web fetch timed out", "WEB_FETCH_TIMEOUT", reason)
	}
	if signal.Err() != nil {
		return webError("web fetch aborted", "WEB_ABORTED", err)
	}
	failure := ClassifyTransportFailure(err)
	return webError("web fetch failed: "+failure.Message, failure.Code, err)
}
