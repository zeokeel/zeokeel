// Port of DSH packages/acp/acp/tests/model-control.spec.ts.
//
// Standard ACP session configuration over one Agent's model selection.

package acp

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// stubModel is one Agent's mutable model selection.
type stubModel struct {
	selection *agent.ModelSelection
}

// Current implements agent.Model.
func (m *stubModel) Current() *agent.ModelSelection {
	if m.selection == nil {
		return nil
	}
	copied := *m.selection
	return &copied
}

// Select implements agent.Model.
func (m *stubModel) Select(selection agent.ModelSelection) error {
	m.selection = &selection
	return nil
}

// newModelControl builds a control over the harness runtime and a stub model.
func newModelControl(t *testing.T, h *acpHarness, selection *agent.ModelSelection) (*AcpModelControl, *stubModel) {
	t.Helper()
	runtime, ok := cordis.Get(h.root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("the llm service is not mounted")
	}
	model := &stubModel{selection: selection}
	return NewAcpModelControl(runtime, model), model
}

// TestModelControlRepresentsAnAbsentRouteAndValidatesValueTypes is DSH's
// `represents an absent route and validates value types before mutation`.
func TestModelControlRepresentsAnAbsentRouteAndValidatesValueTypes(t *testing.T) {
	h := newACPHarness(t, harnessOptions{})
	control, _ := newModelControl(t, h, nil)

	options, err := control.Options(context.Background())
	if err != nil {
		t.Fatalf("options: %v", err)
	}
	if len(options) != 0 {
		t.Fatalf("options = %+v", options)
	}
	_, err = control.Set("model", 42, context.Background())
	var configError *AcpModelConfigError
	if !errorsAs(err, &configError) || configError.Message != "model requires a select value" {
		t.Fatalf("value type error = %v", err)
	}
	_, err = control.Set("model", `["mock","mock"]`, context.Background())
	if !errorsAs(err, &configError) || configError.Message != "this session has no model selection" {
		t.Fatalf("absent route error = %v", err)
	}
}

// TestModelControlSynthesizesAnUnlistedCurrentRoute is DSH's `synthesizes an
// unlisted current route and exposes reasoning descriptions`.
func TestModelControlSynthesizesAnUnlistedCurrentRoute(t *testing.T) {
	selection := &agent.ModelSelection{Provider: "mock", Model: "unlisted"}
	h := newACPHarness(t, harnessOptions{})
	control, _ := newModelControl(t, h, selection)

	options, err := control.Options(context.Background())
	if err != nil {
		t.Fatalf("options: %v", err)
	}
	if len(options) == 0 {
		t.Fatalf("options = %+v", options)
	}
	model := options[0]
	if model.ID != "model" || model.Type != "select" || model.CurrentValue != `["mock","unlisted"]` {
		t.Fatalf("model option = %+v", model)
	}
	groups, _ := model.Options.([]SessionConfigSelectGroup)
	found := false
	for _, group := range groups {
		if group.Group != "mock" {
			continue
		}
		for _, option := range group.Options {
			if option.Value == `["mock","unlisted"]` && option.Name == "unlisted" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the unlisted route was not synthesized: %+v", groups)
	}
	// A route the catalog cannot resolve exposes no dependent reasoning option.
	for _, option := range options[1:] {
		if option.ID == reasoningConfigID {
			t.Fatalf("an unresolved route exposed reasoning: %+v", option)
		}
	}
}

// TestModelControlExposesReasoningDescriptions is the second half of DSH's
// `synthesizes an unlisted current route and exposes reasoning descriptions`.
func TestModelControlExposesReasoningDescriptions(t *testing.T) {
	selection := &agent.ModelSelection{Provider: "mock", Model: "mock"}
	h := newACPHarness(t, harnessOptions{})
	control, _ := newModelControl(t, h, selection)
	options, err := control.Options(context.Background())
	if err != nil {
		t.Fatalf("options: %v", err)
	}
	var reasoning *SessionConfigOption
	for index := range options {
		if options[index].ID == reasoningConfigID {
			reasoning = &options[index]
		}
	}
	if reasoning == nil {
		t.Fatalf("options = %+v", options)
	}
	// The resolved route reports the adapter's own default effort, so the
	// current value is that effort rather than the provider-default choice.
	if reasoning.Category != "thought_level" || reasoning.CurrentValue != "high" {
		t.Fatalf("reasoning option = %+v", reasoning)
	}
	efforts, _ := reasoning.Options.([]SessionConfigSelectOption)
	names := make([]string, 0, len(efforts))
	for _, effort := range efforts {
		names = append(names, effort.Name)
	}
	if strings.Join(names, ",") != "Low,High" {
		t.Fatalf("efforts = %v", names)
	}
}

// TestModelControlRejectsAnUnadvertisedReasoningEffort is DSH's `rejects an
// unadvertised reasoning effort and accepts a later valid change`.
func TestModelControlRejectsAnUnadvertisedReasoningEffort(t *testing.T) {
	selection := &agent.ModelSelection{Provider: "mock", Model: "mock"}
	h := newACPHarness(t, harnessOptions{})
	control, model := newModelControl(t, h, selection)

	_, err := control.Set(reasoningConfigID, "medium", context.Background())
	var configError *AcpModelConfigError
	if !errorsAs(err, &configError) ||
		configError.Message != "unknown reasoning effort for mock/mock: medium" {
		t.Fatalf("unknown effort error = %v", err)
	}
	if model.selection == nil || model.selection.ReasoningEffort != "" {
		t.Fatalf("the rejected change mutated the selection: %+v", model.selection)
	}
	options, err := control.Set(reasoningConfigID, "low", context.Background())
	if err != nil {
		t.Fatalf("valid change: %v", err)
	}
	if model.selection.ReasoningEffort != llm.ReasoningEffortID("low") {
		t.Fatalf("selection = %+v", model.selection)
	}
	for _, option := range options {
		if option.ID == reasoningConfigID && option.CurrentValue != "low" {
			t.Fatalf("reasoning currentValue = %q", option.CurrentValue)
		}
	}
}

// errorsAs is a tiny errors.As helper for the ACP config error.
func errorsAs(err error, target **AcpModelConfigError) bool {
	if err == nil {
		return false
	}
	configError, ok := err.(*AcpModelConfigError)
	if ok {
		*target = configError
	}
	return ok
}
