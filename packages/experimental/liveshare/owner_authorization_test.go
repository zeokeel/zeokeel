// Port of DSH packages/experimental/liveshare/tests/host-relay-checks.spec.ts
// (the claim half) and the PKCE half of tests/owner-login-wire.spec.ts.

package liveshare

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClaimOwnerHostTakesAndReleasesTheStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "liveshare")
	claim, err := ClaimOwnerHost(dir, OwnerHostClaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if claim.HostID() == "" || !claim.Holds() {
		t.Fatalf("claim = %+v", claim)
	}
	content, err := os.ReadFile(OwnerHostClaimPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(content, &record); err != nil {
		t.Fatal(err)
	}
	if record["hostId"] != claim.HostID() {
		t.Fatalf("record = %v", record)
	}
	// The same process may claim the state again: every host in one process
	// shares the same owner state.
	second, err := ClaimOwnerHost(dir, OwnerHostClaimOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Holds() {
		t.Fatal("second claim does not hold")
	}
	// The first claim no longer names its host, so it reports so.
	if claim.Holds() {
		t.Fatal("replaced claim still reports held")
	}
	claim.Release()
	if _, err := os.Stat(OwnerHostClaimPath(dir)); err != nil {
		t.Fatalf("release removed the successor's claim: %v", err)
	}
	second.Release()
	if _, err := os.Stat(OwnerHostClaimPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("release left the claim file: %v", err)
	}
}

func TestClaimOwnerHostRefusesALiveHolderAndReclaimsADeadOne(t *testing.T) {
	dir := t.TempDir()
	record := `{"hostId":"other","pid":424242}`
	if err := os.WriteFile(OwnerHostClaimPath(dir), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ClaimOwnerHost(dir, OwnerHostClaimOptions{Alive: func(pid int) bool { return pid == 424242 }})
	held, ok := err.(*OwnerHostClaimHeldError)
	if !ok || held.HolderPid != 424242 || held.Error() != "the LiveShare owner state is held by dsh pid 424242" {
		t.Fatalf("error = %v", err)
	}
	// A holder that is gone is reclaimed by the next host.
	claim, err := ClaimOwnerHost(dir, OwnerHostClaimOptions{Alive: func(int) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	if !claim.Holds() {
		t.Fatal("reclaimed claim does not hold")
	}
	claim.Release()
}

func TestClaimOwnerHostReclaimsAnUnreadableRecord(t *testing.T) {
	// A record that names no holder states none to respect, so the next host
	// replaces it rather than reporting the state as held.
	dir := t.TempDir()
	if err := os.WriteFile(OwnerHostClaimPath(dir), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	claim, err := ClaimOwnerHost(dir, OwnerHostClaimOptions{Alive: func(int) bool { return true }})
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if !claim.Holds() {
		t.Fatal("reclaimed claim does not hold")
	}
	claim.Release()
}

func TestOwnerAuthorizationsRunOneTransaction(t *testing.T) {
	now := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	store := NewOwnerAuthorizations()
	store.Now = func() time.Time { return now }
	transaction := store.Begin("https://relay.example", "instance-one", "https://page.example")
	if transaction.State == "" || transaction.Verifier == "" {
		t.Fatalf("transaction = %+v", transaction)
	}
	// The challenge is base64url(sha256(verifier)): the PKCE S256 transform.
	sum := sha256.Sum256([]byte(transaction.Verifier))
	if transaction.Challenge != Base64URL(sum[:]) {
		t.Fatalf("challenge = %q", transaction.Challenge)
	}
	if !transaction.ExpiresAt.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("expiresAt = %v", transaction.ExpiresAt)
	}
	// Only the origin the transaction bound may read it.
	if view := store.Read(transaction.State, "https://other.example"); view.Known {
		t.Fatal("foreign origin read the transaction")
	}
	view := store.Read(transaction.State, "https://page.example")
	if !view.Known || view.Status != LoginViewAwaitingCode || view.Transaction == nil || view.Transaction.State != transaction.State {
		t.Fatalf("view = %+v", view)
	}
	// A moved Relay or host instance leaves the transaction awaiting its code.
	if outcome := store.Complete(transaction.State, "https://other.example", "instance-one"); outcome.OK ||
		outcome.Code != RefusalRelayChanged {
		t.Fatalf("outcome = %+v", outcome)
	}
	if outcome := store.Complete(transaction.State, "https://relay.example", "other"); outcome.OK ||
		outcome.Code != RefusalInstanceChanged {
		t.Fatalf("outcome = %+v", outcome)
	}
	outcome := store.Complete(transaction.State, "https://relay.example", "instance-one")
	if !outcome.OK || outcome.Completed.Verifier != transaction.Verifier {
		t.Fatalf("outcome = %+v", outcome)
	}
	// A second completion is unknown: the transaction was consumed.
	if outcome := store.Complete(transaction.State, "https://relay.example", "instance-one"); outcome.Code != RefusalUnknownTransaction {
		t.Fatalf("outcome = %+v", outcome)
	}
	if view := store.Read(transaction.State, "https://page.example"); view.Status != LoginViewRedeeming {
		t.Fatalf("view = %+v", view)
	}
	store.Settle(transaction.State, VerifiedOwnerLogin(OwnerIdentityStatus{State: OwnerIdentityVerified, Relay: "https://relay.example"}))
	if view := store.Read(transaction.State, "https://page.example"); view.Status != LoginViewSettled || view.Settlement == nil || !view.Settlement.OK {
		t.Fatalf("view = %+v", view)
	}
	// The settlement lapses one transaction lifetime after it was recorded.
	now = now.Add(5 * time.Minute)
	if view := store.Read(transaction.State, "https://page.example"); view.Known {
		t.Fatal("settlement outlived its retention")
	}
}

func TestOwnerAuthorizationsExpireAndCancel(t *testing.T) {
	now := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	store := NewOwnerAuthorizations()
	store.Now = func() time.Time { return now }
	transaction := store.Begin("https://relay.example", "instance", "https://page.example")
	now = now.Add(5 * time.Minute)
	if outcome := store.Complete(transaction.State, "https://relay.example", "instance"); outcome.Code != RefusalExpired {
		t.Fatalf("outcome = %+v", outcome)
	}
	other := store.Begin("https://relay.example", "instance", "https://page.example")
	if !store.Cancel(other.State) {
		t.Fatal("cancel reported nothing held")
	}
	if store.Cancel(other.State) {
		t.Fatal("second cancel reported held")
	}
	if view := store.Read(other.State, "https://page.example"); view.Known {
		t.Fatal("cancelled transaction still readable")
	}
	// A settlement recorded while the attempt still awaited its code keeps the
	// transaction's own origin.
	pending := store.Begin("https://relay.example", "instance", "https://page.example")
	store.Settle(pending.State, RefusedOwnerLogin("owner-login-failed"))
	if view := store.Read(pending.State, "https://page.example"); view.Status != LoginViewSettled ||
		view.Settlement == nil || view.Settlement.Error != "owner-login-failed" {
		t.Fatalf("view = %+v", view)
	}
}

func TestOwnerAuthorizeURL(t *testing.T) {
	url, err := OwnerAuthorizeURL("https://relay.example/base", "state-1", "challenge-1", "instance-1", "dsh-app://app")
	if err != nil {
		t.Fatal(err)
	}
	const want = "https://relay.example/base/__liveshare/owner-authorize?code_challenge=challenge-1&instance=instance-1&mode=poll&origin=dsh-app%3A%2F%2Fapp&state=state-1"
	if url != want {
		t.Fatalf("url = %q", url)
	}
}

func TestOwnerLoginFailureCode(t *testing.T) {
	cases := map[OwnerAuthorizationRefusal]string{
		RefusalRelayChanged:       "owner-login-mismatch",
		RefusalInstanceChanged:    "owner-login-mismatch",
		RefusalExpired:            "owner-login-expired",
		RefusalUnknownTransaction: "owner-login-expired",
	}
	for refusal, want := range cases {
		if got := ownerLoginFailureCode(refusal); got != want {
			t.Fatalf("ownerLoginFailureCode(%s) = %q, want %q", refusal, got, want)
		}
	}
}
