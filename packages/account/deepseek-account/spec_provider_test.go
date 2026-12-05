// Port of the account.spec.ts cases whose DSH fixture replaces methods of the
// mounted credentials service with spies: a failing credential commit, a
// failing local expiry removal, a held local sign-out / write, and a grant
// read that is rewritten or invalidated under the caller. The service here is
// the test-local provider from credentials_fixture_test.go delegating to a
// real credentials-local provider.

package deepseekaccount

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// providerFixture mounts the account service over a test-owned credentials
// service (a real credentials-local provider behind one fake) and the real
// webserver, so the OAuth callback is served exactly as in production.
type providerFixture struct {
	t        *testing.T
	root     cordis.Context
	platform *platform
	provider *fakeCredentialProvider
	account  *DeepSeekAccount
	fiber    *cordis.Fiber
	origin   string
	baseURL  string
}

func newProviderFixture(t *testing.T, options ...fixtureOptions) *providerFixture {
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
	inference := opts.inferenceOrigin
	if inference == "" {
		inference = "https://api.deepseek.com"
	}
	f := &providerFixture{t: t, platform: p, origin: p.origin}
	f.root = cordis.Root()
	t.Cleanup(func() { _ = f.root.DisposeAll() })
	if _, err := f.root.Plugin(webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.root.Plugin(authorization.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	f.provider = newFakeCredentialProvider(t)
	f.provider.mount(f.root)
	config := map[string]any{
		"platformOrigin": p.origin, "harnessOrigin": p.origin, "inferenceOrigin": inference,
		"allowLoopbackHttp": true, "logoutRetryDelayMs": 1,
	}
	if opts.requestHeaders != nil {
		config["requestHeaders"] = opts.requestHeaders
	}
	if opts.accountRequestHeaders != nil {
		config["accountRequestHeaders"] = opts.accountRequestHeaders
	}
	fiber, err := f.root.Plugin(&Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	f.fiber = fiber
	info, err := webserver.Launch(f.root)
	if err != nil {
		t.Fatal(err)
	}
	f.baseURL = strings.TrimSuffix(info.BaseURL, "/")
	f.account, _ = cordis.Get(f.root, Key)
	return f
}

// callbackOrigin is the browser-visible Host origin the callback returns to.
func (f *providerFixture) callbackOrigin() string { return f.baseURL }

// callback is the browser return URL for the attempt started last.
func (f *providerFixture) callback(state ...string) string {
	f.platform.mu.Lock()
	defer f.platform.mu.Unlock()
	s := f.platform.init["state"]
	if len(state) > 0 {
		s = state[0]
	}
	return f.platform.init["redirect_uri"] + "?code=test&state=" + s
}

// storeAccount writes the grant the fixture starts signed in with.
func (f *providerFixture) storeAccount() {
	f.t.Helper()
	f.writeGrant("test-platform-grant")
}

func (f *providerFixture) writeGrant(token string) {
	f.t.Helper()
	if _, err := f.provider.ModifyRecord(grantKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &credentials.CredentialRecord{Kind: credentials.KindGrant,
			Payload: map[string]any{"version": 1, "issuer": f.origin, "token": token}}, nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// waitForPhase follows the account watch until the attempt reaches phase.
func waitForPhase(t *testing.T, account *DeepSeekAccount, phase string) AccountView {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var found *AccountView
	err := account.Watch(ctx, false, func(update AccountUpdate) error {
		if update.State.Attempt != nil && update.State.Attempt.Phase == phase {
			state := update.State
			found = &state
			cancel()
		}
		return nil
	})
	if found == nil {
		t.Fatalf("missing phase %s (%v)", phase, err)
	}
	return *found
}

func TestFailsTheSignInWhenTheCredentialCommitFails(t *testing.T) {
	silence(t)
	f := newProviderFixture(t)
	var commits int
	f.provider.setModify(func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error) {
		if key == grantKey {
			commits++
			return nil, errors.New("store unavailable")
		}
		return next()
	})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin(), "desktop"); err != nil {
		t.Fatal(err)
	}
	waitForPhase(t, f.account, PhaseWaitingBrowser)
	if status := get(t, f.callback()).StatusCode; status != 204 {
		t.Fatalf("callback status %d", status)
	}
	state := waitForPhase(t, f.account, PhaseFailed)
	if state.Attempt.ErrorCode != ErrorStorage || state.Status != StatusSignedOut {
		t.Fatalf("state %+v", state)
	}
	if commits != 1 {
		t.Fatalf("the commit was not attempted: %d", commits)
	}
}

func TestRetainsTheGrantWhenLocalExpiryRemovalFailsAndAllowsARetry(t *testing.T) {
	silence(t)
	f := newProviderFixture(t)
	f.storeAccount()
	f.platform.mu.Lock()
	f.platform.detailStatus = 401
	f.platform.mu.Unlock()
	var attempts int
	f.provider.setDelete(func(key credentials.CredentialKey, next func() error) error {
		if key == grantKey {
			attempts++
			if attempts == 1 {
				return errors.New("storage failed")
			}
		}
		return next()
	})
	if balance, err := f.account.GetBalance(clientMetadata()); balance != nil || err == nil || err.Error() != "storage failed" {
		t.Fatalf("balance %+v %v", balance, err)
	}
	if state := mustState(t, f.account); state.Status != StatusCredentialStored {
		t.Fatalf("grant removed: %+v", state)
	}
	if balance, err := f.account.GetBalance(clientMetadata()); balance != nil || err != nil {
		t.Fatalf("retry %+v %v", balance, err)
	}
	if state := mustState(t, f.account); state.Status != StatusSignedOut {
		t.Fatalf("expiry did not complete: %+v", state)
	}
}

func TestRechecksTheStoredGrantBeforeExpiryRemoval(t *testing.T) {
	silence(t)
	for _, tc := range []struct{ field, change string }{
		{"balance", "invalidated"}, {"balance", "missing"}, {"balance", "other-kind"},
		{"balance", "token"}, {"balance", "issuer"}, {"profile", "missing"},
	} {
		f := newProviderFixture(t)
		f.storeAccount()
		f.platform.mu.Lock()
		f.platform.detailStatus = 401
		f.platform.mu.Unlock()
		var reads int
		var deleted int
		f.provider.setRead(func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error) {
			record, err := next()
			if key != grantKey || err != nil {
				return record, err
			}
			reads++
			if reads != 2 {
				return record, nil
			}
			switch tc.change {
			case "invalidated":
				f.root.Emit(credentials.EventRecordUpdated, key)
			case "missing":
				return nil, nil
			case "other-kind":
				return &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "another-kind"}, nil
			case "token":
				return &credentials.CredentialRecord{Kind: credentials.KindGrant,
					Payload: map[string]any{"version": 1, "issuer": f.origin, "token": "replacement-token"}}, nil
			case "issuer":
				return &credentials.CredentialRecord{Kind: credentials.KindGrant,
					Payload: map[string]any{"version": 1, "issuer": "https://another.example", "token": "test-platform-grant"}}, nil
			}
			return record, nil
		})
		f.provider.setDelete(func(key credentials.CredentialKey, next func() error) error {
			if key == grantKey {
				deleted++
			}
			return next()
		})
		var outcome any = "unset"
		if tc.field == "profile" {
			profile, err := f.account.GetProfile(clientMetadata())
			if profile != nil || err != nil {
				t.Fatalf("%v: profile %+v %v", tc, profile, err)
			}
		} else {
			balance, err := f.account.GetBalance(clientMetadata())
			if balance != nil || err != nil {
				t.Fatalf("%v: balance %+v %v", tc, balance, err)
			}
		}
		_ = outcome
		if reads < 2 {
			t.Fatalf("%v: the expiry removal never re-read the grant (%d reads)", tc, reads)
		}
		if deleted != 0 {
			t.Fatalf("%v: removed a grant it did not reject", tc)
		}
		if state := mustState(t, f.account); state.Status != StatusCredentialStored {
			t.Fatalf("%v: %+v", tc, state)
		}
	}
}

func TestInvalidatesAccountReadsBeforeTheGrantLookupReturns(t *testing.T) {
	f := newProviderFixture(t)
	f.storeAccount()
	var reads int
	f.provider.setRead(func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error) {
		record, err := next()
		if key == grantKey && err == nil && record != nil {
			reads++
			// The invalidation lands before the lookup returns to its caller.
			f.root.Emit(credentials.EventRecordUpdated, key)
		}
		return record, err
	})
	if session, err := f.account.GetPlatformSession(); session != nil || err != nil {
		t.Fatalf("session %+v %v", session, err)
	}
	if profile, err := f.account.GetProfile(clientMetadata()); profile != nil || err != nil {
		t.Fatalf("profile %+v %v", profile, err)
	}
	f.platform.mu.Lock()
	requests := append([]string(nil), f.platform.detailRequests...)
	f.platform.mu.Unlock()
	if len(requests) != 0 {
		t.Fatalf("details %v", requests)
	}
	if reads == 0 {
		t.Fatal("the grant lookup was not intercepted")
	}
}

func TestWithholdsTheCachedIdentityFromAGrantItWasNotReadWith(t *testing.T) {
	f := newProviderFixture(t)
	f.storeAccount()
	if _, err := f.account.GetProfile(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	f.provider.setRead(func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error) {
		if key == grantKey {
			return &credentials.CredentialRecord{Kind: credentials.KindGrant,
				Payload: map[string]any{"version": 1, "issuer": f.origin, "token": "rotated-token"}}, nil
		}
		return next()
	})
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.Token != "rotated-token" || session.UserID != nil {
		t.Fatalf("session %+v %v", session, err)
	}
}

func TestWaitsForLocalSignOutBeforeBeginningANewAuthorization(t *testing.T) {
	f := newProviderFixture(t)
	f.storeAccount()
	admitted := make(chan struct{})
	release := make(chan struct{})
	var once bool
	f.provider.setDelete(func(key credentials.CredentialKey, next func() error) error {
		if key == grantKey && !once {
			once = true
			close(admitted)
			<-release
		}
		return next()
	})
	type outcome struct {
		view AccountView
		err  error
	}
	signedOut := make(chan outcome, 1)
	go func() {
		view, err := f.account.SignOut(clientMetadata())
		signedOut <- outcome{view, err}
	}()
	<-admitted
	login := make(chan outcome, 1)
	go func() {
		view, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin(), "web")
		login <- outcome{view, err}
	}()
	close(release)
	if out := <-signedOut; out.err != nil || out.view.Status != StatusSignedOut {
		t.Fatalf("sign-out %+v %v", out.view, out.err)
	}
	if out := <-login; out.err != nil || out.view.Attempt == nil || !isActivePhase(out.view.Attempt.Phase) {
		t.Fatalf("sign-in %+v %v", out.view, out.err)
	}
	waitForPhase(t, f.account, PhaseWaitingBrowser)
}

func TestDoesNotBeginARemoteLogoutAfterDisposalDuringLocalRemoval(t *testing.T) {
	f := newProviderFixture(t)
	f.storeAccount()
	admitted := make(chan struct{})
	release := make(chan struct{})
	var once bool
	f.provider.setDelete(func(key credentials.CredentialKey, next func() error) error {
		if key == grantKey && !once {
			once = true
			close(admitted)
			<-release
		}
		return next()
	})
	signedOut := make(chan AccountView, 1)
	var signOutErr error
	go func() {
		view, err := f.account.SignOut(clientMetadata())
		signOutErr = err
		signedOut <- view
	}()
	<-admitted
	disposed := make(chan error, 1)
	go func() { disposed <- f.fiber.Dispose() }()
	// The subject is a remote logout that would begin *after* disposal, so pin
	// the order: wait until disposal has marked the account closed (close() sets
	// the flag before it waits for the removal in flight) instead of racing the
	// release against it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.account.mu.Lock()
		closed := f.account.closed
		f.account.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disposal did not close the account")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if view := <-signedOut; signOutErr != nil || view.Status != StatusSignedOut {
		t.Fatalf("sign-out %+v %v", view, signOutErr)
	}
	if err := <-disposed; err != nil {
		t.Fatal(err)
	}
	f.platform.mu.Lock()
	logouts := f.platform.logoutCount
	f.platform.mu.Unlock()
	if logouts != 0 {
		t.Fatalf("remote logout after disposal: %d", logouts)
	}
}

func TestHoldsCancellationAndDisposalUntilAnAdmittedWriteCompletes(t *testing.T) {
	f := newProviderFixture(t)
	admitted := make(chan struct{})
	release := make(chan struct{})
	var once bool
	f.provider.setModify(func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error) {
		if key == grantKey && !once {
			once = true
			close(admitted)
			<-release
		}
		return next()
	})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin(), "web"); err != nil {
		t.Fatal(err)
	}
	state := waitForPhase(t, f.account, PhaseWaitingBrowser)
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
	<-admitted
	cancelled := make(chan AccountView, 1)
	go func() {
		view, _ := f.account.CancelSignIn(state.Attempt.ID)
		cancelled <- view
	}()
	disposed := make(chan error, 1)
	go func() { disposed <- f.fiber.Dispose() }()
	close(release)
	if status := <-callback; status != 302 {
		t.Fatalf("callback status %d", status)
	}
	if view := <-cancelled; view.Status != StatusCredentialStored {
		t.Fatalf("cancel %+v", view)
	}
	if err := <-disposed; err != nil {
		t.Fatal(err)
	}
}

func TestClearsACompletedLoginFromSnapshotsWhileDeletionSettles(t *testing.T) {
	f := newProviderFixture(t)
	if _, err := f.account.StartSignIn(clientMetadata("en"), f.callbackOrigin(), "desktop"); err != nil {
		t.Fatal(err)
	}
	waitForPhase(t, f.account, PhaseWaitingBrowser)
	if status := get(t, f.callback()).StatusCode; status != 302 {
		t.Fatalf("callback status %d", status)
	}
	waitForPhase(t, f.account, PhaseSucceeded)
	removed := make(chan struct{})
	release := make(chan struct{})
	var once bool
	f.provider.setDelete(func(key credentials.CredentialKey, next func() error) error {
		if key == grantKey {
			err := next()
			if err == nil && !once {
				once = true
				close(removed)
				<-release
			}
			return err
		}
		return next()
	})
	signingOut := make(chan AccountView, 1)
	var signOutErr error
	go func() {
		view, err := f.account.SignOut(clientMetadata())
		signOutErr = err
		signingOut <- view
	}()
	<-removed
	state := mustState(t, f.account)
	if state.Status != StatusSignedOut || state.Attempt != nil {
		t.Fatalf("state %+v", state)
	}
	close(release)
	if view := <-signingOut; signOutErr != nil || view.Status != StatusSignedOut {
		t.Fatalf("sign-out %+v %v", view, signOutErr)
	}
}

// blockingGrantRead installs a read hook that holds the first grant read until
// release is closed, so a credential write or a subscription abort can land
// while a snapshot is being read.
func (f *providerFixture) blockingGrantRead(t *testing.T) (entered chan struct{}, release chan struct{}) {
	t.Helper()
	entered = make(chan struct{})
	release = make(chan struct{})
	var blocked atomic.Bool
	f.provider.setRead(func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error) {
		record, err := next()
		// Only the first completed read holds; a later read (a sign-out, say)
		// proceeds so the test can interleave with it.
		if key == grantKey && blocked.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
		return record, err
	})
	return entered, release
}

func TestKeepsAQueuedCredentialChangeAheadOfALaterProfileSnapshot(t *testing.T) {
	f := newProviderFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan AccountUpdate, 8)
	go func() {
		_ = f.account.Watch(ctx, true, func(update AccountUpdate) error { updates <- update; return nil })
	}()
	if first := <-updates; first.Type != UpdateSnapshot {
		t.Fatalf("first %+v", first)
	}
	f.writeGrant("first-token")
	if _, err := f.account.GetProfile(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	next := <-updates
	if next.Type != UpdateCredentialsChanged || next.State.Status != StatusCredentialStored {
		t.Fatalf("next %+v", next)
	}
}

func TestDiscardsAnOpeningSnapshotInvalidatedDuringTheRead(t *testing.T) {
	for _, change := range []string{"replacement", "abort"} {
		f := newProviderFixture(t)
		entered, release := f.blockingGrantRead(t)
		ctx, cancel := context.WithCancel(context.Background())
		updates := make(chan AccountUpdate, 4)
		done := make(chan error, 1)
		go func() {
			done <- f.account.Watch(ctx, false, func(update AccountUpdate) error { updates <- update; return nil })
		}()
		<-entered
		if change == "replacement" {
			f.writeGrant("replacement-token")
		} else {
			cancel()
		}
		close(release)
		if change == "replacement" {
			select {
			case update := <-updates:
				if update.Type != UpdateCredentialsChanged || update.State.Status != StatusCredentialStored {
					t.Fatalf("%s: %+v", change, update)
				}
			case err := <-done:
				t.Fatalf("%s: watch ended (%v)", change, err)
			}
			cancel()
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", change, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: watch did not end", change)
		}
		cancel()
		if change == "abort" {
			if len(updates) != 0 {
				t.Fatalf("aborted watch yielded %v", <-updates)
			}
		}
	}
}
