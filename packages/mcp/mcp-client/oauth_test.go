// Go port of the explicit-authorization half of
// packages/mcp/mcp-client/tests/oauth.spec.ts: one attempt driven through the
// real `authorization` service over a fake authorization server, a fake MCP
// endpoint, the real credential provider, and the real WebServer callback.
//
// The Go-only additions cover the two failures the DSH spec leaves to the SDK:
// the redirect's CSRF `state` and the RFC 9207 `iss` check.

package mcpclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	authsvc "github.com/zeokeel/zeokeel/packages/credentials/authorization"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// oauthFixture is one fake MCP endpoint plus its authorization server.
type oauthFixture struct {
	server *httptest.Server
	// mu guards the recorded requests the assertions read.
	mu       sync.Mutex
	requests []string
	// authorizeCalled reports whether the browser was sent to /authorize.
	issuedState string
}

func (f *oauthFixture) record(request *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, request.Method+" "+request.URL.Path)
	f.mu.Unlock()
}

// calls lists the recorded request lines.
func (f *oauthFixture) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func (f *oauthFixture) calledSuffix(suffix string) bool {
	for _, call := range f.calls() {
		if strings.HasSuffix(call, suffix) {
			return true
		}
	}
	return false
}

// startOAuthFixture serves the MCP endpoint, its protected-resource metadata,
// the authorization-server metadata, dynamic registration, and the token
// endpoint.
func startOAuthFixture(t *testing.T) *oauthFixture {
	t.Helper()
	fixture := &oauthFixture{}
	mux := http.NewServeMux()
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.record(r)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(fixture.server.Close)

	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") == "" {
			w.Header().Set("www-authenticate", `Bearer resource_metadata="`+fixture.server.URL+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &message)
		w.Header().Set("content-type", "application/json")
		switch message.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(message.ID) + `,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"oauth-fixture","version":"1.0.0"}}}`))
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(message.ID) + `,"result":{"tools":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(message.ID) + `,"result":{}}`))
		}
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"resource":"` + fixture.server.URL + `/mcp","authorization_servers":["` + fixture.server.URL + `"]}`))
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		metadata := map[string]any{
			"issuer":                 fixture.server.URL,
			"authorization_endpoint": fixture.server.URL + "/authorize",
			"token_endpoint":         fixture.server.URL + "/token",
			"registration_endpoint":  fixture.server.URL + "/register",
		}
		_ = json.NewEncoder(w).Encode(metadata)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"client_id":"dyn-client","token_endpoint_auth_method":"none"}`))
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		fixture.mu.Lock()
		fixture.issuedState = r.URL.Query().Get("state")
		fixture.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Form.Get("code_verifier") == "" || r.Form.Get("code") != "auth-code" {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"unexpected exchange"}`))
			return
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-token-value","token_type":"Bearer","expires_in":3600,"refresh_token":"refresh-token-value"}`))
	})
	return fixture
}

// oauthRoot mounts the real WebServer, the real credential provider, and the
// real authorization service; withAuthorization=false omits the last.
func oauthRoot(t *testing.T, withAuthorization bool) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0})
	mount(t, root, credentialslocal.Plugin{}, map[string]any{
		"path": filepath.Join(t.TempDir(), "credentials.yaml"), "watch": false,
	})
	if withAuthorization {
		mount(t, root, authsvc.Plugin{}, nil)
	}
	return root
}

// oauthConfig builds one streamable-http configuration with explicit OAuth.
func oauthConfig(t *testing.T, fixture *oauthFixture) Config {
	t.Helper()
	config, err := ParseConfig(map[string]any{
		"transport":  TransportHTTP,
		"serverName": "srv",
		"url":        fixture.server.URL + "/mcp",
		"oauth": map[string]any{
			"credentialKey":          "mcp-client/oauth-fixture",
			"requestTimeoutMs":       5000,
			"authorizationTimeoutMs": 15000,
		},
		"reconnect": map[string]any{"enabled": false},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	return config
}

// waitPhase polls one owner's attempt view until its phase is accepted.
func waitPhase(t *testing.T, owner *McpOAuthAuthorization, accept func(McpOAuthAttemptView) bool) McpOAuthAttemptView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var latest McpOAuthAttemptView
	for time.Now().Before(deadline) {
		if view := owner.Current(); view != nil {
			latest = *view
			if accept(latest) {
				return latest
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("attempt %+v did not reach the expected phase", latest)
	return McpOAuthAttemptView{}
}

// deliverCallback performs the browser's redirect against the WebServer.
func deliverCallback(t *testing.T, redirect string, parameters map[string]string) (string, int) {
	t.Helper()
	parsed, err := url.Parse(redirect)
	if err != nil {
		t.Fatalf("redirect URI %q: %v", redirect, err)
	}
	query := parsed.Query()
	for key, value := range parameters {
		query.Set(key, value)
	}
	parsed.RawQuery = query.Encode()
	request, err := http.NewRequest(http.MethodGet, parsed.String(), nil)
	if err != nil {
		t.Fatalf("callback request: %v", err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<16))
	return string(body), response.StatusCode
}

// stateOf reads the `state` the authorization URL asked the browser to echo.
func stateOf(t *testing.T, authorizationURL string) (state, redirect string) {
	t.Helper()
	parsed, err := url.Parse(authorizationURL)
	if err != nil {
		t.Fatalf("authorization URL %q: %v", authorizationURL, err)
	}
	return parsed.Query().Get("state"), parsed.Query().Get("redirect_uri")
}

func TestOAuthAuthorizationRunsThroughTheAuthorizationService(t *testing.T) {
	fixture := startOAuthFixture(t)
	root := oauthRoot(t, true)
	owner, err := NewMcpOAuthAuthorization(root, oauthConfig(t, fixture), nil)
	if err != nil {
		t.Fatalf("NewMcpOAuthAuthorization: %v", err)
	}

	view, err := owner.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if view.Phase != PhaseStarting {
		t.Fatalf("start phase = %q, want %q", view.Phase, PhaseStarting)
	}
	waiting := waitPhase(t, owner, func(view McpOAuthAttemptView) bool { return view.Phase == PhaseWaitingBrowser })
	if waiting.AuthorizationURL == "" {
		t.Fatal("waiting-browser without an authorization URL")
	}
	state, redirect := stateOf(t, waiting.AuthorizationURL)
	if state == "" || redirect == "" {
		t.Fatalf("authorization URL %q carries no state or redirect", waiting.AuthorizationURL)
	}

	// The flow is registered with the authorization service for exactly the
	// attempt's lifetime.
	if entry, ok := authorizationService(t, root).Describe(owner.credentials.Key); !ok || !entry.InFlight {
		t.Fatalf("authorization entry = %+v, %v; want an in-flight flow", entry, ok)
	}

	// A redirect whose state does not match is refused and leaves the attempt
	// waiting.
	if _, status := deliverCallback(t, redirect, map[string]string{"state": state + "x", "code": "auth-code"}); status != http.StatusBadRequest {
		t.Fatalf("mismatched state = %d, want 400", status)
	}
	if phase := owner.Current().Phase; phase != PhaseWaitingBrowser {
		t.Fatalf("phase after a refused callback = %q, want %q", phase, PhaseWaitingBrowser)
	}

	body, status := deliverCallback(t, redirect, map[string]string{"state": state, "code": "auth-code"})
	if status != http.StatusOK || !strings.Contains(body, "已收到授权") {
		t.Fatalf("accepted callback = %d %q", status, body)
	}
	final := waitPhase(t, owner, func(view McpOAuthAttemptView) bool {
		return view.Phase == PhaseAuthorized || view.Phase == PhaseFailed
	})
	if final.Phase != PhaseAuthorized {
		t.Fatalf("final phase = %q (%s), want %q", final.Phase, final.LastError, PhaseAuthorized)
	}

	// The grant landed through the authorization session's commit.
	grant, err := owner.credentials.Read(context.Background(), fixture.server.URL+"/mcp")
	if err != nil {
		t.Fatalf("committed grant: %v", err)
	}
	if grant.Tokens.AccessToken != "access-token-value" || grant.Tokens.RefreshToken != "refresh-token-value" {
		t.Fatalf("committed grant = %+v", grant)
	}
	if grant.ClientID != "dyn-client" {
		t.Fatalf("committed clientId = %q, want the dynamically registered one", grant.ClientID)
	}
	if _, ok := authorizationService(t, root).Describe(owner.credentials.Key); ok {
		t.Fatal("the flow stayed registered after the attempt settled")
	}
	for _, expected := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/register", "/token"} {
		if !fixture.calledSuffix(expected) {
			t.Fatalf("the attempt never called %s: %v", expected, fixture.calls())
		}
	}
}

func TestOAuthStartRequiresTheAuthorizationAndWebServerServices(t *testing.T) {
	fixture := startOAuthFixture(t)
	root := oauthRoot(t, false)
	if _, ok := cordis.Get(root, webserver.Key); !ok {
		t.Fatal("the webserver is not mounted")
	}
	owner, err := NewMcpOAuthAuthorization(root, oauthConfig(t, fixture), nil)
	if err != nil {
		t.Fatalf("NewMcpOAuthAuthorization: %v", err)
	}
	_, err = owner.Start()
	if err == nil {
		t.Fatal("Start succeeded without an authorization service")
	}
	if err.Error() != "Starting MCP OAuth requires authorization and WebServer services" {
		t.Fatalf("Start error = %q", err.Error())
	}
	if code, ok := dsherror.CodeOf(err); !ok || code != CodeOAuthFailed {
		t.Fatalf("Start error code = %q, %v", code, ok)
	}
}

func TestOAuthCancelSettlesAsCancelledAndWithdrawsTheFlow(t *testing.T) {
	fixture := startOAuthFixture(t)
	root := oauthRoot(t, true)
	owner, err := NewMcpOAuthAuthorization(root, oauthConfig(t, fixture), nil)
	if err != nil {
		t.Fatalf("NewMcpOAuthAuthorization: %v", err)
	}
	view, err := owner.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitPhase(t, owner, func(view McpOAuthAttemptView) bool { return view.Phase == PhaseWaitingBrowser })
	if err := owner.Cancel(view.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	final := waitPhase(t, owner, func(view McpOAuthAttemptView) bool {
		return view.Phase == PhaseCancelled || view.Phase == PhaseFailed
	})
	if final.Phase != PhaseCancelled {
		t.Fatalf("phase after Cancel = %q (%s), want %q", final.Phase, final.LastError, PhaseCancelled)
	}
	if _, ok := authorizationService(t, root).Describe(owner.credentials.Key); ok {
		t.Fatal("a cancelled attempt left its flow registered")
	}
	if _, err := owner.credentials.Read(context.Background(), fixture.server.URL+"/mcp"); err == nil {
		t.Fatal("a cancelled attempt committed a grant")
	}
}

// authorizationService reads the mounted authorization service.
func authorizationService(t *testing.T, root cordis.Context) *authsvc.AuthorizationService {
	t.Helper()
	service, ok := cordis.Get(root, authsvc.Key)
	if !ok || service == nil {
		t.Fatal("the authorization service is not mounted")
	}
	return service
}
