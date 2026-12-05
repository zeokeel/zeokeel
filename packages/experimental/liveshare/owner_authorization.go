// Port of DSH packages/experimental/liveshare/src/host/owner-authorization.ts.
//
// The host's half of one owner-authorization: a transaction the page starts
// here, a single-use code the Relay issues on its own origin, and the PKCE
// verifier only this host holds.

package liveshare

import (
	"crypto/rand"
	"crypto/sha256"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// OwnerAuthorizationRefusal is why one owner-authorization attempt was refused.
type OwnerAuthorizationRefusal string

// The refusals.
const (
	// RefusalUnknownTransaction: no transaction has this id, or it was already
	// completed.
	RefusalUnknownTransaction OwnerAuthorizationRefusal = "unknown-transaction"
	// RefusalExpired: the transaction outlived its deadline.
	RefusalExpired OwnerAuthorizationRefusal = "expired"
	// RefusalRelayChanged: the address in force is not the one this transaction
	// authorized.
	RefusalRelayChanged OwnerAuthorizationRefusal = "relay-changed"
	// RefusalInstanceChanged: this host's instance is not the one the
	// transaction was minted for.
	RefusalInstanceChanged OwnerAuthorizationRefusal = "instance-changed"
)

// OwnerLoginSettlement is how one transaction ended, as the page that began it
// reads it: the stored identity, or a stable `owner-login-*` error code.
type OwnerLoginSettlement struct {
	OK       bool
	Identity *OwnerIdentityStatus
	Error    string
}

// VerifiedOwnerLogin is the settlement of a successful exchange.
func VerifiedOwnerLogin(identity OwnerIdentityStatus) OwnerLoginSettlement {
	return OwnerLoginSettlement{OK: true, Identity: &identity}
}

// RefusedOwnerLogin is the settlement of a refused exchange.
func RefusedOwnerLogin(code string) OwnerLoginSettlement {
	return OwnerLoginSettlement{Error: code}
}

// OwnerLoginViewStatus is the phase one page reads.
type OwnerLoginViewStatus string

// The phases.
const (
	LoginViewAwaitingCode OwnerLoginViewStatus = "awaiting-code"
	LoginViewRedeeming    OwnerLoginViewStatus = "redeeming"
	LoginViewSettled      OwnerLoginViewStatus = "settled"
)

// OwnerLoginView is what the page that began a transaction can learn now.
type OwnerLoginView struct {
	Status      OwnerLoginViewStatus
	Transaction *OwnerAuthorizationTransaction
	Settlement  *OwnerLoginSettlement
	Known       bool
}

// OwnerAuthorizationTransaction is one transaction the host began and is
// waiting to complete.
type OwnerAuthorizationTransaction struct {
	// State is the single-use identifier the Relay binds its code to; it is
	// also the transaction's key.
	State string
	// Verifier is the PKCE verifier, held only by this host.
	Verifier string
	// Challenge is the S256 challenge the Relay is given.
	Challenge   string
	Relay       string
	InstanceKey string
	// Origin is the exact page origin allowed to read the transaction.
	Origin string
	// ExpiresAt is the epoch instant after which the transaction is refused.
	ExpiresAt time.Time
}

// CompletedOwnerAuthorization is what one completed transaction hands the
// redemption step.
type CompletedOwnerAuthorization struct {
	Relay       string
	InstanceKey string
	Verifier    string
}

// OwnerAuthorizationOutcome is the outcome of completing a transaction: the
// verifier and its bindings, or a stable refusal.
type OwnerAuthorizationOutcome struct {
	OK        bool
	Completed CompletedOwnerAuthorization
	Code      OwnerAuthorizationRefusal
}

// loginRecord is one transaction at each point of its life.
type loginRecord struct {
	status      OwnerLoginViewStatus
	transaction OwnerAuthorizationTransaction
	origin      string
	retainUntil time.Time
	settlement  *OwnerLoginSettlement
}

// defaultOwnerAuthorizationTTL is one authorization's lifetime; short because
// the owner completes it in the same sitting.
const defaultOwnerAuthorizationTTL = 5 * time.Minute

// OwnerAuthorizations are the transactions this host has begun, from minting
// through the settlement their pages read.
//
// Held in memory and keyed by id: a restart invalidates pending authorizations,
// which the owner retries from the page rather than the host resurrecting one it
// can no longer vouch for. A settlement is retained for one transaction lifetime
// after its completion.
type OwnerAuthorizations struct {
	mu      sync.Mutex
	records map[string]*loginRecord
	// Now and TTL are the clock and lifetime seams; zero values use the
	// production defaults.
	Now func() time.Time
	TTL time.Duration
}

// NewOwnerAuthorizations returns an empty store.
func NewOwnerAuthorizations() *OwnerAuthorizations {
	return &OwnerAuthorizations{records: map[string]*loginRecord{}}
}

func (s *OwnerAuthorizations) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *OwnerAuthorizations) ttl() time.Duration {
	if s.TTL > 0 {
		return s.TTL
	}
	return defaultOwnerAuthorizationTTL
}

// Begin starts one authorization for a Relay address, a host instance, and the
// page that asked. The verifier stays here and only its S256 challenge is
// published.
func (s *OwnerAuthorizations) Begin(relay, instanceKey, origin string) OwnerAuthorizationTransaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	verifier := base64urlRandom(32)
	transaction := OwnerAuthorizationTransaction{
		State:       base64urlRandom(16),
		Verifier:    verifier,
		Challenge:   base64urlSum(verifier),
		Relay:       relay,
		InstanceKey: instanceKey,
		Origin:      origin,
		ExpiresAt:   s.now().Add(s.ttl()),
	}
	s.records[transaction.State] = &loginRecord{status: LoginViewAwaitingCode, transaction: transaction}
	return transaction
}

// Complete completes one authorization with the code the Relay issued, checking
// the bindings that may have moved.
func (s *OwnerAuthorizations) Complete(state, relay, instanceKey string) OwnerAuthorizationOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[state]
	if !ok || record.status != LoginViewAwaitingCode {
		return OwnerAuthorizationOutcome{Code: RefusalUnknownTransaction}
	}
	transaction := record.transaction
	if !s.now().Before(transaction.ExpiresAt) {
		delete(s.records, transaction.State)
		return OwnerAuthorizationOutcome{Code: RefusalExpired}
	}
	if relay != transaction.Relay {
		return OwnerAuthorizationOutcome{Code: RefusalRelayChanged}
	}
	if instanceKey != transaction.InstanceKey {
		return OwnerAuthorizationOutcome{Code: RefusalInstanceChanged}
	}
	record.status = LoginViewRedeeming
	record.origin = transaction.Origin
	record.retainUntil = s.now().Add(s.ttl())
	return OwnerAuthorizationOutcome{OK: true, Completed: CompletedOwnerAuthorization{
		Relay: transaction.Relay, InstanceKey: transaction.InstanceKey, Verifier: transaction.Verifier,
	}}
}

// Settle records how one transaction ended.
func (s *OwnerAuthorizations) Settle(state string, settlement OwnerLoginSettlement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[state]
	if !ok {
		return
	}
	var origin string
	switch {
	case record.status == LoginViewAwaitingCode && !settlement.OK:
		origin = record.transaction.Origin
	case record.status == LoginViewRedeeming:
		origin = record.origin
	default:
		return
	}
	stored := settlement
	s.records[state] = &loginRecord{status: LoginViewSettled, origin: origin,
		retainUntil: s.now().Add(s.ttl()), settlement: &stored}
}

// Read reads one transaction for the page that began it; only the origin the
// transaction bound may read it.
func (s *OwnerAuthorizations) Read(state, origin string) OwnerLoginView {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	record, ok := s.records[state]
	if !ok {
		return OwnerLoginView{}
	}
	switch record.status {
	case LoginViewAwaitingCode:
		if record.transaction.Origin != origin {
			return OwnerLoginView{}
		}
		transaction := record.transaction
		return OwnerLoginView{Status: LoginViewAwaitingCode, Transaction: &transaction, Known: true}
	case LoginViewRedeeming:
		if record.origin != origin {
			return OwnerLoginView{}
		}
		return OwnerLoginView{Status: LoginViewRedeeming, Known: true}
	case LoginViewSettled:
		if record.origin != origin {
			return OwnerLoginView{}
		}
		return OwnerLoginView{Status: LoginViewSettled, Settlement: record.settlement, Known: true}
	}
	return OwnerLoginView{}
}

// Cancel drops one transaction the page abandoned.
func (s *OwnerAuthorizations) Cancel(state string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[state]; !ok {
		return false
	}
	delete(s.records, state)
	return true
}

// sweepLocked drops lapsed transactions and settlements.
func (s *OwnerAuthorizations) sweepLocked() {
	now := s.now()
	for id, record := range s.records {
		until := record.retainUntil
		if record.status == LoginViewAwaitingCode {
			until = record.transaction.ExpiresAt
		}
		if !now.Before(until) {
			delete(s.records, id)
		}
	}
}

// OwnerAuthorizeURL is the URL a browser opens, on the Relay's own origin, to
// sign in and confirm this authorization. `mode=poll` asks the Relay to hold the
// code for this host to collect.
func OwnerAuthorizeURL(relay, state, challenge, instanceKey, origin string) (string, error) {
	target, err := url.Parse(relay + "/__liveshare/owner-authorize")
	if err != nil {
		return "", err
	}
	query := target.Query()
	query.Set("state", state)
	query.Set("code_challenge", challenge)
	query.Set("instance", instanceKey)
	query.Set("origin", origin)
	query.Set("mode", "poll")
	target.RawQuery = query.Encode()
	return target.String(), nil
}

// base64urlRandom is base64url(randomBytes(count)) without padding.
func base64urlRandom(count int) string {
	bytes := make([]byte, count)
	_, _ = rand.Read(bytes)
	return Base64URL(bytes)
}

// base64urlSum is base64url(sha256(value)): the PKCE S256 transformation.
func base64urlSum(value string) string {
	sum := sha256.Sum256([]byte(value))
	return Base64URL(sum[:])
}

var _ = strconv.Itoa
