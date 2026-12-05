// The Peer types of DSH packages/typert/protocol/src/types.ts (PeerId,
// Principal, PeerScope), which WebServer's API names. They live in
// packages/typert/protocol; these are aliases kept for existing imports.

package webserver

import "github.com/zeokeel/zeokeel/packages/typert/protocol"

// PeerID identifies one Peer.
type PeerID = protocol.PeerID

// Principal is one caller identity.
type Principal = protocol.Principal

// PrincipalOwner is the local user who owns this Host.
const PrincipalOwner = protocol.PrincipalOwner

// OwnerPrincipal is `{ kind: 'owner' }`.
func OwnerPrincipal() Principal { return protocol.OwnerPrincipal() }

// PeerScope is one Peer's session on this Host.
type PeerScope = protocol.PeerScope

// peerAborted reports DSH's `peer.signal.aborted`.
func peerAborted(peer PeerScope) bool {
	return peer != nil && peer.Signal() != nil && peer.Signal().Err() != nil
}
