// Port of the remaining cases of DSH
// packages/subagent/subagent/tests/continuation-presets.spec.ts:
//
//   - "propagates a registry join failure unchanged"
//   - `it.each([undefined, 'coding'])('restores historical children from their
//     own header preset %s')` (2 variants)
//   - "restores a fork from its own later preset selection"
//   - `it.each(['missing', 'broken'])('refuses an independent cold resume when
//     its preset is %s')` (the `broken` variant; `missing` is covered by
//     TestPresetRetiredSelectionIsNotResumable and the projection case)
//
// The spec's join failure is placed with `vi.spyOn(ctx.agentPresets,
// 'composeFrom')`; the Go registry has no module-level double, so the same
// contract — the failure reaches the caller unwrapped and nothing is created —
// is asserted through the join failure the registry itself produces for a row
// that cannot load. Everything else uses the real cross-package composition.

package subagent_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// presetToolNames lists the tool names one Agent's scope resolves.
func presetToolNames(t *testing.T, h *presetHost, a agent.Agent) []string {
	t.Helper()
	definitions, err := h.tools.GetAll(scope.ScopeOf(a.Ctx()))
	if err != nil {
		t.Fatalf("getAll: %v", err)
	}
	names := []string{}
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

// continueColdChild resumes one cold child with a queued user prompt (DSH's
// `continueChild` through the manager's `deliverPrompt`).
func continueColdChild(t *testing.T, h *presetHost, childID session.SessionID) (llm.MessageID, error) {
	t.Helper()
	return subagent.DeliverPromptForTest(h.runtime, childID,
		[]llm.ContentBlock{llm.TextBlock("continue")}, subagent.DeliveryQueue,
		llm.MessageSource{Kind: llm.SourceUser}, context.Background())
}

// TestPresetJoinFailurePropagatesUnchanged proves a join failure reaches the
// caller exactly as the registry raised it: no wrapping, no Agent, no Session,
// no model call.
func TestPresetJoinFailurePropagatesUnchanged(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-join-failure", "coding")
	sessionsBefore := len(h.sessions.List())
	eventsBefore := len(parent.Session().Events())
	agentsBefore := len(h.agents.List())
	if _, err := h.presets.Register(h.root, agentpresetregistry.PresetDefinition{
		ID:      "broken-join",
		Plugins: []any{map[string]any{"name": "cordis:missing-plugin"}},
	}); err != nil {
		t.Fatalf("register the broken preset: %v", err)
	}
	_, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
		AgentPreset: "broken-join",
	})
	if err == nil {
		t.Fatal("a join failure must fail the start")
	}
	if _, wrapped := subagent.SubagentErrorOf(err); wrapped {
		t.Fatalf("the join failure must propagate unchanged: %v", err)
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != agentpresetregistry.ErrInvalid {
		t.Fatalf("join failure = %#v", err)
	}
	if got := len(h.agents.List()); got != agentsBefore {
		t.Fatalf("agents = %d, want the parent only", got)
	}
	if got := len(h.sessions.List()); got != sessionsBefore {
		t.Fatalf("sessions = %d, want %d", got, sessionsBefore)
	}
	if got := len(parent.Session().Events()); got != eventsBefore {
		t.Fatalf("the parent log grew to %d events", got)
	}
	if calls := h.adapter.Calls(); calls != 0 {
		t.Fatalf("model calls = %d", calls)
	}
}

// TestPresetRestoresHistoricalChildrenFromTheirOwnHeaderPreset ports the two
// `restores historical children from their own header preset` variants: a
// child whose own header recorded a preset (or none) restores under exactly
// that composition — its descriptor persona and its tool filter — even after
// the parent switched presets.
func TestPresetRestoresHistoricalChildrenFromTheirOwnHeaderPreset(t *testing.T) {
	for _, agentPreset := range []string{"", "coding"} {
		name := "no header preset"
		if agentPreset != "" {
			name = "header preset " + agentPreset
		}
		t.Run(name, func(t *testing.T) {
			h := composePresetsWith(t, map[string]any{
				"personaPrefix": "Deployment persona.",
				"personaSuffix": "Keep project policy.",
			})
			parent := h.createPresetParent(t, "session-preset-historical", "coding")
			parkAgent(t, h.host, parent)

			childID := session.SessionID("historical-child")
			depth := 1
			meta := &agent.CreateAgentMeta{
				ParentSession: parent.ID(), Origin: session.OriginSubagent, DelegationDepth: &depth,
			}
			if agentPreset != "" {
				meta.AgentPreset = agentPreset
			}
			historical, err := h.agents.Create(h.root, agent.CreateAgentOptions{
				SessionID:    childID,
				Meta:         meta,
				AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
				Setup: func(childCtx cordis.Context, child agent.Agent) (agent.AgentSetupCommit, error) {
					if _, err := child.Session().Append(subagent.EventDescriptor, map[string]any{
						"version":       3,
						"mode":          "continuable",
						"provider":      "separate",
						"label":         "historical",
						"agentProvider": "test",
						"agentModel":    "m1",
						"persona":       "Historical child persona.",
						"toolFilter":    map[string]any{"allow": []any{}},
					}, nil); err != nil {
						return nil, err
					}
					_, _, err := h.presets.ComposeFrom(childCtx, parent.Ctx())
					return nil, err
				},
			})
			if err != nil {
				t.Fatalf("create the historical child: %v", err)
			}
			if _, err := parent.Session().Append(subagent.EventCatalog, map[string]any{
				"version": 0, "childId": string(childID),
				"childCreatedAt": historical.Agent.Session().Header().CreatedAt,
				"mode":           subagent.CatalogContinuable, "label": "historical",
			}, nil); err != nil {
				t.Fatalf("append the catalog fact: %v", err)
			}
			if err := historical.Dispose(); err != nil {
				t.Fatalf("dispose the historical child: %v", err)
			}
			if _, err := h.presets.Recompose(parent.Ctx(), "reviewing"); err != nil {
				t.Fatalf("recompose the parent: %v", err)
			}

			h.adapter.steps = [][]llm.StreamChunk{textChunks("restored")}
			if _, err := continueColdChild(t, h, childID); err != nil {
				t.Fatalf("continue the historical child: %v", err)
			}
			if !waitFor(t, 30*time.Second, func() bool { _, live := h.agents.Get(childID); return !live }) {
				t.Fatal("the resumed child never settled")
			}
			header, events := h.openStored(t, childID)
			if header.AgentPreset != agentPreset {
				t.Fatalf("restored header preset = %q, want %q", header.AgentPreset, agentPreset)
			}
			if indexOfType(events, agentpresetregistry.SelectedEventType) >= 0 {
				t.Fatalf("a historical restore must not record a selection: %v", eventTypesOf(events))
			}
			if calls := h.adapter.Calls(); calls != 1 {
				t.Fatalf("model calls = %d", calls)
			}
			if names := h.requestTools(0); len(names) != 0 {
				t.Fatalf("restored request tools = %v, want the historical filter", names)
			}
			system := childSystemText(events)
			for _, want := range []string{"Historical child persona.", "Keep project policy.", "You are an AI agent powered by DeepSeek Harness."} {
				if !strings.Contains(system, want) {
					t.Fatalf("restored system prompt lost %q: %q", want, system)
				}
			}
			if strings.Contains(system, "Deployment persona.") {
				t.Fatalf("restored system prompt carries the parent's new persona: %q", system)
			}
		})
	}
}

// TestPresetRestoresAForkFromItsOwnLaterSelection proves a forked child that
// selected a preset after its creation restores under that later selection.
func TestPresetRestoresAForkFromItsOwnLaterSelection(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-fork-later", "coding")
	parkAgent(t, h.host, parent)
	// DSH: `ctx.on('agent/created', ...) => ctx.agentPresets.select(agent,
	// 'reviewing')` for the child this delegation creates.
	if _, err := agent.OnCreated(h.root,
		func(_ context.Context, payload agent.CreatedPayload) error {
			if payload.Source != agent.SourceStartup || payload.Agent == nil {
				return nil
			}
			if payload.Agent.Session().Header().ParentSession != parent.ID() {
				return nil
			}
			_, err := h.presets.Select(payload.Agent, "reviewing")
			return err
		}); err != nil {
		t.Fatal(err)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("forked")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "fork", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatalf("start the fork: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("fork result: %v", err)
	}
	header, events := h.openStored(t, started.ChildID)
	if header.IsSeeded {
		t.Fatal("a fork of a parent with no completed turn must not be seeded")
	}
	descriptor := indexOfType(events, subagent.EventDescriptor)
	selected := indexOfType(events, agentpresetregistry.SelectedEventType)
	if descriptor < 0 || selected <= descriptor {
		t.Fatalf("the later selection must follow the descriptor: descriptor=%d selected=%d", descriptor, selected)
	}

	h.adapter.steps = [][]llm.StreamChunk{textChunks("continued")}
	if _, err := continueColdChild(t, h, started.ChildID); err != nil {
		t.Fatalf("continue the fork: %v", err)
	}
	if !waitFor(t, 30*time.Second, func() bool { _, live := h.agents.Get(started.ChildID); return !live }) {
		t.Fatal("the continued fork never settled")
	}
	for index := 0; index < h.adapter.Calls(); index++ {
		names := h.requestTools(index)
		if len(names) != 1 || names[0] != "reviewing_only" {
			t.Fatalf("request %d tools = %v, want the later selection", index, names)
		}
	}
}

// TestPresetBrokenColdResumeIsNotResumable ports the `broken` variant of
// "refuses an independent cold resume when its preset is %s": the preset is
// re-declared with a row that cannot load, and the resume refuses with
// NOT_RESUMABLE carrying the registry's invalid code.
func TestPresetBrokenColdResumeIsNotResumable(t *testing.T) {
	h := composePresets(t)
	parent := h.createPresetParent(t, "session-preset-broken-resume", "coding")
	parkAgent(t, h.host, parent)
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "separate", Label: "preset work", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
		AgentPreset: "reviewing",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := started.Result.Wait(waitContext(t, 30*time.Second)); err != nil {
		t.Fatalf("result: %v", err)
	}
	created := append([]session.SessionEvent(nil), mustOpenEvents(t, h, started.ChildID)...)
	if err := h.unregister["reviewing"](); err != nil {
		t.Fatalf("retire reviewing: %v", err)
	}
	if _, err := h.presets.Register(h.root, agentpresetregistry.PresetDefinition{
		ID:      "reviewing",
		Plugins: []any{map[string]any{"name": "cordis:missing-plugin"}},
	}); err != nil {
		t.Fatalf("re-declare reviewing as broken: %v", err)
	}
	_, err = continueColdChild(t, h, started.ChildID)
	if err == nil {
		t.Fatal("a broken preset must refuse the resume")
	}
	typed, ok := subagent.SubagentErrorOf(err)
	if !ok || typed.Code != subagent.CodeNotResumable {
		t.Fatalf("resume failure = %v", err)
	}
	if cause := gateway.RemoteErrorOf(err); cause == nil || cause.Code != agentpresetregistry.ErrInvalid {
		t.Fatalf("resume cause = %v", typed.Cause)
	}
	if calls := h.adapter.Calls(); calls != 1 {
		t.Fatalf("model calls = %d, want only the original turn", calls)
	}
	_, events := h.openStored(t, started.ChildID)
	// The refused resume only appends the closing seed: every earlier event is
	// byte-identical (DSH: `stored.events.slice(0, created.length)`).
	if len(events) != len(created)+1 {
		t.Fatalf("the refused resume changed the log: %d events, want %d", len(events), len(created)+1)
	}
	for index := range created {
		if events[index].Type != created[index].Type ||
			!reflect.DeepEqual(events[index].Data, created[index].Data) {
			t.Fatalf("event %d changed: %s -> %s", index, created[index].Type, events[index].Type)
		}
	}
	if events[len(created)].Type != "session/end-seed" {
		t.Fatalf("the refused resume appended %v", eventTypesOf(events[len(created):]))
	}
	if names := presetToolNames(t, h, parent); len(names) != 1 || names[0] != "preset_only" {
		t.Fatalf("the parent lost its own preset tools: %v", names)
	}
}

// mustOpenEvents reads one stored session's event log.
func mustOpenEvents(t *testing.T, h *presetHost, id session.SessionID) []session.SessionEvent {
	t.Helper()
	_, events := h.openStored(t, id)
	return events
}
