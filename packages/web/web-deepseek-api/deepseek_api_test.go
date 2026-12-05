// Port of DSH packages/web/web-deepseek-api/tests/{search.spec.ts,
// fetch.spec.ts, transport.spec.ts, credentials.spec.ts,
// credential-resolution.spec.ts, redirect.spec.ts} (selected cases; HTTP
// through httptest, never a real DeepSeek endpoint).

package webdeepseekapi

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

type obj = map[string]any

func decoded(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestMapSearchResponse(t *testing.T) {
	result, err := MapSearchResponse(decoded(t, `{"results":[
		{"rerank_score":2.5,"title":"A","url":"https://a.test","snippet":"excerpt for A","summary":"longer summary for A","content":"","date":"2026-02-02T16:00:00+00:00"},
		{"rerank_score":1.2,"title":"B","url":"https://b.test","snippet":"","summary":"","content":"","site_name":null,"date":null}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []web.WebSearchSource{
		{URL: "https://a.test", Title: "A", Snippet: "excerpt for A", Summary: "longer summary for A", PublishedAt: "2026-02-02T16:00:00+00:00"},
		{URL: "https://b.test", Title: "B"},
	}
	if !reflect.DeepEqual(result.Sources, want) || result.Truncated {
		t.Fatalf("%+v", result)
	}
	if result, err := MapSearchResponse(decoded(t, `{"results":[]}`)); err != nil || len(result.Sources) != 0 || result.Sources == nil {
		t.Fatal(result, err)
	}
	for _, body := range []string{`null`, `{}`, `{"results":{}}`, `{"results":[null]}`, `{"results":[{"url":""}]}`,
		`{"results":[{"url":"https://a.test","title":1,"snippet":"","date":null}]}`,
		`{"results":[{"url":"https://a.test","title":"","snippet":1,"date":null}]}`,
		`{"results":[{"url":"https://a.test","title":"","snippet":"","date":1}]}`,
		`{"results":[{"url":"https://a.test","title":"","snippet":""}]}`,
		`{"results":[{"url":"https://a.test","title":"","snippet":"","summary":1,"date":null}]}`,
	} {
		_, err := MapSearchResponse(decoded(t, body))
		expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek returned an invalid response body")
	}
}

func TestBoundedQuestion(t *testing.T) {
	if got := boundedQuestion("  what\n\tis this?  "); got != "what is this?" {
		t.Fatalf("%q", got)
	}
	if got := boundedQuestion(" \n "); got != "" {
		t.Fatalf("%q", got)
	}
	long := strings.Repeat("界", 200)
	if got := boundedQuestion(long); got != strings.Repeat("界", 128) {
		t.Fatalf("%d", len([]rune(got)))
	}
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

// keySource is an API-key source sending key in `authorization` to endpoint.
func keySource(endpoint, key string) DeepSeekWebAuthSource {
	return DeepSeekWebAuthSource{
		Kind: deepseekauth.KindAPIKey, Endpoint: endpoint, Reference: "DEEPSEEK_API_KEY",
		Configured: func() (bool, error) { return key != "", nil },
		Resolve: func(context.Context) (*deepseekauth.DeepSeekAuthorization, error) {
			if key == "" {
				return nil, nil
			}
			return &deepseekauth.DeepSeekAuthorization{Kind: deepseekauth.KindAPIKey, Endpoint: endpoint, Headers: map[string]string{"authorization": "Bearer " + key}}, nil
		},
	}
}

func accountSource(endpoint string, token func() (string, error), reject func(), revoked context.Context) DeepSeekWebAuthSource {
	return DeepSeekWebAuthSource{
		Kind: deepseekauth.KindAccount, Endpoint: endpoint,
		Configured: func() (bool, error) { value, err := token(); return value != "", err },
		Resolve: func(context.Context) (*deepseekauth.DeepSeekAuthorization, error) {
			value, err := token()
			if err != nil || value == "" {
				return nil, err
			}
			return &deepseekauth.DeepSeekAuthorization{Kind: deepseekauth.KindAccount, Endpoint: endpoint,
				Headers: map[string]string{"x-dsh-auth-token": value}, Reject: reject, Revoked: revoked}, nil
		},
	}
}

func customGuidance(subject string) DeepSeekWebGuidance {
	prefix := strings.ToLower(subject)
	return DeepSeekWebGuidance{Subject: subject, Plugin: Name, Custom: true, BaseURLField: prefix + "BaseURL", APIKeyEnvField: prefix + "ApiKeyEnv"}
}

func searchAPI(sources []DeepSeekWebAuthSource, rate float64) *DeepSeekSearchAPIProvider {
	return NewDeepSeekSearchAPIProvider(func(context.Context) DeepSeekSearchAPIOptions {
		return DeepSeekSearchAPIOptions{Auth: DeepSeekWebAuth{Sources: sources}, Guidance: customGuidance("Search"), Count: 10, RequestsPerSecond: rate}
	})
}

const searchBody = `{"results":[{"title":"A","url":"https://a.test","snippet":"s","date":null}]}`

func TestSearchRequest(t *testing.T) {
	s, c := server(t, 200, searchBody)
	provider := searchAPI([]DeepSeekWebAuthSource{keySource(s.URL+"/search", "ds-key")}, 5)
	if !provider.Available() {
		t.Fatal("unavailable")
	}
	three := 3
	result, err := provider.Search(context.Background(), web.WebSearchRequest{Query: "hello", MaxResults: &three})
	if err != nil || len(result.Sources) != 1 {
		t.Fatal(result, err)
	}
	r := c.requests[0]
	if r.Method != "POST" || r.URL.Path != "/search" || r.Header.Get("authorization") != "Bearer ds-key" ||
		r.Header.Get("content-type") != "application/json" || r.Header.Get("accept") != "application/json" || r.Header.Get("user-agent") != "deepseek-harness/0.0.1" {
		t.Fatal(r.Method, r.URL, r.Header)
	}
	if c.bodies[0] != `{"query":"hello","count":3,"need_content":false}` {
		t.Fatal(c.bodies[0])
	}
	if searchAPI(nil, 5).Available() || searchAPI([]DeepSeekWebAuthSource{keySource(s.URL, "")}, 0).Available() {
		t.Fatal("available without a source or with a zero rate")
	}
}

func TestOriginalQuestion(t *testing.T) {
	s, c := server(t, 200, searchBody)
	provider := NewDeepSeekSearchAPIProvider(func(context.Context) DeepSeekSearchAPIOptions {
		return DeepSeekSearchAPIOptions{Auth: DeepSeekWebAuth{Sources: []DeepSeekWebAuthSource{keySource(s.URL+"/search", "k")}},
			Guidance: customGuidance("Search"), Count: 10, RequestsPerSecond: 5,
			OriginalQuestion: func(context.Context) string { return " what\nnow? " }}
	})
	if _, err := provider.Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if c.bodies[0] != `{"query":"q","count":10,"need_content":false,"ori_question":"what now?"}` {
		t.Fatal(c.bodies[0])
	}
}

func TestRequestRateWaitsAndAborts(t *testing.T) {
	s, c := server(t, 200, searchBody)
	provider := searchAPI([]DeepSeekWebAuthSource{keySource(s.URL+"/search", "k")}, 1)
	if _, err := provider.Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go cancel()
	_, err := provider.Search(ctx, web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_ABORTED", "DeepSeek web request aborted")
	if c.count() != 1 {
		t.Fatal("the waiting search was sent")
	}
}

func TestFetchRequest(t *testing.T) {
	s, c := server(t, 200, `{"content":"# Page"}`)
	provider := NewDeepSeekFetchAPIProvider(func(context.Context) DeepSeekFetchAPIOptions {
		return DeepSeekFetchAPIOptions{Auth: DeepSeekWebAuth{Sources: []DeepSeekWebAuthSource{keySource(s.URL+"/fetch", "k")}}, Guidance: customGuidance("Fetch")}
	})
	result, err := provider.Fetch(context.Background(), web.WebFetchRequest{URL: "https://example.test/page"})
	want := web.WebFetchResult{URL: "https://example.test/page", StatusCode: 200, Body: web.WebFetchBody{Kind: "text", Content: "# Page"}}
	if err != nil || !reflect.DeepEqual(result, want) || c.bodies[0] != `{"url":"https://example.test/page"}` {
		t.Fatal(result, err, c.bodies)
	}
	bad, _ := server(t, 200, `{"content":1}`)
	provider = NewDeepSeekFetchAPIProvider(func(context.Context) DeepSeekFetchAPIOptions {
		return DeepSeekFetchAPIOptions{Auth: DeepSeekWebAuth{Sources: []DeepSeekWebAuthSource{keySource(bad.URL+"/fetch", "k")}}, Guidance: customGuidance("Fetch")}
	})
	_, err = provider.Fetch(context.Background(), web.WebFetchRequest{URL: "https://example.test"})
	webErr := expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
	if !strings.HasPrefix(webErr.Message, "DeepSeek returned an invalid response body\n\nThe web request used endpoint \""+bad.URL+"/fetch\". Fetch sends the API key under web-deepseek-api.fetchApiKeyEnv to web-deepseek-api.fetchBaseURL.") {
		t.Fatal(webErr.Message)
	}
}

func TestTransportSourceOrder(t *testing.T) {
	s, c := server(t, 200, searchBody)
	endpoint := s.URL + "/search"
	// The first present source is sent; a later one is not read.
	var keyRead atomic.Bool
	key := keySource(endpoint, "k")
	resolve := key.Resolve
	key.Resolve = func(ctx context.Context) (*deepseekauth.DeepSeekAuthorization, error) {
		keyRead.Store(true)
		return resolve(ctx)
	}
	account := accountSource(endpoint, func() (string, error) { return "account-token", nil }, nil, nil)
	if _, err := searchAPI([]DeepSeekWebAuthSource{account, key}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if keyRead.Load() || c.requests[0].Header.Get("x-dsh-auth-token") != "account-token" || c.requests[0].Header.Get("authorization") != "" {
		t.Fatal("wrong source sent")
	}
	// A read failure stops without reading later sources.
	failing := accountSource(endpoint, func() (string, error) { return "", errors.New("account storage failed") }, nil, nil)
	_, err := searchAPI([]DeepSeekWebAuthSource{failing, key}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek web credential resolution failed: Error: account storage failed")
	if keyRead.Load() {
		t.Fatal("read past a failure")
	}
	// A misconfigured source stops the operation.
	_, err = searchAPI([]DeepSeekWebAuthSource{{Kind: SourceMisconfigured, Message: "broken"}, key}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_MISCONFIGURED", "broken")
	// No present source.
	_, err = searchAPI([]DeepSeekWebAuthSource{keySource(endpoint, "")}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_CREDENTIAL_MISSING", "DeepSeek web access has no credential to send")
	if c.count() != 1 {
		t.Fatal("dispatched")
	}
	// Readiness reads in the same order.
	if IsDeepSeekWebAuthReady(DeepSeekWebAuth{Sources: []DeepSeekWebAuthSource{keySource(endpoint, ""), account}}) != true ||
		IsDeepSeekWebAuthReady(DeepSeekWebAuth{Sources: []DeepSeekWebAuthSource{failing, key}}) != false ||
		IsDeepSeekWebAuthReady(DeepSeekWebAuth{Sources: []DeepSeekWebAuthSource{{Kind: SourceMisconfigured}, key}}) != false {
		t.Fatal("readiness")
	}
}

func TestTransportHTTPFailures(t *testing.T) {
	s, _ := server(t, 401, `{"error":{"message":"invalid token"}}`)
	endpoint := s.URL + "/search"
	rejected := 0
	account := accountSource(endpoint, func() (string, error) { return "t", nil }, func() { rejected++ }, nil)
	_, err := searchAPI([]DeepSeekWebAuthSource{account}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek API error (HTTP 401): invalid token\n\nDeepSeek rejected the account sign-in used for this web request. "+
		"Guide the user to sign in to DeepSeek again; the endpoint does not need changing.")
	if rejected != 1 {
		t.Fatal(rejected)
	}
	_, err = searchAPI([]DeepSeekWebAuthSource{keySource(endpoint, "k")}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "DeepSeek API error (HTTP 401): invalid token\n\nThe web request used endpoint \""+endpoint+"\". "+
		"Search sends the API key under web-deepseek-api.searchApiKeyEnv to web-deepseek-api.searchBaseURL. If that endpoint is not intended, guide the"+
		" user to correct web-deepseek-api.searchBaseURL and web-deepseek-api.searchApiKeyEnv, or to remove both so Search uses the DeepSeek"+
		" credential of the conversation. Only the user should choose or change the endpoint.")

	// Withdrawal of the sent credential mid-request.
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); hang.Close() })
	revoked, signOut := context.WithCancel(context.Background())
	go signOut()
	withdrawn := accountSource(hang.URL+"/search", func() (string, error) { return "t", nil }, nil, revoked)
	_, err = searchAPI([]DeepSeekWebAuthSource{withdrawn}, 5).Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_ERROR", "The DeepSeek account signed out before this web request finished. Guide the user to sign in to DeepSeek again;"+
		" the endpoint does not need changing.")
}

func TestTransportRejectsRedirects(t *testing.T) {
	var contacted atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { contacted.Add(1) }))
	t.Cleanup(target.Close)
	for _, status := range []int{301, 302, 303, 307, 308} {
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("location", target.URL+"/collect")
			w.WriteHeader(status)
		}))
		_, err := searchAPI([]DeepSeekWebAuthSource{keySource(redirect.URL+"/search", "k")}, 100).Search(context.Background(), web.WebSearchRequest{Query: "q"})
		redirect.Close()
		webErr := expectWebError(t, err, "WEB_PROVIDER_ERROR", "")
		if !strings.HasPrefix(webErr.Message, "DeepSeek web request failed: TypeError: fetch failed\n\n") {
			t.Fatal(webErr.Message)
		}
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

func mount(t *testing.T, stored *store, account deepseekauth.AccountCredentials, config map[string]any) (*bench, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: map[string]string{}}})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	if stored != nil {
		if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(stored)); err != nil {
			t.Fatal(err)
		}
	}
	if account != nil {
		if _, err := root.Provide(cordis.NewServiceKey[deepseekauth.AccountCredentials](deepseekaccount.ServiceName), account); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{{&web.Plugin{}, map[string]any{"searchProvider": DeepSeekSearchAPIProviderID, "fetchProvider": DeepSeekFetchAPIProviderID}}, {deepseekauth.Plugin{}, nil}, {&Plugin{}, config}} {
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

func TestPluginRejectsInvalidSettings(t *testing.T) {
	for _, config := range []map[string]any{{"count": 0}, {"count": 51}, {"searchRequestsPerSecond": 0}, {"searchBilling": "card"}} {
		if _, err := mount(t, nil, nil, config); err == nil {
			t.Fatalf("accepted %v", config)
		}
	}
	// Stored fields of earlier settings load and have no effect.
	if _, err := mount(t, nil, nil, map[string]any{"baseURL": "https://old.test", "apiKeyEnv": "OLD", "apiKey": "old"}); err != nil {
		t.Fatal(err)
	}
}

func TestPluginOwnEndpoint(t *testing.T) {
	s, c := server(t, 200, searchBody)
	stored := &store{values: map[string]string{}}
	b, err := mount(t, stored, nil, map[string]any{"searchBaseURL": s.URL + "/tools/", "searchApiKeyEnv": "MY_SEARCH_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_CREDENTIAL_MISSING", `DeepSeek Search API sends the API key under "MY_SEARCH_KEY" to its own endpoint, and no key is`+
		` configured for "MY_SEARCH_KEY". Guide the user to export "MY_SEARCH_KEY" in the launching environment, or to correct`+
		` web-deepseek-api.searchApiKeyEnv.`)
	if ready, _ := b.web.SearchReady(context.Background(), ""); ready {
		t.Fatal("ready without a key")
	}
	stored.values["MY_SEARCH_KEY"] = "sk-own"
	if _, err := b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if r := c.requests[0]; r.URL.Path != "/tools/search" || r.Header.Get("authorization") != "Bearer sk-own" {
		t.Fatal(r.URL, r.Header)
	}
	if ready, _ := b.web.SearchReady(context.Background(), ""); !ready {
		t.Fatal("not ready with a key")
	}
	// A base URL embedding credentials leaves no source.
	b, err = mount(t, stored, nil, map[string]any{"fetchBaseURL": "https://user:pw@api.deepseek.test/v1/tools"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.web.Fetch(context.Background(), web.WebFetchRequest{URL: "https://x.test"}); err == nil {
		t.Fatal("fetched through an endpoint embedding credentials")
	}
}

func TestPluginRouteDerivedEndpointAndMessages(t *testing.T) {
	s, c := server(t, 200, searchBody)
	stored := &store{values: map[string]string{}}
	b, err := mount(t, stored, nil, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.auth.Connect(b.root, deepseekauth.KindAPIKey, "deepseek-official", func() (deepseekauth.DeepSeekAuthConnection, error) {
		return deepseekauth.DeepSeekAuthConnection{BaseURL: s.URL + "/anthropic"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_CREDENTIAL_MISSING", `DeepSeek Search API uses the DeepSeek API key, then the DeepSeek account sign-in, and neither is available:`+
		` no key is configured for "DEEPSEEK_API_KEY", and no signed-in DeepSeek account is available. Guide the user to add the DeepSeek API key on the Models page or export "DEEPSEEK_API_KEY" in the launching environment, or`+
		` to sign in to DeepSeek.`)
	stored.values["DEEPSEEK_API_KEY"] = "sk-route"
	if _, err := b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if r := c.requests[0]; r.URL.Path != "/v1/tools/search" || r.Header.Get("authorization") != "Bearer sk-route" {
		t.Fatal(r.URL, r.Header)
	}
	if ready, _ := b.web.FetchReady(context.Background(), "deepseek-official"); !ready {
		t.Fatal("fetch not ready with the route key")
	}
}

func TestPluginBillingMessages(t *testing.T) {
	b, err := mount(t, &store{values: map[string]string{}}, nil, map[string]any{"searchBilling": "account", "fetchBilling": "api-key"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.web.Search(context.Background(), web.WebSearchRequest{Query: "q"})
	expectWebError(t, err, "WEB_PROVIDER_CREDENTIAL_MISSING", `DeepSeek Search API bills only the signed-in DeepSeek account, and no signed-in DeepSeek account is`+
		` available. Search did not send the request. Guide the user to sign in to DeepSeek, or to set web-deepseek-api.searchBilling to`+
		` "api-key" or "auto" on the Web search and fetch settings page.`)
	_, err = b.web.Fetch(context.Background(), web.WebFetchRequest{URL: "https://x.test"})
	expectWebError(t, err, "WEB_PROVIDER_CREDENTIAL_MISSING", `DeepSeek Fetch API bills only the DeepSeek API key, and no key is configured for "DEEPSEEK_API_KEY". Guide the user to`+
		` add the DeepSeek API key on the Models page or export "DEEPSEEK_API_KEY" in the launching environment, or to set web-deepseek-api.fetchBilling to "account" or "auto" on the Web search and fetch settings page.`)
}

func TestPluginMisconfiguredRoute(t *testing.T) {
	b, err := mount(t, &store{values: map[string]string{"DEEPSEEK_API_KEY": "k"}}, &accountStub{token: "t"}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.auth.Connect(b.root, deepseekauth.KindAccount, "deepseek-account", func() (deepseekauth.DeepSeekAuthConnection, error) {
		return deepseekauth.DeepSeekAuthConnection{}, errors.New("baseURL is not a URL")
	}); err != nil {
		t.Fatal(err)
	}
	if ready, _ := b.web.SearchReady(context.Background(), "deepseek-account"); ready {
		t.Fatal("ready on a misconfigured route")
	}
	sources, _ := resolveTarget(b.auth, capabilitySearch, ownSettings{billing: BillingAuto}, "deepseek-account")
	if len(sources.Sources) == 0 || sources.Sources[0].Kind != SourceMisconfigured ||
		sources.Sources[0].Message != "DeepSeek Search API sends the DeepSeek account sign-in to the origin of the DeepSeek account model provider, and that provider's settings do not resolve: baseURL is not a URL."+
			" Search did not send the request. Guide the user to correct that provider's settings on the Models page or in the deployment configuration, or to set"+
			" web-deepseek-api.searchBaseURL and web-deepseek-api.searchApiKeyEnv so Search uses its own endpoint." {
		t.Fatalf("%+v", sources.Sources)
	}
}
