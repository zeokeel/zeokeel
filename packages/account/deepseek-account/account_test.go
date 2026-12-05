// Port of DSH packages/account/deepseek-account/tests/account.spec.ts
// (selected cases; see PARITY.md) with its fixture: a mock Platform server,
// the real webserver, credentials-local and authorization services.

package deepseekaccount

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

func clientMetadata(locale ...string) AccountClientMetadata {
	l := "en"
	if len(locale) > 0 {
		l = locale[0]
	}
	return AccountClientMetadata{Version: "1.2.3", Locale: l, TimezoneOffsetSeconds: 28_800}
}

type receivedHeader struct {
	clientPlatform, bundleID, version, locale, timezoneOffset, path, cookie, token string
}

type platform struct {
	mu              sync.Mutex
	origin          string
	init            map[string]string
	cancellations   []map[string]string
	count           int
	logoutCount     int
	logoutFailed    bool
	logoutHold      bool
	businessCode    int
	exchange        map[string]any
	initOverride    map[string]any
	hold            bool
	detailsHold     bool
	balanceHold     bool
	detailStatus    int
	detailCode      int
	summaryFailed   bool
	profileFailed   bool
	normalWallets   any
	bonusWallets    any
	contact         map[string]any
	detailRequests  []string
	receivedHeaders []receivedHeader
	exchanged       chan struct{}
	exchangedOnce   sync.Once
	detailsStarted  chan struct{}
	detailsOnce     sync.Once
	cancelled       chan struct{}
	cancelOnce      sync.Once
	release         chan struct{}
	releaseOnce     sync.Once
}

func (p *platform) releaseAll() { p.releaseOnce.Do(func() { close(p.release) }) }

func (p *platform) handle(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.receivedHeaders = append(p.receivedHeaders, receivedHeader{
		clientPlatform: r.Header.Get("x-client-platform"), bundleID: r.Header.Get("x-client-bundle-id"),
		version: r.Header.Get("x-client-version"), locale: r.Header.Get("x-client-locale"),
		timezoneOffset: r.Header.Get("x-client-timezone-offset"), path: r.URL.RequestURI(),
		cookie: r.Header.Get("cookie"), token: r.Header.Get(AccountTokenHeader),
	})
	p.mu.Unlock()
	write := func(value any) {
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	if r.URL.Path == "/auth-api/v0/users/logout" {
		p.mu.Lock()
		p.logoutCount++
		failed, hold := p.logoutFailed, p.logoutHold
		p.mu.Unlock()
		if hold {
			<-p.release
		}
		code := 0
		if failed {
			code = 50000
		}
		write(map[string]any{"code": code, "data": map[string]any{"biz_code": 0, "biz_data": nil}})
		return
	}
	if r.Method == http.MethodGet {
		p.mu.Lock()
		p.detailRequests = append(p.detailRequests, r.URL.RequestURI()+" "+r.Header.Get(AccountTokenHeader))
		status, code, hold := p.detailStatus, p.detailCode, p.detailsHold || (p.balanceHold && r.URL.Path == pathUserSummary)
		p.mu.Unlock()
		p.detailsOnce.Do(func() { close(p.detailsStarted) })
		if hold {
			<-p.release
		}
		if status != 200 {
			w.WriteHeader(status)
			return
		}
		if code != 0 {
			write(map[string]any{"code": code, "data": nil})
			return
		}
		p.mu.Lock()
		var value any
		biz := 0
		if r.URL.Path == pathCurrentUser {
			user := map[string]any{"id": "test-user", "token": "never-copy-response-token", "id_profile": map[string]any{"name": "Test Account", "picture": nil}}
			for k, v := range p.contact {
				user[k] = v
			}
			value = user
			if p.profileFailed {
				biz = 17
			}
		} else {
			value = map[string]any{"normal_wallets": p.normalWallets, "bonus_wallets": p.bonusWallets}
			if p.summaryFailed {
				biz = 17
			}
		}
		p.mu.Unlock()
		write(map[string]any{"code": 0, "data": map[string]any{"biz_code": biz, "biz_data": value}})
		return
	}
	data, _ := io.ReadAll(r.Body)
	var body map[string]string
	_ = json.Unmarshal(data, &body)
	var value any
	switch {
	case strings.HasSuffix(r.URL.Path, "auth_cancel"):
		p.mu.Lock()
		p.cancellations = append(p.cancellations, body)
		p.mu.Unlock()
		p.cancelOnce.Do(func() { close(p.cancelled) })
	case strings.HasSuffix(r.URL.Path, "auth_init"):
		p.mu.Lock()
		p.init = body
		init := map[string]any{"authorize_url": p.origin + "/dsh/authorize?authorize_id=test", "expires_in": 600, "authorize_id": "test"}
		for k, v := range p.initOverride {
			init[k] = v
		}
		p.mu.Unlock()
		value = init
	default:
		p.mu.Lock()
		p.count++
		hold := p.hold
		result := map[string]any{"user": nil, "token": "dsh_mock_test", "authorized_url": p.origin + "/dsh/authorized?result=test&locale=zh_CN"}
		for k, v := range p.exchange {
			if v == nil {
				delete(result, k)
			} else {
				result[k] = v
			}
		}
		p.mu.Unlock()
		p.exchangedOnce.Do(func() { close(p.exchanged) })
		if hold {
			<-p.release
		}
		value = result
	}
	p.mu.Lock()
	biz := p.businessCode
	p.mu.Unlock()
	write(map[string]any{"code": 0, "data": map[string]any{"biz_code": biz, "biz_msg": "sensitive diagnostic", "biz_data": value}})
}

type fixture struct {
	t              *testing.T
	host           *gatewaytest.Host
	platform       *platform
	account        *DeepSeekAccount
	fiber          *cordis.Fiber
	config         map[string]any
	callbackOrigin string
	origin         string
}

type fixtureOptions struct {
	requestHeaders        map[string]any
	accountRequestHeaders map[string]any
	rewriteBrowserOrigin  bool
	inferenceOrigin       string
	embeddedPageDist      string
	balanceTimeoutMs      float64
	attemptTimeoutMs      float64
	contact               map[string]any
}

func newFixture(t *testing.T, options ...fixtureOptions) *fixture {
	t.Helper()
	var opts fixtureOptions
	if len(options) > 0 {
		opts = options[0]
	}
	p := &platform{
		detailStatus: 200,
		contact:      map[string]any{"email": "t***@example.invalid", "mobile": "138****5678"},
		normalWallets: []any{map[string]any{"currency": "CNY", "balance": "123.45", "token_estimation": "0"},
			map[string]any{"currency": "USD", "balance": "6.78", "token_estimation": "0"}},
		bonusWallets: []any{map[string]any{"currency": "CNY", "balance": "10.00"}},
		exchanged:    make(chan struct{}), detailsStarted: make(chan struct{}), cancelled: make(chan struct{}), release: make(chan struct{}),
	}
	server := httptest.NewServer(http.HandlerFunc(p.handle))
	t.Cleanup(func() { p.releaseAll(); server.Close() })
	p.origin = server.URL
	if opts.rewriteBrowserOrigin {
		p.initOverride = map[string]any{"authorize_url": "https://platform.deepseek.com/dsh/authorize?authorize_id=test"}
	}
	inference := opts.inferenceOrigin
	if inference == "" {
		inference = "https://api.deepseek.com"
	}
	config := map[string]any{
		"platformOrigin": p.origin, "inferenceOrigin": inference, "embeddedPageDist": opts.embeddedPageDist,
		"allowLoopbackHttp": true, "rewriteBrowserOrigin": opts.rewriteBrowserOrigin, "logoutRetryDelayMs": 1,
	}
	if opts.requestHeaders != nil {
		config["requestHeaders"] = opts.requestHeaders
	}
	if opts.accountRequestHeaders != nil {
		config["accountRequestHeaders"] = opts.accountRequestHeaders
	}
	if opts.balanceTimeoutMs != 0 {
		config["balanceTimeoutMs"] = opts.balanceTimeoutMs
	}
	if opts.attemptTimeoutMs != 0 {
		config["attemptTimeoutMs"] = opts.attemptTimeoutMs
	}
	if opts.contact != nil {
		p.contact = opts.contact
	}
	host := gatewaytest.Compose(t, gatewaytest.Step{Plugin: authorization.Plugin{}})
	f := &fixture{t: t, host: host, platform: p, config: config, origin: p.origin,
		callbackOrigin: strings.TrimSuffix(host.Info.BaseURL, "/")}
	f.mount()
	return f
}

func (f *fixture) mount() *DeepSeekAccount {
	f.t.Helper()
	fiber, err := f.host.Root.Plugin(&Plugin{}, f.config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		f.t.Fatal(err)
	}
	f.fiber = fiber
	account, ok := cordis.Get(f.host.Root, Key)
	if !ok {
		f.t.Fatal("account service not live")
	}
	f.account = account
	return account
}

func (f *fixture) dispose() {
	f.t.Helper()
	if err := f.fiber.Dispose(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) remount() *DeepSeekAccount {
	f.dispose()
	return f.mount()
}

func (f *fixture) store() credentials.CredentialProvider {
	store, _ := cordis.Get(f.host.Root, credentials.Key)
	return store
}

func (f *fixture) storeAccount() {
	f.t.Helper()
	f.writeGrant(map[string]any{"version": 1, "issuer": f.origin, "token": "test-platform-grant"})
}

func (f *fixture) writeGrant(payload map[string]any) {
	f.t.Helper()
	if _, err := f.store().ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: payload}, nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// wait follows the account watch until the attempt reaches phase.
func (f *fixture) wait(phase string) AccountView {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var found *AccountView
	err := f.account.Watch(ctx, false, func(update AccountUpdate) error {
		if update.State.Attempt != nil && update.State.Attempt.Phase == phase {
			state := update.State
			found = &state
			cancel()
		}
		return nil
	})
	if found == nil {
		f.t.Fatalf("missing phase %s (%v)", phase, err)
	}
	return *found
}

func (f *fixture) callback(state ...string) string {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	s := f.platform.init["state"]
	if len(state) > 0 {
		s = state[0]
	}
	return f.platform.init["redirect_uri"] + "?code=test&state=" + s
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func get(t *testing.T, target string, headers ...map[string]string) *http.Response {
	t.Helper()
	request, _ := http.NewRequest(http.MethodGet, target, nil)
	for _, h := range headers {
		for k, v := range h {
			request.Header.Set(k, v)
		}
	}
	response, err := noRedirect.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	return response
}

func (f *fixture) count() int {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	return f.platform.count
}

func mustState(t *testing.T, a *DeepSeekAccount) AccountView {
	t.Helper()
	state, err := a.GetState()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAcceptsCrossSiteOAuthReturn(t *testing.T) {
	f := newFixture(t)
	crossSite := map[string]string{"sec-fetch-site": "cross-site", "sec-fetch-mode": "navigate", "sec-fetch-dest": "document"}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if got := get(t, f.callback("wrong"), crossSite).StatusCode; got != 400 {
		t.Fatalf("wrong state: %d", got)
	}
	if f.count() != 0 {
		t.Fatal("exchanged on a wrong state")
	}
	response := get(t, f.callback(), crossSite)
	if response.StatusCode != 302 || response.Header.Get("cache-control") != "no-store" {
		t.Fatalf("callback: %d %v", response.StatusCode, response.Header)
	}
	if f.count() != 1 || mustState(t, f.account).Status != StatusCredentialStored {
		t.Fatal("not stored")
	}
}

func TestLeavesAttemptUnconsumedOnDifferentHost(t *testing.T) {
	f := newFixture(t)
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	request, _ := http.NewRequest(http.MethodGet, f.callback(), nil)
	request.Host = "untrusted.invalid"
	response, err := noRedirect.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode == 302 || f.count() != 0 {
		t.Fatalf("consumed on another host: %d", response.StatusCode)
	}
	if mustState(t, f.account).Attempt.Phase != PhaseWaitingBrowser {
		t.Fatal("attempt consumed")
	}
	if get(t, f.callback()).StatusCode != 302 || f.count() != 1 {
		t.Fatal("not accepted on the right host")
	}
}

func TestStoresGrantBeforeRedirectingAndSignsOutKeepingDevice(t *testing.T) {
	f := newFixture(t)
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if get(t, f.callback("wrong")).StatusCode != 400 {
		t.Fatal("wrong state accepted")
	}
	response := get(t, f.callback())
	if response.StatusCode != 302 {
		t.Fatalf("status %d", response.StatusCode)
	}
	f.platform.mu.Lock()
	init := f.platform.init
	f.platform.mu.Unlock()
	if init["login_source"] != "desktop" {
		t.Fatalf("init %v", init)
	}
	if _, has := init["client_type"]; has {
		t.Fatal("client_type sent")
	}
	if got, want := response.Header.Get("location"), f.origin+"/dsh/authorized?result=test&locale=zh_CN&login_source=desktop"; got != want {
		t.Fatalf("location %q, want %q", got, want)
	}
	if mustState(t, f.account).Status != StatusCredentialStored {
		t.Fatal("not stored")
	}
	data, _ := os.ReadFile(filepath.Join(f.host.Home, ".credentials.yaml"))
	if !strings.Contains(string(data), "dsh_mock_test") {
		t.Fatalf("credentials file: %s", data)
	}
	if _, err := f.account.GetProfile(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.Origin != f.origin || session.Token != "dsh_mock_test" || session.UserID == nil || *session.UserID != "test-user" || len(session.RequestHeaders) != 0 {
		t.Fatalf("session %+v %v", session, err)
	}
	if credential, _ := f.account.ResolveRequestCredential("https://api.deepseek.com"); credential != nil {
		t.Fatal("mock grant released to official inference")
	}
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	if mustState(t, f.account).Status != StatusSignedOut {
		t.Fatal("still stored")
	}
	if session, _ := f.account.GetPlatformSession(); session != nil {
		t.Fatal("session after sign-out")
	}
	info, err := f.store().DescribeRecord(deviceKey)
	if err != nil || !info.Configured {
		t.Fatal("device identity removed")
	}
}

func TestDoesNotPersistDelayedExchangeAfterCancellation(t *testing.T) {
	f := newFixture(t)
	f.platform.exchange = map[string]any{"user": map[string]any{"email": "c***@example.invalid", "id_profile": map[string]any{"name": "Cancelled User"}}}
	f.platform.hold = true
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	waiting := f.wait(PhaseWaitingBrowser)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if response, err := noRedirect.Get(f.callback()); err == nil {
			response.Body.Close()
		}
	}()
	<-f.platform.exchanged
	cancelled, err := f.account.CancelSignIn(waiting.Attempt.ID)
	if err != nil || cancelled.Attempt.Phase != PhaseCancelled {
		t.Fatalf("cancel %+v %v", cancelled.Attempt, err)
	}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	next := f.wait(PhaseWaitingBrowser)
	f.platform.releaseAll()
	<-done
	state := mustState(t, f.account)
	if state.Attempt.ID != next.Attempt.ID || state.Status != StatusSignedOut || f.count() != 1 {
		t.Fatalf("state %+v", state)
	}
	if profile, _ := f.account.GetProfile(clientMetadata()); profile != nil {
		t.Fatal("profile without a grant")
	}
	_, _ = f.account.CancelSignIn(next.Attempt.ID)
}

func TestAllowsRealCredentialsOnlyOnExactOfficialOrigin(t *testing.T) {
	f := newFixture(t)
	f.writeGrant(map[string]any{"version": 1, "issuer": "https://platform.deepseek.com", "token": "test-account-token"})
	credential, err := f.account.ResolveRequestCredential("https://api.deepseek.com/v1")
	if err != nil || credential == nil || credential.Headers[AccountTokenHeader] != "test-account-token" || len(credential.Headers) != 1 {
		t.Fatalf("credential %+v %v", credential, err)
	}
	for _, target := range []string{"http://api.deepseek.com", "https://api.deepseek.com.evil.test", "https://api.deepseek.com:8443", "https://user@api.deepseek.com"} {
		if credential, _ := f.account.ResolveRequestCredential(target); credential != nil {
			t.Fatalf("released to %s", target)
		}
	}
}

const privateInference = "http://inference.example.test:8094"

func (f *fixture) storedCredential() *AccountRequestCredential {
	f.t.Helper()
	credential, err := f.account.ResolveRequestCredential(privateInference + "/v1/messages")
	if err != nil || credential == nil {
		f.t.Fatalf("missing stored credential: %v", err)
	}
	return credential
}

func TestReleasesRequestCredentialAndRemovesRejectedToken(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.platform.exchange = map[string]any{"token": "test-account-token"}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	get(t, f.callback())
	f.wait(PhaseSucceeded)
	endpoint := privateInference + "/v1/tools/search"
	if credential, _ := f.account.ResolveRequestCredential("https://api.deepseek.com/v1/tools/search"); credential != nil {
		t.Fatal("released to official")
	}
	credential, err := f.account.ResolveRequestCredential(endpoint)
	if err != nil || credential == nil || credential.Headers[AccountTokenHeader] != "test-account-token" {
		t.Fatalf("credential %+v %v", credential, err)
	}
	credential.Reject()
	if mustState(t, f.account).Status != StatusSignedOut {
		t.Fatal("rejected token kept")
	}
	if credential, _ := f.account.ResolveRequestCredential(endpoint); credential != nil {
		t.Fatal("released after rejection")
	}
}

func TestContainsStorageFailureWhileRemovingRejectedToken(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	credential := f.storedCredential()
	if _, err := f.store().ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "wrong-kind"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	credential.Reject()
	if _, err := f.account.GetState(); err == nil || err.Error() != "account: storage" {
		t.Fatalf("state error %v", err)
	}
}

func TestInvalidatesRejectedTokenThroughMountedService(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	credential := f.storedCredential()
	replacement := f.remount()
	var published atomic.Int32
	if _, err := f.host.Root.On(EventSignedOut, func([]cordis.Value) cordis.EventResult {
		published.Add(1)
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	credential.Reject()
	if published.Load() != 1 || mustState(t, replacement).Status != StatusSignedOut {
		t.Fatalf("published %d", published.Load())
	}
	if record, _ := f.store().ReadRecord(grantKey); record != nil {
		t.Fatal("grant kept")
	}
}

func TestKeepsRejectedTokenWhileNoServiceIsMounted(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	credential := f.storedCredential()
	f.dispose()
	credential.Reject()
	record, _ := f.store().ReadRecord(grantKey)
	if record == nil || record.Kind != credentials.KindGrant {
		t.Fatal("grant removed without a mounted service")
	}
	if parsed, ok := parseGrant(record.Payload); !ok || parsed.Token != "test-platform-grant" {
		t.Fatalf("grant %+v", record.Payload)
	}
}

func TestRestrictsPlatformDestinations(t *testing.T) {
	if _, err := PlatformOrigin("http://localhost:8081", false, "platformOrigin"); err == nil {
		t.Fatal("loopback http accepted without opt-in")
	}
	if got, err := PlatformOrigin("http://localhost:8081", true, "platformOrigin"); err != nil || got != "http://localhost:8081" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := PlatformOrigin("http://example.com", true, "platformOrigin"); err == nil {
		t.Fatal("remote http accepted")
	}
	silence(t)
	if _, err := BrowserURL("https://evil.test/dsh/authorized", "https://platform.deepseek.com", "/dsh/authorized", false); err == nil {
		t.Fatal("foreign origin accepted")
	}
	if _, err := BrowserURL("https://platform.deepseek.com/other", "https://platform.deepseek.com", "/dsh/authorized", false); err == nil {
		t.Fatal("foreign path accepted")
	}
}

func TestMapsBrowserPagesToDevelopmentOrigin(t *testing.T) {
	f := newFixture(t, fixtureOptions{rewriteBrowserOrigin: true})
	f.platform.exchange = map[string]any{"authorized_url": "https://platform.deepseek.com/dsh/authorized?result=a%2Fb&locale=zh_CN"}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	if got := f.wait(PhaseWaitingBrowser).Attempt.AuthorizeURL; got != f.origin+"/dsh/authorize?authorize_id=test" {
		t.Fatalf("authorize %q", got)
	}
	response := get(t, f.callback())
	if got, want := response.Header.Get("location"), f.origin+"/dsh/authorized?result=a%2Fb&locale=zh_CN&login_source=desktop"; response.StatusCode != 302 || got != want {
		t.Fatalf("%d %q", response.StatusCode, got)
	}
}

func TestRedirectsCompletionWithLoginSource(t *testing.T) {
	for _, tc := range []struct{ client, query string }{
		{"web", ""}, {"desktop", ""},
		{"web", "&login_source=desktop&login_source=desktop"}, {"desktop", "&login_source=web&login_source=web"},
	} {
		f := newFixture(t)
		f.platform.exchange = map[string]any{"authorized_url": f.origin + "/dsh/authorized?result=a%2Fb&locale=zh_CN" + tc.query}
		if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, tc.client); err != nil {
			t.Fatal(err)
		}
		f.wait(PhaseWaitingBrowser)
		response := get(t, f.callback())
		if got, want := response.Header.Get("location"), f.origin+"/dsh/authorized?result=a%2Fb&locale=zh_CN&login_source="+tc.client; got != want {
			t.Fatalf("%q, want %q", got, want)
		}
	}
	f := newFixture(t)
	f.platform.exchange = map[string]any{"authorized_url": f.origin + "/dsh/authorized?client_type=DSH"}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	if got := get(t, f.callback()).Header.Get("location"); got != f.origin+"/dsh/authorized?client_type=DSH&login_source=web" {
		t.Fatalf("location %q", got)
	}
}

func TestRejectsInvalidCompletionURLBeforeStoring(t *testing.T) {
	silence(t)
	for _, authorized := range []any{nil, "https://other.example/dsh/authorized", "/dsh/authorized"} {
		f := newFixture(t)
		f.platform.exchange = map[string]any{"authorized_url": authorized}
		if authorized == nil {
			f.platform.exchange = map[string]any{"authorized_url": nil}
		}
		if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
			t.Fatal(err)
		}
		f.wait(PhaseWaitingBrowser)
		if status := get(t, f.callback()).StatusCode; status != 204 {
			t.Fatalf("%v: status %d", authorized, status)
		}
		if f.wait(PhaseFailed).Status != StatusSignedOut {
			t.Fatal("stored")
		}
		if info, _ := f.store().DescribeRecord(grantKey); info.Configured {
			t.Fatal("grant stored")
		}
	}
}

func TestBusinessCodeUsesGenericFailure(t *testing.T) {
	silence(t)
	for _, code := range []int{2, 17} {
		f := newFixture(t)
		f.platform.businessCode = code
		if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
			t.Fatal(err)
		}
		state := f.wait(PhaseFailed)
		if state.Status != StatusSignedOut || state.Attempt.ErrorCode != ErrorProtocol {
			t.Fatalf("state %+v", state)
		}
		encoded, _ := json.Marshal(state)
		if strings.Contains(string(encoded), "sensitive diagnostic") {
			t.Fatal("backend text exposed")
		}
	}
}

func TestRemovesCallbackRouteOnDisposal(t *testing.T) {
	f := newFixture(t)
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	callback := f.callback()
	account := f.account
	f.dispose()
	if status := get(t, callback).StatusCode; status != 404 {
		t.Fatalf("callback after disposal: %d", status)
	}
	if _, err := account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err == nil {
		t.Fatal("sign-in after disposal")
	}
	if record, _ := f.store().ReadRecord(grantKey); record != nil {
		t.Fatal("grant stored")
	}
}

func TestDerivesPortalLinksFromPrivateOrigin(t *testing.T) {
	f := newFixture(t)
	if links := mustState(t, f.account).Links; links != (AccountLinks{UsageURL: f.origin + "/usage", TopUpURL: f.origin + "/top_up"}) {
		t.Fatalf("links %+v", links)
	}
}

func readDetails(t *testing.T, a *DeepSeekAccount) (*ProfileOutcome, *BalanceOutcome) {
	t.Helper()
	var profile *ProfileOutcome
	var balance *BalanceOutcome
	var wg sync.WaitGroup
	var profileErr, balanceErr error
	wg.Add(2)
	go func() { defer wg.Done(); profile, profileErr = a.GetProfile(clientMetadata()) }()
	go func() { defer wg.Done(); balance, balanceErr = a.GetBalance(clientMetadata()) }()
	wg.Wait()
	if profileErr != nil || balanceErr != nil {
		t.Fatal(profileErr, balanceErr)
	}
	return profile, balance
}

func TestQueriesPlatformWebEndpointsWithStoredGrant(t *testing.T) {
	f := newFixture(t)
	if profile, balance := readDetails(t, f.account); profile != nil || balance != nil {
		t.Fatal("details while signed out")
	}
	f.storeAccount()
	profile, balance := readDetails(t, f.account)
	encodedProfile, _ := json.Marshal(profile)
	encodedBalance, _ := json.Marshal(balance)
	if string(encodedProfile) != `{"status":"ready","value":{"id":"test-user","name":"Test Account","contact":"138****5678","avatarUrl":null}}` {
		t.Fatalf("profile %s", encodedProfile)
	}
	if string(encodedBalance) != `{"status":"ready","value":[{"currency":"CNY","balance":"123.45"},{"currency":"USD","balance":"6.78"}],"bonusWallets":[{"currency":"CNY","balance":"10.00"}]}` {
		t.Fatalf("balance %s", encodedBalance)
	}
	f.platform.mu.Lock()
	requests := strings.Join(f.platform.detailRequests, "\n")
	f.platform.mu.Unlock()
	for _, want := range []string{pathCurrentUser + " test-platform-grant", pathUserSummary + " test-platform-grant"} {
		if !strings.Contains(requests, want) {
			t.Fatalf("requests %s", requests)
		}
	}
}

func TestRetainsProfileWhenBalanceFails(t *testing.T) {
	silence(t)
	f := newFixture(t)
	f.storeAccount()
	f.platform.summaryFailed = true
	profile, balance := readDetails(t, f.account)
	if profile.Status != OutcomeReady || balance.Status != OutcomeFailed {
		t.Fatalf("%+v %+v", profile, balance)
	}
}

func TestPublishesSignOutAfterLocalRemoval(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	var observed atomic.Int32
	if _, err := f.host.Root.On(EventSignedOut, func([]cordis.Value) cordis.EventResult {
		observed.Add(1)
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	if observed.Load() != 1 || mustState(t, f.account).Status != StatusSignedOut {
		t.Fatal("sign-out not published")
	}
}

func TestWithdrawsReleasedCredentialsAfterListenersRan(t *testing.T) {
	for _, cause := range []string{"user sign-out", "rejected token"} {
		f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
		f.storeAccount()
		credential := f.storedCredential()
		var observed []bool
		if _, err := f.host.Root.On(EventSignedOut, func([]cordis.Value) cordis.EventResult {
			observed = append(observed, credential.Revoked.Err() != nil)
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
		if cause == "user sign-out" {
			if _, err := f.account.SignOut(clientMetadata()); err != nil {
				t.Fatal(err)
			}
		} else {
			f.storedCredential().Reject()
		}
		if len(observed) != 1 || observed[0] || credential.Revoked.Err() == nil {
			t.Fatalf("%s: observed %v, revoked %v", cause, observed, credential.Revoked.Err())
		}
		f.storeAccount()
		next := f.storedCredential()
		if next.Revoked == credential.Revoked || next.Revoked.Err() != nil {
			t.Fatal("next sign-in shares the revoked signal")
		}
	}
}

func TestKeepsReleasedCredentialsWhenServiceIsReplaced(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	credential := f.storedCredential()
	replacement := f.remount()
	if credential.Revoked.Err() != nil {
		t.Fatal("revoked by replacement")
	}
	current, err := replacement.ResolveRequestCredential(privateInference + "/v1/messages")
	if err != nil || current == nil {
		t.Fatal(err)
	}
	if _, err := replacement.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	if credential.Revoked.Err() != nil || current.Revoked.Err() == nil {
		t.Fatal("replacement withdrew another instance's credential")
	}
}

func TestDiscardsDetailsWhenSignOutRaces(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.detailsHold = true
	type result struct {
		profile *ProfileOutcome
		balance *BalanceOutcome
	}
	pending := make(chan result, 1)
	go func() {
		profile, balance := readDetails(t, f.account)
		pending <- result{profile, balance}
	}()
	<-f.platform.detailsStarted
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	if got := <-pending; got.profile != nil || got.balance != nil {
		t.Fatalf("details after sign-out: %+v", got)
	}
	f.platform.releaseAll()
	if profile, balance := readDetails(t, f.account); profile != nil || balance != nil {
		t.Fatal("details while signed out")
	}
}

func TestStartsSignedOutAfterDiscardingAnotherPlatformGrant(t *testing.T) {
	f := newFixture(t)
	f.writeGrant(map[string]any{"version": 1, "issuer": "https://platform.deepseek.com", "token": "other"})
	replacement := f.remount()
	if state := mustState(t, replacement); state.Status != StatusSignedOut {
		t.Fatalf("state %+v", state)
	}
	f.storeAccount()
	replacement = f.remount()
	if state := mustState(t, replacement); state.Status != StatusCredentialStored {
		t.Fatalf("matching grant discarded: %+v", state)
	}
}

func TestReadsDeviceIdentityWithoutMinting(t *testing.T) {
	f := newFixture(t)
	identity, err := f.account.GetDeviceIdentity()
	if err != nil || identity.DeviceID != "" || identity.UserID != nil || !strings.HasPrefix(identity.OsVersion, nodePlatform()+" ") {
		t.Fatalf("identity %+v %v", identity, err)
	}
	if info, _ := f.store().DescribeRecord(deviceKey); info.Configured {
		t.Fatal("device minted")
	}
}

func TestCancelsRemotelyWithOriginalVerifier(t *testing.T) {
	f := newFixture(t)
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	waiting := f.wait(PhaseWaitingBrowser)
	if _, err := f.account.CancelSignIn(waiting.Attempt.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.platform.cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("no remote cancellation")
	}
	f.platform.mu.Lock()
	cancellation := f.platform.cancellations[0]
	f.platform.mu.Unlock()
	if cancellation["authorize_id"] != "test" || cancellation["code_verifier"] == "" {
		t.Fatalf("cancellation %v", cancellation)
	}
	if state := mustState(t, f.account); state.Attempt.Phase != PhaseCancelled {
		t.Fatalf("state %+v", state)
	}
}

func TestClosesFailedWebAuthorizationTab(t *testing.T) {
	silence(t)
	f := newFixture(t)
	f.platform.exchange = map[string]any{"authorized_url": "https://other.example/dsh/authorized"}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	response, err := noRedirect.Get(f.callback())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("content-type"), "text/html") ||
		!strings.Contains(response.Header.Get("content-security-policy"), "frame-ancestors 'none'") {
		t.Fatalf("%d %v", response.StatusCode, response.Header)
	}
	expected, _ := os.ReadFile("testdata/web-exchange-failure.txt")
	if !strings.Contains(string(body), strings.TrimSpace(string(expected))) || !strings.Contains(string(body), "window.close()") {
		t.Fatalf("body %s", body)
	}
}

func TestNormalizesLoopbackCallbackOrigins(t *testing.T) {
	for input, want := range map[string]string{
		"http://localhost:3000": "http://localhost:3000", "http://127.0.0.1:3000/": "http://127.0.0.1:3000",
		"http://[::1]:3000": "http://[::1]:3000", "HTTP://LOCALHOST:3000": "http://localhost:3000",
	} {
		if got, err := LoginOrigin(input); err != nil || got != want {
			t.Fatalf("%s: %q %v", input, got, err)
		}
	}
	for _, input := range []string{"http://localhost", "http://localhost:0", "https://localhost:3000", "http://example.com:3000", "http://localhost:3000/path", "http://u@localhost:3000"} {
		if _, err := LoginOrigin(input); err == nil {
			t.Fatalf("%s accepted", input)
		}
	}
}

// silence replaces the stderr diagnostics for one test.
func silence(t *testing.T) *[]string {
	t.Helper()
	var mu sync.Mutex
	var logged []string
	diagnosticsMu.Lock()
	previous := diagnostics
	diagnostics = func(message string, fields map[string]any) {
		encoded, _ := json.Marshal(fields)
		mu.Lock()
		logged = append(logged, message+" "+string(encoded))
		mu.Unlock()
	}
	diagnosticsMu.Unlock()
	t.Cleanup(func() {
		diagnosticsMu.Lock()
		diagnostics = previous
		diagnosticsMu.Unlock()
	})
	return &logged
}
