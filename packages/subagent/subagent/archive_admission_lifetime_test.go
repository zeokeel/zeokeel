// Port of the lifetime case of DSH
// packages/subagent/subagent/tests/archive-admission.spec.ts:
//
//	`it.each(['ready', 'failed', 'disposed'])('installs reporting only after
//	identity registration is %s')`
//
// DSH holds the `subagent` projection registration in flight with
// `vi.spyOn(ctx.sessionProjections, 'register')`: while the registration is
// pending the family reports nothing, and its outcome (ready/failed/disposed)
// decides whether it ever reports. Go's `sessionprojection.Register` is
// synchronous — there is no "registration in flight" window (PARITY 偏差 8) —
// so the three outcomes are instead driven through the same registry's own
// refusal/success/disposal and asserted on the same observable surface: the
// `workspace/session-activity` waterfall.

package subagent_test

import (
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// conflictingProjection registers one unit on the identity key the subagents
// row owns, with a different state version, so that row's own registration is
// refused (DSH's "identity registration failed").
func conflictingProjection(t *testing.T, h *archiveHost) *sp.ProjectionHandle[struct{}] {
	t.Helper()
	handle, err := sp.Register(h.root, sp.ProjectionDefinition[struct{}]{
		Key:          "subagent",
		StateVersion: 99,
		Init:         func(session.SessionHeader, session.SessionLogOffset) struct{} { return struct{}{} },
		Apply:        func(state struct{}, _ session.SessionEvent) struct{} { return state },
	})
	if err != nil {
		t.Fatalf("register the conflicting projection: %v", err)
	}
	return handle
}

// TestArchiveAdmissionInstallsReportingAfterIdentityRegistration proves the
// reporting family exists only while the identity projection is installed.
func TestArchiveAdmissionInstallsReportingAfterIdentityRegistration(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		h := archiveHarness(t, true, false)
		parent := h.createSession(t, "initializing-parent", nil)
		h.liveAgent(t, parent, coreagent.StatusIdle)
		child := h.childOf(t, "initializing-child", parent.ID(), "reviewer")
		h.liveAgent(t, child, coreagent.StatusRunning)
		conflict := conflictingProjection(t, h)
		defer conflict.Dispose()

		fiber, err := h.root.Plugin(&subagent.Plugin{}, map[string]any{})
		failure := err
		if failure == nil && fiber != nil {
			failure = fiber.Error()
		}
		if failure == nil {
			t.Fatalf("the identity registration must fail (state %v)", fiber.State())
		}
		if !strings.Contains(failure.Error(), `session projection key "subagent" is already registered`) {
			t.Fatalf("failure = %v", failure)
		}
		if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 0 {
			t.Fatalf("a failed identity registration still reported: %+v", items)
		}
	})
	t.Run("ready", func(t *testing.T) {
		h := archiveHarness(t, true, false)
		parent := h.createSession(t, "initializing-parent", nil)
		h.liveAgent(t, parent, coreagent.StatusIdle)
		child := h.childOf(t, "initializing-child", parent.ID(), "reviewer")
		h.liveAgent(t, child, coreagent.StatusRunning)
		h.row = mountFiber(t, h.root, &subagent.Plugin{}, map[string]any{})
		items := subagentItems(activity(t, h.root, parent.ID()))
		if len(items) != 1 || items[0].ID != "initializing-child" || items[0].Label != "reviewer" {
			t.Fatalf("items = %+v", items)
		}
	})
	t.Run("disposed", func(t *testing.T) {
		h := archiveHarness(t, true, false)
		parent := h.createSession(t, "initializing-parent", nil)
		h.liveAgent(t, parent, coreagent.StatusIdle)
		child := h.childOf(t, "initializing-child", parent.ID(), "reviewer")
		h.liveAgent(t, child, coreagent.StatusRunning)
		h.row = mountFiber(t, h.root, &subagent.Plugin{}, map[string]any{})
		if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 1 {
			t.Fatalf("items before disposal = %+v", items)
		}
		if err := h.row.Dispose(); err != nil {
			t.Fatalf("dispose the row: %v", err)
		}
		if items := subagentItems(activity(t, h.root, parent.ID())); len(items) != 0 {
			t.Fatalf("a disposed identity registration still reported: %+v", items)
		}
	})
}
