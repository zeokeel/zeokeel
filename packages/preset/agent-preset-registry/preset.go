// Port of DSH packages/preset/agent-preset-registry/src/preset.ts: the public
// preset roster row and the selection configuration.

package agentpresetregistry

import (
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// AgentPreset is one declared preset and its current activation failure, if
// any.
type AgentPreset struct {
	ID          string   `json:"id"`
	Name        *string  `json:"name,omitempty"`
	Description *string  `json:"description,omitempty"`
	Order       *float64 `json:"order,omitempty"`
	Broken      *string  `json:"broken,omitempty"`
}

// Config is the registry selection policy.
type Config struct {
	// Default is the deployment default when the caller omits a preset (nil:
	// such a caller fails).
	Default *string `json:"default"`
	// SelectedDefault is the user-selected default, edited through Settings.
	SelectedDefault *cosmokit.Volatile `json:"selectedDefault"`
}

// ConfigSchema is DSH `AgentPresetRegistry.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("default", schemastery.String()),
	schemastery.Field("selectedDefault", schemastery.String().Volatile()),
)
