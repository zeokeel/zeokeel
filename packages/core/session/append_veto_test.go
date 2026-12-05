// Go-only tests for the pre-commit veto (append_veto.go): the point where DSH
// runs `internal/dispatch` validation of `session/event`. Ported from DSH
// packages/core/session/tests/session.spec.ts ("runs internal dispatch
// validation on one frozen candidate before commit and resets after a veto",
// "does not publish a surface transition rejected by internal dispatch",
// "resolves session/event dispatch before commit so instrumentation failure
// cannot hide a logged event") and tests/append.spec.ts ("rejects the entire
// group when dispatch validation vetoes its last event"), plus the Go-only
// disposer contract.

package session

import (
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func TestAppendVetoSeesCandidateBeforeCommitAndResets(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "dispatch-veto", nil)
	mustOK(t, err)

	var logLengths []int
	var seqs []SessionSeq
	var observed []SessionSeq
	reject := true
	remove := s.AddAppendVeto(func(current *Session, event SessionEvent) error {
		if current != s {
			t.Fatalf("veto saw session %v", current.ID())
		}
		logLengths = append(logLengths, len(current.SnapshotEvents(0, SessionLogOffset(current.Seq()))))
		seqs = append(seqs, event.Seq)
		if reject {
			reject = false
			return errors.New("reject first candidate")
		}
		return nil
	})
	defer remove()
	_, err = OnEvent(root, func(current *Session, event SessionEvent) {
		if current == s {
			observed = append(observed, event.Seq)
		}
	})
	mustOK(t, err)

	if _, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil); err == nil || err.Error() != "reject first candidate" {
		t.Fatalf("first append: %v", err)
	}
	if events := s.SnapshotEvents(0, SessionLogOffset(s.Seq())); len(events) != 0 {
		t.Fatalf("log changed after veto: %v", types(events))
	}
	if len(observed) != 0 {
		t.Fatalf("observer published a vetoed event: %v", observed)
	}

	appended, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	if len(logLengths) != 2 || logLengths[0] != 0 || logLengths[1] != 0 {
		t.Fatalf("veto log lengths %v", logLengths)
	}
	if len(seqs) != 2 || seqs[0] != 0 || seqs[1] != 0 {
		t.Fatalf("veto seqs %v", seqs)
	}
	if len(observed) != 1 || observed[0] != appended.Seq {
		t.Fatalf("observer %v, appended seq %v", observed, appended.Seq)
	}
}

// The sandbox-mode fence reads the mode through the session projection; a
// refused surface transition must leave both the log and the surface untouched.
func TestAppendVetoLeavesSurfaceTransitionUnpublished(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "surface-dispatch-veto", nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventStepStart, StepData{Turn: 1, Step: 1}, nil)
	mustOK(t, err)
	source := appendUser(t, s, "u1")
	reject := true
	remove := s.AddAppendVeto(func(*Session, SessionEvent) error {
		if reject {
			reject = false
			return errors.New("reject surface candidate")
		}
		return nil
	})
	defer remove()

	start := source.Seq
	_, err = s.Append(EventUserMessage, llm.Message{
		Role: "user", ID: "u2", Content: []llm.ContentBlock{llm.TextBlock("replacement")},
		Source: llm.MessageSource{Kind: "test"},
	}, &SurfaceIntent{
		SurfaceOp:       ReplaceOp(start, start),
		SourceEventSeqs: []SessionSeq{start},
	})
	if err == nil || err.Error() != "reject surface candidate" {
		t.Fatalf("replacement: %v", err)
	}
	if events := s.SnapshotEvents(0, SessionLogOffset(s.Seq())); len(events) != 3 {
		t.Fatalf("log changed after veto: %v", types(events))
	}
	if nodes := s.Surface().Nodes(); len(nodes) != 1 || nodes[0] != start {
		t.Fatalf("surface nodes %v", nodes)
	}
	if generation := s.Surface().ReplaceGeneration(); generation != 0 {
		t.Fatalf("replace generation %d", generation)
	}

	appendUser(t, s, "u3")
	if nodes := s.Surface().Nodes(); len(nodes) != 2 || nodes[0] != start || nodes[1] != start+1 {
		t.Fatalf("surface nodes after next append %v", nodes)
	}
}

func TestAppendVetoRefusesBatchEntirely(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "veto-batch", nil)
	mustOK(t, err)
	var observed []SessionSeq
	_, err = OnEvent(root, func(current *Session, event SessionEvent) {
		if current == s {
			observed = append(observed, event.Seq)
		}
	})
	mustOK(t, err)
	remove := s.AddAppendVeto(func(_ *Session, event SessionEvent) error {
		if event.Seq == 1 {
			return errors.New("veto final event")
		}
		return nil
	})

	_, err = s.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventUserMessage, Data: llm.Message{
			Role: "user", ID: "candidate", Content: []llm.ContentBlock{llm.TextBlock("candidate")},
			Source: llm.MessageSource{Kind: "user"},
		}, Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
	})
	if err == nil || err.Error() != "veto final event" {
		t.Fatalf("batch: %v", err)
	}
	if events := s.SnapshotEvents(0, SessionLogOffset(s.Seq())); len(events) != 0 {
		t.Fatalf("log changed after batch veto: %v", types(events))
	}
	if nodes := s.Surface().Nodes(); len(nodes) != 0 {
		t.Fatalf("surface nodes %v", nodes)
	}
	if len(observed) != 0 {
		t.Fatalf("observer published vetoed batch: %v", observed)
	}
	remove()
	if _, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatalf("append after veto removal: %v", err)
	}
	if len(observed) != 1 || observed[0] != 0 {
		t.Fatalf("observer %v", observed)
	}
}

func TestAppendVetoDisposerIsIdempotent(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "veto-disposer", nil)
	mustOK(t, err)
	calls := 0
	remove := s.AddAppendVeto(func(*Session, SessionEvent) error { calls++; return nil })
	if _, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	remove()
	remove()
	if _, err := s.Append(EventStepStart, StepData{Turn: 1, Step: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("veto calls %d", calls)
	}
}
