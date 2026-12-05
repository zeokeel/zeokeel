// Port of DSH packages/client/remote-connection/src/pairing-requests.ts.
//
// Bounded, process-local requests and repeatable delivery of an approved
// browser Cookie.

package remoteconnection

import (
	"crypto/rand"
	"crypto/subtle"
	"sync"
	"time"
)

// PairingLimits are deployment limits resolved by the plugin configuration.
type PairingLimits struct {
	RequestTTLMs      int64
	MaxRequests       int
	RequestIntervalMs int64
	PollIntervalMs    int64
}

type pairingRecord struct {
	id         PairingRequestID
	code       string
	secret     string
	authority  string
	sourceIP   *string
	expiresAt  time.Time
	nextPollAt time.Time
	status     string // pending | denied | cancelled | approved | completed
	cookie     string
}

// PairingPoll is the state result consumed by the HTTP response owner;
// Cookie is set only for "completed".
type PairingPoll struct {
	Status string
	Cookie string
}

// PairingRequests owns one plugin activation's private request tickets and
// decisions.
type PairingRequests struct {
	limits         PairingLimits
	mu             sync.Mutex
	order          []PairingRequestID
	records        map[PairingRequestID]*pairingRecord
	nextCreationAt time.Time
	now            func() time.Time
}

// NewPairingRequests builds the request pool.
func NewPairingRequests(limits PairingLimits) *PairingRequests {
	return &PairingRequests{limits: limits, records: map[PairingRequestID]*pairingRecord{}, now: time.Now}
}

const pairingAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

func ms(d int64) time.Duration { return time.Duration(d) * time.Millisecond }

// Create allocates one ticket; repeating its identity returns the retained
// ticket without renewing it. ok is false on a credential conflict, creation
// rate limit, or full pool.
func (p *PairingRequests) Create(authority string, sourceIP *string, credential PairingCredential) (PairingTicket, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune()
	if existing := p.records[credential.ID]; existing != nil {
		if existing.authority != authority || !matches(credential.Secret, existing.secret) {
			return PairingTicket{}, false
		}
		return PairingTicket{PendingPairingRequest: p.publicValue(existing), Secret: existing.secret, PollIntervalMs: p.limits.PollIntervalMs}, true
	}
	now := p.now()
	if now.Before(p.nextCreationAt) || len(p.records) >= p.limits.MaxRequests {
		return PairingTicket{}, false
	}
	var code string
	for {
		var bytes [8]byte
		_, _ = rand.Read(bytes[:])
		buf := make([]byte, 8)
		for i, b := range bytes {
			buf[i] = pairingAlphabet[b&31]
		}
		code = string(buf)
		taken := false
		for _, record := range p.records {
			if record.code == code {
				taken = true
			}
		}
		if !taken {
			break
		}
	}
	record := &pairingRecord{
		id: credential.ID, secret: credential.Secret, code: code, authority: authority, sourceIP: sourceIP,
		expiresAt: now.Add(ms(p.limits.RequestTTLMs)), nextPollAt: now.Add(ms(p.limits.PollIntervalMs)), status: "pending",
	}
	p.records[record.id] = record
	p.order = append(p.order, record.id)
	p.nextCreationAt = now.Add(ms(p.limits.RequestIntervalMs))
	return PairingTicket{PendingPairingRequest: p.publicValue(record), Secret: record.secret, PollIntervalMs: p.limits.PollIntervalMs}, true
}

// List reads only pending, unexpired requests without their private credentials.
func (p *PairingRequests) List() []PendingPairingRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune()
	out := []PendingPairingRequest{}
	for _, id := range p.order {
		if record := p.records[id]; record.status == "pending" {
			out = append(out, p.publicValue(record))
		}
	}
	return out
}

// Decide keeps the first decision when owner devices race or retry.
func (p *PairingRequests) Decide(id PairingRequestID, decision PairingDecision) PairingDecisionResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune()
	record := p.records[id]
	if record == nil {
		return "unavailable"
	}
	if record.status == "pending" {
		if decision == "allow" {
			record.status = "approved"
		} else {
			record.status = "denied"
		}
	}
	if record.status == "approved" || record.status == "denied" {
		return record.status
	}
	return "unavailable"
}

// Poll reads or cancels one ticket; only approval can sign a Cookie, once per
// ticket. A failed signer ("" cookie) leaves the approval intact.
func (p *PairingRequests) Poll(id PairingRequestID, secret, authority string, cancel bool, issueCookie func() (string, bool)) PairingPoll {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune()
	record := p.records[id]
	if record == nil || record.authority != authority || !matches(secret, record.secret) {
		return PairingPoll{Status: "expired"}
	}
	if cancel && record.status != "completed" && record.status != "denied" {
		record.status = "cancelled"
	}
	now := p.now()
	if !cancel && now.Before(record.nextPollAt) {
		return PairingPoll{Status: "slow-down"}
	}
	record.nextPollAt = now.Add(ms(p.limits.PollIntervalMs))
	if record.status == "approved" {
		cookie, ok := issueCookie()
		if !ok {
			return PairingPoll{Status: "unavailable"}
		}
		record.status, record.cookie = "completed", cookie
	}
	if record.status == "completed" {
		return PairingPoll{Status: "completed", Cookie: record.cookie}
	}
	return PairingPoll{Status: record.status}
}

// Clear removes every private ticket and retained Cookie when the plugin unloads.
func (p *PairingRequests) Clear() {
	p.mu.Lock()
	p.records = map[PairingRequestID]*pairingRecord{}
	p.order = nil
	p.mu.Unlock()
}

func (p *PairingRequests) prune() {
	now := p.now()
	kept := p.order[:0]
	for _, id := range p.order {
		if !p.records[id].expiresAt.After(now) {
			delete(p.records, id)
			continue
		}
		kept = append(kept, id)
	}
	p.order = kept
}

func (p *PairingRequests) publicValue(record *pairingRecord) PendingPairingRequest {
	return PendingPairingRequest{
		ID: record.id, Code: record.code, Authority: record.authority, SourceIP: record.sourceIP,
		ExpiresInMs: record.expiresAt.Sub(p.now()).Milliseconds(),
	}
}

func matches(actual, expected string) bool {
	return len(actual) == len(expected) && subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}
