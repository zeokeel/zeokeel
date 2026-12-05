// Port of the mount-level cases of DSH
// packages/subagent/tool-subagent/tests/preset-selection.spec.ts that PARITY.md
// listed as not yet translated: they compose the preset registry, the subagent
// runtime, a scripted spawn provider and the tool row in one context, then
// assert what the model sees and what the provider's start received
// (`agentPreset`, route authorization, or the fixed preset errors).

package toolsubagent_test

import (
	"errors"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/tool-subagent"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// presetHost is the composition the preset cases run against: the registry with
// `writer`/`reviewer` registered plus a scripted spawn provider that records the
// start it received.
type presetHost struct {
	*host
	starts []subagent.ResolvedStartRequest
}

// composeWithPresets mounts the host, the preset registry, the scripted provider
// and the delegation tool in one context.
func composeWithPresets(t *testing.T, toolConfig map[string]any) *presetHost {
	t.Helper()
	workdir := t.TempDir()
	home := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	// The preset registry injects the Loader; the `contribute` builtin is the
	// fixture row each registered preset mounts (DSH's loader composition).
	if _, _, err := loader.Start(ctx, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"contribute": func() cordis.Plugin { return presetContribute{} },
			// DSH's `cordis:subagentTool` builtin: a preset may declare the
			// delegation tool row itself (preset-selection.spec.ts's
			// self/mutually-selecting/shared-tool cases).
			"subagentTool": func() cordis.Plugin { return &toolsubagent.Plugin{} },
		},
	}); err != nil {
		t.Fatalf("loader: %v", err)
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{sessionpersistencejsonl.Plugin{}, map[string]any{"root": home + "/sessions", "compression": "none"}},
		{&agent.Plugin{}, nil},
		{llm.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{fslocal.Plugin{}, nil},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workdir}},
		{provideSessionQuery{}, nil},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}}},
		{&agentpresetregistry.Plugin{}, map[string]any{"default": "writer"}},
		{&subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}},
	} {
		mount(t, ctx, step.plugin, step.config)
	}
	presets, ok := cordis.Get(ctx, agentpresetregistry.Key)
	if !ok {
		t.Fatal("the agent-presets service is unavailable")
	}
	for _, id := range []string{"writer", "reviewer"} {
		if _, err := presets.Register(ctx, agentpresetregistry.PresetDefinition{
			ID:      id,
			Plugins: []any{map[string]any{"name": "cordis:contribute", "config": map[string]any{"tool": id + "_only"}}},
		}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}
	h := &presetHost{host: &host{ctx: ctx, home: home, adapter: &adapter{}}}
	h.sessions = getService(t, ctx, session.Key)
	h.agents = getService(t, ctx, agent.Key)
	h.tools = getService(t, ctx, tools.Key)
	h.runtime = getService(t, ctx, subagent.Key)
	if _, err := getService(t, ctx, llm.Key).RegisterAdapter(ctx, []string{"test"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	mountScriptedProviderFixture(t, ctx, scriptedConfig{
		name:        "custom-spawn",
		agentPreset: true,
		onStartRequest: func(request subagent.ResolvedStartRequest) {
			h.starts = append(h.starts, request)
		},
	})
	if toolConfig != nil {
		mount(t, ctx, &toolsubagent.Plugin{}, toolConfig)
	}
	return h
}

// presetArgs is the DSH suite's argument object.
func presetArgs() map[string]any {
	return map[string]any{"description": "review task", "prompt": "Review this change."}
}

// TestPresetSelectionSelectsAndAuthorizesRoutes ports
// `it.each([false, true])('selects presets with modelSelection=%s and enforces
// route authorization')`: the model sees `agent_preset` with the allowlist enum,
// `model` appears only with model selection, an allowed preset reaches the
// provider, and an unapproved route is refused before any start.
func TestPresetSelectionSelectsAndAuthorizesRoutes(t *testing.T) {
	for _, modelSelection := range []bool{false, true} {
		name := "modelSelection=false"
		if modelSelection {
			name = "modelSelection=true"
		}
		t.Run(name, func(t *testing.T) {
			h := composeWithPresets(t, map[string]any{
				"provider":            "custom-spawn",
				"allowedAgentPresets": []any{"writer", "reviewer"},
				"modelSelection":      modelSelection,
			})
			definition := h.tool(t, "subagent")
			if definition == nil {
				t.Fatal("the delegation tool is not registered")
			}
			if !hasProperty(t, definition, "agent_preset") {
				t.Fatal("a configured allowlist must expose agent_preset")
			}
			if choices, ok := choicesOf(t, definition, "agent_preset"); !ok ||
				len(choices) != 2 || choices[0] != "writer" || choices[1] != "reviewer" {
				t.Fatalf("agent_preset choices = %v", choices)
			}
			if hasProperty(t, definition, "model") != modelSelection {
				t.Fatalf("modelSelection=%v must be the only case exposing model", modelSelection)
			}
			parent := h.createParent(t, "preset-parent")
			args := presetArgs()
			args["agent_preset"] = "reviewer"
			if result := h.call(t, parent, "subagent", args); result.IsError {
				t.Fatalf("an allowed preset must be accepted: %+v", result)
			}
			if len(h.starts) != 1 || h.starts[0].AgentPreset != "reviewer" {
				t.Fatalf("starts = %+v", h.starts)
			}
			// The preset route is authorized against the parent's route: an
			// unapproved provider/model pair is refused before the provider starts.
			forced := presetArgs()
			forced["agent_preset"] = "reviewer"
			forced["provider"] = "unapproved"
			forced["model"] = "unapproved"
			if result := h.call(t, parent, "subagent", forced); !result.IsError {
				t.Fatalf("an unapproved route must be refused: %+v", result)
			}
			if len(h.starts) != 1 {
				t.Fatalf("a refused delegation must not start a provider: %d starts", len(h.starts))
			}
		})
	}
}

// TestPresetSelectionUsesADefaultWithoutExposingASelector ports "uses a default
// without exposing a model selector": a configured default reaches the provider
// while the model sees no `agent_preset` argument, and a forced selection is
// refused with the fixed disabled code.
func TestPresetSelectionUsesADefaultWithoutExposingASelector(t *testing.T) {
	h := composeWithPresets(t, map[string]any{"provider": "custom-spawn", "agentPreset": "reviewer"})
	definition := h.tool(t, "subagent")
	if definition == nil {
		t.Fatal("the delegation tool is not registered")
	}
	if hasProperty(t, definition, "agent_preset") {
		t.Fatal("a default without an allowlist must not expose agent_preset")
	}
	parent := h.createParent(t, "preset-default-parent")
	if result := h.call(t, parent, "subagent", presetArgs()); result.IsError {
		t.Fatalf("the default must be accepted: %+v", result)
	}
	if len(h.starts) != 1 || h.starts[0].AgentPreset != "reviewer" {
		t.Fatalf("starts = %+v", h.starts)
	}
	forced := presetArgs()
	forced["agent_preset"] = "writer"
	result := h.call(t, parent, "subagent", forced)
	if !result.IsError {
		t.Fatalf("a forced selection must be refused: %+v", result)
	}
	if result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != subagent.CodePresetSelectionDisabled {
		t.Fatalf("error = %+v", result.Error)
	}
	if len(h.starts) != 1 {
		t.Fatalf("a refused delegation must not start a provider: %d starts", len(h.starts))
	}
}

// TestPresetSelectionPreservesInheritance ports
// `it.each([{}, {allowedAgentPresets: [...]}])('preserves inheritance when no
// default or argument is supplied')`: without a default and without an
// argument the start carries no preset at all.
func TestPresetSelectionPreservesInheritance(t *testing.T) {
	for _, config := range []map[string]any{
		{"provider": "custom-spawn"},
		{"provider": "custom-spawn", "allowedAgentPresets": []any{"writer", "reviewer"}},
	} {
		h := composeWithPresets(t, config)
		parent := h.createParent(t, "preset-inherit-parent")
		if result := h.call(t, parent, "subagent", presetArgs()); result.IsError {
			t.Fatalf("an inheriting delegation must be accepted: %+v", result)
		}
		if len(h.starts) != 1 {
			t.Fatalf("starts = %+v", h.starts)
		}
		if h.starts[0].AgentPreset != "" {
			t.Fatalf("an omitted preset must inherit the parent: %+v", h.starts[0])
		}
	}
}

// TestPresetSelectionUsesTheDefaultAndRejectsUnlistedIDs ports "uses the default
// when a selectable argument is omitted and rejects unlisted ids".
func TestPresetSelectionUsesTheDefaultAndRejectsUnlistedIDs(t *testing.T) {
	h := composeWithPresets(t, map[string]any{
		"provider":            "custom-spawn",
		"agentPreset":         "reviewer",
		"allowedAgentPresets": []any{"writer", "reviewer"},
	})
	parent := h.createParent(t, "preset-omitted-parent")
	if result := h.call(t, parent, "subagent", presetArgs()); result.IsError {
		t.Fatalf("the configured default must be accepted: %+v", result)
	}
	if len(h.starts) != 1 || h.starts[0].AgentPreset != "reviewer" {
		t.Fatalf("starts = %+v", h.starts)
	}
	unlisted := presetArgs()
	unlisted["agent_preset"] = "absent"
	if result := h.call(t, parent, "subagent", unlisted); !result.IsError {
		t.Fatalf("an unlisted preset must be refused: %+v", result)
	}
	if len(h.starts) != 1 {
		t.Fatalf("a refused delegation must not start a provider: %d starts", len(h.starts))
	}
}

// choicesOf reads the enum of one string parameter.
func choicesOf(t *testing.T, definition *tools.ToolDefinition, name string) ([]string, bool) {
	t.Helper()
	schema, err := tools.AssertObjectJsonSchema(definition.ToolSchema.Parameters)
	if err != nil || schema == nil {
		return nil, false
	}
	for _, property := range schema.Properties {
		if property.Name != name {
			continue
		}
		if property.Schema == nil {
			return nil, true
		}
		choices := make([]string, 0, len(property.Schema.Enum))
		for _, choice := range property.Schema.Enum {
			if text, ok := choice.(string); ok {
				choices = append(choices, text)
			}
		}
		return choices, true
	}
	return nil, false
}

// presetContribute is the fixture row a registered preset mounts: it registers
// one named tool so the composition has a visible contribution (DSH's
// `tests/fixtures/activation-presets/plugins/preset-tool.js`).
type presetContribute struct{}

// Name implements cordis.Plugin.
func (presetContribute) Name() string { return "preset-contribute" }

// Inject implements cordis.Plugin.
func (presetContribute) Inject() []string { return []string{tools.ServiceName} }

// Activate implements cordis.Plugin.
func (presetContribute) Activate(ctx cordis.Context, config cordis.Value) error {
	entry, _ := config.(map[string]any)
	name, _ := entry["tool"].(string)
	if name == "" {
		name = "preset_only"
	}
	definition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name:        name,
		Description: "fixture tool " + name,
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(struct{}, string) []llm.ContentBlock { return nil },
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return name, nil },
	})
	if err != nil {
		return err
	}
	service, ok := ctx.Get(tools.Key)
	if !ok || service == nil {
		return errors.New("preset-contribute: the tools service is unavailable")
	}
	if _, err := service.Register(ctx, definition); err != nil {
		return err
	}
	return nil
}
