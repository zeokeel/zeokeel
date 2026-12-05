// Go-only port of pi-ai 1.7.0 auth/oauth/*: the interactive OAuth sign-ins the
// catalog providers advertise (auth/oauth/load.js), their refresh, and the
// request auth each grant derives.
//
// The flows are the published library's: a loopback callback server raced
// against a pasted redirect URL (browser logins), RFC 8628 device-code polling,
// PKCE-S256 challenges, and the providers' own token endpoints. Every endpoint
// the flow talks to lives in the provider's endpoint struct below, so a test
// can point a flow at a local server instead of the vendor.

package llmpiai

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// piAuthPrompt is pi-ai's AuthPrompt (one question during login).
type piAuthPrompt struct {
	// Kind is text, secret, select or manual_code.
	Kind        string
	Message     string
	Placeholder string
	Options     []piAuthPromptOption
	// Signal withdraws this prompt alone (a callback that won the race).
	Signal context.Context
}

// piAuthPromptOption is one `select` choice.
type piAuthPromptOption struct {
	ID          string
	Label       string
	Description string
}

// piAuthEvent is pi-ai's AuthEvent (login progress).
type piAuthEvent struct {
	// Type is info, auth_url, device_code or progress.
	Type            string
	Message         string
	URL             string
	Instructions    string
	UserCode        string
	VerificationURI string
	// IntervalSeconds and ExpiresInSeconds are the device-code flow's timing.
	IntervalSeconds  *float64
	ExpiresInSeconds *float64
	Links            []piAuthInfoLink
}

// piAuthInfoLink is one `info` link.
type piAuthInfoLink struct {
	URL   string
	Label string
}

// piAuthInteraction is pi-ai's ProviderAuthInteraction.
type piAuthInteraction interface {
	Prompt(prompt piAuthPrompt) (string, error)
	Notify(event piAuthEvent)
	Signal() context.Context
}

// piOAuthAuth is pi-ai's OAuthAuth.
type piOAuthAuth struct {
	Name           string
	LoginLabel     string
	IsSubscription bool
	// Login runs the interactive flow and returns the grant to store.
	Login func(interaction piAuthInteraction) (*jsObject, error)
	// Refresh exchanges the stored grant's refresh token (a network call).
	Refresh func(credential *jsObject, signal context.Context) (*jsObject, error)
	// ToAuth derives request auth from a valid grant.
	ToAuth func(credential *jsObject) (*piAuthResult, error)
}

// Grant field names (pi-ai's OAuthCredential).
const (
	oauthTypeField     = "type"
	oauthAccessField   = "access"
	oauthRefreshField  = "refresh"
	oauthExpiresField  = "expires"
	oauthTypeOAuth     = "oauth"
	oauthExpiringSkew  = 5 * time.Minute
	oauthRequestTimout = 30 * time.Second
)

// oauthGrant builds a grant object with pi-ai's field order: type, access,
// refresh, expires, then the provider's extra members.
func oauthGrant(access, refresh string, expires int64, extras ...any) *jsObject {
	grant := newJSObject().
		set(oauthTypeField, oauthTypeOAuth).
		set(oauthAccessField, access).
		set(oauthRefreshField, refresh).
		set(oauthExpiresField, float64(expires))
	for i := 0; i+1 < len(extras); i += 2 {
		name, _ := extras[i].(string)
		grant.set(name, extras[i+1])
	}
	return grant
}

func oauthGrantString(grant *jsObject, name string) string {
	if grant == nil {
		return ""
	}
	value, _ := strField(grant, name)
	return value
}

func oauthGrantExpires(grant *jsObject) float64 {
	if grant == nil {
		return 0
	}
	value, _ := numField(grant, oauthExpiresField)
	return value
}

// piOAuthEndpoints is every endpoint one flow may talk to.
type piOAuthEndpoints struct {
	// CallbackHost is PI_OAUTH_CALLBACK_HOST (default loopback).
	CallbackHost string
	// Values are the flow's URLs; a test replaces them with local servers.
	Values map[string]string
}

func (e piOAuthEndpoints) value(name string) string {
	if e.Values == nil {
		return ""
	}
	return e.Values[name]
}

// oauthCallbackHost is getProviderEnvValue("PI_OAUTH_CALLBACK_HOST") || 127.0.0.1.
func oauthCallbackHost(env map[string]string) string {
	if host := providerEnv("PI_OAUTH_CALLBACK_HOST", env); host != "" {
		return host
	}
	return "127.0.0.1"
}

// oauthPKCE is pkce.js generatePKCE: 32 random bytes as a base64url verifier,
// its SHA-256 as the S256 challenge.
func oauthPKCE() (verifier, challenge string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// oauthRandomHex is createState (16 random bytes, hex).
func oauthRandomHex() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return hexEncode(raw)
}

// oauthRandomUUID is crypto.randomUUID (used for state and callback paths).
func oauthRandomUUID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	raw[6] = 0x40 | (raw[6] & 0x0f)
	raw[8] = 0x80 | (raw[8] & 0x3f)
	return fmt.Sprintf("%s-%s-%s-%s-%s", hexEncode(raw[0:4]), hexEncode(raw[4:6]), hexEncode(raw[6:8]), hexEncode(raw[8:10]), hexEncode(raw[10:16]))
}

func hexEncode(raw []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(raw)*2)
	for i, b := range raw {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return string(out)
}

// trustedHTTPURL is trusted-url.js trustedHttpUrl: only http(s) URLs, or nil.
func trustedHTTPURL(value string) string {
	if value == "" {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return ""
	}
	return parsed.String()
}

// oauthForm encodes a form-urlencoded body in field order.
func oauthForm(fields ...any) string {
	parts := make([]string, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		name, _ := fields[i].(string)
		value, _ := fields[i+1].(string)
		parts = append(parts, url.QueryEscape(name)+"="+url.QueryEscape(value))
	}
	return strings.Join(parts, "&")
}

// oauthJSONBody is JSON.stringify of an ordered object.
func oauthJSONBody(fields ...any) string {
	body := newJSObject()
	for i := 0; i+1 < len(fields); i += 2 {
		name, _ := fields[i].(string)
		body.set(name, fields[i+1])
	}
	return jsStringify(body)
}

// oauthHTTPResult is one response the flows read.
type oauthHTTPResult struct {
	status int
	body   string
	json   *jsObject
	header http.Header
}

func (r oauthHTTPResult) ok() bool { return r.status >= 200 && r.status < 300 }

// oauthDo posts a body and decodes a JSON response (nil when the body is not a
// JSON object).
func oauthDo(client *http.Client, signal context.Context, method, target, contentType, body string) (oauthHTTPResult, error) {
	if signal != nil && signal.Err() != nil {
		return oauthHTTPResult{}, &piError{message: "Login cancelled"}
	}
	if client == nil {
		client = oauthHTTPClient()
	}
	requestCtx := contextOrBackground(signal)
	requestCtx, cancel := context.WithTimeout(requestCtx, oauthRequestTimout)
	defer cancel()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(requestCtx, method, target, reader)
	if err != nil {
		return oauthHTTPResult{}, err
	}
	request.Header.Set("accept", "application/json")
	if contentType != "" {
		request.Header.Set("content-type", contentType)
	}
	response, err := client.Do(request)
	if err != nil {
		if signal != nil && signal.Err() != nil {
			return oauthHTTPResult{}, &piError{message: "Login cancelled"}
		}
		return oauthHTTPResult{}, err
	}
	defer response.Body.Close()
	text := readAllString(response.Body)
	result := oauthHTTPResult{status: response.StatusCode, body: text, header: response.Header}
	if parsed, err := jsonParse(text); err == nil {
		if object, ok := parsed.(*jsObject); ok {
			result.json = object
		}
	}
	return result, nil
}

// oauthAbortableSleep is abortableSleep: a sleep the login signal can cut short.
func oauthAbortableSleep(ms int64, signal context.Context, cancelMessage string) error {
	if signal != nil && signal.Err() != nil {
		return &piError{message: cancelMessage}
	}
	if ms <= 0 {
		return nil
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	if signal == nil {
		<-timer.C
		return nil
	}
	select {
	case <-timer.C:
		return nil
	case <-signal.Done():
		return &piError{message: cancelMessage}
	}
}

// oauthDevicePollResult is one poll's outcome.
type oauthDevicePollResult struct {
	// status is complete, pending, slow_down or failed.
	status          string
	value           func() (*jsObject, error)
	message         string
	intervalSeconds *float64
}

// oauthPollDeviceCode is device-code.js pollOAuthDeviceCodeFlow.
func oauthPollDeviceCode(intervalSeconds, expiresInSeconds *float64, signal context.Context, waitBeforeFirstPoll bool, poll func() (oauthDevicePollResult, error)) (*jsObject, error) {
	const cancelMessage = "Login cancelled"
	const minimumIntervalMs = 1000
	deadline := time.Time{}
	if expiresInSeconds != nil {
		deadline = time.Now().Add(time.Duration(*expiresInSeconds*1000) * time.Millisecond)
	}
	intervalMs := int64(minimumIntervalMs)
	if intervalSeconds != nil {
		intervalMs = maxInt64(minimumIntervalMs, int64(*intervalSeconds*1000))
	} else {
		intervalMs = 5000
	}
	slowDownResponses := 0
	remaining := func() int64 {
		if deadline.IsZero() {
			return 1 << 62
		}
		return int64(time.Until(deadline) / time.Millisecond)
	}
	if waitBeforeFirstPoll {
		if rest := remaining(); rest > 0 {
			if err := oauthAbortableSleep(minInt64(intervalMs, rest), signal, cancelMessage); err != nil {
				return nil, err
			}
		}
	}
	for deadline.IsZero() || time.Now().Before(deadline) {
		if signal != nil && signal.Err() != nil {
			return nil, &piError{message: cancelMessage}
		}
		result, err := poll()
		if err != nil {
			return nil, err
		}
		switch result.status {
		case "complete":
			return result.value()
		case "failed":
			return nil, &piError{message: result.message}
		case "slow_down":
			slowDownResponses++
			if result.intervalSeconds != nil && *result.intervalSeconds > 0 {
				intervalMs = maxInt64(minimumIntervalMs, int64(*result.intervalSeconds*1000))
			} else {
				intervalMs = maxInt64(minimumIntervalMs, intervalMs+5000)
			}
		}
		rest := remaining()
		if rest <= 0 {
			break
		}
		if err := oauthAbortableSleep(minInt64(intervalMs, rest), signal, cancelMessage); err != nil {
			return nil, err
		}
	}
	if slowDownResponses > 0 {
		return nil, &piError{message: "Device flow timed out after one or more slow_down responses. This is often caused by clock drift in WSL or VM environments. Please sync or restart the VM clock and try again."}
	}
	return nil, &piError{message: "Device flow timed out"}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// oauthCallbackServer is callback-server.js startOAuthCallbackServer.
type oauthCallbackServer struct {
	RedirectURI string
	wait        chan oauthCallbackResult
	server      *http.Server
	listener    net.Listener
}

// oauthCallbackResult is the server's single outcome.
type oauthCallbackResult struct {
	value string
	err   error
}

// startOAuthCallbackServer serves the loopback redirect once.
func startOAuthCallbackServer(providerName, host, redirectHost string, port int, path string, state string, complete func(code string) (string, error), signal context.Context) (*oauthCallbackServer, error) {
	if signal != nil && signal.Err() != nil {
		return nil, &piError{message: "Login cancelled"}
	}
	if host == "" {
		host = "127.0.0.1"
	}
	claimHost := host
	if claimHost == "localhost" {
		claimHost = "127.0.0.1"
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(claimHost, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	server := &oauthCallbackServer{wait: make(chan oauthCallbackResult, 1), listener: listener}
	settled := false
	claimed := false
	finish := func(result oauthCallbackResult) {
		if settled {
			return
		}
		settled = true
		server.wait <- result
	}
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			writeOAuthPage(w, 404, "Callback route not found.")
			return
		}
		if state != "" && r.URL.Query().Get("state") != state {
			writeOAuthPage(w, 400, "State mismatch.")
			return
		}
		if claimed || settled {
			writeOAuthPage(w, 409, "This sign-in has already been handled.")
			return
		}
		if query := r.URL.Query(); query.Get("error") != "" {
			description := query.Get("error_description")
			if description == "" {
				description = query.Get("error")
			}
			writeOAuthPage(w, 400, providerName+" authorization failed. "+description)
			finish(oauthCallbackResult{err: fmt.Errorf("%s authorization failed: %s", providerName, description)})
			return
		}
		code := r.URL.Query().Get("code")
		if code == "" {
			writeOAuthPage(w, 400, "Missing authorization code.")
			return
		}
		claimed = true
		value, err := complete(code)
		if err != nil {
			writeOAuthPage(w, 502, providerName+" sign-in failed. "+err.Error())
			finish(oauthCallbackResult{err: err})
			return
		}
		writeOAuthPage(w, 200, "Signed in to "+providerName+". You may now close this page.")
		finish(oauthCallbackResult{value: value})
	})
	server.server = &http.Server{Handler: mux}
	go func() { _ = server.server.Serve(listener) }()
	if signal != nil {
		go func() {
			<-signal.Done()
			finish(oauthCallbackResult{err: &piError{message: "Login cancelled"}})
		}()
	}
	address := listener.Addr().(*net.TCPAddr)
	if redirectHost == "" {
		redirectHost = host
	}
	if strings.Contains(redirectHost, ":") {
		redirectHost = "[" + redirectHost + "]"
	}
	server.RedirectURI = fmt.Sprintf("http://%s:%d%s", redirectHost, address.Port, path)
	return server, nil
}

func (s *oauthCallbackServer) close() {
	if s == nil {
		return
	}
	_ = s.server.Close()
}

// writeOAuthPage is utils/oauth-page.js's plain HTML answer.
//
// The answer is flushed before returning. net/http buffers what a handler
// writes until the handler returns, while these flows report the outcome from
// inside the handler (`finish`), and the caller closes the callback server as
// soon as it observes that outcome. A close that lands in that window discards
// the buffered page and the browser sees an empty reply (EOF) instead of the
// page. Node's `res.end` commits the bytes eagerly, so flushing keeps the
// upstream ordering.
func writeOAuthPage(w http.ResponseWriter, status int, message string) {
	w.Header().Set("content-type", "text/html; charset=utf-8")
	w.Header().Set("cache-control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<!doctype html><html><body><p>"+htmlEscape(message)+"</p></body></html>")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func htmlEscape(text string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return replacer.Replace(text)
}

// oauthCallbackOutcome distinguishes the browser callback from a pasted value.
type oauthCallbackOutcome struct {
	ambiguous bool
	value     string
	input     string
}

// waitForCallbackOrManualInput races the callback server against the prompt.
func waitForCallbackOrManualInput(interaction piAuthInteraction, callback *oauthCallbackServer, message, placeholder string) (oauthCallbackOutcome, error) {
	type promptResult struct {
		input string
		err   error
	}
	promptCtx, cancelPrompt := context.WithCancel(contextOrBackground(interaction.Signal()))
	defer cancelPrompt()
	done := make(chan promptResult, 1)
	go func() {
		input, err := interaction.Prompt(piAuthPrompt{Kind: "manual_code", Message: message, Placeholder: placeholder, Signal: promptCtx})
		done <- promptResult{input, err}
	}()
	if callback == nil {
		result := <-done
		if result.err != nil {
			return oauthCallbackOutcome{}, result.err
		}
		return oauthCallbackOutcome{input: result.input}, nil
	}
	select {
	case callbackResult := <-callback.wait:
		if callbackResult.err != nil {
			return oauthCallbackOutcome{}, callbackResult.err
		}
		return oauthCallbackOutcome{ambiguous: true, value: callbackResult.value}, nil
	case result := <-done:
		callback.close()
		// The callback may have won the race just before the prompt answered.
		select {
		case callbackResult := <-callback.wait:
			if callbackResult.err == nil {
				return oauthCallbackOutcome{ambiguous: true, value: callbackResult.value}, nil
			}
		default:
		}
		if result.err != nil {
			return oauthCallbackOutcome{}, result.err
		}
		return oauthCallbackOutcome{input: result.input}, nil
	}
}

// parseOAuthCodeInput is parseAuthorizationInput: a pasted redirect URL, a
// `code#state` pair, a query string, or a bare code.
func parseOAuthCodeInput(input string) (code, state string) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", ""
	}
	if parsed, err := url.Parse(value); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		query := parsed.Query()
		return query.Get("code"), query.Get("state")
	}
	if first, second, ok := strings.Cut(value, "#"); ok {
		return first, second
	}
	if strings.Contains(value, "code=") {
		query, err := url.ParseQuery(value)
		if err == nil {
			return query.Get("code"), query.Get("state")
		}
	}
	return value, ""
}

// oauthTokenExpiry is `Date.now() + expires_in * 1000 (- skew)`.
func oauthTokenExpiry(expiresInSeconds float64, skew time.Duration) int64 {
	return time.Now().UnixMilli() + int64(expiresInSeconds*1000) - skew.Milliseconds()
}

// javaScriptMaxSafeInteger is Number.MAX_SAFE_INTEGER (a permanent token's
// expiry in the stored grant).
const javaScriptMaxSafeInteger = 9007199254740991

// oauthStringField reads a required non-empty string member.
func oauthStringField(obj *jsObject, name, message string) (string, error) {
	if value, ok := strField(obj, name); ok && value != "" {
		return value, nil
	}
	return "", &piError{message: message}
}

// oauthHTTPClientOverride lets a test route the flows' traffic to local
// servers (the production value is the default client).
var oauthHTTPClientOverride *http.Client

// oauthHTTPClient is the client the flows use.
func oauthHTTPClient() *http.Client {
	if oauthHTTPClientOverride != nil {
		return oauthHTTPClientOverride
	}
	return http.DefaultClient
}

// oauthSend performs one request and decodes an optional JSON body.
func oauthSend(client *http.Client, signal context.Context, request *http.Request) (oauthHTTPResult, error) {
	if signal != nil && signal.Err() != nil {
		return oauthHTTPResult{}, &piError{message: "Login cancelled"}
	}
	if client == nil {
		client = oauthHTTPClient()
	}
	ctx, cancel := context.WithTimeout(contextOrBackground(signal), oauthRequestTimout)
	defer cancel()
	request = request.WithContext(ctx)
	response, err := client.Do(request)
	if err != nil {
		if signal != nil && signal.Err() != nil {
			return oauthHTTPResult{}, &piError{message: "Login cancelled"}
		}
		return oauthHTTPResult{}, err
	}
	defer response.Body.Close()
	text := readAllString(response.Body)
	result := oauthHTTPResult{status: response.StatusCode, body: text, header: response.Header}
	if parsed, err := jsonParse(text); err == nil {
		if object, ok := parsed.(*jsObject); ok {
			result.json = object
		}
	}
	return result, nil
}

// floatPtr is a float64 pointer for the optional device-code members.
func floatPtr(value float64) *float64 { return &value }

// parseFloat is Number(text) for a decimal string.
func parseFloat(text string) (float64, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, false
	}
	var out float64
	if _, err := fmt.Sscanf(trimmed, "%g", &out); err != nil {
		return 0, false
	}
	return out, true
}

// stringSliceValues converts a string slice to the []any JS arrays use.
func stringSliceValues(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// uniqueStrings is [...new Set(values)] preserving order.
func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
