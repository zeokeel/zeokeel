// Port of DSH packages/subagent/subagent/tests/child-agent.spec.ts.
//
// Child Agent option resolution and delegation depth limits: the parent's
// route and route-owned effort, explicit overrides, and the exact integer
// range of the depth cap.

package subagent

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// childAgentParent is the spec's parentAgent: configured options plus one
// durable current selection.
func childAgentParent(selection *agent.ModelSelection) *stubAgent {
	maxTokens := 512
	return &stubAgent{
		id:        "parent",
		options:   &agent.AgentOptions{Provider: "parent-provider", Model: "parent-model", ReasoningEffort: "high", MaxTokens: &maxTokens},
		selection: selection,
		header:    session.SessionHeader{DelegationDepth: intPtr(0)},
	}
}

// TestChildOptionsInheritTheParentRoute proves an unrequested child inherits
// provider, model, effort, output cap, and its own depth.
func TestChildOptionsInheritTheParentRoute(t *testing.T) {
	parent := childAgentParent(nil)
	options := ResolveChildAgentOptions(parent, nil, 1)
	if options.Provider != "parent-provider" || options.Model != "parent-model" ||
		options.ReasoningEffort != "high" || options.MaxTokens == nil || *options.MaxTokens != 512 {
		t.Fatalf("inherited options = %+v", options)
	}
	if options.SubagentDepth == nil || *options.SubagentDepth != 1 {
		t.Fatalf("depth = %v", options.SubagentDepth)
	}
}

// TestChildOptionsKeepEffortForTheSameRoute proves an override that leaves the
// route untouched keeps the parent's effort.
func TestChildOptionsKeepEffortForTheSameRoute(t *testing.T) {
	parent := childAgentParent(nil)
	options := ResolveChildAgentOptions(parent, &agent.AgentOptions{Model: "parent-model"}, 1)
	if options.ReasoningEffort != "high" {
		t.Fatalf("same route effort = %+v", options)
	}
	// An explicit child depth override is replaced by the resolved depth.
	options = ResolveChildAgentOptions(parent, &agent.AgentOptions{SubagentDepth: intPtr(9)}, 2)
	if options.SubagentDepth == nil || *options.SubagentDepth != 2 {
		t.Fatalf("resolved depth = %v", options.SubagentDepth)
	}
}

// TestChildOptionsClearEffortOnRouteChange proves a changed provider or model
// without an explicit effort clears the route-owned effort.
func TestChildOptionsClearEffortOnRouteChange(t *testing.T) {
	parent := childAgentParent(nil)
	changed := ResolveChildAgentOptions(parent, &agent.AgentOptions{Model: "child-model"}, 1)
	if changed.ReasoningEffort != "" || changed.Model != "child-model" || changed.Provider != "parent-provider" {
		t.Fatalf("route change = %+v", changed)
	}
	if changed.MaxTokens == nil || *changed.MaxTokens != 512 {
		t.Fatalf("maxTokens must survive: %+v", changed)
	}
	if parent.options.ReasoningEffort != "high" {
		t.Fatal("the parent choice must not be mutated")
	}
}

// TestChildOptionsKeepAnExplicitEffortOnRouteChange proves an explicit child
// effort wins over the clearing rule.
func TestChildOptionsKeepAnExplicitEffortOnRouteChange(t *testing.T) {
	parent := childAgentParent(nil)
	explicit := ResolveChildAgentOptions(parent, &agent.AgentOptions{
		Provider: "child-provider", Model: "child-model", ReasoningEffort: "max",
	}, 1)
	if explicit.Provider != "child-provider" || explicit.Model != "child-model" || explicit.ReasoningEffort != "max" {
		t.Fatalf("explicit effort = %+v", explicit)
	}
}

// TestChildOptionsInheritTheRecordedSelection proves a durable selection that
// the parent has not used in a request yet is still inherited.
func TestChildOptionsInheritTheRecordedSelection(t *testing.T) {
	parent := childAgentParent(&agent.ModelSelection{Provider: "current-provider", Model: "current-model", ReasoningEffort: "low"})
	options := ResolveChildAgentOptions(parent, nil, 1)
	if options.Provider != "current-provider" || options.Model != "current-model" || options.ReasoningEffort != "low" {
		t.Fatalf("recorded selection = %+v", options)
	}
	if options.MaxTokens == nil || *options.MaxTokens != 512 {
		t.Fatalf("output cap = %+v", options)
	}
}

// TestChildOptionsOmitAdapterDefaultedEffort proves an adapter-defaulted
// effort is not inherited as a route choice.
func TestChildOptionsOmitAdapterDefaultedEffort(t *testing.T) {
	parent := childAgentParent(&agent.ModelSelection{Provider: "parent-provider", Model: "parent-model"})
	options := ResolveChildAgentOptions(parent, nil, 1)
	if options.ReasoningEffort != "" {
		t.Fatalf("adapter-defaulted effort must stay absent: %+v", options)
	}
}

// TestChildDepthRejectsAnInvalidRuntimeDepth proves the runtime depth option
// must be a non-negative safe integer.
func TestChildDepthRejectsAnInvalidRuntimeDepth(t *testing.T) {
	for _, depth := range []int{-1, -2} {
		parent := &stubAgent{id: "parent", options: &agent.AgentOptions{SubagentDepth: intPtr(depth)}}
		_, err := ResolveChildDepth(parent, nil)
		typed, ok := SubagentErrorOf(err)
		if !ok || typed.Code != CodeInvalidDepth {
			t.Fatalf("depth %d = %v", depth, err)
		}
		if !strings.Contains(typed.Error(), "agent subagentDepth must be a non-negative safe integer") {
			t.Fatalf("depth message = %v", typed)
		}
	}
}

// TestChildDepthRejectsBeyondTheExactIntegerRange proves the child depth stays
// inside the exact integer range.
func TestChildDepthRejectsBeyondTheExactIntegerRange(t *testing.T) {
	// The persisted header is the authoritative floor, so a parent already at
	// the largest exact integer cannot delegate further.
	parent := &stubAgent{id: "parent", depth: intPtr(maxSafeInteger)}
	if _, err := ResolveChildDepth(parent, nil); err == nil || !strings.Contains(err.Error(), "exceeds the safe-integer range") {
		t.Fatalf("range check = %v", err)
	}
}

// TestChildSessionMetaCarriesLineage proves the child's durable creation meta
// copies the parent workspace and records its own depth.
func TestChildSessionMetaCarriesLineage(t *testing.T) {
	parent := childAgentParent(nil)
	parent.header.Cwd = "/workspace/project"
	meta := ChildSessionMeta(parent, 2, false, "")
	if meta.Cwd != "/workspace/project" || meta.ParentSession != "parent" ||
		meta.Origin != session.OriginSubagent || meta.DelegationDepth == nil || *meta.DelegationDepth != 2 ||
		meta.IsSeeded {
		t.Fatalf("child meta = %+v", meta)
	}
	seeded := ChildSessionMeta(parent, 1, true, "preset-x")
	if !seeded.IsSeeded || seeded.AgentPreset != "preset-x" {
		t.Fatalf("seeded meta = %+v", seeded)
	}
}
