// Port of DSH packages/mcp/mcp-client/src/host.ts: the MCP client host,
// `ctx.mcpClientHost`, the operations a plugin that manages MCP servers needs
// from this package (validate, mount, probe, authorize).

package mcpclient

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// McpClientHostServiceName is the Cordis service name (`ctx.mcpClientHost`).
const McpClientHostServiceName = "mcpClientHost"

// HostKey is the typed handle of the host service.
var HostKey = cordis.NewServiceKey[*McpClientHost](McpClientHostServiceName)

// McpServerInstance is one server instance the host mounted below its own
// fiber.
type McpServerInstance struct {
	// cell is the instance's status handle once activation finished.
	cell   *McpStatusCell
	fiber  *cordis.Fiber
	handle *ConnectionHandle
	err    error
}

// Ready is the instance's status handle, or its activation failure.
func (i *McpServerInstance) Ready() (McpConnectionStatusHandle, error) {
	if i.err != nil {
		return nil, i.err
	}
	if i.cell == nil {
		return nil, errors.New("mcp-client: activated without connection status")
	}
	return i.cell, nil
}

// Dispose stops the instance and returns its latest cleanup result (nil when
// activation never registered one).
func (i *McpServerInstance) Dispose() *McpCloseResult {
	if i.handle != nil {
		_ = i.handle.Dispose()
	}
	if i.fiber != nil {
		_ = i.fiber.Dispose()
	}
	if i.cell == nil {
		return nil
	}
	result := i.cell.Closure()
	return &result
}

// McpClientHost validates, mounts, probes, and authorizes MCP servers for the
// plugin that manages them.
type McpClientHost struct {
	owner cordis.Context
}

// NewMcpClientHost builds the host for the managing plugin's context.
func NewMcpClientHost(ctx cordis.Context) *McpClientHost { return &McpClientHost{owner: ctx} }

// Name implements the Cordis service.
func (*McpClientHost) Name() string { return McpClientHostServiceName }

// Validate resolves a server configuration and refuses what an instance would
// refuse when it starts.
func (h *McpClientHost) Validate(input map[string]any, path []string) (Config, error) {
	where := joinPath(path)
	serverName, _ := input["serverName"].(string)
	if !ServerNamePattern.MatchString(serverName) {
		return Config{}, errors.New(where + ": server name must match " + ServerNamePattern.String())
	}
	config, err := ParseConfig(input)
	if err != nil {
		return Config{}, errors.New(where + ": " + err.Error())
	}
	if HasOAuthWithAuthorizationHeader(config) {
		return Config{}, errors.New(where + ": OAuth and an Authorization header cannot be configured together")
	}
	if config.ExpandTemplates {
		for _, field := range templatedFields(config) {
			if err := AssertTemplateSyntax(field[0], where+"."+field[1]); err != nil {
				return Config{}, err
			}
		}
	}
	if _, err := ResolveReconnectPolicy(config.Reconnect, where+".reconnect"); err != nil {
		return Config{}, err
	}
	return config, nil
}

// Mount mounts one server instance below the host.
func (h *McpClientHost) Mount(config Config) *McpServerInstance {
	fiber, err := h.owner.Plugin(Plugin{config: &config}, nil)
	instance := &McpServerInstance{fiber: fiber}
	// A refused activation is reported by the fiber even when the kernel's
	// Plugin call itself returns no error; DSH's `await ctx.plugin` rejects
	// with it, so a mount must not hide the reason.
	if err == nil && fiber != nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("mcp-client: activation did not complete")
		}
	}
	if err != nil {
		instance.err = err
		return instance
	}
	fiberCtx, hasCtx := fiber.Context()
	if hasCtx {
		if cell, ok := ConnectionStatusIn(fiberCtx); ok {
			instance.cell = cell.(*McpStatusCell)
		}
		if handle, ok := connectionHandles.Load(KeyOfContext(fiberCtx)); ok {
			instance.handle = handle.(*ConnectionHandle)
		}
	}
	return instance
}

// Probe probes a server without mounting it.
func (h *McpClientHost) Probe(config Config, options McpProbeOptions) (McpProbeResult, error) {
	return ProbeServer(h.owner, config, options)
}

// Authorization creates the explicit OAuth authorization owner of one server.
func (h *McpClientHost) Authorization(config Config, changed func()) (*McpOAuthAuthorization, error) {
	return NewMcpOAuthAuthorization(h.owner, config, changed)
}

// joinPath renders a configuration path the way DSH's `path.join('.')` does.
func joinPath(path []string) string {
	out := ""
	for index, segment := range path {
		if index > 0 {
			out += "."
		}
		out += segment
	}
	return out
}

var _ = timeout.MaxTimerDelayMs
var _ = context.Background
