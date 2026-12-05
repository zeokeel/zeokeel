// Port of DSH packages/host/plugin-inventory/src/types.ts.
//
// Wire shapes of the `pluginInventory/list` snapshot. Field spellings and
// optionality are the ones the published Typert client validates
// (@deepseek-ai/dsh-host-plugin-inventory/lib/typert.remote-client.js).

package hostplugininventory

import pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"

// PluginEntryID is the stable Loader-tree identity of one configured plugin
// entry (DSH branded `PluginEntryId`).
type PluginEntryID = string

// PluginFiberPhase is the lifecycle state of an entry's root Fiber, or nil
// when it has no live root Fiber (DSH maps DISPOSED to null).
type PluginFiberPhase = *string

// The wire phase strings DSH publishes.
const (
	PhasePending   = "pending"
	PhaseLoading   = "loading"
	PhaseActive    = "active"
	PhaseFailed    = "failed"
	PhaseUnloading = "unloading"
)

// Meta is PluginLocalizedMeta: local display text, an icon data URL, or a
// metadata diagnostic. Title and Description are optional on the wire: DSH
// omits each when the package declared none.
type Meta struct {
	Title       *pm.LocalizedText `json:"title,omitempty"`
	Description *pm.LocalizedText `json:"description,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	// Error is the unmodified local metadata diagnostic.
	Error string `json:"error,omitempty"`
}

// PluginInventoryEntry is one non-group Loader entry exposed to trusted
// clients.
type PluginInventoryEntry struct {
	// EntryID is the Loader-tree identity of the configured entry.
	EntryID PluginEntryID `json:"entryId"`
	// ModuleName is the exact module specifier imported by the Loader entry.
	ModuleName string `json:"moduleName"`
	// Enabled is the effective Loader enablement, including disabled ancestor
	// groups.
	Enabled bool `json:"enabled"`
	// FiberPhase is the root Fiber's state; nil when there is none.
	FiberPhase PluginFiberPhase `json:"fiberPhase"`
	// Diagnostic is the current startup failure message, absent when this
	// entry has no failed fiber.
	Diagnostic string `json:"diagnostic,omitempty"`
	// Meta is local package display metadata, independent of whether the entry
	// is enabled.
	Meta *Meta `json:"meta,omitempty"`
}

// PresetPluginEnablement is the effective enablement of one preset
// composition row: a literal boolean or `'conditional'` (DSH PresetPluginEnablement).
type PresetPluginEnablement = any

// AgentPresetPluginRow is one plugin row an agent preset's composition names.
type AgentPresetPluginRow struct {
	// EntryID is the composition row id, or nil when the row declares none.
	EntryID *string `json:"entryId"`
	// ModuleName is the module specifier the row names.
	ModuleName string `json:"moduleName"`
	// Enabled is the effective enablement, including disabled ancestor groups.
	Enabled PresetPluginEnablement `json:"enabled"`
	// Condition is the row's own `!!js` disabled expression, when it carries one.
	Condition *string `json:"condition,omitempty"`
	// FiberPhase is the root-fiber phase when the composition is live; nil
	// otherwise.
	FiberPhase PluginFiberPhase `json:"fiberPhase"`
	// Meta is local package display metadata, independent of whether the preset
	// is mounted.
	Meta *Meta `json:"meta,omitempty"`
}

// AgentPresetPluginGroup is one agent preset's identity and flattened
// composition in the inventory.
type AgentPresetPluginGroup struct {
	// ID is the stable preset id.
	ID string `json:"id"`
	// Name is the display name the preset published; nil falls back to the id.
	Name *string `json:"name,omitempty"`
	// IsDefault is whether a session naming no preset composes this one.
	IsDefault bool `json:"isDefault"`
	// Broken is why this preset's composition cannot be read; absent when rows
	// answer.
	Broken *string `json:"broken,omitempty"`
	// Rows are the plugin rows in composition order; empty when the preset is
	// broken.
	Rows []AgentPresetPluginRow `json:"rows"`
}

// PluginInventorySnapshot is the point-in-time inventory returned by the
// plugin inventory Remote. Field order is the order DSH builds the result in.
type PluginInventorySnapshot struct {
	// Entries are the current non-group Loader entries in Loader order.
	Entries []PluginInventoryEntry `json:"entries"`
	// AgentPresets are the per-preset compositions, present only when an
	// agent-preset roster is composed in this deployment.
	AgentPresets []AgentPresetPluginGroup `json:"agentPresets,omitempty"`
	// ManagementAvailable reports whether this Host exposes persistent
	// current-profile management.
	ManagementAvailable *bool `json:"managementAvailable,omitempty"`
}
