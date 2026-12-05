// Port of DSH packages/subagent/subagent/tests/model-selection-lifecycle.spec.ts.
//
// `selectModel` on a resident child records the choice through the child's own
// Session, then confirms it survived the durability checkpoint: without a
// persistence backend the request is refused up front, and an unconfirmed
// append is reported as an uncertain durable outcome.

package subagent_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// TestSelectModelRequiresPersistence proves a volatile child's selection is
// refused before anything is recorded, even with an unrelated flush listener.
func TestSelectModelRequiresPersistence(t *testing.T) {
	h := composeWithOptions(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}, false)
	if _, err := session.OnFlush(h.root, func(context.Context, *session.Session) error { return nil }); err != nil {
		t.Fatal(err)
	}
	parent := h.createAgent(t, "session-model-selection-volatile", t.TempDir())
	h.adapter.steps = [][]llm.StreamChunk{textChunks("answer"), textChunks("second")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "volatile child",
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = started.Dispose() })
	_, err = h.runtime.SelectModel(started.ChildID,
		agent.ModelSelection{Provider: "test", Model: "selected"},
		subagent.UserInterruptAuthority(), waitContext(t, 20*time.Second))
	if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodePersistenceUnavailable {
		t.Fatalf("select model error = %v", err)
	}
	child, ok := h.agents.Get(started.ChildID)
	if !ok {
		t.Fatal("the child must stay live")
	}
	current := child.Model().Current()
	if current == nil || current.Provider != "test" || current.Model != "m1" {
		t.Fatalf("current selection = %+v", current)
	}
}

// TestSelectModelReportsUnconfirmedPersistence proves a child created before
// the backend was mounted keeps the selected route but is reported as an
// uncertain durable outcome, and that no durable child log exists.
func TestSelectModelReportsUnconfirmedPersistence(t *testing.T) {
	h := composeWithOptions(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4}, false)
	if _, err := session.OnFlush(h.root, func(context.Context, *session.Session) error { return nil }); err != nil {
		t.Fatal(err)
	}
	parent := h.createAgent(t, "session-model-selection-unconfirmed", t.TempDir())
	// The child stays resident (its turn is held open) while the backend is
	// mounted after its creation, exactly the DSH harness's hang fixture.
	gate := make(chan struct{})
	h.adapter.setGate(gate)
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "volatile child",
		Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = started.Dispose() })
	// Cleanups run last-in first-out: the gate opens before disposal.
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	h.mountPersistence()
	selected := agent.ModelSelection{Provider: "test", Model: "selected"}
	_, err = h.runtime.SelectModel(started.ChildID, selected,
		subagent.UserInterruptAuthority(), waitContext(t, 20*time.Second))
	if typed, ok := subagent.SubagentErrorOf(err); !ok || typed.Code != subagent.CodePersistenceUnconfirmed {
		t.Fatalf("select model error = %v", err)
	}
	child, ok := h.agents.Get(started.ChildID)
	if !ok {
		t.Fatal("the child must stay live")
	}
	if current := child.Model().Current(); current == nil || *current != selected {
		t.Fatalf("current selection = %+v", current)
	}
	// The child's log was never created by a mounted backend.
	backend, err := sessionpersistencejsonl.NewJsonlSessionPersistence(
		sessionpersistencejsonl.Config{Root: h.home + "/sessions", Compression: sessionpersistencejsonl.CompressionNone},
		sessionpersistencejsonl.NewJsonlBackendTracker("subagent-model-selection"),
		func(string) {},
	)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := backend.Open(context.Background(), started.ChildID, sessionpersistence.AccessRead)
	if err == nil {
		handle.Close()
		t.Fatalf("a durable child log must not exist for %q", started.ChildID)
	}
	if _, notFound := err.(*sessionpersistence.SessionPersistenceNotFoundError); !notFound {
		t.Fatalf("open error = %v (%T)", err, fmt.Errorf("%w", err))
	}
}
