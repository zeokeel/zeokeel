// Port of DSH packages/interaction/permission-presets/src/types.ts (and the
// client.ts re-export, which has no Go counterpart).

package permissionpresets

import "github.com/zeokeel/zeokeel/packages/core/session"

// PresetOption is the presentation for an available preset or the derived
// `custom` current value.
type PresetOption struct {
	// Value is the stable option value: a configured preset key, live `auto`,
	// or derived `custom`.
	Value string `json:"value"`
	// Name is the display label.
	Name string `json:"name"`
	// Description is one user-facing sentence on what the value means;
	// omitted when not configured.
	Description *string `json:"description,omitempty"`
}

// PermissionCatalog is the process-level permission catalog. It changes with
// live contributions and is deliberately separate from Session history.
type PermissionCatalog struct {
	// Options is every currently selectable preset, in contribution order.
	Options []PresetOption `json:"options"`
	// DefaultOptions are the configured presets eligible as defaults for
	// future sessions.
	DefaultOptions []PresetOption `json:"defaultOptions"`
	// DefaultPreset is the effective default when the Config field is omitted.
	DefaultPreset string `json:"defaultPreset"`
}

// PermissionSelection is the whole `permissions` Session projection: the
// current durable selection only.
type PermissionSelection struct {
	// CurrentValue is the effective current value: a configured preset key,
	// `auto`, or `custom`.
	CurrentValue string `json:"currentValue"`
}

// PermissionPresetSetRequest is the request of the `permissionPresets/set`
// Remote: switch one live Session to another preset.
type PermissionPresetSetRequest struct {
	// SessionID is the live Session whose knobs the switch writes.
	SessionID session.SessionID `json:"sessionId"`
	// Preset is the preset name to switch to; an unknown name refuses the
	// call without writing.
	Preset string `json:"preset"`
}

// EventCatalogChanged is the payload-free `permission-presets/catalog-changed`
// emit: the selectable process catalog changed; consumers re-read the
// complete catalog.
const EventCatalogChanged = "permission-presets/catalog-changed"

// ProjectionKey is the `permissions` Session projection key.
const ProjectionKey = "permissions"
