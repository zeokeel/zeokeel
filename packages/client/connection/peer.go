// Port of DSH packages/client/connection/src/peer.ts.
//
// The Peer: one party admitted to this Host. Its creator fixes the principal it
// speaks for and owns its lifetime; Gateway hands it to each Remote call as
// `invocation.peer`.
//
// PeerId, Principal and PeerScope are DSH @deepseek-ai/dsh-typert-protocol
// types. typert-protocol is not ported, and WebServer (which Connection
// depends on) already names them, so their single Go declaration stays in
// packages/host/webserver/peer.go; this package re-exports them as aliases
// (DSH client-connection re-exports them the same way).

package connection

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// PeerID identifies one Peer.
type PeerID = webserver.PeerID

// Principal is one caller identity.
type Principal = webserver.Principal

// PeerScope is one Peer's session on this Host.
type PeerScope = webserver.PeerScope

// PrincipalOwner is the local user who owns this Host.
const PrincipalOwner = webserver.PrincipalOwner

// OwnerPrincipal is `{ kind: 'owner' }`.
func OwnerPrincipal() Principal { return webserver.OwnerPrincipal() }

// PeerOptions are the construction options for one Peer.
type PeerOptions struct {
	// Principal is the caller identity every call through this Peer speaks for.
	Principal Principal
	// Interactions is "answer" (default when empty) or "none".
	Interactions ConnectionInteractions
}

// Peer is one Peer's scope: a child fiber of its owner Context, disposed with
// it.
type Peer struct {
	id           PeerID
	ctx          cordis.Context
	fiber        *cordis.Fiber
	principal    Principal
	interactions ConnectionInteractions
	signal       context.Context
	abort        context.CancelCauseFunc

	disposeOnce sync.Once
	disposeErr  error
}

var _ PeerScope = (*Peer)(nil)

// peerScopePlugin activates the Peer's scope fiber under its owner.
type peerScopePlugin struct{ peer *Peer }

func (peerScopePlugin) Name() string { return "client-connection: Peer" }

func (p peerScopePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.peer.ctx = ctx
	peer := p.peer
	// Runs however the scope ends: Dispose() or the owner Context unloading.
	_, err := ctx.EffectLabeled("client-connection: Peer lifetime", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			peer.abort(fmt.Errorf("Peer %s was disposed", peer.id))
		})}
	})
	return err
}

// NewPeer creates one Peer under owner; disposing owner disposes the Peer.
func NewPeer(owner cordis.Context, options PeerOptions) (*Peer, error) {
	interactions := options.Interactions
	if interactions == "" {
		interactions = InteractionsAnswer
	}
	signal, abort := context.WithCancelCause(context.Background())
	peer := &Peer{
		id:           PeerID(randomUUID()),
		principal:    options.Principal,
		interactions: interactions,
		signal:       signal,
		abort:        abort,
	}
	fiber, err := owner.Plugin(peerScopePlugin{peer: peer}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("client-connection: Peer scope did not activate")
		}
	}
	if err != nil {
		abort(err)
		if fiber != nil {
			_ = fiber.Dispose()
		}
		return nil, err
	}
	peer.fiber = fiber
	return peer, nil
}

// ID implements PeerScope.
func (p *Peer) ID() PeerID { return p.id }

// Ctx implements PeerScope: connection-lifetime registrations, disposed with
// the Peer.
func (p *Peer) Ctx() cordis.Context { return p.ctx }

// Principal implements PeerScope.
func (p *Peer) Principal() Principal { return p.principal }

// Signal implements PeerScope; cancelled once the Peer is disposed.
func (p *Peer) Signal() context.Context { return p.signal }

// Interactions implements PeerScope.
func (p *Peer) Interactions() string { return p.interactions }

// Dispose tears down every connection-lifetime registration; racing calls
// share one completion.
func (p *Peer) Dispose() error {
	p.disposeOnce.Do(func() {
		p.abort(fmt.Errorf("Peer %s was disposed", p.id))
		p.disposeErr = p.fiber.Dispose()
	})
	return p.disposeErr
}

// randomUUID is crypto.randomUUID(): an RFC 4122 version-4 UUID.
func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// RandomUUID returns a fresh version-4 UUID (DSH: crypto.randomUUID()).
func RandomUUID() string { return randomUUID() }
