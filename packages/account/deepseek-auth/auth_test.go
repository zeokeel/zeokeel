// Port of DSH packages/account/deepseek-auth/tests/{harness.ts,
// destinations.spec.ts, candidates.spec.ts, authorize.spec.ts}.

package deepseekauth

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// planes are the credential planes of one test context.
type planes struct {
	environment map[string]string
	// stored is the mounted credentials service by reference; nil mounts none.
	stored  map[string]string
	account AccountCredentials
}

type storedCredentials struct {
	credentials.CredentialProvider
	values map[string]string
	fail   error
}

func (s *storedCredentials) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	value, ok := s.values[string(ref)]
	if !ok {
		return nil, nil
	}
	return &credentials.ResolvedCredential{Value: value}, nil
}

func (s *storedCredentials) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	return credentials.CredentialInfo{Configured: len(s.values[string(ref)]) > 0}, nil
}

func mount(t *testing.T, p planes) (cordis.Context, *DeepSeekAuth) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: p.environment}})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	if p.stored != nil {
		if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(&storedCredentials{values: p.stored})); err != nil {
			t.Fatal(err)
		}
	}
	if p.account != nil {
		if _, err := root.Provide(accountKey, p.account); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	auth, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("deepseekAuth not live")
	}
	return root, auth
}

func request(overrides ...func(*DeepSeekAuthRequest)) DeepSeekAuthRequest {
	r := DeepSeekAuthRequest{Consumer: "web-test", Accepts: []DeepSeekAuthKind{KindAccount, KindAPIKey}, Destination: DeepSeekAuthDestination{Path: "/v1/tools/search"}}
	for _, o := range overrides {
		o(&r)
	}
	return r
}

func billing(value string) func(*DeepSeekAuthRequest) {
	return func(r *DeepSeekAuthRequest) { r.Billing = value }
}

func summary(entries []DeepSeekAuthCandidate) []string {
	out := []string{}
	for _, entry := range entries {
		if entry.Unresolved != "" {
			out = append(out, entry.Kind+" !"+entry.Unresolved)
		} else {
			out = append(out, entry.Kind+" "+entry.Endpoint)
		}
	}
	return out
}

func connect(t *testing.T, root cordis.Context, auth *DeepSeekAuth, kind, route string, connection func() (DeepSeekAuthConnection, error)) {
	t.Helper()
	if _, err := auth.Connect(root, kind, route, connection); err != nil {
		t.Fatal(err)
	}
}

func base(url string) func() (DeepSeekAuthConnection, error) {
	return func() (DeepSeekAuthConnection, error) { return DeepSeekAuthConnection{BaseURL: url}, nil }
}

const (
	official    = "https://api.deepseek.com/v1/tools/search"
	routeBase   = "https://route.deepseek.test/anthropic"
	accountBase = "https://account.deepseek.test/anthropic"
)

func expectSummary(t *testing.T, got []DeepSeekAuthCandidate, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if s := summary(got); !reflect.DeepEqual(s, want) {
		t.Fatalf("got %v, want %v", s, want)
	}
}

// ---- destinations.spec.ts ----

func TestAbsoluteDestinations(t *testing.T) {
	root, auth := mount(t, planes{})
	connect(t, root, auth, KindAPIKey, "deepseek-official", base(routeBase))
	target := "https://route.deepseek.test/anthropic/v1/models"
	expectSummary(t, auth.Candidates(request(billing(KindAPIKey), func(r *DeepSeekAuthRequest) { r.Destination = DeepSeekAuthDestination{URL: target} })), "api-key "+target)
	for _, target := range []string{
		"https://other.deepseek.test/anthropic/v1/models", "http://route.deepseek.test/anthropic/v1/models",
		"https://user:secret@route.deepseek.test/anthropic/v1/models",
	} {
		expectSummary(t, auth.Candidates(request(billing(KindAPIKey), func(r *DeepSeekAuthRequest) { r.Destination = DeepSeekAuthDestination{URL: target} })))
	}
	_, plain := mount(t, planes{})
	expectSummary(t, plain.Candidates(request(billing(KindAPIKey), func(r *DeepSeekAuthRequest) { r.Destination = DeepSeekAuthDestination{URL: "not a url"} })), "api-key !connection")
}

func TestAccountDeploymentWithoutConnectedRoute(t *testing.T) {
	for _, environment := range []map[string]string{{}, {"DEEPSEEK_BASE_URL": ""}} {
		_, auth := mount(t, planes{environment: environment})
		expectSummary(t, auth.Candidates(request(billing(KindAccount))), "account "+official)
	}
	_, auth := mount(t, planes{environment: map[string]string{"DEEPSEEK_BASE_URL": "https://gateway.deepseek.test/anthropic"}})
	expectSummary(t, auth.Candidates(request(billing(KindAccount))), "account https://gateway.deepseek.test/v1/tools/search")
	expectSummary(t, auth.Candidates(request(billing(KindAPIKey))), "api-key "+official)
	for _, value := range []string{"not a url", "ftp://gateway.deepseek.test", "https://user:secret@gateway.deepseek.test"} {
		_, auth := mount(t, planes{environment: map[string]string{"DEEPSEEK_BASE_URL": value}})
		entries := auth.Candidates(request(billing(KindAccount)))
		if len(entries) != 1 || entries[0].Kind != KindAccount || entries[0].Unresolved != UnresolvedDeployment || entries[0].Error == nil {
			t.Fatalf("%s: %+v", value, entries)
		}
	}
}

// ---- candidates.spec.ts ----

func TestBillingOrder(t *testing.T) {
	for _, tc := range []struct {
		billing, route string
		kinds          []string
	}{
		{"api-key", "", []string{"api-key"}}, {"api-key", "deepseek-account", []string{"api-key"}},
		{"account", "deepseek-official", []string{"account"}}, {"auto", "deepseek-official", []string{"api-key"}},
		{"auto", "deepseek-account", []string{"account", "api-key"}}, {"auto", "moonshotai", []string{"api-key", "account"}},
		{"auto", "", []string{"api-key", "account"}}, {"", "", []string{"api-key", "account"}},
	} {
		root, auth := mount(t, planes{})
		connect(t, root, auth, KindAPIKey, "deepseek-official", base(routeBase))
		connect(t, root, auth, KindAccount, "deepseek-account", base(accountBase))
		var kinds []string
		for _, entry := range auth.Candidates(request(billing(tc.billing), func(r *DeepSeekAuthRequest) { r.Route = tc.route })) {
			kinds = append(kinds, entry.Kind)
		}
		if !reflect.DeepEqual(kinds, tc.kinds) {
			t.Fatalf("%+v: %v", tc, kinds)
		}
	}
	root, auth := mount(t, planes{})
	connect(t, root, auth, KindAccount, "deepseek-account", base(accountBase))
	expectSummary(t, auth.Candidates(request(func(r *DeepSeekAuthRequest) { r.Route = "deepseek-account" })),
		"account https://account.deepseek.test/v1/tools/search", "api-key "+official)
	for _, route := range []string{"deepseek-account", "deepseek-official"} {
		_, auth := mount(t, planes{})
		expectSummary(t, auth.Candidates(request(func(r *DeepSeekAuthRequest) { r.Route = route })), "api-key "+official, "account "+official)
	}
	_, auth = mount(t, planes{})
	expectSummary(t, auth.Candidates(request(func(r *DeepSeekAuthRequest) {
		r.Accepts, r.Destination = []string{KindAPIKey}, DeepSeekAuthDestination{Path: "/v1/tools/asr"}
	})), "api-key https://api.deepseek.com/v1/tools/asr")
	expectSummary(t, auth.Candidates(request(billing(KindAccount), func(r *DeepSeekAuthRequest) { r.Accepts = []string{KindAPIKey} })))
}

type routePlugin struct {
	auth *DeepSeekAuth
	kind string
}

func (p routePlugin) Name() string { return "account-route" }
func (p routePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := p.auth.Connect(ctx, p.kind, map[string]string{KindAccount: "deepseek-account", KindAPIKey: "deepseek-official"}[p.kind], base(accountBase))
	return err
}

func TestRouteKindFollowsConnectingPlugin(t *testing.T) {
	root, auth := mount(t, planes{})
	kinds := func() []string {
		var out []string
		for _, route := range []string{"gateway", "deepseek-account", "deepseek-official", ""} {
			out = append(out, auth.RouteKind(route))
		}
		return out
	}
	if got := kinds(); !reflect.DeepEqual(got, []string{"", "", "", ""}) {
		t.Fatal(got)
	}
	connect(t, root, auth, KindAPIKey, "gateway", base(routeBase))
	fiber, err := root.Plugin(routePlugin{auth, KindAccount}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(); !reflect.DeepEqual(got, []string{"api-key", "account", "", ""}) {
		t.Fatal(got)
	}
	_ = fiber.Dispose()
	if got := kinds(); !reflect.DeepEqual(got, []string{"api-key", "", "", ""}) {
		t.Fatal(got)
	}
}

func TestConnections(t *testing.T) {
	root, auth := mount(t, planes{})
	connect(t, root, auth, KindAPIKey, "deepseek-official", base(routeBase))
	connect(t, root, auth, KindAccount, "deepseek-account", base(accountBase))
	expectSummary(t, auth.Candidates(request()), "api-key https://route.deepseek.test/v1/tools/search", "account https://account.deepseek.test/v1/tools/search")
	if _, err := auth.Connect(root, KindAccount, "another-account-route", base(routeBase)); err == nil {
		t.Fatal("second connection accepted")
	} else if code, _ := dsherrorCode(err); code != CodeDuplicateConnection {
		t.Fatalf("%v", err)
	}
	own := map[string]DeepSeekAuthConnection{KindAPIKey: {BaseURL: "https://own.deepseek.test/api/v1/tools"}}
	expectSummary(t, auth.Candidates(request(billing(KindAPIKey), func(r *DeepSeekAuthRequest) { r.Connections = own })), "api-key https://own.deepseek.test/v1/tools/search")

	root, auth = mount(t, planes{})
	next := routeBase
	connect(t, root, auth, KindAPIKey, "deepseek-official", func() (DeepSeekAuthConnection, error) { return DeepSeekAuthConnection{BaseURL: next}, nil })
	next = "https://next.deepseek.test/anthropic"
	expectSummary(t, auth.Candidates(request(billing(KindAPIKey))), "api-key https://next.deepseek.test/v1/tools/search")

	root, auth = mount(t, planes{})
	fiber, err := root.Plugin(routePlugin{auth, KindAPIKey}, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectSummary(t, auth.Candidates(request(billing(KindAPIKey))), "api-key https://account.deepseek.test/v1/tools/search")
	_ = fiber.Dispose()
	expectSummary(t, auth.Candidates(request(billing(KindAPIKey))), "api-key "+official)

	root, auth = mount(t, planes{})
	failure := errors.New("settings do not resolve")
	connect(t, root, auth, KindAPIKey, "deepseek-official", func() (DeepSeekAuthConnection, error) { return DeepSeekAuthConnection{}, failure })
	connect(t, root, auth, KindAccount, "deepseek-account", base("not a url"))
	entries := auth.Candidates(request())
	if len(entries) != 2 || entries[0].Unresolved != UnresolvedConnection || entries[0].Error != failure || entries[1].Unresolved != UnresolvedConnection {
		t.Fatalf("%+v", entries)
	}
}

func dsherrorCode(err error) (string, bool) {
	var auth *DeepSeekAuthError
	if errors.As(err, &auth) {
		return auth.Code, true
	}
	return "", false
}

// ---- authorize.spec.ts ----

var keyRequest = request(billing(KindAPIKey))
var signIn = request(billing(KindAccount))

func TestAPIKey(t *testing.T) {
	_, auth := mount(t, planes{stored: map[string]string{"DEEPSEEK_API_KEY": " sk-stored "}})
	if configured, _ := auth.Candidates(keyRequest)[0].Configured(); !configured {
		t.Fatal("not configured")
	}
	got, err := auth.Authorize(context.Background(), keyRequest)
	if err != nil || got.Kind != KindAPIKey || got.Endpoint != official || got.Reference != "DEEPSEEK_API_KEY" ||
		!reflect.DeepEqual(got.Headers, map[string]string{"authorization": "Bearer sk-stored"}) || got.Reject != nil || got.Revoked != nil {
		t.Fatalf("%+v %v", got, err)
	}
	for _, tc := range []struct {
		names   []string
		headers map[string]string
	}{
		{[]string{"x-api-key"}, map[string]string{"x-api-key": "sk-stored"}},
		{[]string{"x-api-key", "authorization"}, map[string]string{"x-api-key": "sk-stored", "authorization": "Bearer sk-stored"}},
	} {
		got, _ := auth.Authorize(context.Background(), request(billing(KindAPIKey), func(r *DeepSeekAuthRequest) { r.APIKeyHeaders = tc.names }))
		if !reflect.DeepEqual(got.Headers, tc.headers) {
			t.Fatalf("%v: %v", tc.names, got.Headers)
		}
	}
	root, auth := mount(t, planes{stored: map[string]string{"DEEPSEEK_API_KEY": "sk-default", "ROUTE_KEY": "sk-route"}})
	connect(t, root, auth, KindAPIKey, "deepseek-official", func() (DeepSeekAuthConnection, error) {
		return DeepSeekAuthConnection{BaseURL: "https://route.deepseek.test", Reference: "ROUTE_KEY"}, nil
	})
	if got, _ := auth.Authorize(context.Background(), keyRequest); got.Reference != "ROUTE_KEY" || got.Headers["authorization"] != "Bearer sk-route" {
		t.Fatalf("%+v", got)
	}
}

func TestAPIKeyFromProcessEnvironmentOnlyWithoutCredentialsService(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "sk-ambient")
	_, ambient := mount(t, planes{})
	if got, _ := ambient.Authorize(context.Background(), keyRequest); got == nil || got.Headers["authorization"] != "Bearer sk-ambient" {
		t.Fatalf("%+v", got)
	}
	_, authoritative := mount(t, planes{stored: map[string]string{}})
	if configured, _ := authoritative.Candidates(keyRequest)[0].Configured(); configured {
		t.Fatal("configured from the environment despite a mounted service")
	}
	if got, _ := authoritative.Authorize(context.Background(), keyRequest); got != nil {
		t.Fatal("released")
	}
}

func TestRefusesUnusableKey(t *testing.T) {
	for _, tc := range []struct{ value, owner, message string }{
		{"   ", "", "web-test: the API key resolved from DEEPSEEK_API_KEY is blank; set DEEPSEEK_API_KEY to the raw key" +
			" (the web Models page writes it) or export it in the launching environment"},
		{"sk-你好", "llm-deepseek", "llm-deepseek: the API key resolved from DEEPSEEK_API_KEY contains characters no HTTP header can carry;" +
			" set DEEPSEEK_API_KEY to the raw key alone (the web Models page writes it)"},
	} {
		_, auth := mount(t, planes{stored: map[string]string{"DEEPSEEK_API_KEY": tc.value}})
		connections := map[string]DeepSeekAuthConnection{KindAPIKey: {BaseURL: "https://api.deepseek.com", Owner: tc.owner}}
		_, err := auth.Authorize(context.Background(), request(billing(KindAPIKey), func(r *DeepSeekAuthRequest) { r.Connections = connections }))
		var failure *DeepSeekAuthError
		if !errors.As(err, &failure) || failure.Code != CodeInvalidCredential || failure.Message != tc.message {
			t.Fatalf("%v", err)
		}
	}
}

func TestStartsNoReadForCancelledLookup(t *testing.T) {
	_, auth := mount(t, planes{stored: map[string]string{"DEEPSEEK_API_KEY": "sk-stored"}})
	reason := errors.New("cancelled")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(reason)
	if _, err := auth.Authorize(ctx, keyRequest); err != reason {
		t.Fatalf("%v", err)
	}
}

// accountStub is packages/account/deepseek-account/tests/account-stub.ts.
type accountStub struct {
	token     func(target string) string
	rejected  []string
	asked     []string
	signedOut context.Context
}

func (s *accountStub) ResolveRequestCredential(target string) (*deepseekaccount.AccountRequestCredential, error) {
	s.asked = append(s.asked, target)
	token := s.token(target)
	if token == "" {
		return nil, nil
	}
	signedOut := s.signedOut
	if signedOut == nil {
		signedOut = context.Background()
	}
	return &deepseekaccount.AccountRequestCredential{
		Headers: map[string]string{deepseekaccount.AccountTokenHeader: token}, Revoked: signedOut,
		Reject: func() { s.rejected = append(s.rejected, token) },
	}, nil
}

func TestAccountSignIn(t *testing.T) {
	_, auth := mount(t, planes{})
	if configured, _ := auth.Candidates(signIn)[0].Configured(); configured {
		t.Fatal("configured without the account service")
	}
	if got, _ := auth.Authorize(context.Background(), signIn); got != nil {
		t.Fatal("released without the account service")
	}
	signedOut, signOut := context.WithCancel(context.Background())
	defer signOut()
	stub := &accountStub{token: func(string) string { return "account-token" }, signedOut: signedOut}
	_, auth = mount(t, planes{account: stub})
	if configured, _ := auth.Candidates(signIn)[0].Configured(); !configured {
		t.Fatal("not configured")
	}
	got, err := auth.Authorize(context.Background(), signIn)
	if err != nil || got.Kind != KindAccount || got.Endpoint != official || got.Headers[deepseekaccount.AccountTokenHeader] != "account-token" || got.Revoked != signedOut {
		t.Fatalf("%+v %v", got, err)
	}
	if !reflect.DeepEqual(stub.asked, []string{official, official}) {
		t.Fatal(stub.asked)
	}
	got.Reject()
	if !reflect.DeepEqual(stub.rejected, []string{"account-token"}) {
		t.Fatal(stub.rejected)
	}
	empty := &accountStub{token: func(string) string { return "" }}
	_, auth = mount(t, planes{account: empty})
	if got, _ := auth.Authorize(context.Background(), signIn); got != nil {
		t.Fatal("released nothing expected")
	}
	empty.asked = nil
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancelled")
	cancel(reason)
	if _, err := auth.Authorize(ctx, signIn); err != reason || empty.asked != nil {
		t.Fatalf("%v %v", err, empty.asked)
	}
}

func TestAuthorizeChoosesFirstKindWithCredential(t *testing.T) {
	stub := &accountStub{token: func(string) string { return "account-token" }}
	_, auth := mount(t, planes{stored: map[string]string{"DEEPSEEK_API_KEY": "sk-stored"}, account: stub})
	if got, _ := auth.Authorize(context.Background(), request()); got.Kind != KindAPIKey || stub.asked != nil {
		t.Fatalf("%+v %v", got, stub.asked)
	}
	_, withAccount := mount(t, planes{stored: map[string]string{}, account: &accountStub{token: func(string) string { return "account-token" }}})
	if got, _ := withAccount.Authorize(context.Background(), request()); got == nil || got.Kind != KindAccount {
		t.Fatalf("%+v", got)
	}
	_, empty := mount(t, planes{stored: map[string]string{}})
	if got, _ := empty.Authorize(context.Background(), request()); got != nil {
		t.Fatal("released")
	}
	stub = &accountStub{token: func(string) string { return "account-token" }}
	root, auth := mount(t, planes{account: stub})
	failure := errors.New("settings do not resolve")
	connect(t, root, auth, KindAPIKey, "deepseek-official", func() (DeepSeekAuthConnection, error) { return DeepSeekAuthConnection{}, failure })
	_, err := auth.Authorize(context.Background(), request())
	var stopped *DeepSeekAuthError
	if !errors.As(err, &stopped) || stopped.Code != CodeUnresolvedConnection || !errors.Is(err, failure) ||
		!strings.Contains(stopped.Message, "the api-key connection does not resolve: Error: settings do not resolve") || stub.asked != nil {
		t.Fatalf("%v", err)
	}
}

func TestPropagatesCredentialStoreFailure(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	failure := errors.New("store unreadable")
	if _, err := root.Provide(credentials.Key, credentials.CredentialProvider(&storedCredentials{fail: failure})); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	auth, _ := cordis.Get(root, Key)
	if _, err := auth.Authorize(context.Background(), keyRequest); err != failure {
		t.Fatalf("%v", err)
	}
}

func TestRealAccountServiceSatisfiesTheSeam(t *testing.T) {
	var _ AccountCredentials = (*deepseekaccount.DeepSeekAccount)(nil)
}
