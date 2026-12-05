// Port of DSH packages/account/deepseek-account/src/protocol.ts.
//
// Validated platform HTTP messages and restricted browser destinations.

package deepseekaccount

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// AccountTokenHeader is the request header carrying the account token on
// every request the token authenticates.
const AccountTokenHeader = "x-dsh-auth-token"

// PlatformAuthError is a protocol error exposing a stable code, never a
// response body or authorization URL.
type PlatformAuthError struct {
	Code SignInErrorCode
	// unauthorized marks DSH's AccountUnauthorizedError subclass: an
	// authenticated Platform request was rejected with HTTP 401 or code 40003.
	unauthorized bool
}

// NewPlatformAuthError builds a PlatformAuthError with code.
func NewPlatformAuthError(code SignInErrorCode) *PlatformAuthError {
	return &PlatformAuthError{Code: code}
}

// NewAccountUnauthorizedError builds DSH's AccountUnauthorizedError
// (code `expired`).
func NewAccountUnauthorizedError() *PlatformAuthError {
	return &PlatformAuthError{Code: ErrorExpired, unauthorized: true}
}

func (e *PlatformAuthError) Error() string { return "account: " + e.Code }

// ErrorCode implements the shared coded-error shape.
func (e *PlatformAuthError) ErrorCode() string { return e.Code }

// IsAccountUnauthorized reports whether err is DSH's AccountUnauthorizedError.
func IsAccountUnauthorized(err error) bool {
	var platform *PlatformAuthError
	return errors.As(err, &platform) && platform.unauthorized
}

func platformAuthCode(err error) (SignInErrorCode, bool) {
	var platform *PlatformAuthError
	if errors.As(err, &platform) {
		return platform.Code, true
	}
	return "", false
}

// diagnostics is DSH's `console.error(message, fields)`; tests replace it.
var diagnostics = func(message string, fields map[string]any) {
	encoded, _ := json.Marshal(fields)
	fmt.Fprintln(os.Stderr, message, string(encoded))
}

var diagnosticsMu sync.Mutex

func reportError(message string, fields map[string]any) {
	diagnosticsMu.Lock()
	report := diagnostics
	diagnosticsMu.Unlock()
	report(message, fields)
}

// ---- WHATWG URL helpers -------------------------------------------------

// parseURL is `new URL(value)` for the absolute URLs this package handles.
func parseURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Opaque != "" && (u.Scheme == "http" || u.Scheme == "https") {
		return nil, fmt.Errorf("Invalid URL")
	}
	if (u.Scheme == "http" || u.Scheme == "https") && u.Host == "" {
		return nil, fmt.Errorf("Invalid URL")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

var defaultPorts = map[string]string{"http": "80", "https": "443"}

// urlHostname is WHATWG `url.hostname` (IPv6 keeps its brackets).
func urlHostname(u *url.URL) string {
	host := u.Hostname()
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// urlHost is WHATWG `url.host`: hostname plus a non-default port.
func urlHost(u *url.URL) string {
	host := urlHostname(u)
	if port := u.Port(); port != "" && port != defaultPorts[u.Scheme] {
		if n, err := strconv.Atoi(port); err == nil {
			port = strconv.Itoa(n)
		}
		host += ":" + port
	}
	return host
}

// urlOrigin is WHATWG `url.origin` for http(s); "null" otherwise.
func urlOrigin(u *url.URL) string {
	if u.Scheme != "http" && u.Scheme != "https" {
		return "null"
	}
	return u.Scheme + "://" + urlHost(u)
}

// urlPathname is WHATWG `url.pathname` for special schemes.
func urlPathname(u *url.URL) string {
	path := u.EscapedPath()
	if path == "" {
		return "/"
	}
	return path
}

// urlSearch is WHATWG `url.search`.
func urlSearch(u *url.URL) string {
	if u.RawQuery == "" {
		return ""
	}
	return "?" + u.RawQuery
}

func urlHasCredentials(u *url.URL) bool {
	if u.User == nil {
		return false
	}
	password, _ := u.User.Password()
	return u.User.Username() != "" || password != ""
}

func urlHasHash(u *url.URL) bool { return u.Fragment != "" || u.RawFragment != "" }

// urlHref is WHATWG `url.href` for an http(s) URL.
func urlHref(u *url.URL) string {
	href := u.Scheme + "://"
	if urlHasCredentials(u) {
		href += u.User.String() + "@"
	}
	href += urlHost(u) + urlPathname(u) + urlSearch(u)
	if urlHasHash(u) {
		href += "#" + u.EscapedFragment()
	}
	return href
}

func isLoopbackName(hostname string) bool {
	switch hostname {
	case "localhost", "127.0.0.1", "[::1]":
		return true
	}
	return false
}

// PlatformOrigin accepts HTTPS platform endpoints, or explicitly configured
// loopback development HTTP, and returns the normalized origin.
func PlatformOrigin(value string, allowLoopbackHTTP bool, field string) (string, error) {
	u, err := parseURL(value)
	if err != nil {
		return "", err
	}
	loopback := isLoopbackName(urlHostname(u))
	if urlHasCredentials(u) || urlPathname(u) != "/" || u.RawQuery != "" || urlHasHash(u) ||
		!(u.Scheme == "https" || (allowLoopbackHTTP && loopback && u.Scheme == "http")) {
		return "", fmt.Errorf("account: %s must be an HTTPS origin or explicitly enabled loopback HTTP origin", field)
	}
	return urlOrigin(u), nil
}

// BrowserURL validates a platform-owned browser destination without
// forwarding arbitrary URLs: it must be on the configured origin (or any
// HTTPS origin when rewriteOrigin maps validated pages to the configured
// development origin) at the fixed path.
func BrowserURL(value, origin, path string, rewriteOrigin bool) (string, error) {
	u, err := parseURL(value)
	if err != nil {
		reportError("[deepseek-account] browser URL rejected", map[string]any{"path": path, "reason": "invalid-url"})
		return "", NewPlatformAuthError(ErrorProtocol)
	}
	allowedOrigin := urlOrigin(u) == origin || (rewriteOrigin && u.Scheme == "https")
	if !allowedOrigin || urlPathname(u) != path || urlHasCredentials(u) || urlHasHash(u) {
		reportError("[deepseek-account] browser URL rejected", map[string]any{
			"path": path, "originMismatch": !allowedOrigin, "pathMismatch": urlPathname(u) != path,
			"hasCredentials": urlHasCredentials(u), "hasFragment": urlHasHash(u),
		})
		return "", NewPlatformAuthError(ErrorProtocol)
	}
	if rewriteOrigin {
		return origin + urlPathname(u) + urlSearch(u), nil
	}
	return urlHref(u), nil
}

var reservedHeaders = map[string]bool{
	"authorization": true, AccountTokenHeader: true, "host": true, "content-length": true,
	"transfer-encoding": true, "connection": true, "content-type": true,
}

// isHeaderToken is the Fetch `header name` production (RFC 7230 token).
func isHeaderToken(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r > 0x7e || r <= 0x20 || strings.ContainsRune("\"(),/:;<=>?@[\\]{}", r) {
			return false
		}
	}
	return true
}

// normalizeHeaderValue is the Fetch header value normalization and check:
// strip leading/trailing HTTP whitespace; reject NUL, CR, LF.
func normalizeHeaderValue(value string) (string, bool) {
	value = strings.Trim(value, " \t\r\n")
	if strings.ContainsAny(value, "\x00\r\n") {
		return "", false
	}
	return value, true
}

// PlatformHeaders validates Host-only deployment headers without exposing
// their values in diagnostics; authorization, routing and framing remain
// provider-owned. Names are lowercased (Fetch `Headers`).
func PlatformHeaders(values map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for name, value := range values {
		key := strings.ToLower(name)
		if reservedHeaders[key] {
			return nil, errors.New("account: requestHeaders contains a reserved or duplicate header")
		}
		if _, duplicate := out[key]; duplicate {
			return nil, errors.New("account: requestHeaders contains a reserved or duplicate header")
		}
		normalized, ok := normalizeHeaderValue(value)
		if !ok || !isHeaderToken(name) {
			return nil, errors.New("account: requestHeaders contains an invalid header")
		}
		out[key] = normalized
	}
	return out, nil
}

// ---- requests -----------------------------------------------------------

// errRequestTimeout is the cause of a request deadline (DSH TimeoutError).
var errRequestTimeout = errors.New("TimeoutError: The operation was aborted due to timeout")

// withTimeout is `AbortSignal.any([signal, AbortSignal.timeout(ms)])`.
func withTimeout(parent context.Context, ms float64) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(parent, msDuration(ms), errRequestTimeout)
}

// httpClient is the Platform HTTP client; redirects are failures
// (`redirect: 'error'`). Tests may replace it.
var httpClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect") },
	Transport: &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{}).DialContext,
	},
}

// requestPlatform posts one auth-api request and returns the successful
// business payload, validated by its caller.
func requestPlatform(ctx context.Context, origin, method string, body any, headers map[string]string) (json.RawMessage, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	all := cloneHeaders(headers)
	all["content-type"] = "application/json"
	return platformRequest(ctx, http.MethodPost, origin+"/auth-api/v0/dsh/"+method, all, encoded)
}

// Platform account endpoints read with the grant.
const (
	pathCurrentUser = "/auth-api/v0/users/current"
	pathUserSummary = "/api/v0/users/get_user_summary"
)

// requestAccount fetches a fixed Platform account endpoint with the grant
// kept in Host request headers.
func requestAccount(ctx context.Context, origin, path, token string, headers map[string]string) (json.RawMessage, error) {
	return platformRequest(ctx, http.MethodGet, origin+path, accountHeaders(headers, token), nil)
}

// requestNotifications reads unconsumed account notifications in server order.
func requestNotifications(ctx context.Context, origin, token string, headers map[string]string) (json.RawMessage, error) {
	return platformRequest(ctx, http.MethodGet, origin+"/api/v0/users/notifications/list", accountHeaders(headers, token), nil)
}

// requestNotificationContent reads localized notification content,
// including a consumed notification.
func requestNotificationContent(ctx context.Context, origin, token string, id AccountNotificationID, headers map[string]string) (json.RawMessage, error) {
	return platformRequest(ctx, http.MethodGet, origin+"/api/v0/users/notifications/content?id="+encodeURIComponent(id), accountHeaders(headers, token), nil)
}

// requestNotificationEvent reports an account notification interaction.
func requestNotificationEvent(ctx context.Context, origin, token string, id AccountNotificationID, event AccountNotificationEvent, headers map[string]string) (json.RawMessage, error) {
	all := accountHeaders(headers, token)
	all["content-type"] = "application/json"
	body, _ := json.Marshal(struct {
		NotificationID string `json:"notification_id"`
		Type           string `json:"type"`
	}{id, event})
	return platformRequest(ctx, http.MethodPost, origin+"/api/v0/users/notifications/events", all, body)
}

// accountHeaders: the grant is provider-owned; deployment requestHeaders
// cannot override it or the client identity.
func accountHeaders(headers map[string]string, token string) map[string]string {
	all := cloneHeaders(headers)
	all[AccountTokenHeader] = token
	return all
}

// logoutAccount ends the Platform session using its logout endpoint.
func logoutAccount(ctx context.Context, origin, token string, headers map[string]string) error {
	_, err := platformRequest(ctx, http.MethodPost, origin+"/auth-api/v0/users/logout", accountHeaders(headers, token), nil)
	return err
}

func cloneHeaders(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers)+2)
	for name, value := range headers {
		out[name] = value
	}
	return out
}

// encodeURIComponent is the ECMAScript function of the same name.
func encodeURIComponent(value string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	var b strings.Builder
	for _, c := range []byte(value) {
		if strings.IndexByte(unreserved, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// callerCancelled: caller cancellation stays silent; timeout aborts remain
// failures.
func callerCancelled(ctx context.Context) bool {
	return ctx.Err() != nil && !errors.Is(context.Cause(ctx), errRequestTimeout)
}

func hasTokenHeader(headers map[string]string) bool {
	for name := range headers {
		if strings.EqualFold(name, AccountTokenHeader) {
			return true
		}
	}
	return false
}

const maxResponseBytes = 65_536

func platformRequest(ctx context.Context, method, target string, headers map[string]string, body []byte) (json.RawMessage, error) {
	path := target
	if u, err := url.Parse(target); err == nil {
		path = urlPathname(u)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		if !callerCancelled(ctx) {
			reportError("[deepseek-account] request failed", map[string]any{"path": path, "errorCode": ErrorNoResponse, "aborted": ctx.Err() != nil})
		}
		return nil, NewPlatformAuthError(ErrorNoResponse)
	}
	for name, value := range headers {
		request.Header[http.CanonicalHeaderKey(name)] = []string{value}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		if !callerCancelled(ctx) {
			reportError("[deepseek-account] request failed", map[string]any{"path": path, "errorCode": ErrorNoResponse, "aborted": ctx.Err() != nil})
		}
		return nil, NewPlatformAuthError(ErrorNoResponse)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized && hasTokenHeader(headers) {
		if !callerCancelled(ctx) {
			reportError("[deepseek-account] request failed", map[string]any{"path": path, "status": response.StatusCode, "errorCode": ErrorExpired})
		}
		return nil, NewAccountUnauthorizedError()
	}
	if response.StatusCode < 200 || response.StatusCode > 299 || response.StatusCode == http.StatusNoContent ||
		response.StatusCode == http.StatusResetContent || method == http.MethodHead {
		if !callerCancelled(ctx) {
			reportError("[deepseek-account] request failed", map[string]any{"path": path, "status": response.StatusCode, "errorCode": ErrorNetwork})
		}
		return nil, NewPlatformAuthError(ErrorNetwork)
	}
	stage := "read-body"
	var codes *responseCodes
	var issues []issue
	value, failure := func() (json.RawMessage, error) {
		data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
		if err != nil {
			return nil, NewPlatformAuthError(ErrorProtocol)
		}
		if len(data) > maxResponseBytes {
			stage = "body-limit"
			return nil, NewPlatformAuthError(ErrorProtocol)
		}
		stage = "parse-json"
		var payload json.RawMessage
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, NewPlatformAuthError(ErrorProtocol)
		}
		codes = parseResponseCodes(payload)
		if fields, ok := object(payload); ok && hasTokenHeader(headers) {
			if code, ok := number(fields["code"]); ok && code == 40003 {
				return nil, NewAccountUnauthorizedError()
			}
		}
		stage = "envelope"
		bizCode, bizData, envelopeIssues := parseEnvelope(payload)
		if envelopeIssues != nil {
			issues = envelopeIssues
			return nil, NewPlatformAuthError(ErrorProtocol)
		}
		stage = "business-code"
		if bizCode != 0 {
			// Business failures use the existing generic failure UI; backend
			// messages stay Host-only.
			return nil, NewPlatformAuthError(ErrorProtocol)
		}
		return bizData, nil
	}()
	if failure != nil {
		if !callerCancelled(ctx) {
			fields := map[string]any{"path": path, "status": response.StatusCode, "stage": stage}
			if codes != nil {
				fields["code"] = codes.code
				if codes.bizCode != nil {
					fields["bizCode"] = *codes.bizCode
				}
			}
			if issues != nil {
				fields["issues"] = issues
			}
			code, _ := platformAuthCode(failure)
			fields["errorCode"] = code
			reportError("[deepseek-account] response rejected", fields)
		}
		return nil, failure
	}
	return value, nil
}

type responseCodes struct {
	code    int64
	bizCode *int64
}

// parseResponseCodes is the diagnostic `{code: int, data?: {biz_code: int}}`.
func parseResponseCodes(payload json.RawMessage) *responseCodes {
	fields, ok := object(payload)
	if !ok {
		return nil
	}
	code, ok := integer(fields["code"])
	if !ok {
		return nil
	}
	out := &responseCodes{code: code}
	if raw, present := fields["data"]; present {
		data, ok := object(raw)
		if !ok {
			return nil
		}
		bizCode, ok := integer(data["biz_code"])
		if !ok {
			return nil
		}
		out.bizCode = &bizCode
	}
	return out
}

// parseEnvelope is `{code: 0, data: {biz_code: int, biz_data: unknown}}`.
func parseEnvelope(payload json.RawMessage) (int64, json.RawMessage, []issue) {
	var issues []issue
	fields, ok := object(payload)
	if !ok {
		return 0, nil, []issue{{Path: []any{}, Code: "invalid_type"}}
	}
	if code, ok := number(fields["code"]); !ok || code != 0 {
		issues = append(issues, issue{Path: []any{"code"}, Code: "invalid_value"})
	}
	data, ok := object(fields["data"])
	if !ok {
		issues = append(issues, issue{Path: []any{"data"}, Code: "invalid_type"})
		return 0, nil, issues
	}
	bizCode, ok := integer(data["biz_code"])
	if !ok {
		issueCode := "invalid_type"
		if _, isNumber := number(data["biz_code"]); isNumber {
			issueCode = "invalid_type"
		}
		issues = append(issues, issue{Path: []any{"data", "biz_code"}, Code: issueCode})
	}
	if issues != nil {
		return 0, nil, issues
	}
	return bizCode, data["biz_data"], nil
}

// LoginOrigin accepts a browser-accessible loopback HTTP origin with an
// explicit port for local or SSH-forwarded login; remote domains and
// path-based proxies are unsupported.
func LoginOrigin(value string) (string, error) {
	u, err := parseURL(value)
	if err != nil {
		return "", NewPlatformAuthError(ErrorProtocol)
	}
	match := loginOriginPattern.FindStringSubmatch(value)
	if match == nil {
		return "", NewPlatformAuthError(ErrorProtocol)
	}
	port, err := strconv.ParseFloat(match[1], 64)
	if err != nil || port == 0 || port > math.MaxUint16 || u.Scheme != "http" || !isLoopbackName(urlHostname(u)) ||
		urlHasCredentials(u) || urlPathname(u) != "/" || u.RawQuery != "" || urlHasHash(u) {
		return "", NewPlatformAuthError(ErrorProtocol)
	}
	return u.Scheme + "://" + urlHostname(u) + ":" + strconv.FormatFloat(port, 'f', -1, 64), nil
}

var loginOriginPattern = regexp.MustCompile(`(?i)^http://(?:localhost|127\.0\.0\.1|\[::1\]):([0-9]+)/?$`)
