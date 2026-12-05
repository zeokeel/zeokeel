// Port of DSH packages/mcp/mcp-manager/src/index.ts plugin glue: mounts
// `ctx.mcpManager`, its Remote methods, and the status event.

package mcpmanager

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Inject lists the services required by this service package
// (`static inject = ['tools']`).
var Inject = []string{"tools"}

// Plugin mounts `mcpManager` (DSH default export McpServerManager).
type Plugin struct {
	entry *loader.Entry
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// BindEntry implements loader.EntryAware: the manager's write-time config check
// is registered on its own loader entry (DSH `ctx.on('internal/config', ...)`).
func (p *Plugin) BindEntry(entry *loader.Entry) { p.entry = entry }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	manager, err := NewMcpServerManager(ctx, options)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, manager); err != nil {
		return err
	}
	// A config write may not take a name a plugin already registers, and the
	// merged set must validate (DSH `internal/config` listener).
	if p.entry != nil {
		withdraw, err := p.entry.OnConfigCandidate(manager.CheckConfigCandidate)
		if err != nil {
			return err
		}
		if _, err := ctx.Effect(func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(withdraw)}
		}); err != nil {
			return err
		}
	}
	if _, err := gateway.Register(ctx, mcpManagerMethods...); err != nil {
		return err
	}
	// Teardown cancels probes and unmounts every instance.
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			manager.Stop()
			manager.stopAll()
		})}
	}); err != nil {
		return err
	}
	// A live `servers` dictionary change re-reconciles the fleet.
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		manager.entriesChanged("config reconcile")
		return cordis.Continue()
	}); err != nil {
		ctx.Logger().Warn("mcp-manager: the loader/volatile-update listener is unavailable: "+DescribeError(err), nil)
	}
	// The service is visible to dependents only once this fiber is active, so the
	// first reconcile waits for activation instead of racing it.
	go manager.entriesChanged("initial reconcile")
	return nil
}

// stopAll unmounts every instance after the service stopped.
func (m *McpServerManager) stopAll() {
	m.mu.Lock()
	records := make(map[string]*managedRecord, len(m.instances))
	for name, record := range m.instances {
		records[name] = record
	}
	m.mu.Unlock()
	for name, record := range records {
		m.closeRecord(name, record)
	}
}

// RestartArgs is the `mcpManager/restart` parameter object.
type RestartArgs struct {
	Name string `remote:"name"`
}

// ProbeArgs is the `mcpManager/probe` parameter object.
type ProbeArgs struct {
	Name string `remote:"name"`
}

// RemoteMethods returns the manager's Remote methods
// (`mcpManager/probe`, `mcpManager/restart`, `mcpManager/watch`).

// ServerRowPlugin is the `@deepseek-ai/dsh-mcp-manager/server` row plugin: one
// managed server as its own plugin row, registered with the manager for the
// row's lifetime.
type ServerRowPlugin struct{}

// Name implements cordis.Plugin.
func (ServerRowPlugin) Name() string { return "mcp-manager-server" }

// Inject implements cordis.PluginInjector.
func (ServerRowPlugin) Inject() []string { return []string{ServiceName} }

// ConfigSchema is the row schema: `serverName` beside one entry's fields, and
// `enabled` refused.
var RowConfigSchema = func() cordis.ConfigSchema {
	props := []schemastery.Prop{schemastery.Field("serverName", schemastery.String().Required())}
	for _, key := range []string{"transport", "command", "args", "env", "cwd", "url", "headers", "toolCallTimeoutMs", "startupTimeoutMs", "closeTimeoutMs", "reconnect", "toolLoading", "oauth"} {
		if schema, ok := ServerEntrySchema.Dict[key]; ok {
			props = append(props, schemastery.Field(key, schema))
		}
	}
	props = append(props, schemastery.Field("enabled", schemastery.Never().Description(`Not accepted on a server row. Switch the server off with the row's "disabled" field.`)))
	return schemastery.Object(props...)
}()

// ConfigSchema implements cordis.PluginConfigSchema.
func (ServerRowPlugin) ConfigSchema() cordis.ConfigSchema { return RowConfigSchema }

// Activate registers this row's server with the manager for the row's lifetime.
func (ServerRowPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	manager, ok := cordis.Get(ctx, Key)
	if !ok {
		return nil
	}
	// A row config read from a YAML/JSON file arrives as an ordered
	// session-format object (D12); its members read like a plain Go map's.
	raw, ok := sf.Members(value)
	if !ok {
		return nil
	}
	serverName, _ := raw["serverName"].(string)
	entry := make(map[string]any, len(raw))
	for key, item := range raw {
		if key == "serverName" || key == "enabled" {
			continue
		}
		entry[key] = item
	}
	dispose, err := manager.Register(ctx, serverName, entry)
	if err != nil {
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(dispose)}
	})
	return err
}

var _ sync.Mutex

// mcpManagerOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func mcpManagerOf(inv *gateway.Invocation) *McpServerManager {
	return gateway.MustReceiver[*McpServerManager](inv)
}

// mcpManagerMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var mcpManagerMethods = []gateway.Method{
	gateway.Unary(ServiceName, "restart", func(inv *gateway.Invocation, args RestartArgs) (gateway.Void, error) {
		return gateway.Void{}, mcpManagerOf(inv).Restart(args.Name)
	}, gateway.WithService(ServiceName)),
	gateway.Unary(ServiceName, "probe", func(inv *gateway.Invocation, args ProbeArgs) (mcpclient.McpProbeResult, error) {
		return mcpManagerOf(inv).Probe(args.Name, mcpclient.McpProbeOptions{Signal: inv.Signal})
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
	gateway.Stream(ServiceName, "watch", func(inv *gateway.Invocation, _ struct{}, yield func([]McpManagedServerView) error) error {
		stream, err := mcpManagerOf(inv).Watch(inv.Signal)
		if err != nil {
			return err
		}
		for views := range stream {
			if err := yield(views); err != nil {
				return nil
			}
		}
		return nil
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, mcpManagerMethods...) }
