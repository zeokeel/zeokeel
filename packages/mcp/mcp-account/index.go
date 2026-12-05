// Port of DSH packages/mcp/mcp-account/src/index.ts.

package mcpaccount

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ca "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
)

// ServiceName is the DSH service name.
const ServiceName = "mcpAccounts"

// Key is the service key.
var Key = cordis.NewServiceKey[*McpAccounts](ServiceName)

// McpAccounts shows each connector's MCP server account in the connector
// account registry.
type McpAccounts struct {
	// ownerContext carries the MCP manager and the connector account registry.
	ownerContext cordis.Context
}

// NewMcpAccounts constructs the service for the Host context.
func NewMcpAccounts(ctx cordis.Context) *McpAccounts { return &McpAccounts{ownerContext: ctx} }

// Name implements the service's name.
func (*McpAccounts) Name() string { return ServiceName }

// Register shows one connector's server account (key `mcp:<server>`) on its
// bundle page until the returned idempotent disposer runs. It fails when
// another account already uses the server or the package.
func (s *McpAccounts) Register(registration McpAccountRegistration) (func(), error) {
	accounts, ok := cordis.Get(s.ownerContext, ca.Key)
	if !ok {
		return nil, errors.New("mcp-account: the connectorAccounts service is not available")
	}
	copy := registration.Copy
	return accounts.Register(ca.ConnectorAccountRegistration{
		Key: "mcp:" + registration.Server, PackageName: registration.PackageName,
		Source: NewServerAccount(s.ownerContext, registration.Server), Copy: SectionCopy(copy),
		Operations: []ca.ConnectorAccountOperation{
			{Kind: KindConnect, Notice: copy.Notice.Connected}, {Kind: KindSignOut, Notice: copy.Notice.SignedOut}, {Kind: KindRetry},
		},
		Present: func(view ca.ConnectorAccountView) ca.ConnectorAccountDisplay { return Present(view, copy) },
	})
}

// Plugin mounts `mcpAccounts` (DSH default export McpAccounts, inject
// ['mcpManager', 'connectorAccounts']).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject declares the required services.
func (Plugin) Inject() []string { return []string{McpManagerServiceName, ca.ServiceName} }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, NewMcpAccounts(ctx))
	return err
}
