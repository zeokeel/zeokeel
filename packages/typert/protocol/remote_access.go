// Port of DSH packages/typert/protocol/src/remote-access.ts.

package protocol

// GlobalResourceKind is the built-in identity-less resource kind.
const GlobalResourceKind = "global"

// RemoteAccessResource is one resource a call or forwarded event touches:
// `global` (no ID) or one identity of a declared kind. Identities are wire
// values, read before any lookup resolves them.
type RemoteAccessResource struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}
