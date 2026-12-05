// Port of DSH packages/subagent/subagent/tests/timing-projection.spec.ts and
// the working-directory cases of tests/working-directory.spec.ts.
//
// The timing projection around the child's own descriptor, the identity
// unit's historical one-shot value, and the directory a local child keeps
// across its creation and cold resume.

package subagent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// timingEvent builds one raw event for the pure projection cases; turn ends
// complete normally unless the caller supplies its own data.
func timingEvent(eventType string, seq int, at int64) session.SessionEvent {
	var data any = toJSONValue(nil, map[string]any{})
	switch eventType {
	case session.EventTurnStart:
		data = toJSONValue(nil, session.TurnStartData{Turn: 1})
	case session.EventTurnEnd:
		data = toJSONValue(nil, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}})
	}
	return session.SessionEvent{Type: eventType, Seq: session.SessionSeq(seq), Time: at, Data: data}
}

// timingFold folds one event list into the timing view.
func timingFold(t *testing.T, events []session.SessionEvent) subagent.TimingProjection {
	t.Helper()
	definition := subagent.SubagentTimingProjectionDefinition()
	state := definition.Init(session.SessionHeader{}, 0)
	for _, event := range events {
		state = definition.Apply(state, event)
	}
	view, ok := definition.Wire.View(state).(subagent.TimingProjection)
	if !ok {
		t.Fatalf("timing view = %T", definition.Wire.View(state))
	}
	return view
}

// timingDescriptor is the child's own descriptor event at one time.
func timingDescriptor(seq int, at int64) session.SessionEvent {
	return session.SessionEvent{Type: subagent.EventDescriptor, Seq: session.SessionSeq(seq), Time: at,
		Data: toJSONValue(nil, subagent.DescriptorData{Version: 3, Mode: subagent.DescriptorContinuable, Provider: "spawn", Label: "child"})}
}

// TestTimingProjectionResetsInheritedSeedAtTheDescriptor proves ancestor turns
// are dropped and later completed turns are summed.
func TestTimingProjectionResetsInheritedSeedAtTheDescriptor(t *testing.T) {
	view := timingFold(t, []session.SessionEvent{
		timingEvent(session.EventTurnStart, 0, 100),
		timingDescriptor(1, 110),
		timingEvent(session.EventTurnEnd, 2, 300),
		timingEvent(session.EventTurnStart, 3, 1_000),
		timingDescriptor(4, 1_100),
		timingEvent(session.EventTurnEnd, 5, 4_100),
		timingEvent(session.EventTurnStart, 6, 10_000),
		timingEvent(session.EventTurnEnd, 7, 12_000),
	})
	if view.SettledMs != 5_100 || view.LastTurnCompleted == nil || !*view.LastTurnCompleted || view.Active != nil {
		t.Fatalf("timing view = %+v", view)
	}
}

// TestTimingProjectionKeepsAnOpenTurnAndNeverSubtracts proves a reversed
// boundary contributes nothing and an open turn is exposed.
func TestTimingProjectionKeepsAnOpenTurnAndNeverSubtracts(t *testing.T) {
	view := timingFold(t, []session.SessionEvent{
		timingEvent(session.EventTurnStart, 0, 1_000),
		timingDescriptor(1, 1_100),
		timingEvent(session.EventTurnEnd, 2, 900),
		timingEvent(session.EventTurnStart, 3, 2_000),
		timingEvent(session.EventAssistantAttempt, 4, 2_500),
	})
	if view.SettledMs != 0 || view.Active == nil || view.Active.Since != 2_000 || view.Active.Through != 2_500 {
		t.Fatalf("timing view = %+v", view)
	}
	if view.LastTurnCompleted != nil {
		t.Fatalf("an open turn has no completion: %+v", view)
	}
}

// TestTimingProjectionPublishesOnlyTheLatestCompletion proves the last closed
// turn's completion is replaced by a newer closed turn and cleared when
// another turn opens.
func TestTimingProjectionPublishesOnlyTheLatestCompletion(t *testing.T) {
	interrupted := timingFold(t, []session.SessionEvent{
		timingEvent(session.EventTurnStart, 0, 100),
		timingDescriptor(1, 110),
		timingEvent(session.EventTurnEnd, 2, 200),
		timingEvent(session.EventTurnStart, 3, 300),
		{Type: session.EventTurnEnd, Seq: 4, Time: 400, Data: toJSONValue(nil, session.TurnEndData{
			Turn: 2, Reason: session.TurnEndReason{Kind: session.TurnEndInterrupted},
		})},
	})
	if interrupted.SettledMs != 200 || interrupted.LastTurnCompleted == nil || *interrupted.LastTurnCompleted {
		t.Fatalf("interrupted view = %+v", interrupted)
	}
	open := timingFold(t, []session.SessionEvent{
		timingEvent(session.EventTurnStart, 0, 100),
		timingDescriptor(1, 110),
		timingEvent(session.EventTurnEnd, 2, 200),
		timingEvent(session.EventTurnStart, 3, 300),
	})
	if open.SettledMs != 100 || open.Active == nil || open.Active.Since != 300 || open.Active.Through != 300 {
		t.Fatalf("open view = %+v", open)
	}
}

// TestTimingProjectionIgnoresPreDescriptorFacts proves completed pre-descriptor
// turns and unrelated events change nothing.
func TestTimingProjectionIgnoresPreDescriptorFacts(t *testing.T) {
	definition := subagent.SubagentTimingProjectionDefinition()
	initial := definition.Init(session.SessionHeader{}, 0)
	if next := definition.Apply(initial, timingEvent(session.EventAssistantAttempt, 0, 1)); next != initial {
		t.Fatal("an unrelated event must keep the same state")
	}
	if next := definition.Apply(initial, timingEvent(session.EventTurnEnd, 1, 2)); next != initial {
		t.Fatal("a pre-descriptor turn end must keep the same state")
	}
	descriptor := definition.Apply(initial, timingDescriptor(2, 3))
	if next := definition.Apply(descriptor, timingEvent(session.EventTurnEnd, 3, 4)); next != descriptor {
		t.Fatal("a completed pre-descriptor turn must not settle")
	}
	view := timingFold(t, []session.SessionEvent{
		timingEvent(session.EventTurnStart, 0, 100),
		timingEvent(session.EventTurnEnd, 1, 200),
		timingDescriptor(2, 300),
	})
	if view.SettledMs != 0 || view.Active != nil {
		t.Fatalf("pre-descriptor history = %+v", view)
	}
}

// TestIdentityProjectionKeepsHistoricalOneShotShape proves a historical
// one-shot descriptor exposes its mode and seq without an invented label.
func TestIdentityProjectionKeepsHistoricalOneShotShape(t *testing.T) {
	definition := subagent.SubagentIdentityProjectionDefinition()
	state := definition.Init(session.SessionHeader{}, 0)
	state = definition.Apply(state, session.SessionEvent{Type: subagent.EventDescriptor, Seq: 1, Time: 110,
		Data: toJSONValue(nil, subagent.DescriptorData{Version: 3, Mode: subagent.DescriptorOneShot, Provider: "spawn"})})
	view, ok := definition.Wire.View(state).(subagent.IdentityProjection)
	if !ok {
		t.Fatalf("identity view = %T", definition.Wire.View(state))
	}
	if view.Mode != subagent.DescriptorOneShot || view.Seq != 1 || view.Label != "" {
		t.Fatalf("identity view = %+v", view)
	}
}

// TestChildInheritsTheParentsCurrentDirectoryIndependentlyOfItsOrigin proves a
// spawn child keeps the Session's creation directory while the live directory
// follows the parent's current selection, without changing on later moves.
func TestChildInheritsTheParentsCurrentDirectoryIndependentlyOfItsOrigin(t *testing.T) {
	h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	origin := t.TempDir()
	first := t.TempDir()
	second := t.TempDir()
	directory := mustGet(t, h.root, workingdirectory.Key)
	parent := h.createAgent(t, "session-wd-parent", origin)
	if _, err := directory.Set(context.Background(), parent, first); err != nil {
		t.Fatal(err)
	}
	selected, err := directory.Set(context.Background(), parent, second)
	if err != nil {
		t.Fatal(err)
	}
	h.adapter.steps = [][]llm.StreamChunk{textChunks("done")}
	started, err := h.runtime.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "child", Prompt: []llm.ContentBlock{llm.TextBlock("work")},
		Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryParent,
	})
	if err != nil {
		t.Fatal(err)
	}
	child := childSessionOf(t, h, started.ChildID)
	if child.Header().Cwd != origin {
		t.Fatalf("child header cwd = %q, want %q", child.Header().Cwd, origin)
	}
	if got := directory.Get(child); got != selected {
		t.Fatalf("child directory = %q, want %q", got, selected)
	}
	// Moving the parent again does not move the child.
	if _, err := directory.Set(context.Background(), parent, first); err != nil {
		t.Fatal(err)
	}
	if got := directory.Get(child); got != selected {
		t.Fatalf("child directory changed to %q", got)
	}
	settle(t, started)
}

// TestColdResumeRetainsAnExplicitDirectory proves an explicitly selected child
// directory survives a cold resume of the same child Session.
func TestColdResumeRetainsAnExplicitDirectory(t *testing.T) {
	for _, form := range []string{"relative", "absolute"} {
		t.Run(form, func(t *testing.T) {
			h := composeWith(t, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
			origin := t.TempDir()
			first := t.TempDir()
			second := t.TempDir()
			directory := mustGet(t, h.root, workingdirectory.Key)
			parent := h.createAgent(t, "session-wd-cold", origin)
			h.adapter.steps = [][]llm.StreamChunk{textChunks("child"), textChunks("continued")}
			relative, expected := second, second
			if form == "relative" {
				relative = "second"
				expected = filepath.Join(origin, "second")
				if err := os.MkdirAll(expected, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			started, err := h.runtime.StartActivation(subagent.ActivationSpec{
				Provider: "spawn", Label: "directory child", Cwd: relative,
				Prompt: []llm.ContentBlock{llm.TextBlock("child")},
				Parent: parent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
			})
			if err != nil {
				t.Fatal(err)
			}
			settle(t, started)
			if _, err := directory.Set(context.Background(), parent, first); err != nil {
				t.Fatal(err)
			}
			if _, err := h.runtime.SendMessage(parent, started.ChildID, []llm.ContentBlock{llm.TextBlock("continue")},
				subagent.SendMessageOptions{Signal: context.Background()}); err != nil {
				t.Fatal(err)
			}
			if !waitFor(t, 20*time.Second, func() bool {
				live, ok := h.agents.Get(started.ChildID)
				return !ok || live == nil
			}) {
				t.Fatal("the resumed child never settled")
			}
			header, events := h.openStored(t, started.ChildID)
			if header.Cwd != origin {
				t.Fatalf("stored header cwd = %q", header.Cwd)
			}
			lastCwd := ""
			for _, event := range events {
				if event.Type != workingdirectory.EventWorkspaceRootChange {
					continue
				}
				data, err := session.DecodeData[workingdirectory.WorkspaceRootChangeData](event)
				if err != nil {
					t.Fatal(err)
				}
				lastCwd = data.Cwd
			}
			if lastCwd != realDirectory(t, expected) {
				t.Fatalf("last workspace root = %q, want %q", lastCwd, realDirectory(t, expected))
			}
		})
	}
}

// realDirectory resolves a temporary directory the way the service publishes
// it (symlink-free absolute path).
func realDirectory(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}
