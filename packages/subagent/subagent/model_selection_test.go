// Port of DSH packages/subagent/subagent/tests/model-selection.spec.ts.
//
// The initial child route and the route a cold restore falls back to. DSH
// returns a partial object where Go returns a partially-filled AgentOptions
// with empty members, which the assertions read field by field.

package subagent

import (
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// currentDescriptor is a current (v3) continuable descriptor with no
// historical route.
func currentDescriptor() ContinuableSubagentDescriptorData {
	return SnapshotSubagentDescriptor(ContinuableDescriptorInput{
		Mode: DescriptorContinuable, Provider: "spawn", Label: "child",
	})
}

// historicalDescriptor is a current descriptor that also carries the route a
// pre-v3 record wrote.
func historicalDescriptor() ContinuableSubagentDescriptorData {
	descriptor := currentDescriptor()
	descriptor.AgentProvider = "initial"
	descriptor.AgentModel = "historical"
	descriptor.AgentReasoningEffort = llm.ReasoningEffortID("low")
	return descriptor
}

// TestRequireInitialModelCapturesTheRoute proves the startup route carries the
// explicit effort and never activation controls such as maxTokens.
func TestRequireInitialModelCapturesTheRoute(t *testing.T) {
	maxTokens := 2048
	selection, err := requireInitialModel(&coreagent.AgentOptions{
		Provider: "p", Model: "m", ReasoningEffort: "high", MaxTokens: &maxTokens,
	})
	if err != nil {
		t.Fatalf("require: %v", err)
	}
	if selection.Provider != "p" || selection.Model != "m" || selection.ReasoningEffort != "high" {
		t.Fatalf("selection = %+v", selection)
	}
	plain, err := requireInitialModel(&coreagent.AgentOptions{Provider: "p", Model: "m"})
	if err != nil || plain != (coreagent.ModelSelection{Provider: "p", Model: "m"}) {
		t.Fatalf("plain = %+v (%v)", plain, err)
	}
}

// TestRequireInitialModelRejectsAnUnresolvedRoute proves an incomplete route
// is refused before a child is published.
func TestRequireInitialModelRejectsAnUnresolvedRoute(t *testing.T) {
	for _, options := range []*coreagent.AgentOptions{{}, {Provider: "p"}, {Model: "m"}} {
		_, err := requireInitialModel(options)
		if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeModelUnavailable {
			t.Fatalf("options %+v must be refused: %v", options, err)
		}
	}
}

// TestRestorationLeavesACurrentChildToItsRecordedChoice proves a current child
// with a recorded choice needs no restored route.
func TestRestorationLeavesACurrentChildToItsRecordedChoice(t *testing.T) {
	recorded := &coreagent.ModelSelection{Provider: "chosen", Model: "next"}
	options, err := restorationOptions(currentDescriptor(), recorded, nil)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if options.Provider != "" || options.Model != "" || options.ReasoningEffort != "" {
		t.Fatalf("options = %+v", options)
	}
}

// TestRestorationKeepsAHistoricalRouteAsTheFallback proves the historical
// route applies whenever the child's own log records no choice.
func TestRestorationKeepsAHistoricalRouteAsTheFallback(t *testing.T) {
	recorded := &coreagent.ModelSelection{Provider: "chosen", Model: "next"}
	for _, choice := range []*coreagent.ModelSelection{recorded, nil} {
		options, err := restorationOptions(historicalDescriptor(), choice, nil)
		if err != nil {
			t.Fatalf("restore: %v", err)
		}
		if options.Provider != "initial" || options.Model != "historical" || options.ReasoningEffort != "low" {
			t.Fatalf("options = %+v", options)
		}
	}
	withoutEffort := historicalDescriptor()
	withoutEffort.AgentReasoningEffort = ""
	options, err := restorationOptions(withoutEffort, recorded, nil)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if options.Provider != "initial" || options.Model != "historical" || options.ReasoningEffort != "" {
		t.Fatalf("options without effort = %+v", options)
	}
}

// TestRestorationRejectsAChildWithNoCompleteRoute proves a child whose log
// records no choice and whose descriptor has no model cannot be resumed, while
// a historical route missing only the model still restores the rest.
func TestRestorationRejectsAChildWithNoCompleteRoute(t *testing.T) {
	partial := historicalDescriptor()
	partial.AgentModel = ""
	recorded := &coreagent.ModelSelection{Provider: "chosen", Model: "next"}
	for _, choice := range []*coreagent.ModelSelection{nil} {
		for _, descriptor := range []ContinuableSubagentDescriptorData{currentDescriptor(), partial} {
			_, err := restorationOptions(descriptor, choice, nil)
			if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeNotResumable {
				t.Fatalf("descriptor %+v must be refused: %v", descriptor, err)
			}
			if !strings.Contains(err.Error(), "no complete saved model selection") {
				t.Fatalf("error = %v", err)
			}
		}
	}
	options, err := restorationOptions(partial, recorded, nil)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if options.Provider != "initial" || options.Model != "" || options.ReasoningEffort != "low" {
		t.Fatalf("partial options = %+v", options)
	}
}

// TestRestorationRoutesAMaintenanceRestoreThroughItsRecordedChoice proves a
// maintenance restore supplies its own pending choice only when neither the
// log nor the descriptor has a route.
func TestRestorationRoutesAMaintenanceRestoreThroughItsRecordedChoice(t *testing.T) {
	selecting := &coreagent.ModelSelection{Provider: "repair", Model: "chosen", ReasoningEffort: "high"}
	recorded := &coreagent.ModelSelection{Provider: "chosen", Model: "next"}

	options, err := restorationOptions(currentDescriptor(), nil, selecting)
	if err != nil {
		t.Fatalf("maintenance restore: %v", err)
	}
	if options.Provider != "repair" || options.Model != "chosen" || options.ReasoningEffort != "high" {
		t.Fatalf("options = %+v", options)
	}
	options, err = restorationOptions(currentDescriptor(), recorded, selecting)
	if err != nil {
		t.Fatalf("maintenance restore: %v", err)
	}
	if options.Provider != "" || options.Model != "" || options.ReasoningEffort != "" {
		t.Fatalf("a recorded choice must win: %+v", options)
	}
	options, err = restorationOptions(historicalDescriptor(), nil, selecting)
	if err != nil {
		t.Fatalf("maintenance restore: %v", err)
	}
	if options.Provider != "initial" || options.Model != "historical" || options.ReasoningEffort != "low" {
		t.Fatalf("a historical route must win: %+v", options)
	}
}
