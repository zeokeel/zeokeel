// Port of the badge/usage (profile and wallet detail) cases of DSH
// packages/account/deepseek-account/tests/account.spec.ts and
// tests/details.spec.ts: the wallet number grammar, malformed wallets, the
// balance deadline, the independent profile read, the exchange user, the
// masked contact, and the embedded frontend selector.

package deepseekaccount

import (
	"testing"
	"time"
)

func TestAcceptsExponentAndFullPrecisionBalances(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	// The reported production value: a zero recharge wallet in exponent form
	// beside a bonus wallet carrying more fractional digits than the old
	// provider regex allowed.
	f.platform.mu.Lock()
	f.platform.normalWallets = []any{map[string]any{"currency": "CNY", "balance": "0E-16"}}
	f.platform.bonusWallets = []any{map[string]any{"currency": "CNY", "balance": "5.0000000000000000"}}
	f.platform.mu.Unlock()
	_, balance := readDetails(t, f.account)
	if balance.Status != OutcomeReady || len(balance.Value) != 1 || balance.Value[0].Balance != "0E-16" {
		t.Fatalf("balance %+v", balance)
	}
	if len(balance.BonusWallets) != 1 || balance.BonusWallets[0].Balance != "5.0000000000000000" {
		t.Fatalf("bonus %+v", balance.BonusWallets)
	}
}

func TestKeepsEveryBalanceStringBigJSReads(t *testing.T) {
	for _, balanceString := range []string{"1e+3", "1E-3", ".5", "1.", "-0.00"} {
		f := newFixture(t)
		f.storeAccount()
		f.platform.mu.Lock()
		f.platform.normalWallets = []any{map[string]any{"currency": "CNY", "balance": balanceString}}
		f.platform.mu.Unlock()
		_, balance := readDetails(t, f.account)
		if balance.Status != OutcomeReady || len(balance.Value) != 1 || balance.Value[0].Balance != balanceString {
			t.Fatalf("%q: %+v", balanceString, balance)
		}
	}
}

func TestStillRejectsMalformedBalances(t *testing.T) {
	for _, balanceString := range []string{"NaN", "Infinity", "-Infinity", "1e", "e5", "1.2.3", "", " 1", "+1", "0x10", "1,5"} {
		f := newFixture(t)
		f.storeAccount()
		f.platform.mu.Lock()
		f.platform.normalWallets = []any{map[string]any{"currency": "CNY", "balance": balanceString}}
		f.platform.mu.Unlock()
		profile, balance := readDetails(t, f.account)
		if profile.Status != OutcomeReady || balance.Status != OutcomeFailed {
			t.Fatalf("%q: profile %+v balance %+v", balanceString, profile.Status, balance.Status)
		}
	}
}

func TestRejectsMalformedWalletDataIndependentlyOfTheProfile(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.mu.Lock()
	f.platform.normalWallets = []any{map[string]any{"currency": "CNY", "balance": "not-a-decimal"}}
	f.platform.mu.Unlock()
	profile, balance := readDetails(t, f.account)
	if profile.Status != OutcomeReady {
		t.Fatalf("profile %+v", profile)
	}
	if balance.Status != OutcomeFailed {
		t.Fatalf("balance %+v", balance)
	}
}

func TestFailsABalanceQueryAfterItsDeadlineWhileProfileQueriesRemainAvailable(t *testing.T) {
	f := newFixture(t, fixtureOptions{balanceTimeoutMs: 40})
	f.storeAccount()
	f.platform.balanceHold = true
	type result struct {
		balance *BalanceOutcome
		err     error
	}
	pending := make(chan result, 1)
	go func() {
		balance, err := f.account.GetBalance(clientMetadata())
		pending <- result{balance, err}
	}()
	<-f.platform.detailsStarted
	select {
	case outcome := <-pending:
		if outcome.err != nil || outcome.balance == nil || outcome.balance.Status != OutcomeFailed {
			t.Fatalf("balance %+v %v", outcome.balance, outcome.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the balance deadline did not fire")
	}
	profile, err := f.account.GetProfile(clientMetadata())
	if err != nil || profile == nil || profile.Status != OutcomeReady {
		t.Fatalf("profile %+v %v", profile, err)
	}
	f.platform.releaseAll()
}

func TestReturnsTheProfileWhileTheBalanceRequestIsPending(t *testing.T) {
	f := newFixture(t)
	f.storeAccount()
	f.platform.balanceHold = true
	settled := make(chan struct{})
	balance := make(chan *BalanceOutcome, 1)
	go func() {
		outcome, err := f.account.GetBalance(clientMetadata())
		if err != nil {
			t.Error(err)
		}
		balance <- outcome
		close(settled)
	}()
	<-f.platform.detailsStarted
	profile, err := f.account.GetProfile(clientMetadata())
	if err != nil || profile == nil || profile.Status != OutcomeReady || profile.Value == nil || profile.Value.Name == nil || *profile.Value.Name != "Test Account" {
		t.Fatalf("profile %+v %v", profile, err)
	}
	select {
	case <-settled:
		t.Fatal("the balance request settled before its release")
	default:
	}
	f.platform.releaseAll()
	if outcome := <-balance; outcome == nil || outcome.Status != OutcomeReady {
		t.Fatalf("balance %+v", outcome)
	}
}

func TestUsesTheExchangeUserForTheFirstProfileReadAndFetchesCurrentOnRefresh(t *testing.T) {
	f := newFixture(t)
	f.platform.exchange = map[string]any{"user": map[string]any{
		"id": "exchange-user", "email": "e***@example.invalid", "token": "discard-me",
		"id_profile": map[string]any{"name": "Exchange User"},
	}}
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	get(t, f.callback())
	f.wait(PhaseSucceeded)
	profile, err := f.account.GetProfile(clientMetadata())
	if err != nil || profile == nil || profile.Status != OutcomeReady || profile.Value == nil {
		t.Fatalf("profile %+v %v", profile, err)
	}
	if profile.Value.Name == nil || *profile.Value.Name != "Exchange User" || profile.Value.ID == nil || *profile.Value.ID != "exchange-user" {
		t.Fatalf("profile %+v", profile.Value)
	}
	f.platform.mu.Lock()
	requests := append([]string{}, f.platform.detailRequests...)
	f.platform.mu.Unlock()
	if len(requests) != 0 {
		t.Fatalf("profile queried before the refresh: %v", requests)
	}
	refreshed, err := f.account.GetProfile(clientMetadata())
	if err != nil || refreshed == nil || refreshed.Value == nil || refreshed.Value.Name == nil || *refreshed.Value.Name != "Test Account" {
		t.Fatalf("refreshed %+v %v", refreshed, err)
	}
	f.platform.mu.Lock()
	requests = append([]string{}, f.platform.detailRequests...)
	f.platform.mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("refresh requests %v", requests)
	}
}

func TestFetchesCurrentWhenTheExchangeUserIsUnavailable(t *testing.T) {
	for name, exchange := range map[string]map[string]any{
		"absent":     {"user": nil},
		"not-object": {"user": map[string]any{"email": 123}},
	} {
		f := newFixture(t)
		f.platform.exchange = exchange
		if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
			t.Fatal(err)
		}
		f.wait(PhaseWaitingBrowser)
		get(t, f.callback())
		f.wait(PhaseSucceeded)
		profile, err := f.account.GetProfile(clientMetadata())
		if err != nil || profile == nil || profile.Value == nil || profile.Value.Name == nil || *profile.Value.Name != "Test Account" {
			t.Fatalf("%s: %+v %v", name, profile, err)
		}
		f.platform.mu.Lock()
		requests := len(f.platform.detailRequests)
		f.platform.mu.Unlock()
		if requests != 1 {
			t.Fatalf("%s: requests %d", name, requests)
		}
	}
}

func TestPreservesPlatformContactMasking(t *testing.T) {
	for _, c := range []struct {
		input    map[string]any
		expected string
	}{
		{map[string]any{"email": "", "mobile": "138***78"}, "138***78"},
		{map[string]any{"email": "", "mobile_number": "+86 138••••5678"}, "+86 138••••5678"},
		{map[string]any{"email": "te***@example.invalid"}, "te***@example.invalid"},
	} {
		f := newFixture(t, fixtureOptions{contact: c.input})
		f.storeAccount()
		profile, _ := readDetails(t, f.account)
		if profile.Value == nil || profile.Value.Contact == nil || *profile.Value.Contact != c.expected {
			t.Fatalf("%v: %+v", c.input, profile.Value)
		}
		if profile.Value.ID == nil || *profile.Value.ID != "test-user" {
			t.Fatalf("%v: id %+v", c.input, profile.Value)
		}
	}
}

func TestCarriesTheConfiguredEmbeddedFrontendSelector(t *testing.T) {
	f := newFixture(t, fixtureOptions{embeddedPageDist: "feat/test"})
	if _, err := f.account.StartSignIn(clientMetadata(), f.callbackOrigin, "desktop"); err != nil {
		t.Fatal(err)
	}
	f.wait(PhaseWaitingBrowser)
	get(t, f.callback())
	if _, err := f.account.GetProfile(clientMetadata()); err != nil {
		t.Fatal(err)
	}
	session, err := f.account.GetPlatformSession()
	if err != nil || session == nil || session.EmbeddedPageDist != "feat/test" || session.Token != "dsh_mock_test" {
		t.Fatalf("session %+v %v", session, err)
	}
	if session.UserID == nil || *session.UserID != "test-user" {
		t.Fatalf("user id %+v", session.UserID)
	}
}
