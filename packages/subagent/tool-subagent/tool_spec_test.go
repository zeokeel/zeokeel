// Ports further cases of the DSH tool-subagent suite
// (`model-selection.spec.ts`, `preset-selection.spec.ts`, `list-models.spec.ts`,
// `model-selection-settings.spec.ts`, `tool-subagent.spec.ts`,
// `depth-context.spec.ts`) that the first port left out: route-policy
// validation, preset gating, discovery registration, and the schema a disabled
// tool exposes.

package toolsubagent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
)

// schemaProperties lists the declared parameter names of one tool definition.
func schemaProperties(t *testing.T, definition *tools.ToolDefinition) []string {
	t.Helper()
	if definition == nil {
		t.Fatal("tool definition is missing")
	}
	names := []string{}
	for key := range parameterNames(definition.ToolSchema.Parameters) {
		names = append(names, key)
	}
	return names
}

// parameterNames decodes the parameter object's property names.
func parameterNames(raw []byte) map[string]struct{} {
	names := map[string]struct{}{}
	schema, err := tools.AssertObjectJsonSchema(raw)
	if err != nil || schema == nil {
		return names
	}
	for _, property := range schema.Properties {
		names[property.Name] = struct{}{}
	}
	return names
}

// hasProperty reports whether a tool declares one parameter.
func hasProperty(t *testing.T, definition *tools.ToolDefinition, name string) bool {
	t.Helper()
	_, ok := parameterNames(definition.ToolSchema.Parameters)[name]
	return ok
}

// TestDelegationToolHidesRouteFieldsWhenSelectionIsDisabled proves the default
// tool exposes no model-selection argument.
func TestDelegationToolHidesRouteFieldsWhenSelectionIsDisabled(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	definition := h.tool(t, "subagent")
	if definition == nil {
		t.Fatal("the delegation tool must be registered")
	}
	for _, hidden := range []string{"provider", "model", "reasoning_effort"} {
		if hasProperty(t, definition, hidden) {
			t.Fatalf("disabled model selection exposed %q: %v", hidden, schemaProperties(t, definition))
		}
	}
	for _, required := range []string{"description", "prompt"} {
		if !hasProperty(t, definition, required) {
			t.Fatalf("missing parameter %q: %v", required, schemaProperties(t, definition))
		}
	}
}

// TestDelegationToolExposesRouteFieldsWhenSelectionIsEnabled proves enabling
// model selection adds the three route arguments.
func TestDelegationToolExposesRouteFieldsWhenSelectionIsEnabled(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn", "modelSelection": true})
	definition := h.tool(t, "subagent")
	for _, visible := range []string{"provider", "model", "reasoning_effort"} {
		if !hasProperty(t, definition, visible) {
			t.Fatalf("enabled model selection hid %q: %v", visible, schemaProperties(t, definition))
		}
	}
}

// TestDiscoveryToolIsRegisteredOnlyWhenConfigured proves the discovery tool is
// independent of model selection.
func TestDiscoveryToolIsRegisteredOnlyWhenConfigured(t *testing.T) {
	off := compose(t, map[string]any{"provider": "spawn"})
	if off.tool(t, "list_subagent_models") != nil {
		t.Fatal("discovery must be off by default")
	}
	on := compose(t, map[string]any{"provider": "spawn", "modelDiscovery": true})
	if on.tool(t, "list_subagent_models") == nil {
		t.Fatal("configured discovery must register list_subagent_models")
	}
}

// TestAllowedModelRoutesRejectsMalformedPolicy proves the durable/config
// boundary checks.
func TestAllowedModelRoutesRejectsMalformedPolicy(t *testing.T) {
	if _, err := toolsubagent.AssertAllowedModelRoutes("nope"); err == nil ||
		!isSubagentCode(err, subagent.CodeInvalidModelSelectionSettings) {
		t.Fatalf("a non-array policy must be rejected: %v", err)
	}
	if _, err := toolsubagent.AssertAllowedModelRoutes([]any{map[string]any{"provider": "", "model": "m"}}); err == nil ||
		!isSubagentCode(err, subagent.CodeInvalidModelSelectionSettings) {
		t.Fatalf("an empty provider must be rejected: %v", err)
	}
	duplicate := []any{
		map[string]any{"provider": "p", "model": "m"},
		map[string]any{"provider": "p", "model": "m"},
	}
	if _, err := toolsubagent.AssertAllowedModelRoutes(duplicate); err == nil ||
		!isSubagentCode(err, subagent.CodeInvalidModelSelectionSettings) {
		t.Fatalf("a duplicate route must be rejected: %v", err)
	}
	routes, err := toolsubagent.AssertAllowedModelRoutes([]any{map[string]any{"provider": "p", "model": "m"}})
	if err != nil || len(routes) != 1 || routes[0].Provider != "p" || routes[0].Model != "m" {
		t.Fatalf("routes = %+v, %v", routes, err)
	}
}

// isSubagentCode reports whether err carries one subagent error code.
func isSubagentCode(err error, code string) bool {
	for err != nil {
		if typed, ok := err.(*subagent.SubagentError); ok {
			return typed.Code == code
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// TestAssertAllowedModelSelectionPinsTheParentRouteWhenDisabled proves the
// disabled policy still accepts the parent route and rejects others.
func TestAssertAllowedModelSelectionPinsTheParentRouteWhenDisabled(t *testing.T) {
	parent := agent.AgentOptions{Provider: "test", Model: "m1"}
	if err := toolsubagent.AssertAllowedModelSelection(nil, parent, toolsubagent.AllowedModelRoute{Provider: "test", Model: "m1"}); err != nil {
		t.Fatalf("the parent route must be allowed: %v", err)
	}
	err := toolsubagent.AssertAllowedModelSelection(nil, parent, toolsubagent.AllowedModelRoute{Provider: "test", Model: "m2"})
	if err == nil || !isSubagentCode(err, subagent.CodeModelRouteNotAllowed) {
		t.Fatalf("another route must be refused: %v", err)
	}
	if !strings.Contains(err.Error(), "list_subagent_models") && !strings.Contains(err.Error(), "explicit selection is limited to the parent route") {
		t.Fatalf("the refusal must explain the policy: %v", err)
	}
	policy := &toolsubagent.ModelSelectionPolicy{Routes: []toolsubagent.AllowedModelRoute{{Provider: "test", Model: "m2"}}}
	if err := toolsubagent.AssertAllowedModelSelection(policy, parent, toolsubagent.AllowedModelRoute{Provider: "test", Model: "m2"}); err != nil {
		t.Fatalf("an allowed route must pass: %v", err)
	}
	if err := toolsubagent.AssertAllowedModelSelection(policy, parent, toolsubagent.AllowedModelRoute{Provider: "test", Model: "m1"}); err == nil {
		t.Fatal("a route outside the policy must be refused")
	}
}

// TestPresetSelectionAllowlist proves configured and model-requested preset
// choices.
func TestPresetSelectionAllowlistPolicy(t *testing.T) {
	selection, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{
		AgentPreset: "reviewer", AllowedAgentPresets: []string{"reviewer", "planner"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !selection.Configured() {
		t.Fatal("a configured default counts as configured")
	}
	if id, err := selection.Resolve(toolsubagent.PresetSelectionRequest{}); err != nil || id != "reviewer" {
		t.Fatalf("default = %q, %v", id, err)
	}
	if id, err := selection.Resolve(toolsubagent.PresetSelectionRequest{AgentPreset: "planner"}); err != nil || id != "planner" {
		t.Fatalf("listed preset = %q, %v", id, err)
	}
	if _, err := selection.Resolve(toolsubagent.PresetSelectionRequest{AgentPreset: "other"}); err == nil ||
		!isSubagentCode(err, subagent.CodePresetNotAllowed) {
		t.Fatalf("an unlisted preset must be refused: %v", err)
	}
	if _, err := selection.Resolve(toolsubagent.PresetSelectionRequest{AgentPreset: 7}); err == nil ||
		!isSubagentCode(err, subagent.CodePresetNotAllowed) {
		t.Fatalf("a non-string preset must be refused: %v", err)
	}
	// Without an allowlist, selection is disabled for the model.
	plain, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Configured() {
		t.Fatal("an unconfigured selection is not configured")
	}
	if _, err := plain.Resolve(toolsubagent.PresetSelectionRequest{AgentPreset: "x"}); err == nil ||
		!isSubagentCode(err, subagent.CodePresetSelectionDisabled) {
		t.Fatalf("selection must be disabled: %v", err)
	}
	if id, err := plain.Resolve(toolsubagent.PresetSelectionRequest{}); err != nil || id != "" {
		t.Fatalf("omitted selection inherits the parent: %q, %v", id, err)
	}
}

// TestPresetConfigValidation proves the configured allowlist checks.
func TestPresetConfigValidation(t *testing.T) {
	if _, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{
		AllowedAgentPresets: []string{"a", "a"},
	}); err == nil {
		t.Fatal("a duplicate allowlist entry must be rejected")
	}
	if _, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{
		AgentPreset: "outside", AllowedAgentPresets: []string{"a"},
	}); err == nil {
		t.Fatal("a default outside the allowlist must be rejected")
	}
}

// TestPresetSelectionRequiresACapableProvider proves a provider that inherits
// parent context cannot take an independent preset.
func TestPresetSelectionRequiresACapableProvider(t *testing.T) {
	selection, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{AgentPreset: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := selection.AssertProvider(&stubProvider{name: "forkish", preset: false, inherits: true}); err == nil {
		t.Fatal("an inheriting provider must be refused")
	}
	if err := selection.AssertProvider(&stubProvider{name: "spawn", preset: true}); err != nil {
		t.Fatalf("a capable provider must pass: %v", err)
	}
	// An unconfigured selection imposes no provider requirement.
	plain, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.AssertProvider(&stubProvider{name: "forkish", preset: false, inherits: true}); err != nil {
		t.Fatalf("an unconfigured selection must not restrict providers: %v", err)
	}
}

// stubProvider is one provider whose capabilities the test chooses.
type stubProvider struct {
	name     string
	preset   bool
	inherits bool
}

// Name implements subagent.Provider.
func (p *stubProvider) Name() string { return p.name }

// Capabilities implements subagent.Provider.
func (p *stubProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentPreset: p.preset, AgentOptions: true, OutputSchema: true, DepthLimit: true}
}

// InheritsParentContext implements subagent.Provider.
func (p *stubProvider) InheritsParentContext() bool { return p.inherits }

// PrepareContinuable implements subagent.ProviderContinuable.
func (p *stubProvider) PrepareContinuable(subagent.ContinuableCreateRequest) (subagent.ContinuableCreateSpec, error) {
	return subagent.ContinuableCreateSpec{}, nil
}

// TestRequestedAgentOptionsClearsCompatibleEffort proves an explicit omission
// clears a compatible parent effort.
func TestRequestedAgentOptionsClearsCompatibleEffort(t *testing.T) {
	parent := &agent.AgentOptions{Provider: "test", Model: "m1", ReasoningEffort: llm.ReasoningEffortID("high")}
	request := toolsubagent.DelegationModelRequest{Provider: "test", Model: "m2"}
	policy := &toolsubagent.ModelSelectionPolicy{Routes: []toolsubagent.AllowedModelRoute{{Provider: "test", Model: "m2"}}}
	resolved, err := toolsubagent.RequestedAgentOptions(parent, request, true, policy, *parent)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolved == nil || resolved.Model != "m2" || resolved.ReasoningEffort != "" {
		t.Fatalf("resolved = %+v", resolved)
	}
	// No explicit request keeps the parent route untouched.
	if resolved, err := toolsubagent.RequestedAgentOptions(parent, toolsubagent.DelegationModelRequest{}, true, nil, *parent); err != nil || resolved != parent {
		t.Fatalf("an empty request keeps the configured options: %+v, %v", resolved, err)
	}
	// A route outside the disabled policy is refused before any child exists.
	if _, err := toolsubagent.RequestedAgentOptions(parent, toolsubagent.DelegationModelRequest{Provider: "test", Model: "other"}, true, nil, *parent); err == nil ||
		!isSubagentCode(err, subagent.CodeModelRouteNotAllowed) {
		t.Fatalf("an unauthorized route must be refused: %v", err)
	}
	// A partial request is an argument error with the discovery hint.
	if _, err := toolsubagent.RequestedAgentOptions(parent, toolsubagent.DelegationModelRequest{Model: "m2"}, true, nil, *parent); err == nil {
		t.Fatal("a partial route must be refused")
	}
}

// TestHasDelegationModelRequestIgnoresEmptyStrings proves empty model fields
// count as omitted.
func TestHasDelegationModelRequestIgnoresEmptyStrings(t *testing.T) {
	if toolsubagent.HasDelegationModelRequest(toolsubagent.DelegationModelRequest{Provider: "", Model: "", ReasoningEffort: ""}) {
		t.Fatal("empty fields are omitted")
	}
	if !toolsubagent.HasDelegationModelRequest(toolsubagent.DelegationModelRequest{Model: "m"}) {
		t.Fatal("a model field is a request")
	}
}

// TestPreflightRequiresAnEffectiveRoute proves route resolution failures happen
// before any child exists.
func TestPreflightRequiresAnEffectiveRoute(t *testing.T) {
	err := toolsubagent.PreflightChildLlmRoute(nil, agent.AgentOptions{}, nil, context.Background(), false)
	if err == nil || !strings.Contains(err.Error(), "effective provider and model") {
		t.Fatalf("error = %v", err)
	}
}

// TestResolveMaxDepthKeepsProviderManagedMeaning proves the depth policy
// resolution used by the delegation tool.
func TestResolveMaxDepthKeepsProviderManagedMeaning(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn", "maxDepth": 2})
	provider, ok := h.runtime.GetProvider("spawn")
	if !ok {
		t.Fatal("the spawn provider is not registered")
	}
	cap := 2
	resolved, err := h.runtime.ResolveMaxDepth(&cap, false)
	if err != nil || resolved == nil || *resolved != 2 {
		t.Fatalf("numeric cap = %v, %v", resolved, err)
	}
	providerManaged, err := h.runtime.ResolveMaxDepth(nil, true)
	if err != nil || providerManaged != nil {
		t.Fatalf("provider-managed must send no cap: %v, %v", providerManaged, err)
	}
	if provider.Name() != "spawn" {
		t.Fatalf("provider = %q", provider.Name())
	}
}
