// Port of DSH packages/plan/plan-mode/tests/integration.spec.ts — the
// `plan mode in agent presets` suite.
//
// Two presets each mount their own plan-mode service under a Loader
// `isolate: { planMode: true }` scope, as the Web presets do, and the Agents
// are created through the REAL creation path (`agents.create` with a
// `setup` that calls `agentPresets.mount`) rather than an agenttest stub.
// Only the model is scripted.

package planmode

import (
	"context"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// presetWorld is DSH's `presetHarness(adapter)`: the Loader with a planMode
// builtin, the real spine, the loop, and the preset registry with two
// presets that each isolate their own plan-mode service.
type presetWorld struct {
	t       *testing.T
	root    cordis.Context
	adapter *agentlooptestkit.MockAdapter
	agents  *coreagent.AgentRegistry
	presets *agentpresetregistry.AgentPresetRegistry
	tools   *tools.ToolsService
	handles []*coreagent.AgentHandle
}

func newPresetWorld(t *testing.T, entries ...agentlooptestkit.ScriptEntry) *presetWorld {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, _, err := loader.Start(root, loader.Options{
		Builtins: map[string]registry.Factory{
			// DSH `ctx.loader.builtins.planMode = PlanModeController`.
			"planMode": func() cordis.Plugin { return &Plugin{} },
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, root, &agentpresetregistry.Plugin{}, map[string]any{"default": "first"})
	presets, ok := cordis.Get(root, agentpresetregistry.Key)
	if !ok || presets == nil {
		t.Fatal("agentPresets service missing")
	}
	agents, _ := cordis.Get(root, coreagent.Key)
	toolService, _ := cordis.Get(root, tools.Key)
	for _, id := range []string{"first", "second"} {
		if _, err := presets.Register(root, agentpresetregistry.PresetDefinition{ID: id, Plugins: []any{map[string]any{
			"id":      "plan-mode",
			"name":    "cordis:planMode",
			"isolate": map[string]any{"planMode": true},
			"config":  planConfig,
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	w := &presetWorld{t: t, root: root, adapter: adapter, agents: agents, presets: presets, tools: toolService}
	t.Cleanup(func() {
		for _, handle := range w.handles {
			_ = handle.Dispose()
		}
	})
	return w
}

// create is `ctx.agents.create({ sessionId, agentOptions, setup })`, where the
// setup mounts the preset through the registry's real creation-time path.
func (w *presetWorld) create(id, preset string, setup func(agent coreagent.Agent)) coreagent.Agent {
	w.t.Helper()
	handle, err := w.agents.Create(w.root, coreagent.CreateAgentOptions{
		SessionID:    session.SessionID(id),
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
		Setup: func(agentCtx cordis.Context, agent coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			if _, err := w.presets.Mount(agentCtx, preset); err != nil {
				return nil, err
			}
			if setup != nil {
				setup(agent)
			}
			return nil, nil
		},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	w.handles = append(w.handles, handle)
	return handle.Agent
}

// exitTool reads `ctx.tools.get('exit_plan_mode', agent)`.
func (w *presetWorld) exitTool(agent coreagent.Agent) (*tools.ToolDefinition, error) {
	return w.tools.Get(ExitPlanMode, scope.ScopeOf(agent.Ctx()))
}

// planModeFor is `ctx.agentPresets.serviceFor(agent, 'planMode')`.
func (w *presetWorld) planModeFor(agent coreagent.Agent) *PlanModeController {
	w.t.Helper()
	value, ok := w.presets.ServiceFor(agent.Ctx(), "planMode")
	if !ok {
		w.t.Fatal("no planMode service in the agent's preset")
	}
	controller, ok := value.(*PlanModeController)
	if !ok {
		w.t.Fatalf("planMode service has type %T", value)
	}
	return controller
}

// followupAndWait is DSH's `agent.followup(...)` plus the idle wait.
func (w *presetWorld) followupAndWait(agent coreagent.Agent, text string) {
	w.t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		w.t.Fatalf("agent did not become idle: %v", err)
	}
}

// TestOffersTheExitToolAfterABlankSessionSwitchesToAPresetAnotherSessionRuns is
// DSH's `offers the exit tool after a blank Session switches to a preset
// another Session runs`.
func TestOffersTheExitToolAfterABlankSessionSwitchesToAPresetAnotherSessionRuns(t *testing.T) {
	w := newPresetWorld(t, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Planning.")))
	// The second preset's plan-mode service is already running for another Session.
	other := w.create("it-preset-other", "second", nil)
	if definition, err := w.exitTool(other); err != nil || definition != nil {
		t.Fatalf("the exit tool was offered to an agent of another preset: %v, %v", definition, err)
	}
	agent := w.create("it-preset-blank", "first", nil)
	controller := w.planModeFor(agent)
	if outcome, err := controller.Set(agent, true); err != nil || outcome != OutcomeCommitted {
		t.Fatalf("set = %q, %v", outcome, err)
	}
	if selected, err := w.presets.Select(agent, "second"); err != nil || selected != "second" {
		t.Fatalf("select = %q, %v", selected, err)
	}

	w.followupAndWait(agent, "plan it")

	requests := w.adapter.Requests()
	if len(requests) == 0 {
		t.Fatal("the loop made no request")
	}
	if names := requestToolNames(requests[0]); len(names) != 1 || names[0] != ExitPlanMode {
		t.Fatalf("request tools = %v", names)
	}
}

// TestOffersTheExitToolWhenAPresetSelectionIsRecordedWhileTheAgentIsCreated is
// DSH's `offers the exit tool when a preset selection is recorded while the
// Agent is created`.
func TestOffersTheExitToolWhenAPresetSelectionIsRecordedWhileTheAgentIsCreated(t *testing.T) {
	w := newPresetWorld(t)
	agent := w.create("it-preset-recorded", "second", func(created coreagent.Agent) {
		if _, err := created.Session().Append(EventPlanMode, PlanModeData{Active: true}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := created.Session().Append(agentpresetregistry.SelectedEventType, map[string]any{"agentPreset": "second"}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if definition, err := w.exitTool(agent); err != nil || definition == nil {
		t.Fatalf("the exit tool was not offered: %v, %v", definition, err)
	}
}
