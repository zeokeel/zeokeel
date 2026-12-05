// Port of DSH packages/extensions/plugin-recommendations/src/types.ts.
//
// Fields, recorded data and catalog text of `enable_official_plugin` cards.

package pluginrecommendations

import (
	"encoding/json"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// PluginDetails are the fields the skill asks the model to write in
// `details`: the package name as written in the catalog.
type PluginDetails struct {
	Name string `json:"name"`
}

// PluginPhase is a phase a plugin card records besides the shared
// `dismissed`.
type PluginPhase = string

// Plugin card phases.
const (
	PhaseEnabled        PluginPhase = "enabled"
	PhaseAlreadyEnabled PluginPhase = "already-enabled"
	PhaseFailed         PluginPhase = "failed"
	PhaseUnconfirmed    PluginPhase = "unconfirmed"
)

// PluginData is the data each plugin decision records; profile files own the
// actual configuration.
type PluginData struct {
	// Application is `restart-required` when the saved selection applies only
	// after a restart.
	Application string `json:"application,omitempty"`
	// ErrorCode is the plugin manager error code of a failed change, or
	// `operation-error` when the change was rejected.
	ErrorCode string `json:"errorCode,omitempty"`
	// PendingBuilds are install scripts awaiting the user's permission. This
	// build runs no package manager, so it never records any (see PARITY.md).
	PendingBuilds []string `json:"pendingBuilds,omitempty"`
}

// RecommendationDetails is the card's text, read when it is displayed.
type RecommendationDetails struct {
	// Status is `available`, `installable` or `refused`.
	Status string `json:"status"`
	// Available fields.
	Title       *pm.LocalizedText `json:"title,omitempty"`
	Description *pm.LocalizedText `json:"description,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
	// Connector marks an official connector, whose account the user connects on
	// its Plugins page.
	Connector bool `json:"connector,omitempty"`
	// Refused field.
	Reason string `json:"reason,omitempty"`
}

// Recommendation statuses.
const (
	StatusAvailable   = "available"
	StatusInstallable = "installable"
	StatusRefused     = "refused"
)

// Refusal reasons.
const (
	ReasonUnknown     = "unknown"
	ReasonUnavailable = "unavailable"
	ReasonNotLiveRoot = "not-live-root"
	ReasonClosing     = "closing"
)

// pluginDataOf reads the recorded decision data of one card.
func pluginDataOf(raw json.RawMessage) PluginData {
	if len(raw) == 0 {
		return PluginData{}
	}
	var data PluginData
	if err := json.Unmarshal(raw, &data); err != nil {
		return PluginData{}
	}
	return data
}
