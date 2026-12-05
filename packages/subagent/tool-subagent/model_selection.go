// Port of DSH packages/subagent/tool-subagent/src/model-selection.ts.
//
// Child LLM route selection for the subagent tool.

package toolsubagent

import (
	"context"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// AllowedModelRoute is one exact child LLM route authorized by a user setting.
type AllowedModelRoute struct {
	// Provider is the registered LLM provider id.
	Provider string `json:"provider"`
	// Model is the provider-owned exact model id.
	Model string `json:"model"`
}

// AllowedModelRouteSchema is the schema shared by the Host setting and its
// deployment base.
var AllowedModelRouteSchema = schemastery.Object(
	schemastery.Field("provider", schemastery.String().Min(1).Required()),
	schemastery.Field("model", schemastery.String().Min(1).Required()),
)

// ModelSelectionPolicy is the exact routes the Host setting currently
// authorizes.
type ModelSelectionPolicy struct {
	// Routes are the exact provider/model routes authorized for explicit
	// selection.
	Routes []AllowedModelRoute
}

// ModelRouteKey is the stable identity for one provider/model pair.
func ModelRouteKey(route AllowedModelRoute) string {
	return route.Provider + "\x00" + route.Model
}

// AssertAllowedModelRoutes rejects malformed or duplicate route policy entries
// at a durable or configuration boundary. It fails with
// CodeInvalidModelSelectionSettings.
func AssertAllowedModelRoutes(routes any) ([]AllowedModelRoute, error) {
	list, ok := routes.([]any)
	if !ok {
		if typed, ok := routes.([]AllowedModelRoute); ok {
			list = make([]any, len(typed))
			for i, entry := range typed {
				list[i] = entry
			}
		} else {
			return nil, subagent.NewSubagentError("subagent model selection requires an array of routes",
				subagent.CodeInvalidModelSelectionSettings, nil)
		}
	}
	seen := map[string]struct{}{}
	out := make([]AllowedModelRoute, 0, len(list))
	for _, candidate := range list {
		record, ok := candidate.(map[string]any)
		if !ok {
			if typed, ok := candidate.(AllowedModelRoute); ok {
				record = map[string]any{"provider": typed.Provider, "model": typed.Model}
			}
		}
		provider, _ := record["provider"].(string)
		model, _ := record["model"].(string)
		if record == nil || provider == "" || model == "" {
			return nil, subagent.NewSubagentError("subagent model selection requires non-empty provider and model ids",
				subagent.CodeInvalidModelSelectionSettings, nil)
		}
		route := AllowedModelRoute{Provider: provider, Model: model}
		key := ModelRouteKey(route)
		if _, duplicate := seen[key]; duplicate {
			return nil, subagent.NewSubagentError(
				fmt.Sprintf("subagent model selection repeats route \"%s/%s\"", route.Provider, route.Model),
				subagent.CodeInvalidModelSelectionSettings, nil)
		}
		seen[key] = struct{}{}
		out = append(out, route)
	}
	return out, nil
}

// DelegationModelRequest is the model-facing child LLM route fields.
type DelegationModelRequest struct {
	Provider        string
	Model           string
	ReasoningEffort string
}

// HasText reports whether an optional string tool argument carries a value.
// Some models send `""` for optional fields they leave unset.
func HasText(value string) bool { return value != "" }

// DelegationModelRequestOf reads model-facing route fields from tool arguments,
// treating an empty string as an omitted field.
func DelegationModelRequestOf(args map[string]any) DelegationModelRequest {
	var request DelegationModelRequest
	if value, ok := args["provider"].(string); ok && HasText(value) {
		request.Provider = value
	}
	if value, ok := args["model"].(string); ok && HasText(value) {
		request.Model = value
	}
	if value, ok := args["reasoning_effort"].(string); ok && HasText(value) {
		request.ReasoningEffort = value
	}
	return request
}

// HasDelegationModelRequest reports whether a call explicitly selects any child
// LLM value.
func HasDelegationModelRequest(request DelegationModelRequest) bool {
	return request.Provider != "" || request.Model != "" || request.ReasoningEffort != ""
}

// routeDiscoveryHint is the model-facing pointer to route discovery appended to
// route-selection rejections.
const routeDiscoveryHint = " Call `list_subagent_models`, if available, to see the routes you may select."

// RequestedAgentOptions validates explicit selection against the current Host
// setting and merges it over child defaults. Explicit selection requires both
// provider and model; an omitted effort then uses the selected model's default,
// even when the route is unchanged.
func RequestedAgentOptions(
	configured *agent.AgentOptions,
	request DelegationModelRequest,
	enabled bool,
	policy *ModelSelectionPolicy,
	parentOptions agent.AgentOptions,
) (*agent.AgentOptions, error) {
	if !HasDelegationModelRequest(request) {
		return configured, nil
	}
	if !enabled {
		return nil, subagent.NewSubagentError("child model selection is disabled for this tool instance",
			subagent.CodeModelSelectionDisabled, nil)
	}
	if request.Provider == "" || request.Model == "" {
		hint := "child LLM `provider` and `model` must be supplied together."
		if request.ReasoningEffort != "" {
			hint = "child LLM `reasoning_effort` requires both `provider` and `model`; supply both or omit all three fields."
		}
		return nil, tools.NewToolArgsError([]string{hint + routeDiscoveryHint})
	}
	route := AllowedModelRoute{Provider: request.Provider, Model: request.Model}
	if err := AssertAllowedModelSelection(policy, parentOptions, route); err != nil {
		return nil, err
	}
	resolved := agent.AgentOptions{}
	if configured != nil {
		resolved = *configured
	}
	resolved.Provider = request.Provider
	resolved.Model = request.Model
	// Explicit omission also clears compatible parent effort during child-option
	// merging.
	resolved.ReasoningEffort = llm.ReasoningEffortID(request.ReasoningEffort)
	return &resolved, nil
}

// AssertAllowedModelSelection enforces Host authorization for a complete,
// explicitly selected child route.
func AssertAllowedModelSelection(
	policy *ModelSelectionPolicy,
	parentOptions agent.AgentOptions,
	route AllowedModelRoute,
) error {
	allowed := false
	if policy == nil {
		allowed = route.Provider == parentOptions.Provider && route.Model == parentOptions.Model
	} else {
		for _, candidate := range policy.Routes {
			if candidate.Provider == route.Provider && candidate.Model == route.Model {
				allowed = true
				break
			}
		}
	}
	if allowed {
		return nil
	}
	message := fmt.Sprintf("child LLM route \"%s/%s\" is not allowed by the current subagent model selection setting", route.Provider, route.Model)
	if policy == nil {
		message += "; while subagent model selection is disabled, explicit selection is limited to the parent route"
	}
	return subagent.NewSubagentError(message+"."+routeDiscoveryHint, subagent.CodeModelRouteNotAllowed, nil)
}

// HasConfiguredLlmSelection reports whether configured Agent options require
// route validation before delegation.
func HasConfiguredLlmSelection(options *agent.AgentOptions) bool {
	return options != nil && (options.Provider != "" || options.Model != "" || options.ReasoningEffort != "")
}

// PreflightChildLlmRoute resolves an effective child route through its live
// adapter before the child is created.
func PreflightChildLlmRoute(
	runtime *llm.LlmRuntime,
	parentOptions agent.AgentOptions,
	requested *agent.AgentOptions,
	signal context.Context,
	inheritParentReasoningEffort bool,
) error {
	provider, model := parentOptions.Provider, parentOptions.Model
	var requestedEffort llm.ReasoningEffortID
	if requested != nil {
		if requested.Provider != "" {
			provider = requested.Provider
		}
		if requested.Model != "" {
			model = requested.Model
		}
		requestedEffort = requested.ReasoningEffort
	}
	if provider == "" || model == "" {
		return tools.NewToolContextUnavailableError("cannot select child LLM values without an effective provider and model", nil)
	}
	routeChanged := provider != parentOptions.Provider || model != parentOptions.Model
	effort := requestedEffort
	if effort == "" && inheritParentReasoningEffort && !routeChanged {
		effort = parentOptions.ReasoningEffort
	}
	_, err := runtime.ResolveCallConfig(signal, llm.LlmCallConfig{
		Provider:        provider,
		Model:           model,
		LlmCallControls: llm.LlmCallControls{ReasoningEffort: effort},
	})
	return err
}
