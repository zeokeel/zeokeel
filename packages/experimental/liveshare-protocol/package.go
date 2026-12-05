// Package liveshareprotocol is the Go port of DSH
// packages/experimental/liveshare-protocol
// (@deepseek-ai/dsh-experimental-liveshare-protocol): the wire frames and the
// identity contract shared by the owner bundle and the Relay.
//
// It is a pure library: DSH's src/index.ts only re-exports, so there is no
// Loader row to register and no Cordis service to provide.
package liveshareprotocol

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-liveshare-protocol"
