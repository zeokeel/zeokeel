// Package protocol is the Go port of DSH packages/sdk/protocol
// (@deepseek-ai/dsh-sdk-protocol): the newline-delimited JSON-RPC stdio
// transport plus the named request, result, and notification types both wire
// ends speak. The runtime server plugin (@deepseek-ai/dsh-sdk-jsonrpc-server)
// serves this protocol; SDK clients (dsh-sdk-client, the Python SDK) drive it.
//
// This is a plain library: it registers no Loader row.
package protocol

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sdk-protocol"
