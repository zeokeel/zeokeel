// Port of DSH packages/core/session/tests/append.spec.ts.

package session

import (
	"math"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// appendTestMessage is DSH's `message(text)` fixture.
func appendTestMessage(t testing.TB, text string) sf.Value {
	t.Helper()
	return jv(t, `{"role":"user","id":"`+text+`","content":[{"type":"text","text":"`+text+`"}],"source":{"kind":"user"}}`)
}

func TestAppendBatchRejectsEmptyMemberBeforeChangingLogOrSurface(t *testing.T) {
	s, err := NewSession("sparse-append", nil, nil, nil, nil)
	mustOK(t, err)
	inputs := make([]SessionEventInput, 3)
	inputs[0] = SessionEventInput{Type: EventTurnStart, Data: TurnStartData{Turn: 1}}
	inputs[2] = SessionEventInput{Type: EventUserMessage, Data: appendTestMessage(t, "last"), Surface: &SurfaceIntent{SurfaceOp: AppendOp}}
	_, err = s.AppendBatch(inputs)
	mustErr(t, err, "session batch has an empty member at index 1")
	if s.Seq() != 0 {
		t.Fatalf("seq = %d", s.Seq())
	}
	if nodes := s.Surface().Nodes(); len(nodes) != 0 {
		t.Fatalf("nodes = %v", nodes)
	}
}

func TestAppendReadsOnlySurfaceMetadataFromIntent(t *testing.T) {
	s, err := NewSession("options-append", nil, nil, nil, nil)
	mustOK(t, err)
	old, err := s.Append(EventUserMessage, appendTestMessage(t, "old"), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	next := appendTestMessage(t, "new")
	events, err := s.AppendBatch([]SessionEventInput{{
		Type:    EventUserMessage,
		Data:    next,
		Surface: &SurfaceIntent{SurfaceOp: AppendOp, SourceEventSeqs: []SessionSeq{old.Seq}},
	}})
	mustOK(t, err)
	if len(events) != 1 || sf.Stringify(events[0].Data) != sf.Stringify(next) {
		t.Fatalf("data = %s", sf.Stringify(events[0].Data))
	}
	if len(events[0].SourceEventSeqs) != 1 || events[0].SourceEventSeqs[0] != old.Seq {
		t.Fatalf("sourceEventSeqs = %v", events[0].SourceEventSeqs)
	}
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 2 || messages[0].Content[0].Text != "old" || messages[1].Content[0].Text != "new" {
		t.Fatalf("messages = %+v", messages)
	}
}

func TestAppendBatchEmptyAndSingleMember(t *testing.T) {
	s, err := NewSession("empty-append", nil, nil, nil, nil)
	mustOK(t, err)
	events, err := s.AppendBatch([]SessionEventInput{})
	mustOK(t, err)
	if events == nil || len(events) != 0 {
		t.Fatalf("empty batch = %v", events)
	}
	if s.Seq() != 0 {
		t.Fatalf("seq = %d", s.Seq())
	}
	events, err = s.AppendBatch([]SessionEventInput{{Type: EventTurnStart, Data: TurnStartData{Turn: 1}}})
	mustOK(t, err)
	if len(events) != 1 || events[0].Type != EventTurnStart || events[0].Seq != 0 {
		t.Fatalf("events = %+v", events)
	}
	turn, err := DecodeData[TurnStartData](events[0])
	mustOK(t, err)
	if turn.Turn != 1 {
		t.Fatalf("turn = %d", turn.Turn)
	}
}

func TestAppendBatchPublishesEveryMemberAfterCommit(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Create(root, "observed-append", nil)
	mustOK(t, err)
	var observed []int
	_, err = OnEvent(root, func(current *Session, event SessionEvent) {
		if current != session {
			return
		}
		batch, ok := current.CurrentBatchPublication()
		if !ok || batch.Seq != event.Seq {
			t.Errorf("currentBatchPublication = %+v, ok %v", batch, ok)
		}
		if current.Seq() != 2 || len(current.Surface().Nodes()) != 1 {
			t.Errorf("observer must see the complete batch, seq %d nodes %v", current.Seq(), current.Surface().Nodes())
		}
		messages, err := current.DeriveMessages()
		if err != nil || len(messages) != 1 || messages[0].Content[0].Text != "visible" {
			t.Errorf("deriveMessages = %+v, %v", messages, err)
		}
		observed = append(observed, int(event.Seq))
	})
	mustOK(t, err)
	_, err = session.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventUserMessage, Data: appendTestMessage(t, "visible"), Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
	})
	mustOK(t, err)
	if len(observed) != 2 || observed[0] != 0 || observed[1] != 1 {
		t.Fatalf("observed = %v", observed)
	}
	if _, ok := session.CurrentBatchPublication(); ok {
		t.Fatal("batch publication must reset")
	}
}

func TestAppendBatchReplacesAnEarlierMemberInTheSameAppend(t *testing.T) {
	s, err := NewSession("replace-append", nil, nil, nil, nil)
	mustOK(t, err)
	replacement := appendTestMessage(t, "replacement")
	_, err = s.AppendBatch([]SessionEventInput{
		{Type: EventUserMessage, Data: appendTestMessage(t, "original"), Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
		{Type: EventUserMessage, Data: replacement, Surface: &SurfaceIntent{
			SurfaceOp:       ReplaceOp(0, 0),
			SourceEventSeqs: []SessionSeq{0},
		}},
	})
	mustOK(t, err)
	nodes := s.Surface().Nodes()
	if len(nodes) != 1 || nodes[0] != 1 {
		t.Fatalf("nodes = %v", nodes)
	}
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].Content[0].Text != "replacement" {
		t.Fatalf("messages = %+v", messages)
	}
}

func TestAppendBatchRejectsNonJSONBeforePublishingAnyMember(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Create(root, "non-json-append", nil)
	mustOK(t, err)
	var observed []SessionEvent
	_, err = OnEvent(root, func(_ *Session, event SessionEvent) { observed = append(observed, event) })
	mustOK(t, err)
	_, err = session.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventTurnStart, Data: map[string]any{"turn": math.NaN()}},
	})
	mustErr(t, err, `session batch member 1 ("turn/start") carries non-JSON-serializable data`)
	if session.Seq() != 0 || len(observed) != 0 {
		t.Fatalf("seq = %d, observed = %d", session.Seq(), len(observed))
	}
}

func TestAppendBatchContainsAReentrantAppend(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Create(root, "reentrant-batch", nil)
	mustOK(t, err)
	var observed []int
	var reentrantErr error
	_, err = OnEvent(root, func(current *Session, event SessionEvent) {
		if current == session && event.Seq == 0 {
			_, reentrantErr = session.Append(EventRequestContext, map[string]any{"provider": "mock", "model": "mock"}, nil)
		}
	})
	mustOK(t, err)
	_, err = OnEvent(root, func(current *Session, event SessionEvent) {
		if current == session {
			observed = append(observed, int(event.Seq))
		}
	})
	mustOK(t, err)
	_, err = session.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventStepStart, Data: map[string]any{"turn": 1, "step": 1}},
	})
	mustOK(t, err)
	if session.Seq() != 2 {
		t.Fatalf("seq = %d", session.Seq())
	}
	if len(observed) != 2 || observed[0] != 0 || observed[1] != 1 {
		t.Fatalf("observed = %v", observed)
	}
	mustErr(t, reentrantErr, "session append cannot reenter")
}

func TestAppendBatchDetachesOnlyAfterEveryMemberIsObserved(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Prepare("detached-append", nil)
	mustOK(t, err)
	detach, err := store.Enter(session)
	mustOK(t, err)
	mustOK(t, store.Announce(session))
	var observed []int
	_, err = OnEvent(root, func(current *Session, event SessionEvent) {
		live, ok := store.Get(current.ID())
		if !ok || live != current {
			t.Errorf("session must stay live while it publishes: %+v, %v", live, ok)
		}
		detach()
		observed = append(observed, int(event.Seq))
	})
	mustOK(t, err)
	_, err = session.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventStepStart, Data: map[string]any{"turn": 1, "step": 1}},
	})
	mustOK(t, err)
	if len(observed) != 2 || observed[0] != 0 || observed[1] != 1 {
		t.Fatalf("observed = %v", observed)
	}
	if _, ok := store.Get(session.ID()); ok {
		t.Fatal("detach must remove the session")
	}
}

func TestAppendBatchFoldsPrecedingSingleAppends(t *testing.T) {
	s, err := NewSession("mixed-append", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, appendTestMessage(t, "before"), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	if s.Surface().ContentGeneration() != 0 {
		t.Fatalf("contentGeneration = %d", s.Surface().ContentGeneration())
	}
	_, err = s.AppendBatch([]SessionEventInput{
		{Type: EventUserMessage, Data: appendTestMessage(t, "after"), Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
	})
	mustOK(t, err)
	nodes := s.Surface().Nodes()
	if len(nodes) != 2 || nodes[0] != 0 || nodes[1] != 1 {
		t.Fatalf("nodes = %v", nodes)
	}
	if s.Surface().ReplaceGeneration() != 0 {
		t.Fatalf("replaceGeneration = %d", s.Surface().ReplaceGeneration())
	}
}

func TestAppendBatchRetainsCommittedLogWhenALaterCandidateIsInvalid(t *testing.T) {
	s, err := NewSession("rejected-batch", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, appendTestMessage(t, "before"), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	before, err := s.DeriveMessages()
	mustOK(t, err)
	_, err = s.AppendBatch([]SessionEventInput{
		{Type: EventUserMessage, Data: appendTestMessage(t, "candidate"), Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
		{Type: EventUserMessage, Data: appendTestMessage(t, "invalid"), Surface: &SurfaceIntent{SurfaceOp: ReplaceOp(40, 41)}},
	})
	if err == nil {
		t.Fatal("expected the invalid replace to reject the group")
	}
	if s.Seq() != 1 {
		t.Fatalf("seq = %d", s.Seq())
	}
	after, err := s.DeriveMessages()
	mustOK(t, err)
	if len(after) != len(before) || after[0].Content[0].Text != before[0].Content[0].Text {
		t.Fatalf("messages changed: %+v vs %+v", after, before)
	}
	if nodes := s.Surface().Nodes(); len(nodes) != 1 || nodes[0] != 0 {
		t.Fatalf("nodes = %v", nodes)
	}
}
