// Ports the model-facing preset-selection surface that the DSH
// preset-selection suite pins and the output render/presentationMeta detail of
// tool-subagent.spec.ts.

package toolsubagent_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
)

// TestPresetSelectionModelVisibleSurface proves the advertised choices and the
// default guidance the model reads.
func TestPresetSelectionModelVisibleSurface(t *testing.T) {
	selection, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{
		AgentPreset: "reviewer", AllowedAgentPresets: []string{"writer", "reviewer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	choices := selection.Choices()
	if len(choices) != 2 || choices[0] != "writer" || choices[1] != "reviewer" {
		t.Fatalf("choices = %v", choices)
	}
	if got := selection.Description(); got != "Agent preset for this child. Omit to use reviewer." {
		t.Fatalf("description = %q", got)
	}

	inherit, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{
		AllowedAgentPresets: []string{"writer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := inherit.Description(); got != "Agent preset for this child. Omit to inherit the parent agent's current preset." {
		t.Fatalf("inherit description = %q", got)
	}

	plain, err := toolsubagent.NewSubagentPresetSelection(toolsubagent.PresetSelectionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Choices() != nil {
		t.Fatalf("an unconfigured selection advertises no choices: %v", plain.Choices())
	}
}

// TestDelegationToolOutputMetaAndRender proves the activation receipt's render
// text and the presentation metadata the frontend folds.
func TestDelegationToolOutputMetaAndRender(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	definition := h.tool(t, "subagent")
	if definition == nil {
		t.Fatal("the delegation tool must be registered")
	}
	value := json.RawMessage(`{"kind":"activation","name":"reviewer"}`)
	rendered, err := definition.Output.Render(nil, value)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if len(rendered) != 1 || rendered[0].Text != "started subagent reviewer" {
		t.Fatalf("render = %+v", rendered)
	}
	rawMeta, err := definition.Output.PresentationMeta(nil, value)
	if err != nil {
		t.Fatalf("presentation meta: %v", err)
	}
	meta, ok := rawMeta.(map[string]any)
	if !ok || meta["kind"] != "activation" || meta["name"] != "reviewer" {
		t.Fatalf("presentation meta = %#v", rawMeta)
	}
	// The continuable description promises no collection surface.
	for _, forbidden := range []string{"job_output", "job_kill", "run_in_background", "never poll or wait on it"} {
		if strings.Contains(definition.Description, forbidden) {
			t.Fatalf("the continuable description must not promise %q: %s", forbidden, definition.Description)
		}
	}
	for _, required := range []string{"immediately returns its name", "send_message", "steer it while running"} {
		if !strings.Contains(definition.Description, required) {
			t.Fatalf("the continuable description must mention %q: %s", required, definition.Description)
		}
	}
}
