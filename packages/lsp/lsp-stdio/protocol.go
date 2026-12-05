// Port of DSH packages/lsp/lsp-stdio/src/protocol.ts.
//
// The subset of LSP wire types this generic host reads and writes. DSH
// declares them as TypeScript types only; untrusted payloads arrive here as
// decoded JSON (`map[string]any`, `[]any`, float64, string, bool, nil), and
// the translation layer normalizes them into the seam's closed unions, so the
// Go port keeps the wire as decoded JSON and documents the shapes.

package lspstdio

// WireServerCapabilities is the `ServerCapabilities` object an `initialize`
// result carries. The fields this host inspects are `positionEncoding`,
// `textDocumentSync` (legacy enum 0/1/2 or `{ openClose, change }`), and the
// `definitionProvider`/`referencesProvider`/`implementationProvider`/
// `hoverProvider` slots (a boolean or an options object).
type WireServerCapabilities = map[string]any
