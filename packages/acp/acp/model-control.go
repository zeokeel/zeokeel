// Port of DSH packages/acp/acp/src/model-control.ts.
//
// Standard ACP session configuration over one Agent's model selection.

package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const (
	modelConfigID     = "model"
	reasoningConfigID = "reasoning_effort"
	// The empty opaque ACP value is a disjoint provider-default choice, because
	// DSH reasoning effort ids are non-empty.
	providerDefaultReasoningValue = ""
)

// SessionConfigSelectOption is a possible value for a session configuration
// option.
type SessionConfigSelectOption struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SessionConfigSelectGroup is a group of possible values for a session
// configuration option.
type SessionConfigSelectGroup struct {
	Group   string                      `json:"group"`
	Name    string                      `json:"name"`
	Options []SessionConfigSelectOption `json:"options"`
}

// SessionConfigOption is a session configuration option selector and its current
// state (the ACP `select` variant).
type SessionConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category,omitempty"`
	Type         string `json:"type"`
	CurrentValue string `json:"currentValue"`
	Options      any    `json:"options"`
}

// AcpModelConfigError is a caller-correctable session configuration failure.
type AcpModelConfigError struct{ Message string }

// Error implements error.
func (e *AcpModelConfigError) Error() string { return e.Message }

type modelChoice struct {
	selection agent.ModelSelection
	value     string
}

type configState struct {
	choices map[string]agent.ModelSelection
	options []SessionConfigOption
}

// AcpModelControl projects and mutates one Agent's provider/model/reasoning
// selection through ACP config options. The Session's recorded model selection is
// the only state; a change applies from the Agent's next model step.
type AcpModelControl struct {
	runtime     *llm.LlmRuntime
	model       agent.Model
	mu          sync.Mutex
	hasResolved bool
}

// NewAcpModelControl builds the projection over the runtime and agent model
// accessor.
func NewAcpModelControl(runtime *llm.LlmRuntime, model agent.Model) *AcpModelControl {
	return &AcpModelControl{runtime: runtime, model: model}
}

// Options returns the complete standard config-option state after prior
// mutations settle.
func (c *AcpModelControl) Options(signal context.Context) ([]SessionConfigOption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, err := c.state(signal)
	if err != nil {
		return nil, err
	}
	return state.options, nil
}

// Set sets one advertised option and returns the complete resulting option
// state.
func (c *AcpModelControl) Set(configID string, value any, signal context.Context) ([]SessionConfigOption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	text, ok := value.(string)
	if !ok {
		return nil, &AcpModelConfigError{Message: configID + " requires a select value"}
	}
	current := c.model.Current()
	if current == nil {
		return nil, &AcpModelConfigError{Message: "this session has no model selection"}
	}
	switch configID {
	case modelConfigID:
		state, err := c.state(signal)
		if err != nil {
			return nil, err
		}
		selected, ok := state.choices[text]
		if !ok {
			return nil, &AcpModelConfigError{Message: "unknown model option: " + text}
		}
		resolved, err := c.resolveSelection(signal, selected)
		if err != nil {
			return nil, err
		}
		if err := c.model.Select(resolved); err != nil {
			return nil, &AcpModelConfigError{Message: err.Error()}
		}
	case reasoningConfigID:
		info, err := c.runtime.ResolveModelInfo(signal, current.Provider, current.Model)
		if err != nil {
			return nil, &AcpModelConfigError{Message: err.Error()}
		}
		providerDefault := text == providerDefaultReasoningValue && info.Reasoning != nil &&
			info.Reasoning.DefaultEffort == ""
		known := false
		if info.Reasoning != nil {
			for _, effort := range info.Reasoning.Efforts {
				if string(effort.ID) == text {
					known = true
					break
				}
			}
		}
		if info.Reasoning == nil || (!providerDefault && !known) {
			return nil, &AcpModelConfigError{Message: fmt.Sprintf(
				"unknown reasoning effort for %s/%s: %s", current.Provider, current.Model, text)}
		}
		selection := agent.ModelSelection{Provider: current.Provider, Model: current.Model}
		if !providerDefault {
			selection.ReasoningEffort = llm.ReasoningEffortID(text)
		}
		resolved, err := c.resolveSelection(signal, selection)
		if err != nil {
			return nil, err
		}
		if err := c.model.Select(resolved); err != nil {
			return nil, &AcpModelConfigError{Message: err.Error()}
		}
	default:
		return nil, &AcpModelConfigError{Message: "unknown session config option: " + configID}
	}
	state, err := c.state(signal)
	if err != nil {
		return nil, err
	}
	return state.options, nil
}

// state builds detached model choices and the dependent reasoning option.
func (c *AcpModelControl) state(signal context.Context) (configState, error) {
	selected := c.model.Current()
	if selected == nil {
		return configState{choices: map[string]agent.ModelSelection{}}, nil
	}
	resolved, err := c.resolveSelection(signal, *selected)
	routeAvailable := true
	if err != nil {
		if !c.hasResolved {
			return configState{}, &AcpModelConfigError{Message: err.Error()}
		}
		resolved = *selected
		routeAvailable = false
	} else {
		c.hasResolved = true
	}
	choices := map[string]agent.ModelSelection{}
	groups := make([]SessionConfigSelectGroup, 0, len(c.runtime.ListProviders()))
	for _, provider := range c.runtime.ListProviders() {
		models, listErr := c.runtime.ListModels(provider.ID)
		entries := make([]SessionConfigSelectOption, 0, len(models))
		if listErr == nil {
			for _, model := range models {
				value := modelValue(provider.ID, model.ID)
				choices[value] = agent.ModelSelection{Provider: provider.ID, Model: model.ID}
				entries = append(entries, SessionConfigSelectOption{
					Value: value, Name: model.Name, Description: model.Description,
				})
			}
		}
		groups = append(groups, SessionConfigSelectGroup{
			Group: provider.ID, Name: provider.Name, Options: entries,
		})
	}
	currentValue := modelValue(resolved.Provider, resolved.Model)
	if _, ok := choices[currentValue]; !ok {
		choices[currentValue] = agent.ModelSelection{Provider: resolved.Provider, Model: resolved.Model}
		found := false
		for index := range groups {
			if groups[index].Group == resolved.Provider {
				groups[index].Options = append([]SessionConfigSelectOption{{
					Value: currentValue, Name: resolved.Model,
				}}, groups[index].Options...)
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, SessionConfigSelectGroup{
				Group: resolved.Provider, Name: resolved.Provider,
				Options: []SessionConfigSelectOption{{Value: currentValue, Name: resolved.Model}},
			})
		}
	}
	visible := make([]SessionConfigSelectGroup, 0, len(groups))
	for _, group := range groups {
		if len(group.Options) > 0 {
			visible = append(visible, group)
		}
	}
	options := []SessionConfigOption{{
		ID: modelConfigID, Name: "Model", Category: "model", Type: "select",
		CurrentValue: currentValue, Options: visible,
	}}
	var info *llm.LlmResolvedModelInfo
	if routeAvailable {
		resolvedInfo, infoErr := c.runtime.ResolveModelInfo(signal, resolved.Provider, resolved.Model)
		if infoErr == nil {
			info = &resolvedInfo
		}
	}
	if info != nil && info.Reasoning != nil {
		effortOptions := make([]SessionConfigSelectOption, 0, len(info.Reasoning.Efforts)+1)
		if info.Reasoning.DefaultEffort == "" {
			effortOptions = append(effortOptions, SessionConfigSelectOption{
				Value: providerDefaultReasoningValue, Name: "Provider default",
			})
		}
		for _, effort := range info.Reasoning.Efforts {
			effortOptions = append(effortOptions, SessionConfigSelectOption{
				Value: string(effort.ID), Name: effort.Name, Description: effort.Description,
			})
		}
		currentEffort := providerDefaultReasoningValue
		if resolved.ReasoningEffort != "" {
			currentEffort = string(resolved.ReasoningEffort)
		}
		options = append(options, SessionConfigOption{
			ID: reasoningConfigID, Name: "Reasoning effort", Category: "thought_level", Type: "select",
			CurrentValue: currentEffort, Options: effortOptions,
		})
	}
	return configState{choices: choices, options: options}, nil
}

// resolveSelection validates an exact route and retains only Agent-owned
// selection fields.
func (c *AcpModelControl) resolveSelection(signal context.Context, selection agent.ModelSelection) (agent.ModelSelection, error) {
	resolved, err := c.runtime.ResolveCallConfig(signal, llm.LlmCallConfig{
		Provider:        selection.Provider,
		Model:           selection.Model,
		LlmCallControls: llm.LlmCallControls{ReasoningEffort: selection.ReasoningEffort},
	})
	if err != nil {
		return agent.ModelSelection{}, err
	}
	return agent.ModelSelection{
		Provider: resolved.Provider, Model: resolved.Model, ReasoningEffort: resolved.ReasoningEffort,
	}, nil
}

// modelValue is the opaque ACP selector value carrying the full route identity.
func modelValue(provider, model string) string {
	encoded, err := json.Marshal([]string{provider, model})
	if err != nil {
		return provider + "/" + model
	}
	return string(encoded)
}
