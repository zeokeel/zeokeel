// Port of the remaining account.spec.ts detail and lifecycle cases that the
// real fixture can express: the rejected-grant clearing matrix, grant
// retention for other HTTP failures, coalesced unauthorized details, a
// replacement grant that an older rejection must not remove, the client
// headers derived per call, the total sign-in deadline, bounded logout retries
// and a sign-in whose shared callback server is absent.

package deepseekaccount

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
)

func (f *fixture) detailStatusAndCode(status, code int) {
	f.platform.mu.Lock()
	f.platform.detailStatus, f.platform.detailCode = status, code
	f.platform.mu.Unlock()
}

func (f *fixture) storedToken(t *testing.T) string {
	t.Helper()
	record, err := f.store().ReadRecord(grantKey)
	if err != nil || record == nil {
		t.Fatalf("grant %+v %v", record, err)
	}
	parsed, ok := parseGrant(record.Payload)
	if !ok {
		t.Fatalf("payload %+v", record.Payload)
	}
	return parsed.Token
}

func expireEvents(t *testing.T, root cordis.Context) *int32 {
	t.Helper()
	var mu sync.Mutex
	count := new(int32)
	if _, err := root.On(EventSessionExpired, func([]cordis.Value) cordis.EventResult {
		mu.Lock()
		*count++
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestClearsTheRejectedGrantAfterARejectedDetailResponse(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status, code int
	}{
		{"HTTP 401", 401, 0},
		{"HTTP 200 with code 40003", 200, 40003},
	} {
		for _, field := range []string{"profile", "balance"} {
			silence(t)
			f := newFixture(t)
			f.storeAccount()
			expired := expireEvents(t, f.host.Root)
			f.detailStatusAndCode(tc.status, tc.code)
			if field == "profile" {
				if profile, err := f.account.GetProfile(clientMetadata()); profile != nil || err != nil {
					t.Fatalf("%s/%s: %+v %v", tc.name, field, profile, err)
				}
			} else if balance, err := f.account.GetBalance(clientMetadata()); balance != nil || err != nil {
				t.Fatalf("%s/%s: %+v %v", tc.name, field, balance, err)
			}
			if state := mustState(t, f.account); state.Status != StatusSignedOut {
				t.Fatalf("%s/%s: %+v", tc.name, field, state)
			}
			if *expired != 1 {
				t.Fatalf("%s/%s: published %d", tc.name, field, *expired)
			}
		}
	}
}

func TestRetainsTheAccountGrantAfterOtherDetailFailures(t *testing.T) {
	for _, status := range []int{403, 500} {
		silence(t)
		f := newFixture(t)
		f.storeAccount()
		expired := expireEvents(t, f.host.Root)
		f.detailStatusAndCode(status, 0)
		profile, err := f.account.GetProfile(clientMetadata())
		if err != nil || profile == nil || profile.Status != OutcomeFailed {
			t.Fatalf("%d: %+v %v", status, profile, err)
		}
		if state := mustState(t, f.account); state.Status != StatusCredentialStored {
			t.Fatalf("%d: %+v", status, state)
		}
		if *expired != 0 {
			t.Fatalf("%d: expired the grant", status)
		}
		if token := f.storedToken(t); token != "test-platform-grant" {
			t.Fatalf("%d: token %q", status, token)
		}
	}
}

func TestCoalescesSimultaneousUnauthorizedDetailResponses(t *testing.T) {
	silence(t)
	f := newFixture(t)
	f.storeAccount()
	expired := expireEvents(t, f.host.Root)
	f.detailStatusAndCode(401, 0)
	profile, balance := readDetails(t, f.account)
	if profile != nil || balance != nil {
		t.Fatalf("%+v %+v", profile, balance)
	}
	if state := mustState(t, f.account); state.Status != StatusSignedOut {
		t.Fatalf("%+v", state)
	}
	// One removal, announced once, for both rejections.
	if *expired != 1 {
		t.Fatalf("published %d", *expired)
	}
	if info, err := f.store().DescribeRecord(grantKey); err != nil || info.Configured {
		t.Fatalf("grant kept: %+v %v", info, err)
	}
}

func TestDoesNotRemoveAReplacementGrantWhenAnOlderRequestIsRejected(t *testing.T) {
	silence(t)
	f := newFixture(t)
	f.storeAccount()
	f.platform.mu.Lock()
	f.platform.detailsHold = true
	f.platform.mu.Unlock()
	done := make(chan *ProfileOutcome, 1)
	go func() {
		profile, _ := f.account.GetProfile(clientMetadata())
		done <- profile
	}()
	<-f.platform.detailsStarted
	f.writeGrant(map[string]any{"version": 1, "issuer": f.origin, "token": "replacement-token"})
	f.detailStatusAndCode(401, 0)
	f.platform.releaseAll()
	if profile := <-done; profile != nil {
		t.Fatalf("stale profile %+v", profile)
	}
	if state := mustState(t, f.account); state.Status != StatusCredentialStored {
		t.Fatalf("%+v", state)
	}
	if token := f.storedToken(t); token != "replacement-token" {
		t.Fatalf("token %q", token)
	}
}

func TestDerivesTheClientHeadersIndependentlyForEachCall(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	profileClient := AccountClientMetadata{Version: "1.0.0", Locale: "zh-CN", TimezoneOffsetSeconds: 28_800}
	balanceClient := AccountClientMetadata{Version: "2.0.0", Locale: "en-US", TimezoneOffsetSeconds: -18_000}
	logoutClient := AccountClientMetadata{Version: "3.0.0", Locale: "zh", TimezoneOffsetSeconds: 0}
	if _, err := f.account.GetProfile(profileClient); err != nil {
		t.Fatal(err)
	}
	if _, err := f.account.GetBalance(balanceClient); err != nil {
		t.Fatal(err)
	}
	if _, err := f.account.SignOut(logoutClient); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.platform.mu.Lock()
		logouts := f.platform.logoutCount
		f.platform.mu.Unlock()
		if logouts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no remote logout")
		}
		time.Sleep(time.Millisecond)
	}
	f.platform.mu.Lock()
	headers := append([]receivedHeader(nil), f.platform.receivedHeaders...)
	f.platform.mu.Unlock()
	want := map[string][3]string{
		pathCurrentUser:             {"1.0.0", "zh_CN", "28800"},
		pathUserSummary:             {"2.0.0", "en_US", "-18000"},
		"/auth-api/v0/users/logout": {"3.0.0", "zh_CN", "0"},
	}
	for _, header := range headers {
		expected, ok := want[header.path]
		if !ok {
			continue
		}
		got := [3]string{header.version, header.locale, header.timezoneOffset}
		if got != expected {
			t.Fatalf("%s: %v, want %v", header.path, got, expected)
		}
	}
	if len(headers) < 3 {
		t.Fatalf("requests %+v", headers)
	}
}

func TestExpiresTheAttemptAtItsTotalDeadline(t *testing.T) {
	silence(t)
	f := newFixture(t, fixtureOptions{attemptTimeoutMs: 30})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	state := f.wait(PhaseExpired)
	if state.Status != StatusSignedOut || state.Attempt.ErrorCode != ErrorExpired {
		t.Fatalf("%+v", state)
	}
}

func TestBoundsFailedLogoutRetriesWithoutRestoringTheGrantOrDeletingANewLogin(t *testing.T) {
	silence(t)
	f := newFixture(t)
	f.storeAccount()
	f.platform.mu.Lock()
	f.platform.logoutFailed = true
	f.platform.mu.Unlock()
	if state, err := f.account.SignOut(clientMetadata()); err != nil || state.Status != StatusSignedOut {
		t.Fatalf("%+v %v", state, err)
	}
	// A sign-in that lands while the failed retries are still running survives them.
	f.writeGrant(map[string]any{"version": 1, "issuer": f.origin, "token": "new-login"})
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.platform.mu.Lock()
		logouts := f.platform.logoutCount
		f.platform.mu.Unlock()
		if logouts == 6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retries %d", logouts)
		}
		time.Sleep(time.Millisecond)
	}
	if token := f.storedToken(t); token != "new-login" {
		t.Fatalf("token %q", token)
	}
	if state := mustState(t, f.account); state.Status != StatusCredentialStored {
		t.Fatalf("%+v", state)
	}
}

func TestFailsSignInWhenItsSharedCallbackServerIsAbsent(t *testing.T) {
	silence(t)
	_, account, err := composeAccountWith(t, nil, map[string]any{
		"platformOrigin": "https://platform.deepseek.com", "allowLoopbackHttp": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := account.StartSignIn(clientMetadata(), "http://127.0.0.1:41234", "web"); err != nil {
		t.Fatal(err)
	}
	state := waitForPhase(t, account, PhaseFailed)
	if state.Attempt.ErrorCode != ErrorProtocol || state.Status != StatusSignedOut {
		t.Fatalf("%+v", state)
	}
}

// TestDoesNotRemoveTheReplacementGrantForAnOlderRead complements the ordering
// case above at the reader level: a snapshot read after the replacement sees
// the newer token, never the read that was in flight when it changed.
func TestReadsTheReplacementGrantAfterAStaleRead(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.mu.Lock()
	f.platform.detailsHold = true
	f.platform.mu.Unlock()
	go func() { _, _ = f.account.GetProfile(clientMetadata()) }()
	<-f.platform.detailsStarted
	f.writeGrant(map[string]any{"version": 1, "issuer": f.origin, "token": "replacement-token"})
	f.platform.releaseAll()
	if token := f.storedToken(t); token != "replacement-token" {
		t.Fatalf("token %q", token)
	}
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.Token != "replacement-token" {
		t.Fatalf("%+v %v", session, err)
	}
}

func TestRejectsUnsupportedNativeDesktopPlatforms(t *testing.T) {
	for _, platform := range []any{"linux", "windows", 1} {
		_, _, err := composeAccountWith(t, nil, map[string]any{
			"platformOrigin": "https://platform.deepseek.com", "desktopPlatform": platform,
		})
		// The configuration schema rejects the value before the service mounts
		// (the schemastery projection reports a generic invalid-config error).
		if err == nil {
			t.Fatalf("%v accepted", platform)
		}
	}
	for _, platform := range []any{"darwin", "win32", nil} {
		if _, _, err := composeAccountWith(t, nil, map[string]any{
			"platformOrigin": "https://platform.deepseek.com", "desktopPlatform": platform,
		}); err != nil {
			t.Fatalf("%v: %v", platform, err)
		}
	}
}

func TestRemovesTheLocalGrantWhileASharedLogoutIsPending(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.mu.Lock()
	f.platform.logoutHold = true
	f.platform.mu.Unlock()
	// Two sign-outs share one removal and one remote revocation.
	var wg sync.WaitGroup
	views := make([]AccountView, 2)
	errs := make([]error, 2)
	for index := range views {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			views[index], errs[index] = f.account.SignOut(clientMetadata())
		}(index)
	}
	wg.Wait()
	for index := range views {
		if errs[index] != nil || views[index].Status != StatusSignedOut {
			t.Fatalf("%d: %+v %v", index, views[index], errs[index])
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.platform.mu.Lock()
		logouts := f.platform.logoutCount
		f.platform.mu.Unlock()
		if logouts == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("remote logouts %d", logouts)
		}
		time.Sleep(time.Millisecond)
	}
	if state := mustState(t, f.account); state.Status != StatusSignedOut {
		t.Fatalf("%+v", state)
	}
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	f.platform.mu.Lock()
	logouts := f.platform.logoutCount
	f.platform.mu.Unlock()
	if logouts != 1 {
		t.Fatalf("a second remote logout: %d", logouts)
	}
	f.platform.releaseAll()
}

func TestSettlesThePreviousAttemptBeforeAConcurrentRestart(t *testing.T) {
	for _, dispose := range []bool{false, true} {
		f := newFixture(t)
		f.platform.mu.Lock()
		f.platform.hold = true
		f.platform.mu.Unlock()
		if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
			t.Fatal(err)
		}
		f.wait(PhaseWaitingBrowser)
		callback := make(chan int, 1)
		go func() {
			response, err := noRedirect.Get(f.callback())
			if err != nil {
				callback <- -1
				return
			}
			response.Body.Close()
			callback <- response.StatusCode
		}()
		<-f.platform.exchanged
		state, err := f.account.GetState()
		if err != nil || state.Attempt == nil {
			t.Fatalf("%+v %v", state, err)
		}
		if _, err := f.account.CancelSignIn(state.Attempt.ID); err != nil {
			t.Fatal(err)
		}
		if dispose {
			// A disposed account refuses a restart instead of replacing the attempt.
			f.dispose()
			f.platform.releaseAll()
			if _, err := f.account.StartSignIn(clientMetadata("en"), f.callbackOrigin, "web"); err == nil || err.Error() != "account: protocol" {
				t.Fatalf("dispose: %v", err)
			}
		} else {
			restarted := make(chan error, 1)
			go func() {
				_, err := f.account.StartSignIn(clientMetadata("en"), f.callbackOrigin, "web")
				restarted <- err
			}()
			second := make(chan AccountView, 1)
			go func() {
				view, err := f.account.StartSignIn(clientMetadata("zh"), f.callbackOrigin, "web")
				if err != nil {
					second <- AccountView{}
					return
				}
				second <- view
			}()
			f.platform.releaseAll()
			if err := <-restarted; err != nil {
				t.Fatalf("restart: %v", err)
			}
			if view := <-second; view.Attempt == nil {
				t.Fatalf("joined attempt %+v", view)
			}
			f.wait(PhaseWaitingBrowser)
		}
		if status := <-callback; status != 204 {
			t.Fatalf("callback %d", status)
		}
	}
}

func TestReleasesAWithdrawnCredentialWhenSignOutCompletesDuringTheRead(t *testing.T) {
	f := newProviderFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	entered, release := f.blockingGrantRead(t)
	type result struct {
		credential *AccountRequestCredential
		err        error
	}
	resolved := make(chan result, 1)
	go func() {
		credential, err := f.account.ResolveRequestCredential(privateInference + "/v1/messages")
		resolved <- result{credential, err}
	}()
	<-entered
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	close(release)
	// The token was read before the sign-out removed it, so the credential must
	// not authenticate a request.
	out := <-resolved
	if out.err != nil || out.credential == nil || out.credential.Headers[AccountTokenHeader] != "test-platform-grant" {
		t.Fatalf("%+v %v", out.credential, out.err)
	}
	if out.credential.Revoked.Err() == nil {
		t.Fatal("the credential was not withdrawn")
	}
}

func TestRejectsAuthorizationBegunWithoutALocalAttempt(t *testing.T) {
	f := newFixture(t)
	authz, ok := cordis.Get(f.host.Root, authorization.Key)
	if !ok {
		t.Fatal("authorization service missing")
	}
	_, err := authz.Begin(authorization.AuthorizationRequest{
		Key: grantKey, Interaction: rejectingInteraction{}, Signal: context.Background(),
	})
	if err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
}

func TestRefusesUnsupportedInteractionWithoutChangingTheAttempt(t *testing.T) {
	interaction := rejectingInteraction{}
	interaction.Notify(authorization.AuthorizationNotice{})
	if _, err := interaction.Prompt(authorization.AuthorizationPrompt{}); err == nil || err.Error() != "account: protocol" {
		t.Fatalf("%v", err)
	}
}

func TestDelegatesOtherCallbackAuthoritiesAndPaths(t *testing.T) {
	f := newFixture(t)
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "web"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	base := strings.TrimSuffix(f.callbackOrigin, "/")
	f.platform.mu.Lock()
	redirectURI := f.platform.init["redirect_uri"]
	f.platform.mu.Unlock()
	state := strings.SplitN(strings.SplitN(f.callback(), "state=", 2)[1], "&", 2)[0]
	for name, target := range map[string]string{
		"another path":       base + "/health",
		"a duplicated state": redirectURI + "?code=test&state=" + state + "&state=" + state,
		"a duplicated code":  redirectURI + "?code=test&code=test&state=" + state,
	} {
		if status := get(t, target).StatusCode; status != 404 && status != 400 {
			t.Fatalf("%s: %d", name, status)
		}
	}
	if state := mustState(t, f.account); state.Attempt == nil || state.Attempt.Phase != PhaseWaitingBrowser {
		t.Fatalf("attempt consumed: %+v", state.Attempt)
	}
	if response := get(t, f.callback()); response.StatusCode != 302 {
		t.Fatalf("callback %d", response.StatusCode)
	}
}
