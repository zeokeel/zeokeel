// Port of DSH packages/lsp/lsp/src/brand.ts.

package lsp

// LspProviderId is the opaque provider identity, reserved atomically with its
// extension mappings at registration.
type LspProviderId string

// NewLspProviderId brands a string as an LspProviderId. No validation — the
// registry rejects an empty id at registration.
func NewLspProviderId(id string) LspProviderId { return LspProviderId(id) }
