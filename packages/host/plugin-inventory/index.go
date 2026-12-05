// Port of DSH packages/host/plugin-inventory/src/index.ts.
//
// Read-only projection of the current Cordis Loader plugin entries: the
// `pluginInventory/list` Remote reads the Loader directly on every call, so
// the kernel's entry and fiber state stay the single lifecycle truth, and
// adds each composed agent preset's composition rows when an agent-preset
// roster is present.

package hostplugininventory

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ServiceName is the Cordis service name (`ctx.pluginInventory`).
const ServiceName = "pluginInventory"

// Namespace is the Remote wire namespace.
const Namespace = "pluginInventory"

// Key resolves the inventory service.
var Key = cordis.NewServiceKey[*PluginInventoryGateway](ServiceName)

// pluginManagerService is the optional profile-management service
// (`ctx.pluginManager`); its presence is what `managementAvailable` reports.
const pluginManagerService = "pluginManager"

// phaseOf maps a kernel fiber state to the wire phase; DISPOSED maps to nil
// (absent), as DSH does.
func phaseOf(state cordis.FiberState) PluginFiberPhase {
	var phase string
	switch state {
	case cordis.Pending:
		phase = PhasePending
	case cordis.Loading:
		phase = PhaseLoading
	case cordis.Active:
		phase = PhaseActive
	case cordis.Failed:
		phase = PhaseFailed
	case cordis.Unloading:
		phase = PhaseUnloading
	default: // cordis.Disposed
		return nil
	}
	return &phase
}

// Plugin is the `@deepseek-ai/dsh-host-plugin-inventory` Loader row; DSH's
// plugin is the service class itself, so its plugin name is the class name.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "PluginInventoryGateway" }

// Inject is DSH `static inject = ['loader']`.
func (*Plugin) Inject() []string { return []string{"loader"} }

// Activate provides the service and registers the read-only Remote method.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service := &PluginInventoryGateway{ctx: ctx}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, pluginInventoryMethods...)
	return err
}

// noArgs is the empty wire argument list of `pluginInventory/list`.
type noArgs struct{}

// PluginInventoryGateway is the Remote-only service exposing the Loader's
// current non-group entry state.
type PluginInventoryGateway struct {
	ctx cordis.Context
}

// List reads the Loader and the optional preset roster on every call.
func (s *PluginInventoryGateway) List() PluginInventorySnapshot {
	return ReadPluginInventory(s.ctx)
}

// ReadPluginInventory reads current Loader entries and the optional preset
// compositions.
func ReadPluginInventory(ctx cordis.Context) PluginInventorySnapshot {
	packages, _ := cordis.Get(ctx, appboot.PluginPackagesKey)
	snapshot := PluginInventorySnapshot{Entries: readEntries(ctx, packages)}
	if presets, ok := cordis.Get(ctx, agentpresetregistry.Key); ok && presets != nil {
		snapshot.AgentPresets = readAgentPresets(ctx, presets, packages)
	}
	if _, ok := ctx.GetNamed(pluginManagerService); ok {
		available := true
		snapshot.ManagementAvailable = &available
	}
	return snapshot
}

// readEntries projects every non-group Loader entry in Loader order. Display
// metadata comes from the optional `pluginPackages` service, resolved from the
// declaring Loader tree's base; absent metadata is omitted exactly as DSH's own
// optional lookup leaves it.
func readEntries(ctx cordis.Context, packages *appboot.PluginPackages) []PluginInventoryEntry {
	entries := []PluginInventoryEntry{}
	l, ok := ctx.Get(loader.ServiceKey)
	if !ok || l == nil {
		return entries
	}
	for _, entry := range l.Entries() {
		if entry.IsGroup() {
			continue
		}
		item := PluginInventoryEntry{
			EntryID:    entry.ID(),
			ModuleName: entry.Name(),
			Enabled:    !entry.Disabled(),
		}
		if base := entryBaseURL(entry); base != "" {
			item.Meta = metaOf(packages, entry.Name(), base)
		}
		fiber := entry.Fiber()
		if fiber != nil {
			item.FiberPhase = phaseOf(fiber.State())
			if fiber.State() == cordis.Failed {
				item.Diagnostic = failureText(entry)
			}
		}
		entries = append(entries, item)
	}
	return entries
}

// entryBaseURL is the base URL of the tree that declares one entry
// (DSH `entry.parent.tree.ctx.baseUrl`).
func entryBaseURL(entry *loader.Entry) string {
	parent := entry.Parent()
	if parent == nil || parent.Tree == nil {
		return ""
	}
	return parent.Tree.BaseURL()
}

// metaOf reads one module's local display metadata through the package
// service.
func metaOf(packages *appboot.PluginPackages, moduleName, base string) *Meta {
	if packages == nil {
		return nil
	}
	read := packages.MetaOf(moduleName, base)
	if read == nil {
		return nil
	}
	return &Meta{Title: read.Title, Description: read.Description, Icon: read.Icon, Error: read.Error}
}

// failureText is DSH's `(await fiber.await()).message`: the plugin's own
// activation error when the kernel kept it.
func failureText(entry *loader.Entry) string {
	if err := entry.ActivationError(); err != nil {
		return err.Error()
	}
	if fiber := entry.Fiber(); fiber != nil {
		if err := fiber.Error(); err != nil {
			return err.Error()
		}
	}
	return ""
}

// readAgentPresets projects each composed preset's identity and rows. Rows name
// modules from the roster's own base (DSH `ctx.baseUrl`).
func readAgentPresets(
	ctx cordis.Context, presets *agentpresetregistry.AgentPresetRegistry, packages *appboot.PluginPackages,
) []AgentPresetPluginGroup {
	base := ""
	if l, ok := ctx.Get(loader.ServiceKey); ok && l != nil && l.EntryTree != nil {
		base = l.BaseURL()
	}
	compositions := presets.CompositionInventory()
	groups := make([]AgentPresetPluginGroup, 0, len(compositions))
	for _, composition := range compositions {
		rows := make([]AgentPresetPluginRow, 0, len(composition.Rows))
		for _, row := range composition.Rows {
			item := AgentPresetPluginRow{
				EntryID:    row.EntryID,
				ModuleName: row.ModuleName,
				Enabled:    enablementOf(row.Enabled),
				Condition:  row.Condition,
			}
			if base != "" {
				item.Meta = metaOf(packages, row.ModuleName, base)
			}
			if row.FiberState != nil {
				item.FiberPhase = phaseOf(fiberStateOf(*row.FiberState))
			}
			rows = append(rows, item)
		}
		groups = append(groups, AgentPresetPluginGroup{
			ID:        composition.ID,
			Name:      composition.Name,
			IsDefault: composition.IsDefault,
			Broken:    composition.Broken,
			Rows:      rows,
		})
	}
	return groups
}

// enablementOf converts the registry's enablement enum to the wire value
// (`true`, `false`, or `"conditional"`).
func enablementOf(value agentpresetregistry.CompositionRowEnablement) PresetPluginEnablement {
	switch value {
	case agentpresetregistry.RowEnabled:
		return true
	case agentpresetregistry.RowConditional:
		return "conditional"
	}
	return false
}

// fiberStateOf maps a registry fiber state back to the kernel's.
func fiberStateOf(state agentpresetregistry.FiberState) cordis.FiberState {
	switch state {
	case agentpresetregistry.FiberPending:
		return cordis.Pending
	case agentpresetregistry.FiberLoading:
		return cordis.Loading
	case agentpresetregistry.FiberActive:
		return cordis.Active
	case agentpresetregistry.FiberFailed:
		return cordis.Failed
	case agentpresetregistry.FiberUnloading:
		return cordis.Unloading
	}
	return cordis.Disposed
}

// pluginInventoryOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func pluginInventoryOf(inv *gateway.Invocation) *PluginInventoryGateway {
	return gateway.MustReceiver[*PluginInventoryGateway](inv)
}

// pluginInventoryMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var pluginInventoryMethods = []gateway.Method{
	gateway.Unary(Namespace, "list",
		func(inv *gateway.Invocation, _ noArgs) (PluginInventorySnapshot, error) {
			return pluginInventoryOf(inv).List(), nil
		}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, pluginInventoryMethods...) }
