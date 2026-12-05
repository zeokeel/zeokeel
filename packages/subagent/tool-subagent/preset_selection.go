// Port of DSH packages/subagent/tool-subagent/src/preset-selection.ts.
//
// Deployment-owned preset choices for one delegation tool.

package toolsubagent

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// PresetSelectionConfig is the optional default and model-selectable preset
// ids for a spawn tool.
type PresetSelectionConfig struct {
	// AgentPreset is the default independent preset ("" inherits the parent
	// when the model makes no selection).
	AgentPreset string
	// AllowedAgentPresets is the non-empty allowlist exposing agent_preset to
	// the model (nil disables model selection).
	AllowedAgentPresets []string
}

// PresetSelectionRequest is untrusted preset selection from model/tool JSON.
type PresetSelectionRequest struct {
	AgentPreset any
}

// SubagentPresetSelection validates configured choices and resolves model input
// against the allowlist.
type SubagentPresetSelection struct {
	config PresetSelectionConfig
}

// NewSubagentPresetSelection builds the selection and validates the configured
// allowlist.
func NewSubagentPresetSelection(config PresetSelectionConfig) (*SubagentPresetSelection, error) {
	if config.AllowedAgentPresets != nil {
		seen := map[string]struct{}{}
		for _, preset := range config.AllowedAgentPresets {
			if _, duplicate := seen[preset]; duplicate {
				return nil, fmt.Errorf("tool-subagent: allowedAgentPresets contains duplicate preset ids")
			}
			seen[preset] = struct{}{}
		}
		if config.AgentPreset != "" {
			if _, listed := seen[config.AgentPreset]; !listed {
				return nil, fmt.Errorf("tool-subagent: agentPreset must be included in allowedAgentPresets")
			}
		}
	}
	return &SubagentPresetSelection{config: config}, nil
}

// Configured reports whether this tool requires the preset service and an
// independently composing provider.
func (s *SubagentPresetSelection) Configured() bool {
	return s.config.AgentPreset != "" || s.config.AllowedAgentPresets != nil
}

// Choices are the preset ids advertised in the model parameter.
func (s *SubagentPresetSelection) Choices() []string { return s.config.AllowedAgentPresets }

// Description is the model-visible selection and default guidance.
func (s *SubagentPresetSelection) Description() string {
	fallback := "Omit to inherit the parent agent's current preset."
	if s.config.AgentPreset != "" {
		fallback = "Omit to use " + s.config.AgentPreset + "."
	}
	return "Agent preset for this child. " + fallback
}

// AssertProvider rejects independent selection for providers that inherit
// conversation history or lack support.
func (s *SubagentPresetSelection) AssertProvider(provider subagent.Provider) error {
	if s.Configured() && (!provider.Capabilities().AgentPreset || provider.InheritsParentContext()) {
		return fmt.Errorf("tool-subagent: provider %q does not support independent agent preset selection", provider.Name())
	}
	return nil
}

// Resolve validates model input and applies the deployment default. It returns
// "" to inherit the parent.
func (s *SubagentPresetSelection) Resolve(request PresetSelectionRequest) (string, error) {
	if request.AgentPreset == nil {
		return s.config.AgentPreset, nil
	}
	if s.Choices() == nil {
		return "", subagent.NewSubagentError("agent_preset selection is disabled for this tool instance",
			subagent.CodePresetSelectionDisabled, nil)
	}
	id, ok := request.AgentPreset.(string)
	if !ok {
		return "", subagent.NewSubagentError("agent_preset must be one of: "+joinChoices(s.Choices()),
			subagent.CodePresetNotAllowed, nil)
	}
	for _, choice := range s.Choices() {
		if choice == id {
			return id, nil
		}
	}
	return "", subagent.NewSubagentError("agent_preset must be one of: "+joinChoices(s.Choices()),
		subagent.CodePresetNotAllowed, nil)
}

// joinChoices renders one allowlist for a model-facing message.
func joinChoices(choices []string) string {
	out := ""
	for i, choice := range choices {
		if i > 0 {
			out += ", "
		}
		out += choice
	}
	return out
}
