// Port of DSH packages/web/web-deepseek-api/src/transport.ts.
//
// Authentication and redirect-rejecting transport shared by the Search and
// Fetch API providers in this package.

package webdeepseekapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

const userAgent = "deepseek-harness/0.0.1"

// SourceMisconfigured is the Kind of a source whose settings do not resolve.
const SourceMisconfigured = "misconfigured"

// DeepSeekWebAuthSource is one credential an operation can send, bound to the
// endpoint it is sent to: a credential kind `ctx.deepseekAuth` bound to the
// operation's endpoint (Kind `account` / `api-key`, with Configured and
// Resolve), or a misconfigured source (Kind SourceMisconfigured, with
// Message) that fails the operation with WEB_PROVIDER_MISCONFIGURED.
type DeepSeekWebAuthSource struct {
	Kind string
	// Endpoint is the absolute URL the credential is sent to.
	Endpoint string
	// Reference (API key only) is the reference the key is read under.
	Reference string
	// Message is the model-facing diagnostic of a misconfigured source.
	Message string
	// Configured answers presence without validating the credential.
	Configured func() (bool, error)
	// Resolve releases the request headers per use; nil when none is
	// configured. Read failures fail.
	Resolve func(signal context.Context) (*deepseekauth.DeepSeekAuthorization, error)
}

// CandidateSource is the source of one `ctx.deepseekAuth` candidate.
func CandidateSource(candidate deepseekauth.DeepSeekAuthCandidate) DeepSeekWebAuthSource {
	return DeepSeekWebAuthSource{
		Kind: candidate.Kind, Endpoint: candidate.Endpoint, Reference: string(candidate.Reference),
		Configured: candidate.Configured, Resolve: candidate.Resolve,
	}
}

// DeepSeekWebAuth is the credentials of one operation in the order the caller
// chose. The operation reads them in order and sends one request with the
// first that is present; a later source is not read once an earlier one is
// present, fails to read, or is misconfigured. Request failures never move to
// another source.
type DeepSeekWebAuth struct {
	// Sources are the candidate credentials, first preferred.
	Sources []DeepSeekWebAuthSource
	// MissingCredentialMessage is the WEB_PROVIDER_CREDENTIAL_MISSING
	// diagnostic; "" uses a generic missing-credential message.
	MissingCredentialMessage string
}

// DeepSeekWebGuidance is the user-owned endpoint settings named by dispatch
// failures.
type DeepSeekWebGuidance struct {
	// Subject is the capability whose endpoint failed: `Search` or `Fetch`.
	Subject string
	// Plugin is the plugin configuration namespace.
	Plugin string
	// Custom is whether the endpoint is the capability's own base URL rather
	// than one derived from a model route.
	Custom bool
	// BaseURLField is the configuration field of the capability's own base URL.
	BaseURLField string
	// APIKeyEnvField is the configuration field of its own credential reference.
	APIKeyEnvField string
}

// deepSeekWebRequest is one fully resolved web API request.
type deepSeekWebRequest[T any] struct {
	// body is the JSON request body.
	body any
	// headers are protocol headers without credentials.
	headers map[string]string
	// decode validates and projects the response.
	decode func(payload any) (T, error)
	// guidance is the endpoint recovery settings.
	guidance DeepSeekWebGuidance
	// recordRequest records model input before dispatch; an error prevents
	// dispatch.
	recordRequest func(endpoint string) error
	// waitToSend waits for permission to send after credentials resolve; an
	// error prevents dispatch.
	waitToSend func(signal context.Context) error
}

// HasDeepSeekWebCredential checks synchronously whether an operation has a
// source to try, without reading credentials.
func HasDeepSeekWebCredential(auth DeepSeekWebAuth) bool { return len(auth.Sources) > 0 }

// IsDeepSeekWebAuthReady checks whether an operation would find a
// credential, reading the sources in dispatch order. A misconfigured source
// or a failed read answers false without reading later sources.
func IsDeepSeekWebAuthReady(auth DeepSeekWebAuth) bool {
	for _, source := range auth.Sources {
		if source.Kind == SourceMisconfigured {
			return false
		}
		if source.Configured == nil {
			continue
		}
		configured, err := source.Configured()
		if err != nil {
			// The operation fails on this read before it tries another source.
			return false
		}
		if configured {
			return true
		}
	}
	return false
}

// isRecord narrows a remote JSON object.
func isRecord(value any) (map[string]any, bool) {
	record, ok := value.(map[string]any)
	return record, ok && record != nil
}

// invalidResponse reports malformed upstream JSON without embedding response
// content.
func invalidResponse() *web.WebError {
	return web.NewWebError("DeepSeek returned an invalid response body", "WEB_PROVIDER_ERROR")
}

var errRedirect = errors.New("unexpected redirect")

// client rejects every redirect before contacting Location; its nil
// Transport reads http.DefaultTransport per request (proxy-aware).
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect }}

// dispatchDeepSeekWeb dispatches one operation using a single settings and
// credential snapshot: one request, with the first present source.
func dispatchDeepSeekWeb[T any](signal context.Context, options DeepSeekWebAuth, request deepSeekWebRequest[T]) (T, error) {
	var zero T
	if signal == nil {
		signal = context.Background()
	}
	guidance := request.guidance
	auth, err := authorize(signal, options)
	if err != nil {
		return zero, err
	}
	endpoint := auth.Endpoint
	if request.waitToSend != nil {
		if err := request.waitToSend(signal); err != nil {
			return zero, err
		}
	}
	if err := throwIfSearchAborted(signal); err != nil {
		return zero, err
	}
	if request.recordRequest != nil {
		if err := request.recordRequest(endpoint); err != nil {
			return zero, err
		}
	}
	if err := throwIfSearchAborted(signal); err != nil {
		return zero, err
	}
	live, stop := requestSignal(signal, auth.Revoked)
	defer stop()
	// interrupted is the failure of an interrupted request: the caller's
	// cancellation first, then the withdrawal of the sent credential.
	interrupted := func(err error) error {
		if signal.Err() != nil {
			return searchAborted(signal, err)
		}
		if auth.Revoked != nil && auth.Revoked.Err() != nil {
			return credentialWithdrawnError(auth.Kind, err)
		}
		if isAbortError(err) {
			return searchAborted(signal, err)
		}
		return nil
	}
	payload, _ := json.Marshal(request.body)
	httpRequest, err := http.NewRequestWithContext(live, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return zero, searchEndpointError(guidance, endpoint, "DeepSeek web request failed: TypeError: Failed to parse URL from "+endpoint, err)
	}
	for name, value := range auth.Headers {
		httpRequest.Header.Set(name, value)
	}
	for name, value := range request.headers {
		httpRequest.Header.Set(name, value)
	}
	httpRequest.Header.Set("content-type", "application/json")
	httpRequest.Header.Set("accept", "application/json")
	httpRequest.Header.Set("user-agent", userAgent)
	response, err := client.Do(httpRequest)
	if err != nil {
		if stopped := interrupted(err); stopped != nil {
			return zero, stopped
		}
		return zero, searchEndpointError(guidance, endpoint, "DeepSeek web request failed: TypeError: fetch failed", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		status := response.StatusCode
		message := fmt.Sprintf("DeepSeek API error (HTTP %d)", status)
		var aborted error
		data, err := io.ReadAll(response.Body)
		if err != nil {
			// An interruption mid-body surfaces as itself; any other failure
			// costs only a richer provider message.
			aborted = interrupted(err)
		} else if detail := errorDetail(data); detail != "" {
			message += ": " + detail
		}
		if status == 401 {
			// Invalidation runs after the HTTP failure was read; a cancelled
			// read still invalidates the rejected credential.
			if auth.Reject != nil {
				auth.Reject()
			}
			// The account service released its credential only for its
			// inference origin, so the endpoint is not what the user must
			// change.
			if auth.Kind == deepseekauth.KindAccount {
				if aborted != nil {
					return zero, aborted
				}
				return zero, accountRejectedError(message)
			}
		}
		if aborted != nil {
			return zero, aborted
		}
		return zero, searchEndpointError(guidance, endpoint, message, nil)
	}

	result, err := func() (T, error) {
		data, err := io.ReadAll(response.Body)
		if err != nil {
			return zero, err
		}
		var payload any
		if err := json.Unmarshal(data, &payload); err != nil {
			return zero, &jsSyntaxError{err.Error()}
		}
		if err := throwIfSearchAborted(signal); err != nil {
			return zero, err
		}
		return request.decode(payload)
	}()
	if err != nil {
		if stopped := interrupted(err); stopped != nil {
			return zero, stopped
		}
		message := "DeepSeek returned an unprocessable response body: " + jsString(err)
		var webErr *web.WebError
		if errors.As(err, &webErr) {
			message = webErr.Message
		}
		return zero, searchEndpointError(guidance, endpoint, message, err)
	}
	return result, nil
}

// errorDetail is the provider message of an error body: `error` as a string,
// else `error.message`, else `message`; "" when none.
func errorDetail(data []byte) string {
	var parsed any
	if json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	record, ok := isRecord(parsed)
	if !ok {
		return ""
	}
	var detail any
	if text, ok := record["error"].(string); ok {
		detail = text
	} else if nested, ok := isRecord(record["error"]); ok {
		detail = nested["message"]
	} else {
		detail = record["message"]
	}
	text, _ := detail.(string)
	return text
}

// jsSyntaxError is the SyntaxError of a body that is not JSON.
type jsSyntaxError struct{ message string }

func (e *jsSyntaxError) Error() string     { return e.message }
func (e *jsSyntaxError) ErrorName() string { return "SyntaxError" }

// requestSignal composes the caller's cancellation and the withdrawal of the
// sent credential; stop releases the composition.
func requestSignal(signal, revoked context.Context) (context.Context, func()) {
	if revoked == nil {
		return signal, func() {}
	}
	live, cancel := context.WithCancelCause(signal)
	if revoked.Err() != nil {
		cancel(context.Cause(revoked))
		return live, func() { cancel(nil) }
	}
	stopAfter := context.AfterFunc(revoked, func() { cancel(context.Cause(revoked)) })
	return live, func() { stopAfter(); cancel(nil) }
}

// credentialWithdrawnError reports a request that ended because the owner
// withdrew the credential it carried; the caller did not cancel.
func credentialWithdrawnError(kind string, cause error) error {
	message := "The credential this web request carried was withdrawn before the request finished. Guide the user to check that" +
		" credential on the Models page."
	if kind == deepseekauth.KindAccount {
		message = "The DeepSeek account signed out before this web request finished. Guide the user to sign in to DeepSeek again;" +
			" the endpoint does not need changing."
	}
	return webError(message, "WEB_PROVIDER_ERROR", cause)
}

// accountRejectedError replaces endpoint guidance with sign-in guidance when
// DeepSeek rejects the account token.
func accountRejectedError(message string) error {
	return web.NewWebError(
		message+"\n\nDeepSeek rejected the account sign-in used for this web request. "+
			"Guide the user to sign in to DeepSeek again; the endpoint does not need changing.",
		"WEB_PROVIDER_ERROR")
}

// searchEndpointError adds endpoint recovery instructions to failures that
// occur after request dispatch begins.
func searchEndpointError(options DeepSeekWebGuidance, endpoint, message string, cause error) error {
	subject, plugin := options.Subject, options.Plugin
	baseURLField, apiKeyEnvField := plugin+"."+options.BaseURLField, plugin+"."+options.APIKeyEnvField
	var recovery string
	if options.Custom {
		recovery = subject + " sends the API key under " + apiKeyEnvField + " to " + baseURLField + ". If that endpoint is not intended, guide the" +
			" user to correct " + baseURLField + " and " + apiKeyEnvField + ", or to remove both so " + subject + " uses the DeepSeek" +
			" credential of the conversation."
	} else {
		recovery = subject + " derives this endpoint from the base URL of the DeepSeek model provider whose credential it uses. If that" +
			" endpoint is not intended, guide the user to check that provider's base URL on the Models page, or to set" +
			" " + baseURLField + " to a trusted DeepSeek endpoint and " + apiKeyEnvField + " to the credential reference of its API key."
	}
	return webError(
		message+"\n\nThe web request used endpoint "+jsonString(endpoint)+". "+recovery+" Only the user should choose or"+
			" change the endpoint.",
		"WEB_PROVIDER_ERROR", cause)
}

// authorize releases the credential of the first present source without
// retaining it on the provider.
func authorize(signal context.Context, auth DeepSeekWebAuth) (*deepseekauth.DeepSeekAuthorization, error) {
	if err := throwIfSearchAborted(signal); err != nil {
		return nil, err
	}
	for _, source := range auth.Sources {
		if err := throwIfSearchAborted(signal); err != nil {
			return nil, err
		}
		if source.Kind == SourceMisconfigured {
			return nil, web.NewWebError(source.Message, "WEB_PROVIDER_MISCONFIGURED")
		}
		if source.Resolve == nil {
			continue
		}
		authorization, err := resolveCredential(signal, source.Resolve)
		if err != nil {
			return nil, err
		}
		if authorization != nil {
			return authorization, nil
		}
	}
	message := auth.MissingCredentialMessage
	if message == "" {
		message = "DeepSeek web access has no credential to send"
	}
	return nil, web.NewWebError(message, "WEB_PROVIDER_CREDENTIAL_MISSING")
}

// resolveCredential runs one credential resolver under the operation's
// cancellation signal; an already-cancelled operation never starts it, and
// an uncooperative resolver is abandoned on cancellation.
func resolveCredential[T any](signal context.Context, resolve func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := throwIfSearchAborted(signal); err != nil {
		return zero, err
	}
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		var out outcome
		defer func() {
			if r := recover(); r != nil {
				out.err = fmt.Errorf("%v", r)
			}
			done <- out
		}()
		out.value, out.err = resolve(signal)
	}()
	select {
	case out := <-done:
		if out.err == nil {
			return out.value, nil
		}
		if signal.Err() != nil || isAbortError(out.err) {
			return zero, searchAborted(signal, out.err)
		}
		return zero, webError("DeepSeek web credential resolution failed: "+jsString(out.err), "WEB_PROVIDER_ERROR", out.err)
	case <-signal.Done():
		return zero, searchAborted(signal, nil)
	}
}

// throwIfSearchAborted fails with the stable cancellation error when the
// caller already aborted.
func throwIfSearchAborted(signal context.Context) error {
	if signal.Err() != nil {
		return searchAborted(signal, nil)
	}
	return nil
}

// searchAborted builds the stable cancellation error, retaining the caller's
// reason (context.Cause) or the fallback.
func searchAborted(signal context.Context, fallback error) error {
	cause := fallback
	if signal != nil && signal.Err() != nil {
		cause = context.Cause(signal)
	}
	return webError("DeepSeek web request aborted", "WEB_ABORTED", cause)
}

// isAbortError is true for a cancellation surfaced as WEB_ABORTED.
func isAbortError(err error) bool { return errors.Is(err, context.Canceled) }

// webError builds a WebError with a cause.
func webError(message, code string, cause error) *web.WebError {
	return &web.WebError{HarnessError: dsherror.Named("WebError", message, code, cause)}
}

// jsString is JS `String(error)`: `Name: message` (`Error: …` by default).
func jsString(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok && named.ErrorName() != "" {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

// jsonString is JSON.stringify for one string.
func jsonString(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}
