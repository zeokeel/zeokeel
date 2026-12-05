// Port of the last two mount-level cases of DSH
// packages/subagent/tool-subagent/tests/preset-selection.spec.ts:
//
//   - `it.each(['agent restriction', 'inherited historical filter', 'selected
//     historical filter'])('hides preset delegation from schemas, guidance, and
//     execution with %s')` (3 variants)
//   - "switches to a preset with a missing child reference and retries
//     delegation after declaration"
//
// Both cases are cross-package: the delegation tool is mounted by a *preset*
// row (`cordis:subagentTool`), so hiding it is observed on three model-visible
// surfaces at once — the tool list an Agent's scope resolves, the assembled
// guidance section, and the execution pipeline's UNKNOWN_TOOL refusal. The Go
// fixture is the same composition without the direct delegation row (DSH's
// `loader.root.update([])`): only the preset supplies the tool.

package toolsubagent_test

import (
	"context"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
)

// composePresetOnly mounts the preset fixture composition with *no* direct
// delegation row: the tool comes from the preset's own `cordis:subagentTool`
// row (DSH clears the direct row with `loader.root.update([])`).
func composePresetOnly(t *testing.T) *presetHost {
	t.Helper()
	h := composeWithPresets(t, nil)
	return h
}

// presetAgent creates one Agent whose setup mounts a preset.
func presetAgent(t *testing.T, h *presetHost, id session.SessionID, preset string) *agent.AgentHandle {
	t.Helper()
	return agentOnPreset(t, h, id, preset)
}

// visibleNames lists the tool names one Agent's scope resolves.
func visibleNames(t *testing.T, h *presetHost, a agent.Agent) []string {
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

// guidanceText assembles one Agent's prompt and returns the delegation
// guidance section (`tool:subagent`), "" when the section is absent or empty.
func guidanceText(t *testing.T, h *presetHost, a agent.Agent) string {
	t.Helper()
	prompt := getService(t, h.ctx, systemprompt.Key)
	assembly, err := prompt.Assemble(context.Background(), agent.AssembleContextFor(a))
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	for _, section := range assembly.Sections {
		if section.Name == delegationSectionName {
			return section.Text
		}
	}
	return ""
}

// delegationSectionName is DELEGATION_SECTION from the tool row.
const delegationSectionName = "tool:subagent"

// TestHidesPresetDelegationFromSchemasGuidanceAndExecution ports the three
// `hides preset delegation ...` variants: an Agent whose scope denies the
// delegation tool sees no schema, no guidance text, and an UNKNOWN_TOOL
// refusal, while an unrestricted peer keeps all three.
func TestHidesPresetDelegationFromSchemasGuidanceAndExecution(t *testing.T) {
	args := map[string]any{"description": "review task", "prompt": "Review this change."}
	for _, mode := range []string{"agent restriction", "inherited historical filter", "selected historical filter"} {
		t.Run(mode, func(t *testing.T) {
			h := composePresetOnly(t)
			registerDelegationPreset(t, h, "delegating", map[string]any{
				"provider": "custom-spawn", "agentPreset": "reviewer",
			})
			parent := presetAgent(t, h, "restricted-parent", "delegating")
			peer := presetAgent(t, h, "unrestricted-peer", "delegating")

			var subject agent.Agent
			var liftRestriction func()
			switch mode {
			case "agent restriction":
				subject = parent.Agent
				restriction, err := h.tools.Restrict(subject.Ctx(), tools.ToolRestriction{Deny: []string{"subagent"}})
				if err != nil {
					t.Fatalf("restrict: %v", err)
				}
				liftRestriction = restriction.Dispose
			case "inherited historical filter":
				subject = childWithComposition(t, h, "restricted-child", parent.Agent, subagent.ChildComposition{
					ToolFilter: &tools.ToolRestriction{Deny: []string{"subagent"}},
				})
			case "selected historical filter":
				subject = childWithComposition(t, h, "restricted-child", parent.Agent, subagent.ChildComposition{
					AgentPreset: "delegating",
					ToolFilter:  &tools.ToolRestriction{Deny: []string{"subagent"}},
				})
			}
			if names := visibleNames(t, h, subject); containsName(names, "subagent") {
				t.Fatalf("%s: the delegation schema is still visible: %v", mode, names)
			}
			if text := guidanceText(t, h, subject); text != "" {
				t.Fatalf("%s: the delegation guidance is still assembled: %q", mode, text)
			}
			peerGuidance := guidanceText(t, h, peer.Agent)
			if !strings.Contains(peerGuidance, "Start independent delegations with `subagent`") {
				t.Fatalf("%s: the peer lost its guidance: %q", mode, peerGuidance)
			}
			denied := h.call(t, subject, "subagent", args)
			if !denied.IsError || denied.Error == nil || denied.Error.Info == nil || denied.Error.Info.Code != "UNKNOWN_TOOL" {
				t.Fatalf("%s: a hidden tool must fail as UNKNOWN_TOOL: %+v", mode, denied)
			}
			if got := h.starts; len(got) != 0 {
				t.Fatalf("%s: a hidden tool started a provider: %+v", mode, got)
			}
			if names := visibleNames(t, h, peer.Agent); !containsName(names, "subagent") {
				t.Fatalf("%s: the peer lost the delegation schema: %v", mode, names)
			}
			if result := h.call(t, peer.Agent, "subagent", args); result.IsError {
				t.Fatalf("%s: the peer's delegation failed: %+v", mode, result)
			}
			if got := h.starts; len(got) != 1 {
				t.Fatalf("%s: provider starts = %d", mode, len(got))
			}
			if liftRestriction != nil {
				liftRestriction()
				if names := visibleNames(t, h, subject); !containsName(names, "subagent") {
					t.Fatalf("%s: lifting the restriction did not restore the schema: %v", mode, names)
				}
				if text := guidanceText(t, h, subject); !strings.Contains(text, "Start independent delegations with `subagent`") {
					t.Fatalf("%s: lifting the restriction did not restore the guidance: %q", mode, text)
				}
			}
		})
	}
}

// childWithComposition creates one Agent whose setup applies a child
// composition (DSH's `applyChildComposition(owner, parent, {...})`).
func childWithComposition(
	t *testing.T,
	h *presetHost,
	id session.SessionID,
	parent agent.Agent,
	composition subagent.ChildComposition,
) agent.Agent {
	t.Helper()
	handle, err := h.agents.Create(h.ctx, agent.CreateAgentOptions{
		SessionID:    id,
		Meta:         &agent.CreateAgentMeta{Cwd: t.TempDir()},
		AgentOptions: &agent.AgentOptions{Provider: "test", Model: "m1"},
		Setup: func(agentCtx cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			return nil, subagent.ApplyChildComposition(agentCtx, parent, composition)
		},
	})
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
	return handle.Agent
}

// containsName reports whether one tool list carries a name.
func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// TestSwitchesToAPresetWithAMissingChildReferenceAndRetries ports "switches to
// a preset with a missing child reference and retries delegation after
// declaration": the first delegation fails with the registry's RemoteError
// shape, and after the referenced preset is declared the same (shared) tool
// definition delegates successfully.
func TestSwitchesToAPresetWithAMissingChildReferenceAndRetries(t *testing.T) {
	h := composePresetOnly(t)
	// DSH mounts the real spawn provider here (`mountSpawn`): the preset
	// reference is resolved by the provider that composes the child, not by a
	// scripted double.
	mount(t, h.ctx, &subagentspawninprocess.Plugin{}, nil)
	registerDelegationPreset(t, h, "pending-reference", map[string]any{
		"provider": "spawn", "agentPreset": "later",
	})
	presets := presetService(t, h)
	// The preset's tool definition exists while the preset is only leased (its
	// child reference is not declared yet).
	lease, err := presets.AcquireScope("pending-reference")
	if err != nil {
		t.Fatalf("acquire scope: %v", err)
	}
	shared := visibleToolDefinition(t, h, lease)
	if shared == nil {
		t.Fatal("the leased preset exposes no delegation tool")
	}
	if err := lease.Dispose(); err != nil {
		t.Fatalf("release lease: %v", err)
	}

	owner := presetAgent(t, h, "retry-preset", "writer")
	if _, err := presets.Select(owner.Agent, "pending-reference"); err != nil {
		t.Fatalf("select: %v", err)
	}
	if definition := visibleTool(t, h, owner.Agent, "subagent"); definition != shared {
		t.Fatalf("the selected preset must reuse the shared definition: %p vs %p", definition, shared)
	}
	if preset := presets.PresetForSession(owner.Agent.Session()); preset == nil || *preset != "pending-reference" {
		t.Fatalf("preset for session = %v", preset)
	}
	args := map[string]any{"description": "review task", "prompt": "Review this change."}
	failed := h.call(t, owner.Agent, "subagent", args)
	if !failed.IsError {
		t.Fatalf("an undeclared child preset must fail: %+v", failed)
	}
	if text := resultText(failed); !strings.Contains(text, "Unknown agent preset: later") {
		t.Fatalf("failure text = %q", text)
	}
	if failed.Error == nil || failed.Error.Info == nil ||
		failed.Error.Info.Code != "agent-preset/not-found" || failed.Error.Info.Name != "RemoteError" {
		t.Fatalf("failure info = %+v", failed.Error)
	}

	// Declaring the referenced preset makes the retry succeed.
	if _, err := presets.Register(h.ctx, agentpresetregistry.PresetDefinition{ID: "later", Plugins: []any{}}); err != nil {
		t.Fatalf("register later: %v", err)
	}
	// Completion notices must not consume the response scripted for the child.
	if _, err := agent.OnPreStep(h.ctx,
		func(_ context.Context, payload agent.PreStepPayload, next func() (agent.PreStepDecision, error)) (agent.PreStepDecision, error) {
			if payload.Agent == owner.Agent {
				return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
			}
			return next()
		}); err != nil {
		t.Fatal(err)
	}
	retried := h.call(t, owner.Agent, "subagent", args)
	if retried.IsError {
		t.Fatalf("the retried delegation failed: %+v", retried)
	}
	if text := resultText(retried); !strings.Contains(text, "started subagent") {
		t.Fatalf("retried text = %q", text)
	}
	if _, err := h.runtime.WaitForTreeWork(owner.Agent); err != nil {
		t.Fatalf("wait for tree work: %v", err)
	}
	if definition := visibleTool(t, h, owner.Agent, "subagent"); definition != shared {
		t.Fatalf("the retry must keep the shared definition: %p vs %p", definition, shared)
	}
}

// visibleToolDefinition resolves the delegation tool an acquired scope sees.
func visibleToolDefinition(t *testing.T, h *presetHost, lease *agentpresetregistry.ScopeLease) *tools.ToolDefinition {
	t.Helper()
	definition, err := h.tools.Get("subagent", lease.Key)
	if err != nil || definition == nil {
		return nil
	}
	return definition
}

// resultText joins the text blocks of one tool result.
func resultText(result tools.ToolExecutionResult) string {
	var builder strings.Builder
	for _, block := range result.Content {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// ensure the time import stays meaningful for the retry deadline.
var _ = time.Second
