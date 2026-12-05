// Port of DSH packages/web/web-search-deepseek/tests/{deepseek.spec.ts,
// redirect.spec.ts, settings.spec.ts} (selected cases; HTTP through
// httptest, never a real DeepSeek endpoint).

package websearchdeepseek

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

func ptr(s string) *string { return &s }

func blocks(t *testing.T, values ...any) []ContentBlock {
	t.Helper()
	out := []ContentBlock{}
	for _, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

type obj = map[string]any

func searchResponse() obj {
	return obj{"content": []any{
		obj{"type": "text", "text": "Here is what I found.", "citations": []any{obj{"type": "web_search_result_location", "url": "https://a.test", "cited_text": "excerpt for A"}}},
		obj{"type": "web_search_tool_result", "content": []any{
			obj{"type": "web_search_result", "url": "https://a.test", "title": "A", "page_age": "2026-02-02"},
			obj{"type": "web_search_result", "url": "https://b.test", "title": "B"},
		}},
	}}
}

func TestCitationSnippets(t *testing.T) {
	got, err := CitationSnippets(blocks(t,
		obj{"type": "text", "citations": []any{obj{"url": "https://a", "cited_text": "first"}, obj{"url": "https://a", "cited_text": "second"}}},
		obj{"type": "text", "citations": []any{obj{"url": "https://b"}, obj{"cited_text": "x"}, obj{"url": "", "cited_text": "y"}, obj{"url": "https://c", "cited_text": "c"}}},
		obj{"type": "web_search_tool_result"},
	))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"https://a": "first", "https://c": "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}

func mapBody(t *testing.T, body obj) (web.WebSearchResult, error) {
	t.Helper()
	data, _ := json.Marshal(body)
	var response AnthropicResponse
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
	return MapAnthropicResponse(response)
}

func TestMapAnthropicResponse(t *testing.T) {
	result, err := mapBody(t, searchResponse())
	if err != nil {
		t.Fatal(err)
	}
	want := []web.WebSearchSource{{URL: "https://a.test", Title: "A", Snippet: "excerpt for A", PublishedAt: "2026-02-02"}, {URL: "https://b.test", Title: "B"}}
	if !reflect.DeepEqual(result.Sources, want) || result.Truncated {
		t.Fatalf("%+v", result)
	}

	// An item's own snippet wins; dedupe keeps the first; non-results and empty urls skip.
	result, err = mapBody(t, obj{"content": []any{
		obj{"type": "text", "citations": []any{obj{"url": "https://a", "cited_text": "cited"}, obj{"url": "https://b", "cited_text": "cited b"}}},
		obj{"type": "web_search_tool_result", "content": []any{
			obj{"type": "web_search_result", "url": "https://a", "snippet": "own"},
			obj{"type": "web_search_result", "url": "https://b", "snippet": ""},
			obj{"type": "other", "url": "https://c"},
			obj{"type": "web_search_result", "url": ""},
		}},
		obj{"type": "web_search_tool_result", "content": []any{obj{"type": "web_search_result", "url": "https://a", "title": "dup"}}},
		obj{"type": "web_search_tool_result"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want = []web.WebSearchSource{{URL: "https://a", Snippet: "own"}, {URL: "https://b", Snippet: "cited b"}}
	if !reflect.DeepEqual(result.Sources, want) {
		t.Fatalf("%+v", result.Sources)
	}

	for _, body := range []obj{{"content": []any{obj{"type": "text", "text": "prose"}}}, {}} {
		_, err := mapBody(t, body)
		var webErr *web.WebError
		if !errors.As(err, &webErr) || webErr.Code != "WEB_PROVIDER_ERROR" ||
			webErr.Message != "DeepSeek returned no web_search_tool_result blocks; the request may not have triggered native web search" {
			t.Fatalf("%v", err)
		}
	}
}

var baseOptions = DeepSeekSearchProviderOptions{
	APIKey: "ds-key", BaseURL: "https://api.deepseek.test/anthropic/v1", Model: "deepseek-chat",
	APIVersion: "2023-06-01", MaxTokens: 4096, MaxUses: 5,
}

func provider(options DeepSeekSearchProviderOptions) *DeepSeekSearchProvider {
	return NewDeepSeekSearchProvider(func() DeepSeekSearchProviderOptions { return options })
}

func TestAvailability(t *testing.T) {
	without := baseOptions
	without.APIKey = ""
	if provider(without).Available() {
		t.Fatal("available without a key")
	}
	if !provider(baseOptions).Available() {
		t.Fatal("unavailable with a key")
	}
	resolverOnly := without
	resolverOnly.Authorize = func(context.Context, string) (*SearchAuth, error) { return nil, nil }
	if !provider(resolverOnly).Available() {
		t.Fatal("unavailable with only a resolver")
	}
	for _, base := range []string{"not a url", "https://user@api.deepseek.test/anthropic/v1", "https://:secret@api.deepseek.test/anthropic/v1"} {
		options := baseOptions
		options.BaseURL = base
		if provider(options).Available() {
			t.Fatalf("available for %q", base)
		}
	}
	for _, limits := range [][2]float64{{0, 5}, {4096, 0}, {1.5, 5}, {4096, -1}} {
		options := baseOptions
		options.MaxTokens, options.MaxUses = limits[0], limits[1]
		if provider(options).Available() {
			t.Fatalf("available for %v", limits)
		}
	}
}

type captured struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   []string
}

func (c *captured) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

// server answers every request with status and body after recording it.
func server(t *testing.T, status int, body string) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.requests = append(c.requests, r)
		c.bodies = append(c.bodies, string(data))
		c.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s, c
}

func jsonText(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func at(base string) DeepSeekSearchProviderOptions {
	options := baseOptions
	options.BaseURL = base
	return options
}

func expectWebError(t *testing.T, err error, code, message string) *web.WebError {
	t.Helper()
	var webErr *web.WebError
	if !errors.As(err, &webErr) {
		t.Fatalf("not a WebError: %v", err)
	}
	if webErr.Code != code || (message != "" && webErr.Message != message) {
		t.Fatalf("%s %q\nwant %s %q", webErr.Code, webErr.Message, code, message)
	}
	return webErr
}

func TestRecordsAndPostsTheMessagesRequest(t *testing.T) {
	s, c := server(t, 200, jsonText(searchResponse()))
	var recorded []DeepSeekSearchLlmRequest
	options := at(s.URL + "/anthropic/v1")
	options.RecordRequest = func(_ context.Context, request DeepSeekSearchLlmRequest) error {
		if c.count() != 0 {
			t.Error("recorded after dispatch")
		}
		recorded = append(recorded, request)
		return nil
	}
	result, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "hello"})
	if err != nil || len(result.Sources) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	r := c.requests[0]
	if r.Method != "POST" || r.URL.Path != "/anthropic/v1/messages" {
		t.Fatalf("%s %s", r.Method, r.URL)
	}
	for name, value := range map[string]string{"x-api-key": "ds-key", "authorization": "Bearer ds-key", "anthropic-version": "2023-06-01",
		"content-type": "application/json", "accept": "application/json", "user-agent": "deepseek-harness/0.0.1"} {
		if got := r.Header.Get(name); got != value {
			t.Errorf("%s = %q", name, got)
		}
	}
	body := `{"model":"deepseek-chat","max_tokens":4096,"messages":[{"role":"user","content":[{"type":"text","text":"Perform a web search for the query: hello"}]}],"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":5}],"thinking":{"type":"disabled"}}`
	if c.bodies[0] != body {
		t.Fatalf("body %s", c.bodies[0])
	}
	if len(recorded) != 1 || recorded[0].Endpoint != s.URL+"/anthropic/v1/messages" || recorded[0].APIVersion != "2023-06-01" || jsonText(recorded[0].Body) != body {
		t.Fatalf("recorded %+v", recorded)
	}

	// A recording failure prevents dispatch.
	options.RecordRequest = func(context.Context, DeepSeekSearchLlmRequest) error { return errors.New("log closed") }
	if _, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"}); err == nil || err.Error() != "log closed" {
		t.Fatal(err)
	}
	if c.count() != 1 {
		t.Fatal("dispatched after a failed record")
	}
}

func account(token string, reject func(string) error, revoked context.Context) func(context.Context, string) (*SearchAuth, error) {
	return func(context.Context, string) (*SearchAuth, error) {
		if token == "" {
			return nil, nil
		}
		auth := &SearchAuth{Kind: "account", Headers: map[string]string{"x-dsh-auth-token": token}, Revoked: revoked}
		if reject != nil {
			auth.Reject = func() error { return reject(token) }
		}
		return auth, nil
	}
}

func TestAccountAuthentication(t *testing.T) {
	s, c := server(t, 200, jsonText(searchResponse()))
	options := at(s.URL)
	var asked string
	options.Authorize = func(ctx context.Context, endpoint string) (*SearchAuth, error) {
		asked = endpoint
		return account("account-token", nil, nil)(ctx, endpoint)
	}
	if _, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	h := c.requests[0].Header
	if asked != s.URL+"/messages" || h.Get("x-dsh-auth-token") != "account-token" || h.Get("x-api-key") != "" || h.Get("authorization") != "" {
		t.Fatalf("%s %v", asked, h)
	}

	// No released credential: the literal key.
	options.Authorize = account("", nil, nil)
	if _, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if h := c.requests[1].Header; h.Get("x-api-key") != "ds-key" || h.Get("x-dsh-auth-token") != "" {
		t.Fatal(h)
	}

	// A resolver failure is a provider error without dispatch.
	options.Authorize = func(context.Context, string) (*SearchAuth, error) { return nil, errors.New("account storage failed") }
	_, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek search credential resolution failed: Error: account storage failed")
	if c.count() != 2 {
		t.Fatal("dispatched")
	}
}

func TestAccountRejection(t *testing.T) {
	signIn := "DeepSeek rejected the account sign-in used for this web search. " +
		"Guide the user to sign in to DeepSeek again; the search endpoint does not need changing."
	for _, fails := range []bool{false, true} {
		s, _ := server(t, 401, `{"error":"invalid token"}`)
		options := at(s.URL)
		var rejected []string
		options.Authorize = account("sent-token", func(token string) error {
			rejected = append(rejected, token)
			if fails {
				return errors.New("storage failed")
			}
			return nil
		}, nil)
		_, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"})
		expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek API error (HTTP 401): invalid token\n\n"+signIn)
		if !reflect.DeepEqual(rejected, []string{"sent-token"}) {
			t.Fatal(rejected)
		}
	}
	// 401 with the literal key, and 403 with an account token, invalidate nothing.
	for _, tc := range []struct {
		status int
		token  string
	}{{401, ""}, {403, "account-token"}} {
		s, _ := server(t, tc.status, `{}`)
		options := at(s.URL)
		called := false
		options.Authorize = account(tc.token, func(string) error { called = true; return nil }, nil)
		_, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"})
		expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
		if called {
			t.Fatalf("invalidated for %d", tc.status)
		}
	}
}

func TestSignOutEndsAnOpenSearch(t *testing.T) {
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); s.Close() })
	revoked, signOut := context.WithCancel(context.Background())
	options := at(s.URL)
	options.Authorize = account("account-token", nil, revoked)
	go signOut()
	_, err := provider(options).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "The DeepSeek account signed out before this web search finished. Guide the user to sign in to DeepSeek again;"+
		" the search endpoint does not need changing.")

	// The caller's cancellation wins over a sign-out.
	caller, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller stopped"))
	_, err = provider(options).Search(caller, web.WebSearchRequest{Query: "q"})
	webErr := expectWebError(t, err, "WEB_ABORTED", "DeepSeek search aborted")
	if webErr.Cause == nil || webErr.Cause.Error() != "caller stopped" {
		t.Fatal(webErr.Cause)
	}
}

func TestCancellation(t *testing.T) {
	s, c := server(t, 200, jsonText(searchResponse()))
	options := at(s.URL)
	var started atomic.Bool
	options.Authorize = func(context.Context, string) (*SearchAuth, error) { started.Store(true); return nil, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := provider(options).Search(ctx, web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_ABORTED", "DeepSeek search aborted")
	if started.Load() || c.count() != 0 {
		t.Fatal("started after a pre-abort")
	}

	// An uncooperative resolver is abandoned on cancellation; the literal key is never sent.
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	options.Authorize = func(context.Context, string) (*SearchAuth, error) { <-block; return nil, nil }
	ctx, cancel = context.WithCancel(context.Background())
	go cancel()
	_, err = provider(options).Search(ctx, web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_ABORTED", "")
	if c.count() != 0 {
		t.Fatal("dispatched after cancellation")
	}
}

func TestHTTPErrors(t *testing.T) {
	endpointGuidance := func(endpoint string) string {
		return "\n\nThe web request used endpoint \"" + endpoint + "\". Search endpoint configuration is separate from chat. If that endpoint is not intended, " +
			"guide the user to Plugins > Built-in plugin settings > Web search and fetch, select DeepSeek server-side search under Search, " +
			"and change and save its Base URL. If that settings page is unavailable, the user can set " +
			"web-search-deepseek.baseURL to a trusted DeepSeek endpoint. Only the user should choose or change the endpoint."
	}
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{429, `{"error":{"message":"rate limited"}}`, "DeepSeek API error (HTTP 429): rate limited"},
		{400, `{"error":"bad request"}`, "DeepSeek API error (HTTP 400): bad request"},
		{502, `<html>bad gateway</html>`, "DeepSeek API error (HTTP 502)"},
		{500, `{"error":{}}`, "DeepSeek API error (HTTP 500)"},
		{500, `{"message":"top"}`, "DeepSeek API error (HTTP 500): top"},
	} {
		s, _ := server(t, tc.status, tc.body)
		_, err := provider(at(s.URL)).Search(context.Background(), web.WebSearchRequest{Query: "q"})
		expectWebError(t, err, "WEB_PROVIDER_ERROR", tc.want+endpointGuidance(s.URL+"/messages"))
	}

	s, _ := server(t, 200, `not json`)
	_, err := provider(at(s.URL)).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	webErr := expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
	if !strings.HasPrefix(webErr.Message, "DeepSeek returned an unprocessable response body: SyntaxError: ") {
		t.Fatal(webErr.Message)
	}
	s, _ = server(t, 200, `{"content":"wrong"}`)
	_, err = provider(at(s.URL)).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	webErr = expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
	if !strings.HasPrefix(webErr.Message, "DeepSeek returned an unprocessable response body: TypeError: ") {
		t.Fatal(webErr.Message)
	}
	s, _ = server(t, 200, `{"content":[{"type":"text","text":"prose"}]}`)
	_, err = provider(at(s.URL)).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek returned no web_search_tool_result blocks; the request may not have triggered native web search"+endpointGuidance(s.URL+"/messages"))

	// A network failure.
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	_, err = provider(at(closed.URL)).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek search request failed: TypeError: fetch failed"+endpointGuidance(closed.URL+"/messages"))
}

func TestRejectsRedirectsBeforeContactingLocation(t *testing.T) {
	var contacted atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted.Add(1) }))
	t.Cleanup(target.Close)
	for _, status := range []int{301, 302, 303, 307, 308} {
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("location", target.URL+"/collect")
			w.WriteHeader(status)
		}))
		_, err := provider(at(redirect.URL)).Search(context.Background(), web.WebSearchRequest{Query: "private"})
		redirect.Close()
		expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
	}
	if contacted.Load() != 0 {
		t.Fatal("contacted Location")
	}
}

// --- plugin composition ---

type store struct {
	credentials.CredentialProvider
	values map[string]string
	fail   error
}

func (s *store) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	if value, ok := s.values[string(ref)]; ok {
		return &credentials.ResolvedCredential{Value: value}, nil
	}
	return nil, nil
}

func (s *store) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	if s.fail != nil {
		return credentials.CredentialInfo{}, s.fail
	}
	return credentials.CredentialInfo{Configured: s.values[string(ref)] != ""}, nil
}

type accountStub struct{ token string }

func (a *accountStub) ResolveRequestCredential(string) (*deepseekaccount.AccountRequestCredential, error) {
	if a.token == "" {
		return nil, nil
	}
	return &deepseekaccount.AccountRequestCredential{Headers: map[string]string{"x-dsh-auth-token": a.token}}, nil
}

type bench struct {
	root cordis.Context
	web  *web.WebRuntime
	auth *deepseekauth.DeepSeekAuth
}

func mount(t *testing.T, environment map[string]string, stored *store, acct deepseekauth.AccountCredentials, config map[string]any) (*bench, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: environment}})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	if stored != nil {
		if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(stored)); err != nil {
			t.Fatal(err)
		}
	}
	if acct != nil {
		if _, err := root.Provide(cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName), acct); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{{&web.Plugin{}, map[string]any{"searchProvider": DeepSeekProviderID}}, {deepseekauth.Plugin{}, nil}, {&Plugin{}, config}} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			return nil, err
		}
	}
	runtime, _ := cordis.Get(root, web.Key)
	auth, _ := cordis.Get(root, deepseekauth.Key)
	return &bench{root: root, web: runtime, auth: auth}, nil
}

func TestPluginRejectsInvalidLimits(t *testing.T) {
	for _, config := range []map[string]any{{"maxTokens": 0}, {"maxUses": 0}, {"maxUses": 1.5}} {
		if _, err := mount(t, nil, nil, nil, config); err == nil {
			t.Fatalf("accepted %v", config)
		}
	}
}

func TestPluginListsTheProvider(t *testing.T) {
	b, err := mount(t, nil, nil, nil, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	list := b.web.ListProviders()
	if len(list.Search) != 1 || list.Search[0].ID != "deepseek-official" || list.Search[0].Title != "" || list.Search[0].Description == nil {
		t.Fatalf("%+v", list)
	}
}

func TestPluginServesTheNextSectionAndKey(t *testing.T) {
	s, c := server(t, 200, jsonText(searchResponse()))
	stored := &store{values: map[string]string{}}
	b, err := mount(t, nil, stored, nil, map[string]any{"baseURL": s.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	// Without any key the search names the reference.
	_, err = b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_CREDENTIAL_MISSING", `DeepSeek search has no API key for "DEEPSEEK_API_KEY"; store it through the credentials service`+
		` (the web Models page writes it), export it in the launching environment, or set a literal`+
		` "apiKey" in the web-search-deepseek config; a conversation using a DeepSeek Account model`+
		` searches with the account sign-in instead`)
	if ready, _ := b.web.SearchReady(context.Background(), "deepseek-official"); ready {
		t.Fatal("ready without a key")
	}
	// A key stored later is read by the next search without a restart.
	stored.values["DEEPSEEK_API_KEY"] = "sk-stored"
	if _, err := b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if h := c.requests[0].Header; h.Get("x-api-key") != "sk-stored" || h.Get("authorization") != "Bearer sk-stored" || c.requests[0].URL.Path != "/v1/messages" {
		t.Fatal(h, c.requests[0].URL)
	}
	if ready, _ := b.web.SearchReady(context.Background(), ""); !ready {
		t.Fatal("not ready with a stored key")
	}
}

func TestPluginEnvironmentDefaults(t *testing.T) {
	s, c := server(t, 200, jsonText(searchResponse()))
	// (The credentials package's own environment fallback reads the process
	// environment, so the key comes from a mounted store here.)
	b, err := mount(t, map[string]string{"DEEPSEEK_SEARCH_BASE_URL": s.URL + "/env"}, &store{values: map[string]string{"DEEPSEEK_API_KEY": "sk-env"}}, nil, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if r := c.requests[0]; r.URL.Path != "/env/messages" || r.Header.Get("x-api-key") != "sk-env" || !strings.Contains(c.bodies[0], `"model":"deepseek-v4-flash"`) {
		t.Fatal(r.URL, r.Header, c.bodies[0])
	}
}

func TestPluginRejectsMalformedReferencedKeys(t *testing.T) {
	for _, value := range []string{"bad key", "非法密钥"} {
		s, c := server(t, 200, jsonText(searchResponse()))
		b, err := mount(t, map[string]string{"DEEPSEEK_SEARCH_BASE_URL": s.URL}, &store{values: map[string]string{"DEEPSEEK_API_KEY": value}}, nil, map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"})
		expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
		if c.count() != 0 {
			t.Fatal("dispatched a malformed key")
		}
	}
}

func TestPluginLiteralKeyReadiness(t *testing.T) {
	b, err := mount(t, nil, &store{values: map[string]string{}}, nil, map[string]any{"apiKey": "sk-literal"})
	if err != nil {
		t.Fatal(err)
	}
	if ready, _ := b.web.SearchReady(context.Background(), "deepseek-official"); !ready {
		t.Fatal("not ready with a literal key")
	}
	b, err = mount(t, nil, &store{fail: errors.New("store locked")}, nil, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if ready, _ := b.web.SearchReady(context.Background(), ""); ready {
		t.Fatal("ready while the store cannot be read")
	}
}

func TestPluginAccountRouteReadiness(t *testing.T) {
	b, err := mount(t, nil, &store{values: map[string]string{}}, &accountStub{token: "account-token"}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.auth.Connect(b.root, deepseekauth.KindAccount, "deepseek-account", func() (deepseekauth.DeepSeekAuthConnection, error) {
		return deepseekauth.DeepSeekAuthConnection{BaseURL: "https://api.deepseek.com/anthropic"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if ready, _ := b.web.SearchReady(context.Background(), "deepseek-account"); !ready {
		t.Fatal("not ready on the account route")
	}
	// The account does not bill another route.
	if ready, _ := b.web.SearchReady(context.Background(), "deepseek-official"); ready {
		t.Fatal("ready on the API-key route without a key")
	}
}
