// Ports the sandbox/approval halves of DSH
// packages/subagent/subagent/tests/activation-policy.spec.ts and
// tests/continuation-inheritance.spec.ts that PARITY.md listed as not yet
// translated: a delegated child's log starts with the parent's explicit sandbox
// override and the pinned `never` approval policy, both marked
// `source: 'delegation'`; an unswitched parent still pins approval but leaves
// the sandbox on the deployment default; and the capture made at the delegation
// boundary wins over a later parent change.
//
// The permission-preset identity half of those cases stubs
// `ctx.permissionPresets.current` in DSH; the Go service key is a concrete type
// with no module-level stub, so that half stays in the recorded "no test seam"
// class (see PARITY).

package subagent_test

import (
	"context"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// composePolicy mounts the subagent composition plus the sandbox and approval
// policy services DSH's `setupWalled` provides.
func composePolicy(t *testing.T) *host {
	t.Helper()
	h := compose(t)
	mount(t, h.root, &sandboxpolicy.Plugin{}, map[string]any{
		"mode": "workspace-write", "workspaceRoot": t.TempDir(),
	})
	mount(t, h.root, &userapproval.Plugin{}, nil)
	return h
}

// setParentSandboxMode records one explicit sandbox override on the parent.
func setParentSandboxMode(t *testing.T, sess *session.Session, mode string) {
	t.Helper()
	if _, err := sess.Append(sandboxpolicy.EventMode, sandboxpolicy.ModeData{Mode: mode}, nil); err != nil {
		t.Fatalf("set sandbox mode: %v", err)
	}
}

// eventData reads one event's decoded data.
func childEventTypes(sess *session.Session) []string {
	types := []string{}
	for _, event := range sess.Events() {
		types = append(types, event.Type)
	}
	return types
}

// TestSpawnChildRecordsTheParentSandboxOverrideAndApprovalPin ports "records the
// parent sandbox override and the approval pin before publishing a spawn child"
// (the policy half): the child's log starts with the delegated sandbox mode and
// the delegated `never` approval policy, in that order.
func TestSpawnChildRecordsTheParentSandboxOverrideAndApprovalPin(t *testing.T) {
	h := composePolicy(t)
	parent := h.createAgent(t, "policy-parent", t.TempDir())
	setParentSandboxMode(t, parent.Session(), "read-only")
	policy, ok := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(parent.Session())
	if !ok || policy != "read-only" {
		t.Fatalf("the parent override = %q, %v", policy, ok)
	}
	if _, overridden := mustGet(t, h.root, userapproval.Key).OverrideOf(parent.Session()); overridden {
		t.Fatal("the parent has no approval override: the pin must not depend on one")
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("child done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn",
		Label:    "policy child",
		Prompt:   []llm.ContentBlock{llm.TextBlock("work")},
		Parent:   parent,
		Signal:   context.Background(),
		Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = started.Dispose() }()
	child, live := h.agents.Get(started.ChildID)
	if !live {
		t.Fatalf("the child %q is not live", started.ChildID)
	}
	// DSH asserts slice(2, 4): the child log opens with its descriptor and model
	// selection, then the delegated sandbox mode and the pinned approval policy.
	types := childEventTypes(child.Session())
	if len(types) < 4 || types[2] != sandboxpolicy.EventMode || types[3] != userapproval.EventPolicy {
		t.Fatalf("the child log must record the delegated sandbox mode then approval policy: %v", types)
	}
	if mode, ok := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(child.Session()); !ok || mode != "read-only" {
		t.Fatalf("the child sandbox override = %q, %v", mode, ok)
	}
	if pinned, ok := mustGet(t, h.root, userapproval.Key).OverrideOf(child.Session()); !ok || pinned != "never" {
		t.Fatalf("the child approval policy = %q, %v", pinned, ok)
	}
}

// TestUnswitchedSandboxKeepsTheDeploymentDefaultWhilePinningApproval ports
// "leaves an unswitched sandbox on the deployment default while still pinning
// approval": a parent without an explicit mode seeds no sandbox event, so the
// child keeps the deployment default, while approval is still pinned.
func TestUnswitchedSandboxKeepsTheDeploymentDefaultWhilePinningApproval(t *testing.T) {
	h := composePolicy(t)
	parent := h.createAgent(t, "policy-unswitched", t.TempDir())
	if _, overridden := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(parent.Session()); overridden {
		t.Fatal("the parent starts without an override")
	}
	overrides := subagent.CaptureDelegatedPolicyOverrides(parent)
	if overrides.SandboxMode != "" {
		t.Fatalf("an unswitched parent must seed no sandbox mode: %+v", overrides)
	}
	if overrides.ApprovalPolicy != "never" {
		t.Fatalf("approval must still be pinned: %+v", overrides)
	}
	childSession, err := h.sessions.Create(h.root, "policy-unswitched-child", &session.CreateSessionOptions{})
	if err != nil {
		t.Fatalf("create child session: %v", err)
	}
	if err := subagent.AppendDelegatedPolicyOverrides(childSession, overrides); err != nil {
		t.Fatalf("append: %v", err)
	}
	if types := childEventTypes(childSession); len(types) != 1 || types[0] != userapproval.EventPolicy {
		t.Fatalf("only the approval pin may be seeded: %v", types)
	}
	if mode, ok := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(childSession); ok {
		t.Fatalf("the child sandbox must stay on the deployment default, got %q", mode)
	}
}

// TestCaptureAtDelegationWinsOverALaterParentChange ports "captures policy at
// delegation before asynchronous child creation": the snapshot taken at the
// delegation boundary is what the child log records, even if the parent's own
// mode changes before the child log exists.
func TestCaptureAtDelegationWinsOverALaterParentChange(t *testing.T) {
	h := composePolicy(t)
	parent := h.createAgent(t, "policy-capture", t.TempDir())
	setParentSandboxMode(t, parent.Session(), "read-only")
	captured := subagent.CaptureDelegatedPolicyOverrides(parent)
	if captured.SandboxMode != "read-only" {
		t.Fatalf("captured = %+v", captured)
	}
	// The parent moves on before the child is created.
	setParentSandboxMode(t, parent.Session(), "danger-full-access")
	childSession, err := h.sessions.Create(h.root, "policy-capture-child", &session.CreateSessionOptions{})
	if err != nil {
		t.Fatalf("create child session: %v", err)
	}
	if err := subagent.AppendDelegatedPolicyOverrides(childSession, captured); err != nil {
		t.Fatalf("append: %v", err)
	}
	mode, ok := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(childSession)
	if !ok || mode != "read-only" {
		t.Fatalf("the child must keep the captured mode, got %q (%v)", mode, ok)
	}
	if current, _ := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(parent.Session()); current != "danger-full-access" {
		t.Fatalf("the parent mode must have moved on, got %q", current)
	}
}

// TestAppendedDelegatedPolicyLandsAfterAForkPrefix ports "places inherited
// events after a fork prefix so fresh policy wins stale seed state": the
// delegated override is appended after an already-seeded prefix, so the fresh
// policy wins.
func TestAppendedDelegatedPolicyLandsAfterAForkPrefix(t *testing.T) {
	h := composePolicy(t)
	parent := h.createAgent(t, "policy-fork-parent", t.TempDir())
	childSession, err := h.sessions.Create(h.root, "policy-fork-child", &session.CreateSessionOptions{})
	if err != nil {
		t.Fatalf("create child session: %v", err)
	}
	// The fork prefix carries the stale seed policy.
	setParentSandboxMode(t, childSession, "danger-full-access")
	prefixLength := len(childSession.Events())
	fresh := subagent.DelegatedPolicyOverrides{SandboxMode: "read-only"}
	if err := subagent.AppendDelegatedPolicyOverrides(childSession, fresh); err != nil {
		t.Fatalf("append: %v", err)
	}
	events := childSession.Events()
	if len(events) != prefixLength+1 {
		t.Fatalf("events = %d, want %d", len(events), prefixLength+1)
	}
	if events[len(events)-1].Type != sandboxpolicy.EventMode {
		t.Fatalf("the fresh policy must come after the prefix: %v", childEventTypes(childSession))
	}
	if mode, ok := mustGet(t, h.root, sandboxpolicy.Key).OverrideOf(childSession); !ok || mode != "read-only" {
		t.Fatalf("the fresh policy must win, got %q (%v)", mode, ok)
	}
	_ = parent
}
