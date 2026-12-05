// Port of DSH packages/client/remote-connection/src/login-tickets.ts.
//
// One service-owned, single-use browser login invitation.

package remoteconnection

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// maxQRBytes: version 40 with medium error correction carries at most 2331
// byte-mode bytes.
const maxQRBytes = 2331

type ticket struct {
	id        RemoteLoginID
	expiresAt time.Time
	kind      string
	digest    []byte
}

// LoginTickets holds one outstanding invitation; regeneration replaces it
// without retaining credentials.
type LoginTickets struct {
	mu     sync.Mutex
	ticket *ticket
	now    func() time.Time
}

func newLoginTickets() *LoginTickets { return &LoginTickets{now: time.Now} }

// Create replaces the outstanding invitation with a fresh random credential
// under the advertised application directory URL root.
func (l *LoginTickets) Create(root string, lifetimeMs int64) (RemoteLoginTicket, error) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	token := encodeBase64URL(secret)
	id := randomUUID()
	parsed, err := url.Parse(root)
	if err != nil {
		return RemoteLoginTicket{}, err
	}
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
	}
	parsed.RawQuery = "login=qr"
	parsed.Fragment = token
	href := parsed.String()
	if len(href) > maxQRBytes {
		return RemoteLoginTicket{}, gateway.NewRemoteError(CodeURLTooLong, "The application URL exceeds QR code capacity.", map[string]any{})
	}
	l.mu.Lock()
	l.ticket = &ticket{kind: StatePending, id: id, expiresAt: l.now().Add(time.Duration(lifetimeMs) * time.Millisecond), digest: digest(token)}
	l.mu.Unlock()
	return RemoteLoginTicket{ID: id, URL: href, LifetimeMs: lifetimeMs}, nil
}

// State reads an invitation without revealing its credential; id nil reads
// no invitation.
func (l *LoginTickets) State(id *RemoteLoginID) string {
	if id == nil {
		return StateNone
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire()
	if l.ticket != nil && l.ticket.id == *id {
		return l.ticket.kind
	}
	return StateReplaced
}

// Cancel invalidates only the named invitation; stale cancellation cannot
// cancel a replacement.
func (l *LoginTickets) Cancel(id RemoteLoginID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire()
	if l.ticket != nil && l.ticket.id == id && l.ticket.kind == StatePending {
		l.ticket = &ticket{kind: StateCancelled, id: id, expiresAt: l.ticket.expiresAt}
	}
}

// Consume atomically validates and consumes the credential: true for its
// sole successful exchange.
func (l *LoginTickets) Consume(token string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire()
	t := l.ticket
	if t == nil || t.kind != StatePending || subtle.ConstantTimeCompare(t.digest, digest(token)) != 1 {
		return false
	}
	l.ticket = &ticket{kind: StateUsed, id: t.id, expiresAt: t.expiresAt}
	return true
}

// Dispose removes the outstanding credential when its owning plugin unloads.
func (l *LoginTickets) Dispose() {
	l.mu.Lock()
	l.ticket = nil
	l.mu.Unlock()
}

func (l *LoginTickets) expire() {
	if t := l.ticket; t != nil && t.kind == StatePending && !l.now().Before(t.expiresAt) {
		l.ticket = &ticket{kind: StateExpired, id: t.id, expiresAt: t.expiresAt}
	}
}

func digest(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hex[v>>4], hex[v&0x0f])
	}
	return string(out)
}
