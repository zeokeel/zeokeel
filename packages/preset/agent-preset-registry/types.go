// Port of DSH packages/preset/agent-preset-registry/src/types.ts: client-safe
// payloads owned by the agent-preset domain.

package agentpresetregistry

// BuiltInPresetCopyKey is a dictionary key carrying one shipped preset's
// display copy.
type BuiltInPresetCopyKey string

// Shipped preset copy keys.
const (
	PresetStandardName        BuiltInPresetCopyKey = "presetStandardName"
	PresetStandardDescription BuiltInPresetCopyKey = "presetStandardDescription"
	PresetPtcName             BuiltInPresetCopyKey = "presetPtcName"
	PresetPtcDescription      BuiltInPresetCopyKey = "presetPtcDescription"
	PresetMinimalName         BuiltInPresetCopyKey = "presetMinimalName"
	PresetMinimalDescription  BuiltInPresetCopyKey = "presetMinimalDescription"
	PresetCordisName          BuiltInPresetCopyKey = "presetCordisName"
	PresetCordisDescription   BuiltInPresetCopyKey = "presetCordisDescription"
)

// PresetDisplaySource is the roster fields needed to resolve display copy.
type PresetDisplaySource struct {
	// ID is the stable preset id.
	ID string
	// Name is the unlocalized name published by the preset (nil: none).
	Name *string
	// Description is the unlocalized description published by the preset.
	Description *string
}

// PresetDisplayText is display copy resolved for the active locale.
type PresetDisplayText struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
}

// AgentPresetRow is one declared preset as a client reads it. The wire
// carries every AgentPreset field followed by `isDefault` (DSH
// `{ ...row, isDefault }`), so `order` is present although the TypeScript
// row type does not name it.
type AgentPresetRow struct {
	// ID is the stable identifier; also the label's fallback.
	ID string `json:"id"`
	// Name is the display name the preset published.
	Name *string `json:"name,omitempty"`
	// Description is one sentence on what this preset is for.
	Description *string `json:"description,omitempty"`
	// Order is the declared roster position.
	Order *float64 `json:"order,omitempty"`
	// Broken is why this preset cannot compose a session; absent when it can.
	Broken *string `json:"broken,omitempty"`
	// IsDefault is whether a session naming no preset composes this one.
	IsDefault bool `json:"isDefault"`
}

// AgentPresetRoster is the roster one deployment currently supplies.
type AgentPresetRoster struct {
	// Presets is every current declaration, including activation failures.
	Presets []AgentPresetRow `json:"presets"`
}

// AgentPresetDocument is one preset's declared composition, rendered for
// reading.
type AgentPresetDocument struct {
	// AgentPreset is the preset the composition belongs to.
	AgentPreset string `json:"agentPreset"`
	// Content is the declared child plugin list as entry-list YAML, `!!js`
	// expressions included.
	Content string `json:"content"`
	// Name is the display name the preset published.
	Name *string `json:"name,omitempty"`
	// Description is one sentence on what this preset is for.
	Description *string `json:"description,omitempty"`
}

// Remote error codes (DSH RemoteErrorDetailsMap).
const (
	// ErrNoDefault: the request omitted a preset and the deployment has no
	// default. Details: {available}.
	ErrNoDefault = "agent-preset/no-default"
	// ErrNotFound: no declaration supplies the requested identity. Details:
	// {agentPreset, available}.
	ErrNotFound = "agent-preset/not-found"
	// ErrInvalid: the id is unusable or its composition cannot be installed.
	// Details: {agentPreset, reason}.
	ErrInvalid = "agent-preset/invalid"
	// ErrLocked: the session's conversation has started. Details:
	// {sessionId, agentPreset}.
	ErrLocked = "agent-preset/locked"
)

// EventSelected is the `agent-preset/selected` Cordis event: one session
// committed a different agent preset to its durable log. Args:
// [session.SessionID, string].
const EventSelected = "agent-preset/selected"
