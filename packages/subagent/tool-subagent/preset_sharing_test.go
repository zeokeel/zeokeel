// Port of the remaining mount-level cases of DSH
// packages/subagent/tool-subagent/tests/preset-selection.spec.ts:
//
//   - "creates an Agent from a preset whose delegation tool selects itself"
//   - "creates Agents from mutually selecting presets registered in %s/%s order"
//   - "shares each preset tool across Agents and repeated round trips"
//   - "exposes delegation schemas as soon as a configured preset switch completes"
//
// The subject here is the preset registry's mounted composition: a preset row
// may declare `cordis:subagentTool` itself, so one tool definition is shared by
// every Agent on that generation and follows a live preset switch.

package toolsubagent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
)

// presetService reads the composition's preset registry.
func presetService(t *testing.T, h *presetHost) *agentpresetregistry.AgentPresetRegistry {
	t.Helper()
	presets, ok := cordis.Get(h.ctx, agentpresetregistry.Key)
	if !ok || presets == nil {
		t.Fatal("the agent-presets service is unavailable")
	}
	return presets
}

// registerDelegationPreset registers one preset whose only row is the
// delegation tool (DSH `plugins: [{name: 'cordis:subagentTool', config}]`).
func registerDelegationPreset(t *testing.T, h *presetHost, id string, config map[string]any) {
	t.Helper()
	if _, err := presetService(t, h).Register(h.ctx, agentpresetregistry.PresetDefinition{
		ID:      id,
		Plugins: []any{map[string]any{"name": "cordis:subagentTool", "config": config}},
	}); err != nil {
		t.Fatalf("register preset %s: %v", id, err)
	}
}

// agentOnPreset creates one Agent whose setup mounts the preset (DSH
// `setup: agentCtx => ctx.agentPresets.mount(agentCtx, id)`).
func agentOnPreset(t *testing.T, h *presetHost, id session.SessionID, presetID string) *agent.AgentHandle {
	t.Helper()
	presets := presetService(t, h)
	handle, err := h.agents.Create(h.ctx, agent.CreateAgentOptions{
		SessionID:    id,
		Meta:         &agent.CreateAgentMeta{Cwd: t.TempDir()},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
		Setup: func(agentCtx cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			_, err := presets.Mount(agentCtx, presetID)
			return nil, err
		},
	})
	if err != nil {
		t.Fatalf("create agent %s: %v", id, err)
	}
	return handle
}

// visibleTool returns the model-facing definition an Agent's scope resolves.
func visibleTool(t *testing.T, h *presetHost, a agent.Agent, name string) *tools.ToolDefinition {
	t.Helper()
	definitions, err := h.tools.GetAll(scope.ScopeOf(a.Ctx()))
	if err != nil {
		t.Fatalf("getAll: %v", err)
	}
	for _, definition := range definitions {
		if definition.Name == name {
			return definition
		}
	}
	return nil
}

// parameterEnum reads one string parameter's enum through the canonical schema.
func parameterEnum(t *testing.T, definition *tools.ToolDefinition, name string) []string {
	t.Helper()
	raw := map[string]any{}
	if err := json.Unmarshal(definition.Parameters, &raw); err != nil {
		t.Fatalf("parameters: %v", err)
	}
	properties, _ := raw["properties"].(map[string]any)
	property, _ := properties[name].(map[string]any)
	values, _ := property["enum"].([]any)
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// TestPresetDelegationToolSelectsItself translates "creates an Agent from a
// preset whose delegation tool selects itself": the preset's own row is the
// delegation tool, and its `agent_preset` choice names that same preset.
func TestPresetDelegationToolSelectsItself(t *testing.T) {
	h := composeWithPresets(t, map[string]any{"provider": "custom-spawn"})
	registerDelegationPreset(t, h, "self", map[string]any{
		"provider": "custom-spawn", "toolName": "self_delegate", "allowedAgentPresets": []any{"self"},
	})
	owner := agentOnPreset(t, h, "self-selecting-preset", "self")
	definition := visibleTool(t, h, owner.Agent, "self_delegate")
	if definition == nil {
		t.Fatal("the preset's own delegation tool is not visible")
	}
	enum := parameterEnum(t, definition, "agent_preset")
	if len(enum) != 1 || enum[0] != "self" {
		t.Fatalf("agent_preset enum = %v", enum)
	}
}

// TestMutuallySelectingPresetsRegisteredInEitherOrder translates
// "creates Agents from mutually selecting presets registered in %s/%s order":
// declaration order does not change what either preset's tool exposes.
func TestMutuallySelectingPresetsRegisteredInEitherOrder(t *testing.T) {
	for _, order := range [][2]string{{"alpha", "beta"}, {"beta", "alpha"}} {
		t.Run(order[0]+"/"+order[1], func(t *testing.T) {
			h := composeWithPresets(t, map[string]any{"provider": "custom-spawn"})
			for _, id := range order {
				other := "alpha"
				if id == "alpha" {
					other = "beta"
				}
				registerDelegationPreset(t, h, id, map[string]any{
					"provider": "custom-spawn", "toolName": "peer_delegate", "allowedAgentPresets": []any{other},
				})
			}
			for _, id := range order {
				other := "alpha"
				if id == "alpha" {
					other = "beta"
				}
				owner := agentOnPreset(t, h, session.SessionID("mutually-selecting-"+id), id)
				definition := visibleTool(t, h, owner.Agent, "peer_delegate")
				if definition == nil {
					t.Fatalf("%s: the delegation tool is not visible", id)
				}
				enum := parameterEnum(t, definition, "agent_preset")
				if len(enum) != 1 || enum[0] != other {
					t.Fatalf("%s: agent_preset enum = %v", id, enum)
				}
			}
		})
	}
}

// TestPresetDelegationToolIsSharedAcrossAgentsAndRoundTrips translates "shares
// each preset tool across Agents and repeated round trips": one definition per
// preset generation, shared by every Agent on it, following a live switch and
// surviving the unrelated Agent's disposal and the definition-scope lifecycle.
func TestPresetDelegationToolIsSharedAcrossAgentsAndRoundTrips(t *testing.T) {
	h := composeWithPresets(t, map[string]any{"provider": "custom-spawn"})
	presets := presetService(t, h)
	for _, id := range []string{"standard", "ptc"} {
		registerDelegationPreset(t, h, id, map[string]any{
			"provider": "custom-spawn", "toolName": "shared_delegate", "allowedAgentPresets": []any{"reviewer"},
		})
	}
	standard := agentOnPreset(t, h, "shared-standard", "standard")
	moving := agentOnPreset(t, h, "shared-moving", "standard")
	ptc := agentOnPreset(t, h, "shared-ptc", "ptc")
	standardDefinition := visibleTool(t, h, standard.Agent, "shared_delegate")
	ptcDefinition := visibleTool(t, h, ptc.Agent, "shared_delegate")
	if standardDefinition == nil || ptcDefinition == nil {
		t.Fatal("both presets must expose the delegation tool")
	}
	if standardDefinition == ptcDefinition {
		t.Fatal("different preset generations must own different definitions")
	}
	if got := visibleTool(t, h, moving.Agent, "shared_delegate"); got != standardDefinition {
		t.Fatal("two Agents on one preset must share one definition")
	}
	expected := map[string]*tools.ToolDefinition{"standard": standardDefinition, "ptc": ptcDefinition}
	for _, preset := range []string{"ptc", "standard", "ptc", "standard"} {
		if _, err := presets.Select(moving.Agent, preset); err != nil {
			t.Fatalf("select %s: %v", preset, err)
		}
		if got := visibleTool(t, h, moving.Agent, "shared_delegate"); got != expected[preset] {
			t.Fatalf("after selecting %s the tool is not that generation's definition", preset)
		}
	}
	// Disposing the unrelated Agent leaves the shared definition in place.
	if err := standard.Dispose(); err != nil {
		t.Fatalf("dispose standard: %v", err)
	}
	if got := visibleTool(t, h, moving.Agent, "shared_delegate"); got != standardDefinition {
		t.Fatal("a remaining Agent must keep the shared definition")
	}
	// Acquiring and releasing the definition scope, then unregistering the
	// preset, must not disturb a mounted Agent.
	lease, err := presets.AcquireScope("standard")
	if err != nil {
		t.Fatalf("acquire scope: %v", err)
	}
	if lease.Key == nil {
		t.Fatal("the lease must carry a scope key")
	}
	if err := lease.Dispose(); err != nil {
		t.Fatalf("release lease: %v", err)
	}
	if got := visibleTool(t, h, moving.Agent, "shared_delegate"); got != standardDefinition {
		t.Fatal("the unmounted definition scope must not remove a mounted Agent's tool")
	}
	if err := moving.Dispose(); err != nil {
		t.Fatalf("dispose moving: %v", err)
	}
	if got := visibleTool(t, h, ptc.Agent, "shared_delegate"); got != ptcDefinition {
		t.Fatal("the other preset's definition must survive")
	}
}

// TestPresetDelegationSchemasAppearAsSoonAsTheSwitchCompletes translates
// "exposes delegation schemas as soon as a configured preset switch completes":
// every switch immediately exposes the tool to both the live tool list and the
// next model request, and the request header carries the same tools.
func TestPresetDelegationSchemasAppearAsSoonAsTheSwitchCompletes(t *testing.T) {
	h := composeWithPresets(t, map[string]any{"provider": "custom-spawn"})
	registerDelegationPreset(t, h, "explorer", map[string]any{})
	presets := presetService(t, h)
	for _, id := range []string{"planning", "coding"} {
		registerDelegationPreset(t, h, id, map[string]any{
			"provider": "custom-spawn", "toolName": "switch_delegate",
			"allowedAgentPresets": []any{"writer", "reviewer", "explorer"},
		})
	}
	owner := agentOnPreset(t, h, "switch-ready", "planning")
	type view struct {
		preset string
		names  []string
	}
	views := []view{}
	for _, preset := range []string{"coding", "planning", "coding", "planning"} {
		if _, err := presets.Select(owner.Agent, preset); err != nil {
			t.Fatalf("select %s: %v", preset, err)
		}
		definitions, err := h.tools.GetAll(scope.ScopeOf(owner.Agent.Ctx()))
		if err != nil {
			t.Fatalf("getAll: %v", err)
		}
		names := make([]string, 0, len(definitions))
		for _, definition := range definitions {
			names = append(names, definition.Name)
		}
		views = append(views, view{preset: preset, names: names})
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("Ready.")}
	if err := owner.Agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Reply with Ready.")},
		llm.MessageSource{Kind: "user"})); err != nil {
		t.Fatalf("followup: %v", err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := owner.Agent.WhenIdle(idle); err != nil {
		t.Fatalf("whenIdle: %v", err)
	}
	for _, entry := range views {
		found := false
		for _, name := range entry.names {
			if name == "switch_delegate" {
				found = true
			}
		}
		if !found {
			t.Fatalf("tools after selecting %s = %v", entry.preset, entry.names)
		}
	}
	requests := h.adapter.requestsSnapshot()
	if len(requests) == 0 {
		t.Fatal("no model request was recorded")
	}
	names := []string{}
	for _, schema := range requests[0].Tools {
		names = append(names, schema.Name)
	}
	if !containsString(names, "switch_delegate") {
		t.Fatalf("request tools = %v", names)
	}
	header := requestHeaderTools(t, owner.Agent.Session())
	if !equalStrings(header, names) {
		t.Fatalf("request header tools = %v, request tools = %v", header, names)
	}
}

// requestHeaderTools reads the last request/header's tools from the child log.
func requestHeaderTools(t *testing.T, s *session.Session) []string {
	t.Helper()
	for _, event := range s.SnapshotEvents(0, s.Seq()) {
		if event.Type != "request/header" {
			continue
		}
		var payload struct {
			Header struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"header"`
		}
		if err := event.DecodeData(&payload); err != nil {
			t.Fatalf("header payload: %v", err)
		}
		names := make([]string, 0, len(payload.Header.Tools))
		for _, tool := range payload.Header.Tools {
			names = append(names, tool.Name)
		}
		return names
	}
	return nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
