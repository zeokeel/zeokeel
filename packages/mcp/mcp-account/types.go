// Port of DSH packages/mcp/mcp-account/src/types.ts, plus the slice of
// @deepseek-ai/dsh-mcp-manager and dsh-mcp-client types and the service
// surface this package consumes.

package mcpaccount

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// LocalizedText is the connector-supplied text type.
type LocalizedText = packagemanifest.LocalizedText

// McpAccountDetailCopy is the detail line of each state that names the
// service.
type McpAccountDetailCopy struct {
	Disconnected   LocalizedText
	WaitingBrowser LocalizedText
	Authorizing    LocalizedText
	Connecting     LocalizedText
	Connected      LocalizedText
	// Rejected: the service no longer accepts the grant.
	Rejected LocalizedText
	// Scope: the grant lacks a permission the server requires.
	Scope LocalizedText
}

// McpAccountCopy is the text that names the connector's service; every other
// string comes from this package's shared copy.
type McpAccountCopy struct {
	// Title is the section title.
	Title LocalizedText
	// Connect is the connect button's label, also used by the activation prompt.
	Connect LocalizedText
	// Activation is the prompt after the bundle is switched on while no
	// account is connected.
	Activation struct{ Title, Body LocalizedText }
	Detail     McpAccountDetailCopy
	// SignOut is the sign-out confirmation.
	SignOut struct{ Title, Body LocalizedText }
	// Notice is what a connection and a sign-out report in the browser that
	// started them.
	Notice struct{ Connected, SignedOut LocalizedText }
}

// McpAccountRegistration is one connector's account.
type McpAccountRegistration struct {
	// Server is the name the connector registers its server under with the
	// MCP manager; it also keys the account (`mcp:<server>`).
	Server string
	// PackageName is the npm package whose bundle page carries the section
	// ("" = shown only where a surface renders it by key).
	PackageName string
	Copy        McpAccountCopy
}

// The manager-facing vocabulary is dsh-mcp-client's and dsh-mcp-manager's own
// types, aliased here so this package cannot drift from the service it calls
// (DSH imports the same declarations).
type (
	// McpOAuthAttemptID identifies one MCP OAuth attempt.
	McpOAuthAttemptID = mcpclient.McpOAuthAttemptID
	// McpOAuthAttemptView is one authorization attempt as the manager lists it.
	McpOAuthAttemptView = mcpclient.McpOAuthAttemptView
	// McpManagedServerStatus is the manager's per-server runtime status.
	McpManagedServerStatus = mcpmanager.McpManagedServerStatus
	// McpManagedServerView is one managed server as the manager lists it.
	McpManagedServerView = mcpmanager.McpManagedServerView
)

// MCP OAuth attempt phases, re-exported from dsh-mcp-client.
const (
	PhaseStarting       = mcpclient.PhaseStarting
	PhaseWaitingBrowser = mcpclient.PhaseWaitingBrowser
	PhaseExchanging     = mcpclient.PhaseExchanging
	PhaseCommitting     = mcpclient.PhaseCommitting
	PhaseAuthorized     = mcpclient.PhaseAuthorized
	PhaseCancelled      = mcpclient.PhaseCancelled
	PhaseFailed         = mcpclient.PhaseFailed
)

// McpManager is the `mcpManager` service surface this package consumes.
type McpManager interface {
	List() []McpManagedServerView
	StartAuthorization(name string) (McpOAuthAttemptView, error)
	CancelAuthorization(name string, id McpOAuthAttemptID) error
	SignOut(name string) error
	Restart(name string) error
	// OnStatus is `ctx.on('mcp-manager/status', …)` through the manager's
	// aggregated dispatch (Go-only: the kernel has no aggregating event bus, so
	// this subscription is the surface whose failures the manager collects into
	// the dispatch's AggregateError; see mcp-manager status_gateway.go).
	OnStatus(ctx cordis.Context, listener mcpmanager.StatusListener) (*cordis.Disposer, error)
}

// The manager satisfies the surface this package consumes, field for field.
var _ McpManager = (*mcpmanager.McpServerManager)(nil)

// McpManagerServiceName is the MCP manager's service name.
const McpManagerServiceName = "mcpManager"

// McpManagerKey looks up the MCP manager structurally.
var McpManagerKey = cordis.NewServiceKey[McpManager](McpManagerServiceName)

// EventMcpManagerStatus is `mcp-manager/status(name, status)`.
const EventMcpManagerStatus = "mcp-manager/status"
