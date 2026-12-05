// Port of DSH packages/mcp/mcp-client/src/diagnostic.ts, plus the transport
// failure types of @modelcontextprotocol/client this package translates
// (Go has no SDK; see jsonrpc.go and transport_http.go).

package mcpclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Local failure codes (McpLocalErrorCode).
const (
	CodeConnectionClosed       = "MCP_CONNECTION_CLOSED"
	CodeTimeout                = "MCP_TIMEOUT"
	CodeCredentialsUnavailable = "MCP_CREDENTIALS_UNAVAILABLE"
	CodeCredentialNotFound     = "MCP_CREDENTIAL_NOT_FOUND"
	CodeInstructionsTooLarge   = "MCP_INSTRUCTIONS_TOO_LARGE"
	CodeToolRegistrationFailed = "MCP_TOOL_REGISTRATION_FAILED"
	CodeAuthorizationRequired  = "MCP_AUTHORIZATION_REQUIRED"
	CodeOAuthFailed            = "MCP_OAUTH_FAILED"
)

// Tool/resource failure codes (McpToolErrorCode).
const (
	CodeToolError         = "MCP_TOOL_ERROR"
	CodeUnsupportedTask   = "MCP_UNSUPPORTED_TASK_EXECUTION"
	CodeInvalidResult     = "MCP_INVALID_RESULT"
	CodeServerUnavailable = "MCP_SERVER_UNAVAILABLE"
	CodeRequestFailed     = "MCP_REQUEST_FAILED"
)

// McpLocalError is a local failure whose message contains no expanded
// configuration or upstream text; Code is one of the MCP_* local codes.
type McpLocalError struct {
	*harnesserror.HarnessError
}

// NewMcpLocalError builds a local failure; cause may be nil.
func NewMcpLocalError(message, code string, cause error) *McpLocalError {
	return &McpLocalError{harnesserror.Named("McpLocalError", message, code, cause)}
}

// McpToolError is a failure of one MCP tool or resource request; its message
// may contain upstream text, redacted when the instance resolves credential
// templates.
type McpToolError struct {
	*harnesserror.HarnessError
}

// NewMcpToolError builds a tool/resource failure; cause may be nil.
func NewMcpToolError(message, code string, cause error) *McpToolError {
	return &McpToolError{harnesserror.Named("McpToolError", message, code, cause)}
}

// IsMcpLocalError identifies local failures (McpLocalError and its
// subclasses, matching DSH `instanceof McpLocalError`).
func IsMcpLocalError(err error) (*McpLocalError, bool) {
	var local *McpLocalError
	if errors.As(err, &local) {
		return local, true
	}
	return nil, false
}

// McpAuthorizationRequired is a safe authorization failure with no upstream
// messages or token values (MCP_AUTHORIZATION_REQUIRED).
type McpAuthorizationRequired struct {
	*harnesserror.HarnessError
	// Reason is the McpAuthorizationReason.
	Reason string
}

// NewMcpAuthorizationRequired builds the authorization failure.
func NewMcpAuthorizationRequired(reason string) *McpAuthorizationRequired {
	return &McpAuthorizationRequired{
		HarnessError: harnesserror.Named("McpAuthorizationRequired",
			"MCP OAuth requires authorization: "+reason, CodeAuthorizationRequired, nil),
		Reason: reason,
	}
}

// ProtocolError is a JSON-RPC error object returned by the server.
type ProtocolError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements error.
func (e *ProtocolError) Error() string {
	return fmt.Sprintf("JSON-RPC error %d: %s", e.Code, e.Message)
}

// ConnectionClosedError is a request the client refused because the
// connection generation closed (SDK ErrorCode.ConnectionClosed).
type ConnectionClosedError struct{ Reason error }

// Error implements error.
func (e *ConnectionClosedError) Error() string {
	if e.Reason != nil {
		return "MCP connection closed: " + e.Reason.Error()
	}
	return "MCP connection closed"
}

// RequestTimeoutError is a request that exceeded its deadline (SDK
// ErrorCode.RequestTimeout).
type RequestTimeoutError struct{ Message string }

// Error implements error.
func (e *RequestTimeoutError) Error() string { return e.Message }

// NotConnectedError is a request on a client that never connected (SDK
// ErrorCode.NotConnected).
type NotConnectedError struct{}

// Error implements error.
func (NotConnectedError) Error() string { return "MCP client is not connected" }

// InvalidResultError is a result that violates the MCP result schema (SDK
// ErrorCode.InvalidResult).
type InvalidResultError struct{ Message string }

// Error implements error.
func (e *InvalidResultError) Error() string { return e.Message }

// HTTP status classes the retry/session logic distinguishes.
const (
	// HTTPKindSessionRejected is a POST the server answered 404, or 400 with a
	// body naming the session.
	HTTPKindSessionRejected = "session-rejected"
	// HTTPKindStreamRefused is a refused event-stream GET.
	HTTPKindStreamRefused = "stream-refused"
	// HTTPKindAuthentication is an HTTP 401/403 answer.
	HTTPKindAuthentication = "authentication"
	// HTTPKindOther is any other non-success answer.
	HTTPKindOther = "other"
)

// HTTPError is a non-success HTTP answer of the Streamable HTTP transport.
type HTTPError struct {
	Status int
	Body   string
	Path   string
	Kind   string
}

// Error implements error.
func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d from %s: %s", e.Status, e.Path, e.Body)
}

// classifyHTTP assigns the failure class of one non-success answer.
func classifyHTTP(status int, body, path string) *HTTPError {
	failure := &HTTPError{Status: status, Body: body, Path: path, Kind: HTTPKindOther}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		failure.Kind = HTTPKindAuthentication
	case status == http.StatusNotFound:
		failure.Kind = HTTPKindSessionRejected
	case status == http.StatusBadRequest:
		if sessionRejectionPattern.MatchString(body) {
			failure.Kind = HTTPKindSessionRejected
		}
	}
	return failure
}

// SDK-local error mapping into tool error codes.
func sdkCode(err error) (string, bool) {
	var closed *ConnectionClosedError
	if errors.As(err, &closed) {
		return CodeConnectionClosed, true
	}
	var timeoutErr *RequestTimeoutError
	if errors.As(err, &timeoutErr) {
		return CodeTimeout, true
	}
	var notConnected NotConnectedError
	if errors.As(err, &notConnected) {
		return CodeServerUnavailable, true
	}
	var invalid *InvalidResultError
	if errors.As(err, &invalid) {
		return CodeInvalidResult, true
	}
	return "", false
}

// McpRequestError classifies one failed MCP request. An McpLocalError (such as
// the generation's closure reason) keeps its identity; any other failure
// becomes an McpToolError whose message carries the JSON-RPC or transport
// code. With redact, no cause is attached because the text may contain secret
// values.
func McpRequestError(err error, operation string, redact func(string) string) error {
	if _, ok := IsMcpLocalError(err); ok {
		return err
	}
	code := CodeRequestFailed
	detail := DescribeError(err)
	var protocol *ProtocolError
	var failure *HTTPError
	switch {
	case errors.As(err, &protocol):
		detail = fmt.Sprintf("JSON-RPC error %d: %s", protocol.Code, protocol.Message)
	case errors.As(err, &failure):
		detail = fmt.Sprintf("HTTP %d: %s", failure.Status, failure.Body)
	default:
		if mapped, ok := sdkCode(err); ok {
			code = mapped
			detail = err.Error()
		}
	}
	message := fmt.Sprintf("MCP %s failed: %s", operation, detail)
	if redact != nil {
		return NewMcpToolError(redact(message), code, nil)
	}
	return NewMcpToolError(message, code, err)
}

// OAuthFailure classifies authentication failures without treating ordinary
// forbidden responses as missing authorization.
func OAuthFailure(err error) (*McpAuthorizationRequired, bool) {
	var required *McpAuthorizationRequired
	if errors.As(err, &required) {
		return required, true
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.Kind == HTTPKindAuthentication {
		return NewMcpAuthorizationRequired(ReasonRejected), true
	}
	var oauth *OAuthResponseError
	if errors.As(err, &oauth) && reauthorizationCodes[oauth.Code] {
		return NewMcpAuthorizationRequired(ReasonRejected), true
	}
	return nil, false
}

// OAuthResponseError is an OAuth error response (RFC 6749 §5.2).
type OAuthResponseError struct {
	Code        string
	Description string
	URI         string
}

// Error implements error.
func (e *OAuthResponseError) Error() string {
	text := "OAuth error " + e.Code
	if e.Description != "" {
		text += ": " + e.Description
	}
	return text
}

// OAuth error codes that require a new authorization.
const (
	OAuthInvalidGrant       = "invalid_grant"
	OAuthInvalidClient      = "invalid_client"
	OAuthUnauthorizedClient = "unauthorized_client"
)

var reauthorizationCodes = map[string]bool{
	OAuthInvalidGrant:       true,
	OAuthInvalidClient:      true,
	OAuthUnauthorizedClient: true,
}

// sessionRejectionPattern is the wording servers put in an HTTP 400 body when
// they no longer know the session.
var sessionRejectionPattern = regexp.MustCompile(`(?i)session|not initialized`)

// SessionRejected reports whether the server rejected a POST because it no
// longer knows the Streamable HTTP session: HTTP 404, or HTTP 400 whose body
// names the session.
func SessionRejected(err error) bool {
	var failure *HTTPError
	if !errors.As(err, &failure) {
		return false
	}
	return failure.Kind == HTTPKindSessionRejected
}

// EventStreamRefused reports whether the server refused the event-stream GET.
func EventStreamRefused(err error) bool {
	var failure *HTTPError
	return errors.As(err, &failure) && failure.Kind == HTTPKindStreamRefused
}

// Redacted is the placeholder written in place of a known secret value.
const Redacted = "[redacted]"

// RedactSecrets replaces every occurrence of known secret values, longest
// first so a secret that contains another is replaced whole.
func RedactSecrets(text string, secrets map[string]bool) string {
	values := make([]string, 0, len(secrets))
	for secret := range secrets {
		values = append(values, secret)
	}
	sort.Slice(values, func(i, j int) bool {
		if len(values[i]) != len(values[j]) {
			return len(values[i]) > len(values[j])
		}
		return values[i] < values[j]
	})
	for _, secret := range values {
		text = strings.ReplaceAll(text, secret, Redacted)
	}
	return text
}

// DescribeError flattens an error and its cause chain into `outer, cause:
// inner, …`.
func DescribeError(err error) string {
	if err == nil {
		return "nil"
	}
	var segments []string
	seen := map[error]bool{}
	current := err
	for current != nil && !seen[current] {
		seen[current] = true
		if len(segments) == 0 {
			segments = append(segments, current.Error())
		} else {
			segments = append(segments, segmentOf(current))
		}
		current = errors.Unwrap(current)
	}
	if len(segments) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(segments[0])
	for _, segment := range segments[1:] {
		builder.WriteString(", cause: ")
		builder.WriteString(segment)
	}
	return builder.String()
}

// segmentOf renders one readable chain segment; generic `error` text is noise
// and dropped.
func segmentOf(err error) string {
	name := err.Error()
	if name == "" {
		return "<empty>"
	}
	return name
}

func sortStrings(values []string) { sort.Strings(values) }
