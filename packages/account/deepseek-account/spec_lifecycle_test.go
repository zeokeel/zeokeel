// Port of the credential-lifecycle cases of DSH
// packages/account/deepseek-account/tests/account.spec.ts: profile identity
// caching, credential replacement and removal, expiry through a rejected
// query, and inference-rejected tokens.

package deepseekaccount

import (
	"context"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func (f *fixture) replaceGrant(token string) {
	f.t.Helper()
	f.writeGrant(map[string]any{"version": 1, "issuer": f.origin, "token": token})
}

func TestPublishesACredentialSnapshotWithoutQueryingTheProfile(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.UserID != nil || session.Token != "test-platform-grant" {
		t.Fatalf("session %+v %v", session, err)
	}
	f.platform.mu.Lock()
	requests := append([]string{}, f.platform.detailRequests...)
	f.platform.mu.Unlock()
	if len(requests) != 0 {
		t.Fatalf("profile queried: %v", requests)
	}
}

func TestPublishesASnapshotWhileTheProfileReadIsPending(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.detailsHold = true
	type result struct {
		profile *ProfileOutcome
		err     error
	}
	pending := make(chan result, 1)
	go func() {
		profile, err := f.account.GetProfile(clientMetadata())
		pending <- result{profile, err}
	}()
	<-f.platform.detailsStarted
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.UserID != nil || session.Token != "test-platform-grant" {
		t.Fatalf("pending session %+v %v", session, err)
	}
	f.platform.releaseAll()
	outcome := <-pending
	if outcome.err != nil || outcome.profile == nil || outcome.profile.Status != OutcomeReady {
		t.Fatalf("profile %+v %v", outcome.profile, outcome.err)
	}
	session, err = f.account.GetPlatformSession()
	if err != nil || session == nil || session.UserID == nil || *session.UserID != "test-user" {
		t.Fatalf("resolved session %+v %v", session, err)
	}
}

func TestNeverPublishesAnIdentityReadFromAReplacedCredential(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.detailsHold = true
	type result struct {
		profile *ProfileOutcome
		err     error
	}
	pending := make(chan result, 1)
	go func() {
		profile, err := f.account.GetProfile(clientMetadata())
		pending <- result{profile, err}
	}()
	<-f.platform.detailsStarted
	f.replaceGrant("replacement-token")
	f.platform.releaseAll()
	outcome := <-pending
	if outcome.err != nil || outcome.profile != nil {
		t.Fatalf("profile %+v %v", outcome.profile, outcome.err)
	}
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.Token != "replacement-token" || session.UserID != nil {
		t.Fatalf("session %+v %v", session, err)
	}
}

func TestDiscardsAPendingProfileReadWhenSignOutRemovesTheCredential(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.detailsHold = true
	type result struct {
		profile *ProfileOutcome
		err     error
	}
	pending := make(chan result, 1)
	go func() {
		profile, err := f.account.GetProfile(clientMetadata())
		pending <- result{profile, err}
	}()
	<-f.platform.detailsStarted
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	if session, _ := f.account.GetPlatformSession(); session != nil {
		t.Fatal("session after sign-out")
	}
	f.platform.releaseAll()
	outcome := <-pending
	if outcome.err != nil || outcome.profile != nil {
		t.Fatalf("profile %+v %v", outcome.profile, outcome.err)
	}
}

func TestWithholdsACachedIdentityFromAGrantItWasNotReadWith(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	if _, err := f.account.GetProfile(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	f.replaceGrant("rotated-token")
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.Token != "rotated-token" || session.UserID != nil {
		t.Fatalf("session %+v %v", session, err)
	}
}

func TestReusesTheLastProfileIdentityWithoutQueryingAgain(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	if _, err := f.account.GetProfile(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	f.platform.mu.Lock()
	f.platform.profileFailed = true
	f.platform.mu.Unlock()
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.UserID == nil || *session.UserID != "test-user" {
		t.Fatalf("session %+v %v", session, err)
	}
	f.platform.mu.Lock()
	requests := len(f.platform.detailRequests)
	f.platform.mu.Unlock()
	if requests != 1 {
		t.Fatalf("profile queried %d times", requests)
	}
}

func TestCancelsAPendingSignInWhenTheStoredGrantExpires(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	if _, err := f.account.StartSignIn(clientMetadata("en"), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	f.platform.mu.Lock()
	f.platform.detailStatus = 401
	f.platform.mu.Unlock()
	if balance, err := f.account.GetBalance(clientMetadata()); err != nil || balance != nil {
		t.Fatalf("balance %+v %v", balance, err)
	}
	state := mustState(t, f.account)
	if state.Status != StatusSignedOut || state.Attempt != nil {
		t.Fatalf("state %+v", state)
	}
}

func TestExpiresAnInferenceRejectedTokenWithoutAnotherPlatformRequest(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	credential := f.storedCredential()
	var published []string
	if _, err := f.host.Root.On(EventSignedOut, func([]cordis.Value) cordis.EventResult {
		published = append(published, "signed-out")
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.Root.On(EventSessionExpired, func([]cordis.Value) cordis.EventResult {
		published = append(published, "session-expired")
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	credential.Reject()
	credential.Reject()
	state := mustState(t, f.account)
	f.platform.mu.Lock()
	requests := append([]string{}, f.platform.detailRequests...)
	f.platform.mu.Unlock()
	if state.Status != StatusSignedOut {
		t.Fatalf("status %q", state.Status)
	}
	if len(requests) != 0 {
		t.Fatalf("platform queried: %v", requests)
	}
	if len(published) != 2 || published[0] != "session-expired" || published[1] != "signed-out" {
		t.Fatalf("published %v", published)
	}
}

func TestRetainsAReplacementLoginWhenInferenceRejectsThePreviousToken(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.writeGrant(map[string]any{"version": 1, "issuer": f.origin, "token": "previous-platform-grant"})
	previous := f.storedCredential()
	f.storeAccount()
	previous.Reject()
	if state := mustState(t, f.account); state.Status != StatusCredentialStored {
		t.Fatalf("status %q", state.Status)
	}
	record, err := f.store().ReadRecord(grantKey)
	if err != nil || record == nil {
		t.Fatalf("record %+v %v", record, err)
	}
	if token, _ := parseGrant(record.Payload); token.Token != "test-platform-grant" {
		t.Fatalf("token %q", token.Token)
	}
}

func TestIgnoresAnInferenceRejectionWhileAlreadySignedOut(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	credential := f.storedCredential()
	if err := f.store().DeleteRecord(grantKey); err != nil {
		t.Fatal(err)
	}
	credential.Reject()
	state := mustState(t, f.account)
	if state.Status != StatusSignedOut {
		t.Fatalf("status %q", state.Status)
	}
}

func TestReturnsNoCredentialsWhenSignedOutOrDisposed(t *testing.T) {
	f := newFixture(t, fixtureOptions{inferenceOrigin: privateInference})
	f.storeAccount()
	if credential := f.storedCredential(); credential == nil {
		t.Fatal("missing credential")
	}
	if _, err := f.account.SignOut(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	if credential, err := f.account.ResolveRequestCredential(privateInference + "/v1/messages"); err != nil || credential != nil {
		t.Fatalf("credential after sign-out %+v %v", credential, err)
	}
	f.storeAccount()
	if credential := f.storedCredential(); credential == nil {
		t.Fatal("missing credential after remount")
	}
	f.dispose()
	if credential, err := f.account.ResolveRequestCredential(privateInference + "/v1/messages"); err != nil || credential != nil {
		t.Fatalf("credential after disposal %+v %v", credential, err)
	}
}

func TestNotifiesOnlyIdentityEnabledWatchersOnIdentityChanges(t *testing.T) {
	for _, includeIdentity := range []bool{false, true} {
		f := newFixture(t)
		f.platform.mu.Lock()
		f.platform.profileFailed = true
		f.platform.mu.Unlock()
		f.storeAccount()
		if _, err := f.account.GetProfile(clientMetadata()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		states := make(chan AccountView, 16)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = f.account.Watch(ctx, includeIdentity, func(update AccountUpdate) error {
				states <- update.State
				return nil
			})
		}()
		awaitState(t, states)
		f.platform.mu.Lock()
		f.platform.profileFailed = false
		f.platform.mu.Unlock()
		if profile, err := f.account.GetProfile(clientMetadata()); err != nil || profile == nil || profile.Status != OutcomeReady {
			t.Fatalf("profile %+v %v", profile, err)
		}
		if includeIdentity {
			awaitState(t, states)
		}
		// A later refresh with the same stable ID must not wake publishers again.
		if _, err := f.account.GetProfile(clientMetadata()); err != nil {
			t.Fatal(err)
		}
		assertNoState(t, states, 100*time.Millisecond)
		f.replaceGrant("replacement-token")
		awaitState(t, states)
		if !includeIdentity {
			if extra := drainState(states, 100*time.Millisecond); extra {
				t.Fatal("identity watcher notified too often")
			}
		}
		cancel()
		<-done
	}
}

// awaitState waits for one more state from a watching test.
func awaitState(t *testing.T, states <-chan AccountView) AccountView {
	t.Helper()
	select {
	case state := <-states:
		return state
	case <-time.After(10 * time.Second):
		t.Fatal("no further account state")
		return AccountView{}
	}
}

// assertNoState fails when a watching test receives another state.
func assertNoState(t *testing.T, states <-chan AccountView, wait time.Duration) {
	t.Helper()
	select {
	case state := <-states:
		t.Fatalf("unexpected account state %+v", state)
	case <-time.After(wait):
	}
}

// drainState reports whether a watching test received another state.
func drainState(states <-chan AccountView, wait time.Duration) bool {
	select {
	case <-states:
		return true
	case <-time.After(wait):
		return false
	}
}
