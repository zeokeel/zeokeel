// Port of pi-ai 1.7.0 auth/oauth behaviour: every flow against local fake
// endpoints (no vendor is contacted), the stored-grant refresh path, and one
// end-to-end sign-in through the harness authorization seam.

package llmpiai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// scriptedInteraction answers prompts from a queue and records what the flow
// reported.
type scriptedInteraction struct {
	mu      sync.Mutex
	answers []string
	prompts []piAuthPrompt
	events  []piAuthEvent
	signal  context.Context
}

func (s *scriptedInteraction) Prompt(prompt piAuthPrompt) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prompts = append(s.prompts, prompt)
	if len(s.answers) == 0 {
		return "", fmt.Errorf("unexpected prompt: %s", prompt.Message)
	}
	answer := s.answers[0]
	s.answers = s.answers[1:]
	return answer, nil
}

func (s *scriptedInteraction) Notify(event piAuthEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
}

func (s *scriptedInteraction) Signal() context.Context {
	if s.signal != nil {
		return s.signal
	}
	return context.Background()
}

// fakeEndpoint records one request and answers with a canned body.
type fakeEndpoint struct {
	mu       sync.Mutex
	requests []capturedRequest
	reply    func(request capturedRequest) (int, string)
}

func newFakeEndpoint(reply func(capturedRequest) (int, string)) (*fakeEndpoint, *httptest.Server) {
	endpoint := &fakeEndpoint{reply: reply}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readAllString(r.Body)
		request := capturedRequest{method: r.Method, url: r.URL.String(), headers: r.Header.Clone(), body: body}
		endpoint.mu.Lock()
		endpoint.requests = append(endpoint.requests, request)
		endpoint.mu.Unlock()
		status, reply := endpoint.reply(request)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	return endpoint, server
}

func jsonReply(body string) func(capturedRequest) (int, string) {
	return func(capturedRequest) (int, string) { return http.StatusOK, body }
}

func formValue(t *testing.T, request capturedRequest, name string) string {
	t.Helper()
	values, err := url.ParseQuery(request.body)
	if err != nil {
		t.Fatalf("form body %q: %v", request.body, err)
	}
	return values.Get(name)
}

// TestOAuthXAIDeviceCodeLogin is auth/oauth/xai.js: device authorization, the
// device-code poll, and the grant it produces.
func TestOAuthXAIDeviceCodeLogin(t *testing.T) {
	polls := 0
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(func(capturedRequest) (int, string) {
		return http.StatusOK, ""
	})
	defer server.Close()
	endpoint.reply = func(request capturedRequest) (int, string) {
		switch {
		case strings.HasSuffix(request.url, "/oauth2/device/code"):
			return http.StatusOK, `{"device_code":"dev-1","user_code":"USER-1","verification_uri":"https://x.ai/device","expires_in":900,"interval":0.001}`
		case strings.HasSuffix(request.url, "/oauth2/token"):
			if request.body == oauthForm("grant_type", "urn:ietf:params:oauth:grant-type:device_code",
				"client_id", xaiOAuth.clientID, "device_code", "dev-1") {
				polls++
				pollReply := func() (int, string) {
					if polls == 1 {
						return http.StatusBadRequest, `{"error":"authorization_pending"}`
					}
					return http.StatusOK, `{"access_token":"xai-access","refresh_token":"xai-refresh","expires_in":3600}`
				}
				return pollReply()
			}
			if strings.Contains(request.body, "grant_type=refresh_token") {
				return http.StatusOK, `{"access_token":"xai-access-2","refresh_token":"xai-refresh-2","expires_in":3600}`
			}
		}
		return http.StatusNotFound, "{}"
	}
	saved := xaiOAuth
	defer func() { xaiOAuth = saved }()
	xaiOAuth.deviceCodeURL = server.URL + "/oauth2/device/code"
	xaiOAuth.tokenURL = server.URL + "/oauth2/token"
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	interaction := &scriptedInteraction{}
	grant, err := xaiLogin(nil, interaction)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if got := oauthGrantString(grant, oauthAccessField); got != "xai-access" {
		t.Fatalf("access = %q", got)
	}
	if got := oauthGrantString(grant, oauthRefreshField); got != "xai-refresh" {
		t.Fatalf("refresh = %q", got)
	}
	if p := interaction.events[0]; p.Type != "device_code" || p.UserCode != "USER-1" || p.VerificationURI != "https://x.ai/device" {
		t.Fatalf("device_code notice = %+v", p)
	}
	if len(interaction.events) != 1 {
		t.Fatalf("events = %+v", interaction.events)
	}
	// A refresh reuses the device flow's token endpoint shape.
	refreshed, err := xaiRefresh(nil, grant, context.Background())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := oauthGrantString(refreshed, oauthAccessField); got != "xai-access-2" {
		t.Fatalf("refreshed access = %q", got)
	}
}

// TestOAuthAnthropicCopyCodeLogin is the headless branch of
// auth/oauth/anthropic.js: a `code#state` paste and the JSON exchange.
func TestOAuthAnthropicCopyCodeLogin(t *testing.T) {
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(jsonReply(`{"access_token":"ant-access","refresh_token":"ant-refresh","expires_in":3600}`))
	defer server.Close()
	saved := anthropicOAuth
	defer func() { anthropicOAuth = saved }()
	anthropicOAuth.tokenURL = server.URL + "/v1/oauth/token"
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	interaction := &scriptedInteraction{answers: []string{"copy_code", "the-code"}}
	grant, err := anthropicLogin(nil, interaction)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if oauthGrantString(grant, oauthAccessField) != "ant-access" || oauthGrantString(grant, oauthRefreshField) != "ant-refresh" {
		t.Fatalf("grant = %s", jsStringify(grant))
	}
	if len(interaction.prompts) != 2 || interaction.prompts[0].Kind != "select" || interaction.prompts[1].Kind != "manual_code" {
		t.Fatalf("prompts = %+v", interaction.prompts)
	}
	if len(interaction.events) != 2 || interaction.events[0].Type != "auth_url" || interaction.events[1].Type != "progress" {
		t.Fatalf("events = %+v", interaction.events)
	}
	if !strings.Contains(interaction.events[0].URL, "code_challenge_method=S256") {
		t.Fatalf("authorize url = %s", interaction.events[0].URL)
	}
	if len(endpoint.requests) != 1 {
		t.Fatalf("requests = %d", len(endpoint.requests))
	}
	request := endpoint.requests[0]
	var body map[string]any
	if err := json.Unmarshal([]byte(request.body), &body); err != nil {
		t.Fatalf("body %q: %v", request.body, err)
	}
	if body["grant_type"] != "authorization_code" || body["code"] != "the-code" ||
		body["redirect_uri"] != anthropicOAuth.copyCodeRedirect || body["code_verifier"] == "" ||
		body["state"] == "" {
		t.Fatalf("exchange body = %v", body)
	}
	if request.headers.Get("content-type") != "application/json" {
		t.Fatalf("content-type = %q", request.headers.Get("content-type"))
	}
}

// TestOAuthOpenRouterExchange is auth/oauth/openrouter.js's key exchange: a
// permanent API key, not an expiring token pair.
func TestOAuthOpenRouterExchange(t *testing.T) {
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(jsonReply(`{"key":"sk-or-permanent"}`))
	defer server.Close()
	saved := openrouterOAuth
	defer func() { openrouterOAuth = saved }()
	openrouterOAuth.tokenURL = server.URL + "/api/v1/auth/keys"
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	grant, err := openrouterExchange(nil, "the-code", "the-verifier", context.Background())
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if oauthGrantString(grant, oauthAccessField) != "sk-or-permanent" || oauthGrantString(grant, oauthRefreshField) != "" {
		t.Fatalf("grant = %s", jsStringify(grant))
	}
	if expires := oauthGrantExpires(grant); expires != javaScriptMaxSafeInteger {
		t.Fatalf("expires = %v", expires)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(endpoint.requests[0].body), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "the-code" || body["code_verifier"] != "the-verifier" || body["code_challenge_method"] != "S256" {
		t.Fatalf("exchange body = %v", body)
	}
}

// TestOAuthGitHubCopilotDeviceLogin is auth/oauth/github-copilot.js: the device
// flow, the Copilot token exchange (whose token names the account's endpoint),
// and the account's model list.
func TestOAuthGitHubCopilotDeviceLogin(t *testing.T) {
	token := "tid=1;exp=2000000000;proxy-ep=proxy.enterprise.githubcopilot.com;sku=1"
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(nil)
	defer server.Close()
	endpoint.reply = func(request capturedRequest) (int, string) {
		switch {
		case strings.HasSuffix(request.url, "/login/device/code"):
			return http.StatusOK, `{"device_code":"gh-device","user_code":"GH-USER","verification_uri":"https://github.com/login/device","expires_in":900,"interval":0.001}`
		case strings.HasSuffix(request.url, "/login/oauth/access_token"):
			return http.StatusOK, `{"access_token":"gh-access"}`
		case strings.HasSuffix(request.url, "/copilot_internal/v2/token"):
			return http.StatusOK, fmt.Sprintf(`{"token":%q,"expires_at":1893456000}`, token)
		case strings.HasSuffix(request.url, "/models"):
			return http.StatusOK, `{"data":[{"id":"gemini-3.8-flash","capabilities":{"type":"chat","supports":{"tool_calls":true}},"model_picker_enabled":true},{"id":"gpt-5.3-codex","capabilities":{"type":"chat"},"model_picker_enabled":true,"policy":{"state":"disabled"}}]}`
		case strings.HasSuffix(request.url, "/models/gpt-5.3-codex/policy"):
			return http.StatusOK, `{}`
		}
		return http.StatusNotFound, "{}"
	}
	// The flow derives every URL from the GitHub domain, so the test points
	// them at the fake server.
	copilotEndpointOverride.device = server.URL + "/login/device/code"
	copilotEndpointOverride.accessToken = server.URL + "/login/oauth/access_token"
	copilotEndpointOverride.copilotToken = server.URL + "/copilot_internal/v2/token"
	copilotEndpointOverride.apiBase = server.URL
	defer func() {
		copilotEndpointOverride = struct {
			device       string
			accessToken  string
			copilotToken string
			apiBase      string
		}{}
	}()
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	interaction := &scriptedInteraction{answers: []string{""}}
	grant, err := copilotLogin(nil, interaction)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if oauthGrantString(grant, oauthAccessField) != token {
		t.Fatalf("access = %q", oauthGrantString(grant, oauthAccessField))
	}
	if oauthGrantString(grant, oauthRefreshField) != "gh-access" {
		t.Fatalf("refresh = %q", oauthGrantString(grant, oauthRefreshField))
	}
	available, _ := arrField(grant, "availableModelIds")
	if len(available) != 1 || available[0] != "gemini-3.8-flash" {
		t.Fatalf("availableModelIds = %v", available)
	}
	// toAuth derives the account's endpoint from the token's proxy-ep.
	copilotEndpointOverride.apiBase = ""
	auth, err := oauthProviderAuth("github-copilot").ToAuth(grant)
	if err != nil {
		t.Fatalf("toAuth: %v", err)
	}
	if auth.BaseURL != "https://api.enterprise.githubcopilot.com" || auth.APIKey != token {
		t.Fatalf("toAuth = %+v", auth)
	}
	copilotEndpointOverride.apiBase = server.URL
}

// TestStoredGrantRefreshesAndDerivesRequestAuth covers resolve.js: an expiring
// grant is refreshed under the store lock and persisted; a valid one is used
// as is.
func TestStoredGrantRefreshesAndDerivesRequestAuth(t *testing.T) {
	stored := &piCredential{Type: "oauth", Grant: oauthGrant("old-access", "old-refresh", time.Now().Add(30*time.Second).UnixMilli())}
	store := &staticCredentialStore{credential: stored}
	models := &piModels{credentials: store}
	provider := &piProvider{ID: "xai", Auth: piProviderAuth{OAuth: oauthProviderAuth("xai")}}
	// The refresh path is the provider's own; point it at a fake endpoint.
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(jsonReply(`{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`))
	defer server.Close()
	saved := xaiOAuth
	defer func() { xaiOAuth = saved }()
	xaiOAuth.tokenURL = server.URL + "/oauth2/token"
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	auth, err := models.resolveProviderAuth(provider, nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if auth.APIKey != "new-access" {
		t.Fatalf("apiKey = %q", auth.APIKey)
	}
	if len(endpoint.requests) != 1 {
		t.Fatalf("refresh requests = %d", len(endpoint.requests))
	}
	if got := formValue(t, endpoint.requests[0], "grant_type"); got != "refresh_token" {
		t.Fatalf("grant_type = %q", got)
	}
	if got := oauthGrantString(store.credential.Grant, oauthAccessField); got != "new-access" {
		t.Fatalf("persisted access = %q", got)
	}
	// A valid grant is not refreshed again.
	endpoint.mu.Lock()
	before := len(endpoint.requests)
	endpoint.mu.Unlock()
	auth, err = models.resolveProviderAuth(provider, nil)
	if err != nil || auth.APIKey != "new-access" {
		t.Fatalf("second resolve = %+v, %v", auth, err)
	}
	endpoint.mu.Lock()
	after := len(endpoint.requests)
	endpoint.mu.Unlock()
	if after != before {
		t.Fatalf("valid grant refreshed again (%d -> %d)", before, after)
	}
}

// memoryCredentials is the credentials provider the login test commits into.
type memoryCredentials struct {
	ctx     cordis.Context
	mu      sync.Mutex
	records map[credentials.CredentialKey]credentials.CredentialRecord
}

func (m *memoryCredentials) Name() string { return credentials.ServiceName }
func (m *memoryCredentials) Resolve(credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	return nil, nil
}
func (m *memoryCredentials) Describe(credentials.CredentialRef) (credentials.CredentialInfo, error) {
	return credentials.CredentialInfo{Writable: true}, nil
}
func (m *memoryCredentials) Set(credentials.CredentialRef, string) error { return nil }
func (m *memoryCredentials) Unset(credentials.CredentialRef) error       { return nil }
func (m *memoryCredentials) ReadRecord(key credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key]
	if !ok {
		return nil, nil
	}
	return &record, nil
}
func (m *memoryCredentials) DescribeRecord(key credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key]
	if !ok {
		return credentials.CredentialRecordInfo{Writable: true}, nil
	}
	return credentials.CredentialRecordInfo{Configured: true, Kind: record.Kind, Writable: true}, nil
}
func (m *memoryCredentials) ListRecords() ([]credentials.CredentialRecordEntry, error) {
	return nil, nil
}
func (m *memoryCredentials) ModifyRecord(key credentials.CredentialKey, mutate credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	m.mu.Lock()
	current := m.records[key]
	var pointer *credentials.CredentialRecord
	if _, ok := m.records[key]; ok {
		pointer = &current
	}
	m.mu.Unlock()
	next, err := mutate(pointer)
	if err != nil || next == nil {
		return pointer, err
	}
	m.mu.Lock()
	m.records[key] = *next
	m.mu.Unlock()
	// The authorization seam watches this event to confirm the commit.
	m.ctx.Emit(credentials.EventRecordUpdated, key)
	return next, nil
}
func (m *memoryCredentials) DeleteRecord(key credentials.CredentialKey) error {
	m.mu.Lock()
	delete(m.records, key)
	m.mu.Unlock()
	return nil
}

// TestLoginFlowOffersOAuthAndCommitsGrant is login.ts: the method list, the
// notice/prompt translation, and the committed grant.
func TestLoginFlowOffersOAuthAndCommitsGrant(t *testing.T) {
	// Method tables: the subscription sign-in comes first, `openai` offers only
	// its key method, and a key-only provider still gets a flow.
	codexMethods := loginMethods(catalogProvider("openai-codex"))
	if len(codexMethods) != 1 || codexMethods[0].ID != "oauth" || !strings.Contains(codexMethods[0].Label, "ChatGPT") {
		t.Fatalf("codex methods = %+v", codexMethods)
	}
	anthropicMethods := loginMethods(catalogProvider("anthropic"))
	if len(anthropicMethods) != 2 || anthropicMethods[0].ID != "oauth" || anthropicMethods[1].ID != "api-key" {
		t.Fatalf("anthropic methods = %+v", anthropicMethods)
	}
	openaiMethods := loginMethods(catalogProvider("openai"))
	if len(openaiMethods) != 1 || openaiMethods[0].ID != "api-key" {
		t.Fatalf("openai methods = %+v", openaiMethods)
	}

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	store := &memoryCredentials{ctx: root, records: map[credentials.CredentialKey]credentials.CredentialRecord{}}
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(store)); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(authorization.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(root, authorization.Key)
	if !ok {
		t.Fatal("authorization service not live")
	}
	registerPiAiFlows(root, service)

	// Drive the xAI sign-in (a device flow, no method picker) against a fake.
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(func(request capturedRequest) (int, string) {
		if strings.HasSuffix(request.url, "/oauth2/device/code") {
			return http.StatusOK, `{"device_code":"dev-1","user_code":"USER-1","verification_uri":"https://x.ai/device","expires_in":900,"interval":0.001}`
		}
		return http.StatusOK, `{"access_token":"xai-access","refresh_token":"xai-refresh","expires_in":3600}`
	})
	defer server.Close()
	saved := xaiOAuth
	defer func() { xaiOAuth = saved }()
	xaiOAuth.deviceCodeURL = server.URL + "/oauth2/device/code"
	xaiOAuth.tokenURL = server.URL + "/oauth2/token"
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	surface := &loginSurface{}
	outcome, err := service.Begin(authorization.AuthorizationRequest{
		Key: recordKeyFor("xai"), Method: "oauth", Interaction: surface,
	})
	if err != nil || outcome.Status != authorization.StatusAuthorized {
		t.Fatalf("begin = %+v, %v", outcome, err)
	}
	if len(surface.notices) == 0 || surface.notices[0].Code != "USER-1" || surface.notices[0].URL != "https://x.ai/device" {
		t.Fatalf("notices = %+v", surface.notices)
	}
	record, err := store.ReadRecord(recordKeyFor("xai"))
	if err != nil || record == nil || record.Kind != "grant" {
		t.Fatalf("record = %+v, %v", record, err)
	}
	grant := toPiCredential(record).Grant
	if oauthGrantString(grant, oauthAccessField) != "xai-access" {
		t.Fatalf("committed grant = %s", jsStringify(grant))
	}
	_ = endpoint
}

// loginSurface is the surface half of one authorization attempt.
type loginSurface struct {
	notices []authorization.AuthorizationNotice
	prompts []authorization.AuthorizationPrompt
}

func (s *loginSurface) Notify(notice authorization.AuthorizationNotice) {
	s.notices = append(s.notices, notice)
}

func (s *loginSurface) Prompt(prompt authorization.AuthorizationPrompt) (string, error) {
	s.prompts = append(s.prompts, prompt)
	if prompt.Kind == authorization.PromptSelect && len(prompt.Options) > 0 {
		return prompt.Options[0].ID, nil
	}
	return "typed", nil
}

// funcInteraction is an interaction whose prompt behaviour the test supplies.
type funcInteraction struct {
	promptFn func(piAuthPrompt) (string, error)
	mu       sync.Mutex
	events   []piAuthEvent
	prompts  []piAuthPrompt
	signal   context.Context
}

func (f *funcInteraction) Prompt(prompt piAuthPrompt) (string, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, prompt)
	f.mu.Unlock()
	return f.promptFn(prompt)
}

func (f *funcInteraction) Notify(event piAuthEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
}

func (f *funcInteraction) Signal() context.Context {
	if f.signal != nil {
		return f.signal
	}
	return context.Background()
}

func (f *funcInteraction) lastEvent(kind string) (piAuthEvent, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.events) - 1; i >= 0; i-- {
		if f.events[i].Type == kind {
			return f.events[i], true
		}
	}
	return piAuthEvent{}, false
}

// TestOAuthAnthropicBrowserCallback is the loopback half of
// auth/oauth/anthropic.js: the authorize URL's state reaches the callback
// server, the code is exchanged, and the manual prompt loses the race.
func TestOAuthAnthropicBrowserCallback(t *testing.T) {
	var endpoint *fakeEndpoint
	endpoint, server := newFakeEndpoint(jsonReply(`{"access_token":"ant-access","refresh_token":"ant-refresh","expires_in":3600}`))
	defer server.Close()
	saved := anthropicOAuth
	defer func() { anthropicOAuth = saved }()
	anthropicOAuth.tokenURL = server.URL + "/v1/oauth/token"
	oauthHTTPClientOverride = server.Client()
	defer func() { oauthHTTPClientOverride = nil }()

	promptCancelled := make(chan struct{}, 1)
	interaction := &funcInteraction{promptFn: func(prompt piAuthPrompt) (string, error) {
		if prompt.Kind == "select" {
			return "browser", nil
		}
		// The manual prompt waits for the browser callback to win the race.
		if prompt.Signal != nil {
			<-prompt.Signal.Done()
		}
		promptCancelled <- struct{}{}
		return "", fmt.Errorf("prompt withdrawn")
	}}
	type outcome struct {
		grant *jsObject
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		grant, err := anthropicLogin(nil, interaction)
		done <- outcome{grant, err}
	}()
	// Wait for the authorize URL, then drive the callback it names.
	var authURL string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if event, ok := interaction.lastEvent("auth_url"); ok {
			authURL = event.URL
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if authURL == "" {
		t.Fatal("no authorize URL")
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("authorize url %q: %v", authURL, err)
	}
	query := parsed.Query()
	if query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("state") == "" {
		t.Fatalf("authorize query = %v", query)
	}
	redirectURI, err := url.Parse(query.Get("redirect_uri"))
	if err != nil {
		t.Fatalf("redirect_uri %q: %v", query.Get("redirect_uri"), err)
	}
	if redirectURI.Hostname() != "localhost" {
		t.Fatalf("redirect host = %q", redirectURI.Hostname())
	}
	callbackURL := query.Get("redirect_uri") + "?code=the-code&state=" + url.QueryEscape(query.Get("state"))
	// The callback URL names `localhost`; the server binds the loopback address.
	response, err := http.Get(strings.Replace(callbackURL, "localhost", "127.0.0.1", 1))
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d", response.StatusCode)
	}
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("login: %v", result.err)
		}
		if oauthGrantString(result.grant, oauthAccessField) != "ant-access" {
			t.Fatalf("grant = %s", jsStringify(result.grant))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login did not finish")
	}
	select {
	case <-promptCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("manual prompt was not withdrawn when the callback won")
	}
	if len(endpoint.requests) != 1 {
		t.Fatalf("exchange requests = %d", len(endpoint.requests))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(endpoint.requests[0].body), &body); err != nil {
		t.Fatalf("exchange body: %v", err)
	}
	if body["redirect_uri"] != query.Get("redirect_uri") {
		t.Fatalf("exchange redirect_uri = %v, want %v", body["redirect_uri"], query.Get("redirect_uri"))
	}
}
