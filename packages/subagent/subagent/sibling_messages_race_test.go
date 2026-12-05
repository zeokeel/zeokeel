// Port of the cold-restore race cases of DSH
// packages/subagent/subagent/tests/sibling-messages.spec.ts:
//
//   - `it.each([false, true])('restores the target while its creator is still
//     closing (cleanup failure=%s)')` — the clean variant
//   - "leaves the offline creator untouched when target history cannot be read"
//
// DSH places both races with doubles (`handle.dispose` and
// `ctx.sessionQuery.observeSession`). Go has no module-level spy layer, but the
// same *real* boundaries exist and are used here instead:
// `session.OnFlush` holds a closing creator's final checkpoint open
// (`durableFlushGate`), and a damaged JSONL log makes the target's history
// unreadable for the real Session query. The `cleanup failure=true` variant —
// where the creator's disposal itself reports a failure — is covered by the
// teardown-failure cases of `continuation_durability_test.go` (PARITY 偏差 5).

package subagent_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// TestSiblingMessagesRestoresTheTargetWhileItsCreatorIsClosing proves a
// delivery to a settled leaf restores it even while its creator is still
// closing, and that the closing creator stays registered until it settles.
func TestSiblingMessagesRestoresTheTargetWhileItsCreatorIsClosing(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 16})
	router := newMarkerRouter(map[string][]string{"leaf": {"first", "reply"}}, map[string]bool{"branch": true, "leaf": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-closing-creator", t.TempDir())

	branch, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "branch task", Name: "reviewer",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:branch")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	branchAgent, ok := h.agents.Get(branch.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool { return router.countFor("branch") > 0 }) {
		t.Fatal("the branch child never started")
	}
	leaf, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "leaf task", Name: "checker",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:leaf")},
		Parent: branchAgent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(leaf.ChildID); return !live }) {
		t.Fatal("the leaf never settled")
	}

	// Hold the creator's final durability checkpoint: its close is pending from
	// here on (DSH's wrapped `handle.dispose` holds at the same boundary).
	gate := installFlushGate(t, h.root, func(target *session.Session) bool {
		return target.Header().ID == branch.ChildID
	})
	if err := h.runtime.Interrupt(branch.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatal(err)
	}
	gate.wait(t)

	// The delivery must restore the leaf while the creator is still closing.
	if _, err := h.runtime.SendMessage(parent, leaf.ChildID,
		[]llm.ContentBlock{llm.TextBlock("after close")},
		subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
		t.Fatalf("restore during the creator's close: %v", err)
	}
	if live, ok := h.agents.Get(branch.ChildID); !ok || live != branchAgent {
		t.Fatal("the closing creator was released before its close settled")
	}
	gate.open()
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(branch.ChildID); return !live }) {
		t.Fatal("the creator never finished closing")
	}
	if !waitFor(t, 20*time.Second, func() bool {
		for _, record := range storedUserMessages(t, h, leaf.ChildID) {
			if record.Text == "Agent lead sent a message: after close" {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("the leaf never received the relayed message: %+v", storedUserMessages(t, h, leaf.ChildID))
	}
	_ = h.runtime.Interrupt(leaf.ChildID, subagent.AncestorInterruptAuthority(parent))
}

// TestSiblingMessagesLeavesTheOfflineCreatorUntouchedWhenHistoryIsUnreadable
// proves an unreadable target history refuses the restore with NOT_RESUMABLE
// and restores neither the target nor its offline creator.
func TestSiblingMessagesLeavesTheOfflineCreatorUntouchedWhenHistoryIsUnreadable(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 4, "maxActiveSubagents": 16})
	router := newMarkerRouter(map[string][]string{"leaf": {"first"}}, map[string]bool{"branch": true, "leaf": true})
	t.Cleanup(router.stop)
	router.install(h)
	parent := h.createAgent(t, "session-siblings-unreadable", t.TempDir())

	branch, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "branch task", Name: "reviewer",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:branch")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	branchAgent, ok := h.agents.Get(branch.ChildID)
	if !ok || !waitFor(t, 10*time.Second, func() bool { return router.countFor("branch") > 0 }) {
		t.Fatal("the branch child never started")
	}
	leaf, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "leaf task", Name: "checker",
		Prompt: []llm.ContentBlock{llm.TextBlock("TASK:leaf")},
		Parent: branchAgent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(leaf.ChildID); return !live }) {
		t.Fatal("the leaf never settled")
	}
	if err := h.runtime.Interrupt(branch.ChildID, subagent.AncestorInterruptAuthority(parent)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 20*time.Second, func() bool { _, live := h.agents.Get(branch.ChildID); return !live }) {
		t.Fatal("the branch never settled")
	}
	// DSH: `vi.spyOn(ctx.sessionQuery, 'observeSession')` throws for the leaf.
	// The real seam is the leaf's durable log: an unreadable file makes the
	// same observation fail.
	if !corruptStoredSession(t, h, leaf.ChildID) {
		t.Fatal("the leaf's durable log was not found")
	}
	_, err = h.runtime.SendMessage(parent, leaf.ChildID,
		[]llm.ContentBlock{llm.TextBlock("rejected")},
		subagent.SendMessageOptions{Signal: context.Background()})
	if err == nil {
		t.Fatal("an unreadable target history must refuse the delivery")
	}
	typed, ok := subagent.SubagentErrorOf(err)
	if !ok || typed.Code != subagent.CodeNotResumable {
		t.Fatalf("delivery failure = %v", err)
	}
	if live, ok := h.agents.Get(branch.ChildID); ok && live != nil {
		t.Fatal("the refused delivery restored the offline creator")
	}
	if live, ok := h.agents.Get(leaf.ChildID); ok && live != nil {
		t.Fatal("the refused delivery left the target resident")
	}
}

// corruptStoredSession overwrites one settled child's durable log with garbage
// so the real persistence cannot read it back (DSH's throwing
// `observeSession`). It reports whether the log was found.
func corruptStoredSession(t *testing.T, h *host, id session.SessionID) bool {
	t.Helper()
	root := filepath.Join(h.home, "sessions")
	found := false
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if !strings.Contains(path, string(id)) || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		if writeErr := os.WriteFile(path, []byte("{not a jsonl log}\n"), 0o600); writeErr != nil {
			return writeErr
		}
		found = true
		return nil
	})
	if err != nil {
		t.Fatalf("corrupt %s: %v", id, err)
	}
	return found
}
