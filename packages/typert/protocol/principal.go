// Port of DSH packages/typert/protocol/src/principal.ts.

package protocol

// PrincipalOf is the identity a Remote-call producer records on durable
// output: the caller's principal when it is not the owner; nil for the owner
// and for trusted in-process code outside a Remote call (nil invocation).
func PrincipalOf(invocation RemoteInvocation) *Principal {
	if invocation == nil {
		return nil
	}
	peer := invocation.RemotePeer()
	if peer == nil {
		return nil
	}
	principal := peer.Principal()
	if principal.Kind == PrincipalOwner {
		return nil
	}
	return &principal
}
