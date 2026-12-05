// Port of DSH packages/subagent/tool-subagent/src/list-models.ts.
//
// Model-facing discovery of LLM routes available to child Agents.

package toolsubagent

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// registeredProvider resolves one registered provider with a
// model-correctable diagnostic.
func registeredProvider(runtime *llm.LlmRuntime, policy *ModelSelectionPolicy, providerID string) (llm.LlmProviderInfo, error) {
	providers := runtime.ListProviders()
	for _, candidate := range providers {
		if candidate.ID == providerID {
			return candidate, nil
		}
	}
	available := ""
	for _, candidate := range providers {
		for _, route := range policy.Routes {
			if route.Provider == candidate.ID {
				if available != "" {
					available += ", "
				}
				available += candidate.ID
				break
			}
		}
	}
	if available == "" {
		available = "(none)"
	}
	return llm.LlmProviderInfo{}, subagent.NewSubagentError(
		fmt.Sprintf("LLM provider \"%s\" is not registered; available providers: %s", providerID, available),
		subagent.CodeLlmProviderNotFound, nil)
}

// modelLine renders one advertised or resolved model.
func modelLine(provider string, model llm.LlmModelInfo) string {
	line := provider + "/" + model.ID + " — " + model.Name
	if model.Description != "" {
		line += ": " + model.Description
	}
	return line
}

// listSubagentModels reads the requested provider, allowed models, or
// exact-model efforts.
func listSubagentModels(
	ctx cordis.Context,
	request DelegationModelRequest,
	exec *tools.ToolExecution,
) (string, error) {
	if exec.Agent == nil {
		return "", tools.NewToolContextUnavailableError("list_subagent_models requires a calling agent", nil)
	}
	var policy *ModelSelectionPolicy
	if settings, ok := cordis.Get(ctx, ModelSelectionKey); ok && settings != nil {
		if routes, err := settings.AllowedRoutes(); err != nil {
			return "", err
		} else if routes != nil {
			policy = &ModelSelectionPolicy{Routes: routes}
		}
	}
	selectionEnabled := policy != nil
	if policy == nil {
		parent := subagent.ParentAgentOptionsForDelegation(exec.Agent)
		if parent.Provider == "" || parent.Model == "" {
			return "", tools.NewToolContextUnavailableError(
				"cannot discover child LLM routes without a parent provider and model", nil)
		}
		policy = &ModelSelectionPolicy{Routes: []AllowedModelRoute{{Provider: parent.Provider, Model: parent.Model}}}
	}
	signal := exec.Signal
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return "", tools.NewToolContextUnavailableError(
			"cannot discover child LLM routes because the `llm` service is unavailable", nil)
	}
	if request.Model != "" && request.Provider == "" {
		return "", tools.NewToolArgsError([]string{"`model` requires `provider`"})
	}
	if request.Provider == "" {
		lines := []string{}
		for _, provider := range runtime.ListProviders() {
			for _, route := range policy.Routes {
				if route.Provider == provider.ID {
					lines = append(lines, provider.ID+" — "+provider.Name)
					break
				}
			}
		}
		if len(lines) == 0 {
			return "(no LLM providers)", nil
		}
		return joinLines(lines), nil
	}
	allowedRoutes := []AllowedModelRoute{}
	for _, route := range policy.Routes {
		if route.Provider == request.Provider {
			allowedRoutes = append(allowedRoutes, route)
		}
	}
	if len(allowedRoutes) == 0 {
		return "", subagent.NewSubagentError(
			fmt.Sprintf("LLM provider \"%s\" is not allowed by the current subagent model selection setting", request.Provider),
			subagent.CodeModelRouteNotAllowed, nil)
	}
	provider, err := registeredProvider(runtime, policy, request.Provider)
	if err != nil {
		return "", err
	}
	if request.Model == "" {
		var models []llm.LlmModelInfo
		if selectionEnabled {
			listed, err := runtime.ListModels(provider.ID)
			if err != nil {
				return "", err
			}
			for _, model := range listed {
				for _, route := range allowedRoutes {
					if route.Model == model.ID {
						models = append(models, model)
						break
					}
				}
			}
		} else {
			resolved, err := runtime.ResolveModelInfo(signal, provider.ID, allowedRoutes[0].Model)
			if err != nil {
				return "", err
			}
			models = append(models, resolved.LlmModelInfo)
		}
		if abortedErr := cancelled(signal); abortedErr != nil {
			return "", abortedErr
		}
		if len(models) == 0 {
			return "(no advertised models for " + provider.ID + ")", nil
		}
		lines := make([]string, 0, len(models))
		for _, model := range models {
			lines = append(lines, modelLine(provider.ID, model))
		}
		return joinLines(lines), nil
	}
	allowedModel := false
	for _, route := range allowedRoutes {
		if route.Model == request.Model {
			allowedModel = true
			break
		}
	}
	if !allowedModel {
		return "", subagent.NewSubagentError(
			fmt.Sprintf("child LLM route \"%s/%s\" is not allowed by the current subagent model selection setting", provider.ID, request.Model),
			subagent.CodeModelRouteNotAllowed, nil)
	}
	resolved, err := runtime.ResolveModelInfo(signal, provider.ID, request.Model)
	if err != nil {
		return "", err
	}
	effortLines := []string{}
	if resolved.Reasoning != nil {
		for _, effort := range resolved.Reasoning.Efforts {
			line := string(effort.ID)
			if resolved.Reasoning.DefaultEffort == effort.ID {
				line += " (default)"
			}
			line += " — " + effort.Name
			if effort.Description != "" {
				line += ": " + effort.Description
			}
			effortLines = append(effortLines, line)
		}
	}
	if len(effortLines) == 0 {
		effortLines = []string{"(no advertised reasoning efforts)"}
	}
	return modelLine(provider.ID, resolved.LlmModelInfo) + "\nReasoning efforts:\n" + joinLines(effortLines), nil
}

// RegisterListSubagentModels registers discovery of the child models the Host
// setting authorizes.
func RegisterListSubagentModels(ctx cordis.Context) error {
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "list_subagent_models",
		Description: "Inspect the routes available for explicit subagent model selection. No arguments: authorized providers. " +
			"`provider`: that provider's authorized models. `provider` + `model`: that model and its reasoning efforts.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("provider", tools.ValueSchemaSpec{Type: tools.SchemaString, Description: "Provider id from the no-argument listing."}),
			tools.Prop("model", tools.ValueSchemaSpec{Type: tools.SchemaString, Description: "Exact model id; requires provider."}),
		},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: tools.SchemaString},
			Render: func(_ map[string]any, result string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(result)}
			},
		},
		IsConcurrencySafe: func(map[string]any) bool { return true },
		Execute: func(args map[string]any, exec *tools.ToolExecution) (string, error) {
			return listSubagentModels(ctx, DelegationModelRequestOf(args), exec)
		},
	})
	if err != nil {
		return err
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return fmt.Errorf("tool-subagent: the tools service is unavailable")
	}
	_, err = service.Register(ctx, definition)
	return err
}

// cancelled reports a cancellation error when the signal fired.
func cancelled(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return subagent.NewSubagentError("the operation was cancelled", subagent.CodeCancelled, nil)
	}
	return nil
}

// joinLines joins lines with "\n".
func joinLines(lines []string) string {
	out := ""
	for i, line := range lines {
		if i > 0 {
			out += "\n"
		}
		out += line
	}
	return out
}
