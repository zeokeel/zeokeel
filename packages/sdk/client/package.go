// Package sdkclient is the Go port of DSH packages/sdk/client
// (@deepseek-ai/dsh-sdk-client): the TypeScript SDK client that spawns a
// same-version runtime as a subprocess and drives agent turns over stdio
// JSON-RPC. Client is the lower-level protocol client; Harness is the
// high-level run API.
//
// This is a pure library: it registers nothing on a Cordis context.
package sdkclient

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sdk-client"
