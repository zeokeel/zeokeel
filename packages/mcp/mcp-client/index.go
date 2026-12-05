// Port of DSH packages/mcp/mcp-client/src/index.ts: the plugin entry
// (namespace plugin `mcp-client`, `inject = ['tools']`) and its Config union.
//
// Lifecycle is effect-scoped: disposal disconnects from the server, unregisters
// all tools, and releases the serverName namespace reservation. Identical
// `serverName` reproduces identical public tool names.

package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	mcpresources "github.com/zeokeel/zeokeel/packages/mcp/mcp-resources"
)

// Inject lists the services required by this plugin.
var Inject = []string{"tools"}

// activeServerNames holds live serverName reservations per registration scope
// (the owning fiber's scope key; nil is the root scope).
var activeServerNames = struct {
	sync.Mutex
	names map[string]map[string]bool
}{names: map[string]map[string]bool{}}

// connectionHandles maps a mounted instance's fiber to its connection handle.
var connectionHandles sync.Map // map[FiberKey]*ConnectionHandle

// Plugin connects one MCP server and publishes its initial tool generation.
type Plugin struct {
	// config overrides the Loader's config for host-mounted instances (the
	// host passes a resolved Config so a mount never re-validates raw YAML).
	config *Config
}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PluginName }

// Inject implements cordis.PluginInjector.
func (Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema: the union schema gates the
// Loader row.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin. A host mount passes its resolved Config
// through the plugin value, so that path never re-validates raw YAML.
func (p Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if p.config != nil {
		return activate(ctx, *p.config)
	}
	config, err := resolveActivateConfig(value)
	if err != nil {
		return err
	}
	return activate(ctx, config)
}

// resolveActivateConfig distinguishes the loader's raw value from a host mount.
func resolveActivateConfig(value cordis.Value) (Config, error) {
	if value == nil {
		return Config{}, fmt.Errorf("mcp-client: missing configuration")
	}
	config, err := ParseConfig(value)
	if err != nil {
		return Config{}, err
	}
	return config, nil
}

// activate implements DSH's `apply`: configuration refusals, the namespace
// reservation, the status cell, the supervised connection, and the server
// context registration.
func activate(ctx cordis.Context, config Config) error {
	if HasOAuthWithAuthorizationHeader(config) {
		return fmt.Errorf("MCP OAuth and an Authorization header cannot be configured together")
	}
	var oauth *McpOAuthCredentials
	if config.Transport == TransportHTTP && config.OAuth != nil {
		credentials, err := NewMcpOAuthCredentials(ctx, *config.OAuth)
		if err != nil {
			return err
		}
		oauth = credentials
	}
	// Fail loud at load: reconnect misconfiguration rejects THIS instance
	// before any effect registers.
	if _, err := ResolveReconnectPolicy(config.Reconnect, "mcp-client("+config.ServerName+"): reconnect"); err != nil {
		return err
	}
	binding, err := NewMcpTemplateBinding(ctx, config)
	if err != nil {
		return err
	}
	// Namespace reservations are scope-local; status belongs to the actual
	// fiber and survives its reloads and final disposal.
	fiber := ctx.Fiber()
	// The reservation and the status cell belong to different scopes: the
	// namespace is shared by every instance mounted into the same registration
	// scope (DSH `scopeOf(ctx) ?? ctx[Context.root]`), while the status cell
	// belongs to this exact Fiber and survives its reloads.
	ownerName := "root"
	if parent, ok := fiber.Parent(); ok {
		key := KeyOfContext(parent)
		ownerName = fmt.Sprintf("%p#%d", key.Registry, key.ID)
	}
	activeServerNames.Lock()
	names := activeServerNames.names[ownerName]
	if names == nil {
		names = map[string]bool{}
		activeServerNames.names[ownerName] = names
	}
	if names[config.ServerName] {
		activeServerNames.Unlock()
		return fmt.Errorf("mcp-client: serverName %q is already in use by another mcp-client instance — pick a unique serverName in cordis.yml", config.ServerName)
	}
	names[config.ServerName] = true
	activeServerNames.Unlock()
	releaseName := func() {
		activeServerNames.Lock()
		delete(names, config.ServerName)
		activeServerNames.Unlock()
	}
	warn := func(message string, err error) {
		ctx.Logger().Warn("mcp-client("+config.ServerName+"): "+message, nil)
		if !config.ExpandTemplates && !(config.Transport == TransportHTTP && config.OAuth != nil) && err != nil {
			ctx.Logger().Warn(err.Error(), nil)
		}
	}
	status := RegisterStatusCell(ctx, warn)
	if closure := status.Closure(); !closure.CloseConfirmed || closure.CleanupError != "" {
		releaseName()
		return fmt.Errorf("mcp-client(%s): previous connection cleanup is incomplete; restart the Host", config.ServerName)
	}
	connection, err := StartConnection(ctx, config, mustResolvePolicy(config.Reconnect, config.ServerName), status, oauth, binding)
	if err != nil {
		releaseName()
		return err
	}
	connectionHandles.Store(KeyOfContext(ctx), connection)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			releaseName()
			if fiber != nil {
				if uid, ok := fiber.UID(); !ok || uid == 0 {
					status.Detach()
				}
			}
			_ = connection.Dispose()
			connectionHandles.Delete(KeyOfContext(ctx))
		})}
	}); err != nil {
		releaseName()
		return err
	}
	if err := RegisterServerContext(ctx, config.ServerName, ServerContext{
		Resources: mcpresources.McpResourceProvider{Request: func(request mcpresources.McpResourceRequest, exec *tools.ToolExecution) (json.RawMessage, error) {
			return resourceProvider{handle: connection}.Request(request, exec)
		}},
		Instructions: connection.Instructions,
	}); err != nil {
		return err
	}
	// DSH blocks activation on the initial connection so consumers observe the
	// tools immediately. Go's activation is synchronous and the supervisor runs
	// on its own goroutine, so the outcome is logged instead (see PARITY.md).
	if config.FailOnStartupError {
		outcome := connection.Ready(context.Background())
		if outcome.Err != nil {
			return fmt.Errorf("mcp-client(%s): initial connection or tool synchronization failed: %w", config.ServerName, outcome.Err)
		}
	}
	return nil
}

// mustResolvePolicy resolves the policy a second time for the supervisor; the
// value was validated above and cannot fail.
func mustResolvePolicy(config *ReconnectConfig, serverName string) ResolvedReconnectPolicy {
	policy, err := ResolveReconnectPolicy(config, "mcp-client("+serverName+"): reconnect")
	if err != nil {
		return ResolvedReconnectPolicy{Enabled: true, InitialDelayMs: DefaultReconnectInitialDelayMs,
			MaxDelayMs: DefaultReconnectMaxDelayMs, MaxAttempts: DefaultReconnectMaxAttempts}
	}
	return policy
}

// resourceProvider adapts a connection handle to mcp-resources.
type resourceProvider struct {
	handle *ConnectionHandle
}

// Request runs one resource operation through the connection.
func (p resourceProvider) Request(request mcpresources.McpResourceRequest, exec *tools.ToolExecution) (json.RawMessage, error) {
	var signal context.Context
	var agent any
	if exec != nil {
		signal = exec.Signal
		agent = exec.Agent
	}
	if signal == nil {
		signal = context.Background()
	}
	value, err := p.handle.Resources(signal, ResourceRequest{Method: request.Method, Cursor: request.Cursor, URI: request.URI},
		&resourceExec{Agent: agent, Signal: signal})
	if err != nil {
		return nil, err
	}
	switch typed := value.(type) {
	case json.RawMessage:
		return typed, nil
	case []byte:
		return json.RawMessage(typed), nil
	}
	return json.Marshal(value)
}
