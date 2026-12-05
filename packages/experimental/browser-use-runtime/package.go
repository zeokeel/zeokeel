// Package browseruseruntime is the Go port of DSH
// packages/experimental/browser-use-runtime
// (@deepseek-ai/dsh-experimental-browser-use-runtime): the session-owned
// browser resource layer the experimental browser providers share
// (`SessionResources`, `BrowserSessionError`) and the MCP activation contract
// (`BrowserMcpConfig`, `ValidateBrowserMcpConfig`, `MountSessionMcp`).
//
// It is a library package: DSH exports no Cordis plugin from its index, so no
// Loader row is registered here.
package browseruseruntime

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-experimental-browser-use-runtime"

// McpImportPath is the DSH subpath export the providers import
// (`@deepseek-ai/dsh-experimental-browser-use-runtime/mcp`). It has no Go
// equivalent: `mcp.go` lives in this package and the providers import it
// directly.
const McpImportPath = PackageName + "/mcp"
