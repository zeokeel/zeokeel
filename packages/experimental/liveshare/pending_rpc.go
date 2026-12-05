// Port of DSH packages/experimental/liveshare/src/owner-gateway/pending-rpc.ts.
//
// Correlate IPC requests by worker-issued tokens and Relay ids by their exact
// socket. Request identities remain distinct when a Relay reconnects and reuses
// its numeric ids, so a Host answer is only accepted for the request whose
// token, share and Relay id all match.

package liveshare

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"
)

// PendingRequest is one request and the exact Relay connection that may
// receive its response.
type PendingRequest[T comparable] struct {
	Token   string
	ShareID string
	ID      int64
	Owner   T
	Since   time.Time
}

// PendingRpc correlates pending requests by token and by their socket.
type PendingRpc[T comparable] struct {
	mu     sync.Mutex
	tokens map[string]PendingRequest[T]
	owners map[T]map[int64]PendingRequest[T]
}

// NewPendingRpc returns an empty correlator.
func NewPendingRpc[T comparable]() *PendingRpc[T] {
	return &PendingRpc[T]{tokens: map[string]PendingRequest[T]{}, owners: map[T]map[int64]PendingRequest[T]{}}
}

// Add registers a request with a new IPC token. An existing id on the same
// socket must be cancelled before reuse.
func (p *PendingRpc[T]) Add(shareID string, id int64, owner T) (PendingRequest[T], error) {
	request := PendingRequest[T]{Token: randomTunnelToken(), ShareID: shareID, ID: id, Owner: owner, Since: time.Now()}
	p.mu.Lock()
	defer p.mu.Unlock()
	requests := p.owners[owner]
	if requests == nil {
		requests = map[int64]PendingRequest[T]{}
		p.owners[owner] = requests
	}
	if _, exists := requests[id]; exists {
		return PendingRequest[T]{}, errors.New("Relay request id is already pending on this socket")
	}
	requests[id] = request
	p.tokens[request.Token] = request
	return request, nil
}

// Take claims an answer only when all IPC correlation fields match.
func (p *PendingRpc[T]) Take(token, shareID string, id int64) (PendingRequest[T], bool) {
	p.mu.Lock()
	request, ok := p.tokens[token]
	p.mu.Unlock()
	if !ok || request.ShareID != shareID || request.ID != id {
		return PendingRequest[T]{}, false
	}
	return p.Cancel(request.Owner, request.ID)
}

// Cancel removes one socket-local request.
func (p *PendingRpc[T]) Cancel(owner T, id int64) (PendingRequest[T], bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	requests := p.owners[owner]
	request, ok := requests[id]
	if !ok {
		return PendingRequest[T]{}, false
	}
	delete(p.tokens, request.Token)
	delete(requests, id)
	if len(requests) == 0 {
		delete(p.owners, owner)
	}
	return request, true
}

// Clear removes all requests on a closed socket.
func (p *PendingRpc[T]) Clear(owner T) []PendingRequest[T] {
	p.mu.Lock()
	defer p.mu.Unlock()
	requests := make([]PendingRequest[T], 0, len(p.owners[owner]))
	for _, request := range p.owners[owner] {
		requests = append(requests, request)
	}
	for _, request := range requests {
		delete(p.tokens, request.Token)
	}
	delete(p.owners, owner)
	return requests
}

// randomTunnelToken is `randomUUID()`: a version 4 UUID in its canonical form.
func randomTunnelToken() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		// crypto/rand cannot fail on a supported platform; a fallback keeps the
		// identifier unique within this process rather than failing a read.
		return fmt.Sprintf("00000000-0000-4000-8000-%012x", time.Now().UnixNano()&0xffffffffffff)
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16])
}
