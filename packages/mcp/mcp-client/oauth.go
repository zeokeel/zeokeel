// Port of DSH packages/mcp/mcp-client/src/oauth.ts: explicit browser
// authorization whose callback, flow, and in-flight work share one owner.
//
// The attempt lifecycle is DSH's: the owner registers a flow with the
// `authorization` service, begins one attempt, and reaches the browser. The
// exchange itself is local because Go has no @modelcontextprotocol/client: this
// file implements the RFC 6749 / 8414 / 7591 requests and the RFC 9207 issuer
// check, and commits through the attempt's `AuthorizationSession` (see
// PARITY.md).

package mcpclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	authsvc "github.com/zeokeel/zeokeel/packages/credentials/authorization"
	webserver "github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// OAuth cleanup diagnostics.
const (
	oauthCleanupFailed    = "MCP OAuth cleanup failed"
	oauthCleanupUnsettled = "MCP OAuth cleanup did not settle"
)

// OAuth callback pages (DSH's bilingual HTML).
const oauthCallbackHead = `<!doctype html><html><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width"><title>DSH</title>` +
	`<style>body{font:15px/1.6 system-ui,sans-serif;max-width:32em;margin:20vh auto;padding:0 1em}</style></head><body>`

func oauthCallbackPage(lines ...string) string {
	var builder strings.Builder
	builder.WriteString(oauthCallbackHead)
	for _, line := range lines {
		builder.WriteString("<p>")
		builder.WriteString(line)
		builder.WriteString("</p>")
	}
	builder.WriteString("</body></html>")
	return builder.String()
}

var oauthCallbackPages = map[string]string{
	"received": oauthCallbackPage(
		"已收到授权。可以关闭此页，回到 DSH 查看连接结果。",
		"Authorization received. You can close this page and check the connection in DSH.",
	),
	"incomplete": oauthCallbackPage(
		"授权未完成。请回到 DSH 重试。",
		"Authorization was not completed. Return to DSH to try again.",
	),
}

// oauthMethodID is the one method this authorization flow offers.
const oauthMethodID = "oauth"

// oauthAttempt is one explicit authorization attempt as the authorization
// service drives it: the flow, its redirect handler, and its in-flight work
// share this owner.
type oauthAttempt struct {
	mu   sync.Mutex
	view McpOAuthAttemptView
	// signal withdraws the attempt; retirement and cancellation cancel it.
	signal context.Context
	abort  context.CancelFunc
	// done closes once the attempt settled and released its flow.
	done chan struct{}
	// running closes when the attempt's flow returned; nil until the
	// authorization service starts it.
	running chan struct{}
	// removeCallback withdraws the redirect handler; nil until the flow
	// installed it, and cleared when it ran.
	removeCallback func()
	// cleanupErr is `MCP OAuth cleanup failed` when withdrawing the callback
	// or the flow failed after the attempt settled.
	cleanupErr string
	// state is the CSRF nonce of this attempt's authorization request.
	state string
	// issuer is the discovered authorization-server identity the callback's
	// optional `iss` is checked against; nil before discovery.
	issuer *oauthIssuer
	// consumed reports whether the redirect was already accepted.
	consumed bool
	code     chan oauthCallback
}

// oauthIssuer is the RFC 9207 baseline one callback's `iss` is validated
// against.
type oauthIssuer struct {
	issuer string
	// issParameterSupported is a literal `true` in the server metadata.
	issParameterSupported bool
}

// oauthCallback is one accepted callback.
type oauthCallback struct {
	code string
	iss  string
	err  error
}

// McpOAuthAuthorization reuses registration, retains the active grant until
// commit, and drains cancelled attempts before retry.
type McpOAuthAuthorization struct {
	ctx     cordis.Context
	config  Config
	changed func()

	credentials *McpOAuthCredentials
	binding     *McpTemplateBinding

	mu       sync.Mutex
	attempt  *oauthAttempt
	closed   bool
	redirect string
}

// NewMcpOAuthAuthorization builds one server's explicit authorization owner.
func NewMcpOAuthAuthorization(ctx cordis.Context, config Config, changed func()) (*McpOAuthAuthorization, error) {
	if config.OAuth == nil {
		return nil, NewMcpLocalError("mcp-manager: OAuth is not configured for this server", CodeOAuthFailed, nil)
	}
	creds, err := NewMcpOAuthCredentials(ctx, *config.OAuth)
	if err != nil {
		return nil, err
	}
	binding, err := NewMcpTemplateBinding(ctx, config)
	if err != nil {
		return nil, err
	}
	if changed == nil {
		changed = func() {}
	}
	return &McpOAuthAuthorization{ctx: ctx, config: config, changed: changed, credentials: creds, binding: binding}, nil
}

// Current reads authorization progress without starting a flow.
func (a *McpOAuthAuthorization) Current() *McpOAuthAttemptView {
	a.mu.Lock()
	attempt := a.attempt
	a.mu.Unlock()
	if attempt == nil {
		return nil
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	view := attempt.view
	return &view
}

// Start starts explicit authorization or returns the active attempt, requiring
// the Authorization and WebServer services.
func (a *McpOAuthAuthorization) Start() (McpOAuthAttemptView, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return McpOAuthAttemptView{}, NewMcpLocalError("MCP OAuth authorization owner is closed", CodeOAuthFailed, nil)
	}
	previous := a.attempt
	a.mu.Unlock()
	if previous != nil {
		previous.mu.Lock()
		running := isRunningPhase(previous.view.Phase)
		view := previous.view
		done := previous.done
		previous.mu.Unlock()
		if running {
			return view, nil
		}
		select {
		case <-done:
		case <-time.After(durationFromMs(a.config.CloseTimeoutMs)):
			return McpOAuthAttemptView{}, NewMcpLocalError(oauthCleanupUnsettled, CodeOAuthFailed, nil)
		}
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return McpOAuthAttemptView{}, NewMcpLocalError("MCP OAuth authorization owner is closed", CodeOAuthFailed, nil)
		}
		if a.attempt != previous {
			next := a.attempt
			a.mu.Unlock()
			if next != nil {
				next.mu.Lock()
				view := next.view
				next.mu.Unlock()
				return view, nil
			}
		} else {
			a.mu.Unlock()
		}
	}
	authorization, hasAuthorization := cordis.Get(a.ctx, authsvc.Key)
	server, hasServer := cordis.Get(a.ctx, webserver.Key)
	if !hasAuthorization || authorization == nil || !hasServer || server == nil {
		return McpOAuthAttemptView{}, NewMcpLocalError("Starting MCP OAuth requires authorization and WebServer services", CodeOAuthFailed, nil)
	}
	signal, abort := context.WithCancel(context.Background())
	// The view returned to the caller is the attempt as created: DSH's begin()
	// hands back the attempt at `starting` and the browser step advances it
	// asynchronously, so returning the live field here would race the flow.
	created := McpOAuthAttemptView{ID: McpOAuthAttemptID(RandomID()), Phase: PhaseStarting}
	attempt := &oauthAttempt{
		view:   created,
		signal: signal,
		abort:  abort,
		done:   make(chan struct{}),
		state:  RandomState(),
		code:   make(chan oauthCallback, 1),
	}
	unregister, err := authorization.RegisterFlow(a.ctx, authsvc.AuthorizationFlow{
		Key:     a.credentials.Key,
		Label:   a.config.ServerName,
		Methods: []authsvc.AuthorizationMethod{{ID: oauthMethodID, Label: "OAuth"}},
		Run: func(session authsvc.AuthorizationSession) error {
			started := make(chan struct{})
			attempt.mu.Lock()
			attempt.running = started
			attempt.mu.Unlock()
			defer close(started)
			return a.run(attempt, session, server)
		},
	})
	if err != nil {
		abort()
		return McpOAuthAttemptView{}, err
	}
	a.mu.Lock()
	a.attempt = attempt
	a.mu.Unlock()
	go a.begin(authorization, attempt, unregister)
	a.changed()
	return created, nil
}

// begin runs one attempt through the authorization service, then withdraws
// the redirect handler and the flow it registered.
func (a *McpOAuthAuthorization) begin(authorization *authsvc.AuthorizationService, attempt *oauthAttempt, unregister func()) {
	outcome, err := authorization.Begin(authsvc.AuthorizationRequest{
		Key:         a.credentials.Key,
		Method:      oauthMethodID,
		Interaction: oauthInteraction{},
		Signal:      attempt.signal,
	})
	if err != nil {
		a.update(attempt, PhaseFailed, "", a.safeFailure(err).Error())
	} else {
		a.update(attempt, outcome.Status, "", "")
	}
	// A withdrawn attempt settles before its flow stops reacting, so cleanup
	// waits for the flow it orphaned.
	attempt.mu.Lock()
	running := attempt.running
	attempt.mu.Unlock()
	if running != nil {
		<-running
	}
	cleanup := ""
	if err := contained(func() error {
		attempt.mu.Lock()
		remove := attempt.removeCallback
		attempt.mu.Unlock()
		if remove != nil {
			remove()
		}
		return nil
	}); err != nil {
		cleanup = oauthCleanupFailed
	}
	if cleanup == "" {
		if err := contained(func() error { unregister(); return nil }); err != nil {
			cleanup = oauthCleanupFailed
		}
	}
	attempt.mu.Lock()
	attempt.cleanupErr = cleanup
	attempt.mu.Unlock()
	if cleanup != "" {
		a.update(attempt, PhaseFailed, "", oauthCleanupFailed)
	}
	close(attempt.done)
}

// contained runs one cleanup step as a failure rather than a panic.
func contained(step func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return step()
}

// oauthInteraction is the surface of one attempt: MCP OAuth never renders a
// notice and never asks the human a question.
type oauthInteraction struct{}

// Notify discards a flow's notice.
func (oauthInteraction) Notify(authsvc.AuthorizationNotice) {}

// Prompt refuses the question the flow must not ask.
func (oauthInteraction) Prompt(authsvc.AuthorizationPrompt) (string, error) {
	return "", NewMcpLocalError("MCP OAuth does not request text input", CodeOAuthFailed, nil)
}

func isRunningPhase(phase string) bool {
	switch phase {
	case PhaseStarting, PhaseWaitingBrowser, PhaseExchanging, PhaseCommitting:
		return true
	}
	return false
}

// Retire rejects new starts immediately and withdraws active work.
func (a *McpOAuthAuthorization) Retire() {
	a.mu.Lock()
	a.closed = true
	attempt := a.attempt
	a.mu.Unlock()
	if attempt != nil {
		attempt.abort()
	}
}

// Cancel cancels a matching attempt and awaits cleanup.
func (a *McpOAuthAuthorization) Cancel(id McpOAuthAttemptID) error {
	a.mu.Lock()
	attempt := a.attempt
	a.mu.Unlock()
	if attempt == nil {
		return nil
	}
	attempt.mu.Lock()
	current := attempt.view.ID
	done := attempt.done
	attempt.mu.Unlock()
	if current != id {
		return nil
	}
	attempt.abort()
	select {
	case <-done:
		attempt.mu.Lock()
		cleanup := attempt.cleanupErr
		attempt.mu.Unlock()
		if cleanup != "" {
			return NewMcpLocalError(cleanup, CodeOAuthFailed, nil)
		}
		return nil
	case <-time.After(durationFromMs(a.config.CloseTimeoutMs)):
		return NewMcpLocalError(oauthCleanupUnsettled, CodeOAuthFailed, nil)
	}
}

// Dispose retires the owner and awaits its cleanup within closeTimeoutMs.
func (a *McpOAuthAuthorization) Dispose() McpCloseResult {
	a.Retire()
	a.mu.Lock()
	attempt := a.attempt
	a.mu.Unlock()
	if attempt == nil {
		return McpCloseResult{CloseConfirmed: true}
	}
	select {
	case <-attempt.done:
		attempt.mu.Lock()
		cleanup := attempt.cleanupErr
		attempt.mu.Unlock()
		return McpCloseResult{CloseConfirmed: true, CleanupError: cleanup}
	case <-time.After(durationFromMs(a.config.CloseTimeoutMs)):
		return McpCloseResult{CloseConfirmed: true, CleanupError: oauthCleanupUnsettled}
	}
}

func (a *McpOAuthAuthorization) update(attempt *oauthAttempt, phase, authorizationURL, lastError string) {
	attempt.mu.Lock()
	view := McpOAuthAttemptView{ID: attempt.view.ID, Phase: phase, AuthorizationURL: authorizationURL}
	if lastError != "" {
		view.LastError = lastError
	}
	attempt.view = view
	attempt.mu.Unlock()
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if !closed {
		a.changed()
	}
}

// safeFailure replaces a failure with its safe attempt text, logging the
// redacted cause whenever that text omits it.
func (a *McpOAuthAuthorization) safeFailure(err error) error {
	safe := SafeOAuthError(err)
	if safe != err {
		a.ctx.Logger().Warn(a.binding.Diagnostic(err, "explicit authorization"), nil)
	}
	return safe
}

// run executes the whole flow for one attempt on the authorization service.
func (a *McpOAuthAuthorization) run(attempt *oauthAttempt, session authsvc.AuthorizationSession, server *webserver.WebServer) error {
	signal, cancel := context.WithTimeout(session.Signal(), durationFromMs(a.config.OAuth.AuthorizationTimeoutMs))
	defer cancel()
	removeCallback, err := a.registerCallback(server, attempt, signal)
	if err != nil {
		return a.safeFailure(err)
	}
	attempt.mu.Lock()
	attempt.removeCallback = removeCallback
	attempt.mu.Unlock()
	if _, err := a.authorize(signal, attempt, session, server); err != nil {
		if errors.Is(signal.Err(), context.DeadlineExceeded) {
			return NewMcpLocalError("MCP OAuth authorization timed out", CodeTimeout, err)
		}
		// A withdrawn attempt settles as cancelled, so its interrupted work is
		// not a failure to log.
		if signal.Err() != nil {
			return SafeOAuthError(err)
		}
		return a.safeFailure(err)
	}
	return nil
}

// registerCallback installs the redirect handler on the WebServer. The
// authorization server's redirect is a cross-site navigation, which route
// admission refuses, so the callback answers before route selection and only
// for the redirect URI's own authority and path.
func (a *McpOAuthAuthorization) registerCallback(server *webserver.WebServer, attempt *oauthAttempt, signal context.Context) (func(), error) {
	origin, err := server.GetOrigin()
	if err != nil {
		return nil, err
	}
	// DSH's redirect URI is the Web server's origin plus the callback path;
	// getOrigin() carries no path of its own.
	path := "/mcp/oauth/callback/" + sha256Hex([]string{string(a.credentials.Key)})
	authority := ""
	if base, err := url.Parse(origin); err == nil {
		authority = base.Host
	}
	redirect := strings.TrimSuffix(origin, "/") + path
	a.mu.Lock()
	a.redirect = redirect
	a.mu.Unlock()
	disposer, err := webserver.OnRequest(a.ctx, func(w http.ResponseWriter, r *http.Request, next func() error) error {
		if r.URL.Path != path || (authority != "" && r.Host != authority) {
			return next()
		}
		received := r.URL.Query()
		receivedState := received.Get("state")
		validState := len(receivedState) == len(attempt.state) && constantTimeEqual(receivedState, attempt.state)
		if r.Method != http.MethodGet || !validState || len(received["state"]) != 1 ||
			len(received["iss"]) > 1 || len(received["code"]) > 1 || len(received["error"]) > 1 ||
			received.Has("code") == received.Has("error") ||
			received.Has("code") && received.Get("code") == "" || received.Has("error") && received.Get("error") == "" {
			writeCallback(w, http.StatusBadRequest, "incomplete")
			return nil
		}
		attempt.mu.Lock()
		phase := attempt.view.Phase
		issuer := attempt.issuer
		consumed := attempt.consumed
		attempt.mu.Unlock()
		if signal.Err() != nil || consumed || phase != PhaseWaitingBrowser {
			writeCallback(w, http.StatusGone, "incomplete")
			return nil
		}
		if err := validateAuthorizationResponseIssuer(received.Get("iss"), received.Has("iss"), issuer); err != nil {
			writeCallback(w, http.StatusBadRequest, "incomplete")
			return nil
		}
		attempt.mu.Lock()
		attempt.consumed = true
		attempt.mu.Unlock()
		if received.Has("error") {
			code := received.Get("error")
			writeCallback(w, http.StatusOK, "incomplete")
			if code == "access_denied" {
				attempt.abort()
			} else if code == OAuthInvalidClient {
				attempt.code <- oauthCallback{err: &OAuthResponseError{Code: OAuthInvalidClient, Description: "MCP OAuth client registration was rejected"}}
			} else {
				attempt.code <- oauthCallback{err: NewMcpLocalError("MCP OAuth authorization was rejected", CodeOAuthFailed, nil)}
			}
			return nil
		}
		writeCallback(w, http.StatusOK, "received")
		attempt.code <- oauthCallback{code: received.Get("code"), iss: received.Get("iss")}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(disposer.Dispose) }, nil
}

// validateAuthorizationResponseIssuer applies RFC 9207 to one accepted
// callback against the discovered authorization-server identity: an expected
// issuer makes a mismatching `iss` fatal, and a missing `iss` fatal once the
// server advertised the parameter.
func validateAuthorizationResponseIssuer(value string, present bool, expected *oauthIssuer) error {
	if expected == nil {
		return nil
	}
	if !present {
		if expected.issParameterSupported {
			return fmt.Errorf("MCP OAuth authorization response issuer is missing")
		}
		return nil
	}
	if value != expected.issuer {
		return fmt.Errorf("MCP OAuth authorization response issuer %q does not match %q", value, expected.issuer)
	}
	return nil
}

func writeCallback(w http.ResponseWriter, status int, page string) {
	w.Header().Set("cache-control", "no-store")
	w.Header().Set("content-type", "text/html; charset=utf-8")
	w.Header().Set("content-security-policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, oauthCallbackPages[page])
}

// authorize runs discovery, registration, the browser wait, and the exchange.
func (a *McpOAuthAuthorization) authorize(signal context.Context, attempt *oauthAttempt, session authsvc.AuthorizationSession, server *webserver.WebServer) (*McpOAuthGrant, error) {
	resolved, err := a.binding.Resolve(signal)
	if err != nil {
		return nil, err
	}
	serverURL := resolved.URL
	if _, err := url.Parse(serverURL); err != nil {
		return nil, err
	}
	fetch := oauthFetch(signal, a.config.OAuth.RequestTimeoutMs)
	challenge, err := readChallenge(signal, fetch, serverURL, resolved.Headers)
	if err != nil {
		return nil, err
	}
	metadata, err := discoverMetadata(signal, fetch, serverURL, challenge)
	if err != nil {
		return nil, err
	}
	// The callback's optional `iss` is checked against this identity.
	attempt.mu.Lock()
	attempt.issuer = &oauthIssuer{
		issuer:                metadata.Issuer,
		issParameterSupported: metadata.AuthorizationResponseIssParameterSupported,
	}
	state := attempt.state
	attempt.mu.Unlock()
	a.mu.Lock()
	redirectURI := a.redirect
	a.mu.Unlock()
	if redirectURI == "" {
		return nil, NewMcpLocalError("MCP OAuth redirect URI is unavailable", CodeOAuthFailed, nil)
	}
	clientKey := a.credentials.ClientKey(serverURL, metadata.Issuer, redirectURI)
	information, err := a.credentials.Client(clientKey, metadata.Issuer)
	if err != nil {
		if _, required := OAuthFailure(err); !required {
			return nil, err
		}
		information = nil
	}
	if information == nil {
		if a.config.OAuth.ClientID != "" {
			information = &OAuthClientInformation{ClientID: a.config.OAuth.ClientID}
			if err := a.credentials.SaveClient(signal, clientKey, metadata.Issuer, *information); err != nil {
				return nil, err
			}
		} else {
			registered, err := registerClient(signal, fetch, metadata, redirectURI, a.config.OAuth.Scope)
			if err != nil {
				return nil, err
			}
			if err := a.credentials.SaveClient(signal, clientKey, metadata.Issuer, *registered); err != nil {
				return nil, err
			}
			information = registered
		}
	}
	a.binding.Remember(information.ClientSecret)
	verifier := base64URL(randomBytes(32))
	scope := a.config.OAuth.Scope
	if scope == "" {
		scope = challenge.scope
	}
	authorizationURL, err := buildAuthorizationURL(metadata, *information, redirectURI, state, verifier, scope, challenge.resource)
	if err != nil {
		return nil, err
	}
	if err := AssertOAuthURL(authorizationURL); err != nil {
		return nil, err
	}
	a.update(attempt, PhaseWaitingBrowser, authorizationURL, "")
	var callback oauthCallback
	select {
	case callback = <-attempt.code:
	case <-signal.Done():
		return nil, signal.Err()
	}
	if callback.err != nil {
		return nil, callback.err
	}
	a.binding.Remember(callback.code)
	if err := signal.Err(); err != nil {
		return nil, err
	}
	a.update(attempt, PhaseExchanging, "", "")
	tokens, err := exchangeAuthorizationCode(signal, fetch, metadata, *information, callback.code, callback.iss, verifier, redirectURI, challenge.resource)
	if err != nil {
		if response, ok := asOAuthResponseError(err); ok && response.Code == OAuthInvalidClient {
			_ = a.credentials.InvalidateClient(clientKey)
		}
		return nil, err
	}
	a.binding.Remember(tokens.AccessToken)
	a.binding.Remember(tokens.RefreshToken)
	if err := signal.Err(); err != nil {
		return nil, err
	}
	grant := &McpOAuthGrant{
		Version: 1, Type: OAuthGrantType, ID: RandomID(), ServerURL: serverURL, Issuer: metadata.Issuer,
		ClientKey: string(clientKey), ClientID: information.ClientID,
		ConfiguredClientID: a.config.OAuth.ClientID, ConfiguredScope: a.config.OAuth.Scope,
		Resource: challenge.resource, Metadata: metadata, Tokens: *tokens,
	}
	if tokens.ExpiresIn != nil {
		expires := float64(time.Now().UnixMilli()) + *tokens.ExpiresIn*1000
		grant.ExpiresAt = &expires
	}
	a.update(attempt, PhaseCommitting, "", "")
	// The authorization session owns the commit: it rejects a withdrawn
	// attempt and confirms the record landed before reporting `authorized`.
	if err := session.Commit(OAuthRecord(grant)); err != nil {
		return nil, err
	}
	return grant, nil
}

// challenge is the parsed `WWW-Authenticate` of the MCP endpoint.
type challenge struct {
	resourceMetadataURL string
	scope               string
	resource            string
}

// readChallenge reads the endpoint's authentication challenge.
func readChallenge(ctx context.Context, fetch FetchFunc, serverURL string, headers map[string]string) (challenge, error) {
	requestHeaders := http.Header{}
	requestHeaders.Set("accept", "application/json, text/event-stream")
	for name, value := range headers {
		requestHeaders.Set(name, value)
	}
	requestHeaders.Set("authorization", "")
	request := &httpRequest{Method: http.MethodPost, URL: serverURL, Headers: requestHeaders, Body: []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"dsh-mcp-client","version":"0.0.1"}}}`)}
	response, err := fetch(ctx, request)
	if err != nil {
		return challenge{}, err
	}
	defer func() { _ = response.Body.Close() }()
	parsed := challenge{}
	parameters := parseWWWAuthenticate(response.Header.Get("www-authenticate"))
	parsed.resourceMetadataURL = parameters["resource_metadata"]
	parsed.scope = parameters["scope"]
	parsed.resource = parameters["resource"]
	if response.Status != http.StatusUnauthorized && response.Status != http.StatusForbidden {
		return challenge{}, NewMcpLocalError("MCP server did not answer the OAuth challenge: HTTP "+itoa(response.Status), CodeOAuthFailed, nil)
	}
	if parsed.resource == "" {
		parsed.resource = serverURL
	}
	return parsed, nil
}

// parseWWWAuthenticate reads one challenge's auth-params, skipping the scheme
// token (`Bearer ...`) and honoring quoted values (`extractWWWAuthenticateParams`).
func parseWWWAuthenticate(header string) map[string]string {
	parameters := map[string]string{}
	rest := strings.TrimSpace(header)
	if index := strings.IndexAny(rest, " \t"); index >= 0 && !strings.Contains(rest[:index], "=") {
		rest = rest[index+1:]
	}
	for len(rest) > 0 {
		rest = strings.TrimLeft(rest, " \t,")
		if rest == "" {
			break
		}
		key, value, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		key = strings.ToLower(strings.TrimSpace(key))
		rest = value
		if strings.HasPrefix(rest, "\"") {
			end := 1
			for end < len(rest) && rest[end] != '"' {
				end++
			}
			parameters[key] = rest[1:end]
			if end < len(rest) {
				rest = rest[end+1:]
			} else {
				rest = ""
			}
			continue
		}
		end := strings.IndexAny(rest, ", \t")
		if end < 0 {
			end = len(rest)
		}
		parameters[key] = rest[:end]
		rest = rest[end:]
	}
	return parameters
}

// discoverMetadata finds the authorization-server metadata.
func discoverMetadata(ctx context.Context, fetch FetchFunc, serverURL string, challenge challenge) (*OAuthMetadata, error) {
	issuer := ""
	if challenge.resourceMetadataURL != "" {
		body, err := getJSON(ctx, fetch, challenge.resourceMetadataURL)
		if err != nil {
			return nil, err
		}
		var protected struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		if err := json.Unmarshal(body, &protected); err != nil {
			return nil, NewMcpLocalError("MCP OAuth protected-resource metadata is invalid", CodeOAuthFailed, err)
		}
		if len(protected.AuthorizationServers) > 0 {
			issuer = protected.AuthorizationServers[0]
		}
	}
	if issuer == "" {
		parsed, err := url.Parse(serverURL)
		if err != nil {
			return nil, err
		}
		issuer = parsed.Scheme + "://" + parsed.Host
	}
	candidates := []string{
		strings.TrimSuffix(issuer, "/") + "/.well-known/oauth-authorization-server",
		strings.TrimSuffix(issuer, "/") + "/.well-known/openid-configuration",
	}
	var lastErr error
	for _, candidate := range candidates {
		body, err := getJSON(ctx, fetch, candidate)
		if err != nil {
			lastErr = err
			continue
		}
		metadata := &OAuthMetadata{}
		if err := json.Unmarshal(body, metadata); err != nil {
			lastErr = err
			continue
		}
		if metadata.AuthorizationEndpoint == "" || metadata.TokenEndpoint == "" {
			lastErr = NewMcpLocalError("MCP OAuth authorization-server metadata is incomplete", CodeOAuthFailed, nil)
			continue
		}
		if metadata.Issuer == "" {
			metadata.Issuer = issuer
		}
		return metadata, nil
	}
	if lastErr == nil {
		lastErr = NewMcpLocalError("MCP OAuth issuer is unavailable", CodeOAuthFailed, nil)
	}
	return nil, lastErr
}

func getJSON(ctx context.Context, fetch FetchFunc, endpoint string) ([]byte, error) {
	headers := http.Header{}
	headers.Set("accept", "application/json")
	response, err := fetch(ctx, &httpRequest{Method: http.MethodGet, URL: endpoint, Headers: headers})
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.Status < 200 || response.Status >= 300 {
		return nil, NewMcpLocalError("MCP OAuth metadata request failed: HTTP "+itoa(response.Status), CodeOAuthFailed, nil)
	}
	return body, nil
}

// registerClient performs dynamic client registration (RFC 7591).
func registerClient(ctx context.Context, fetch FetchFunc, metadata *OAuthMetadata, redirectURI, scope string) (*OAuthClientInformation, error) {
	if metadata.RegistrationEndpoint == "" {
		return nil, NewMcpLocalError("MCP OAuth authorization server does not support dynamic client registration", CodeOAuthFailed, nil)
	}
	request := map[string]any{
		"client_name":                "DeepSeek Harness",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
	if scope != "" {
		request["scope"] = scope
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	headers := http.Header{}
	headers.Set("content-type", "application/json")
	headers.Set("accept", "application/json")
	response, err := fetch(ctx, &httpRequest{Method: http.MethodPost, URL: metadata.RegistrationEndpoint, Headers: headers, Body: encoded})
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.Status < 200 || response.Status >= 300 {
		return nil, NewMcpLocalError("MCP OAuth client registration failed: HTTP "+itoa(response.Status), CodeOAuthFailed, nil)
	}
	var information OAuthClientInformation
	if err := json.Unmarshal(body, &information); err != nil || information.ClientID == "" {
		return nil, NewMcpLocalError("MCP OAuth client registration returned an invalid response", CodeOAuthFailed, nil)
	}
	return &information, nil
}

// buildAuthorizationURL composes the browser authorization request with PKCE.
func buildAuthorizationURL(metadata *OAuthMetadata, information OAuthClientInformation, redirectURI, state, verifier, scope, resource string) (string, error) {
	endpoint, err := url.Parse(metadata.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	query := endpoint.Query()
	query.Set("response_type", "code")
	query.Set("client_id", information.ClientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("state", state)
	query.Set("code_challenge", pkceChallenge(verifier))
	query.Set("code_challenge_method", "S256")
	if scope != "" {
		query.Set("scope", scope)
	}
	if resource != "" {
		query.Set("resource", resource)
	}
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

// exchangeAuthorizationCode trades the code for tokens (RFC 6749 §4.1.3).
func exchangeAuthorizationCode(ctx context.Context, fetch FetchFunc, metadata *OAuthMetadata, information OAuthClientInformation, code, iss, verifier, redirectURI, resource string) (*OAuthTokens, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", information.ClientID)
	form.Set("code_verifier", verifier)
	// RFC 9207: the issuer is echoed back when the callback carried one.
	if iss != "" {
		form.Set("iss", iss)
	}
	if resource != "" {
		form.Set("resource", resource)
	}
	return tokenRequest(ctx, fetch, metadata.TokenEndpoint, form, information)
}

// refreshTokens exchanges a refresh token (RFC 6749 §6).
func refreshTokens(ctx context.Context, grant *McpOAuthGrant, information *OAuthClientInformation, fetch FetchFunc) (*OAuthTokens, error) {
	endpoint := ""
	if grant.Metadata != nil {
		endpoint = grant.Metadata.TokenEndpoint
	}
	if endpoint == "" {
		return nil, NewMcpLocalError("MCP OAuth token endpoint is unavailable", CodeOAuthFailed, nil)
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", grant.Tokens.RefreshToken)
	form.Set("client_id", information.ClientID)
	if grant.Resource != "" {
		form.Set("resource", grant.Resource)
	}
	return tokenRequest(ctx, fetch, endpoint, form, *information)
}

// tokenRequest posts one token request and parses its answer.
func tokenRequest(ctx context.Context, fetch FetchFunc, endpoint string, form url.Values, information OAuthClientInformation) (*OAuthTokens, error) {
	headers := http.Header{}
	headers.Set("content-type", "application/x-www-form-urlencoded")
	headers.Set("accept", "application/json")
	if information.ClientSecret != "" {
		headers.Set("authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(information.ClientID)+":"+url.QueryEscape(information.ClientSecret))))
	}
	response, err := fetch(ctx, &httpRequest{Method: http.MethodPost, URL: endpoint, Headers: headers, Body: []byte(form.Encode())})
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.Status < 200 || response.Status >= 300 {
		var failure struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
			URI         string `json:"error_uri"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return nil, &OAuthResponseError{Code: failure.Error, Description: failure.Description, URI: failure.URI}
		}
		return nil, NewMcpLocalError("MCP OAuth token request failed: HTTP "+itoa(response.Status), CodeOAuthFailed, nil)
	}
	var tokens OAuthTokens
	if err := json.Unmarshal(body, &tokens); err != nil || tokens.AccessToken == "" {
		return nil, NewMcpLocalError("MCP OAuth token response is invalid", CodeOAuthFailed, nil)
	}
	return &tokens, nil
}

func asOAuthResponseError(err error) (*OAuthResponseError, bool) {
	var failure *OAuthResponseError
	if errors.As(err, &failure) {
		return failure, true
	}
	return nil, false
}

// pkceChallenge is the S256 code challenge of one verifier.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64URL(sum[:])
}

func base64URL(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func randomBytes(count int) []byte {
	buffer := make([]byte, count)
	if _, err := rand.Read(buffer); err != nil {
		for index := range buffer {
			buffer[index] = byte(index * 7)
		}
	}
	return buffer
}

// parseWithSchema validates raw configuration through a schema and decodes it.
func parseWithSchema(schema *schemastery.Schema, raw any, out any) error {
	validated, err := schema.Validate(raw)
	if err != nil {
		return err
	}
	return schemastery.Decode(validated, out)
}

// constantTimeEqual compares two strings without leaking their contents.
func constantTimeEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

var _ = fmt.Sprintf
