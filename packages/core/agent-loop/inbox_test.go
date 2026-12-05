// Port of DSH packages/core/agent-loop/tests/inbox.spec.ts,
// inbox-projection.spec.ts and inbox-settlement.spec.ts (selected cases; see
// PARITY.md).

package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func ids(messages []llm.Message) []llm.MessageID {
	out := []llm.MessageID{}
	for _, message := range messages {
		out = append(out, message.ID)
	}
	return out
}

func TestReplacesAPendingMessageByIdentityAcrossBothLists(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "replace-inbox", nil)
	var mu sync.Mutex
	var inserted, discarded []llm.MessageID
	if _, err := coreagent.OnInboxInserted(h.root, func(p coreagent.InboxInsertedPayload) error {
		mu.Lock()
		inserted = append(inserted, p.Message.ID)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnInboxDiscarded(h.root, func(p coreagent.InboxDiscardedPayload) error {
		mu.Lock()
		discarded = append(discarded, p.Message.ID)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	original, nextStep, replacement := userMessage("original"), userMessage("step"), userMessage("replacement")
	editedStep := nextStep.Clone()
	editedStep.Content = []llm.ContentBlock{llm.TextBlock("edited step")}
	inbox := a.Inbox()
	must(t, inbox.Append(coreagent.NextTurn, original))
	must(t, inbox.Append(coreagent.NextStep, nextStep))

	if replaced, err := inbox.Replace(userMessage("missing").ID, replacement); err != nil || replaced {
		t.Fatalf("missing replace %v %v", replaced, err)
	}
	if replaced, err := inbox.Replace(original.ID, replacement); err != nil || !replaced {
		t.Fatal(err)
	}
	if replaced, err := inbox.Replace(nextStep.ID, editedStep); err != nil || !replaced {
		t.Fatal(err)
	}
	if got := inbox.NextTurn(); len(got) != 1 || got[0].ID != replacement.ID {
		t.Fatalf("next-turn %v", got)
	}
	if got := inbox.NextStep(); len(got) != 1 || got[0].Content[0].Text != "edited step" {
		t.Fatalf("next-step %v", got)
	}
	mu.Lock()
	if !slices.Equal(discarded, []llm.MessageID{original.ID, nextStep.ID}) ||
		!slices.Equal(inserted, []llm.MessageID{original.ID, nextStep.ID, replacement.ID, editedStep.ID}) {
		t.Fatalf("discarded %v inserted %v", discarded, inserted)
	}
	mu.Unlock()
	if _, err := inbox.Replace(editedStep.ID, replacement); err == nil || err.Error() != fmt.Sprintf(`message "%s" is already pending`, replacement.ID) {
		t.Fatalf("err %v", err)
	}
}

func TestNormalizesSpliceCoordinatesAndRejectsDuplicates(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "splice-inbox", nil)
	first, second, prefixed := userMessage("first"), userMessage("second"), userMessage("prefixed")
	inbox := a.Inbox()
	if _, err := inbox.Splice(coreagent.NextTurn, 0, 0, []llm.Message{first, second}); err != nil {
		t.Fatal(err)
	}
	removed, err := inbox.Splice(coreagent.NextTurn, -1, 1, nil)
	if err != nil || !slices.Equal(ids(removed), []llm.MessageID{second.ID}) {
		t.Fatalf("removed %v %v", removed, err)
	}
	must(t, inbox.Prepend(coreagent.NextTurn, prefixed))
	if got := ids(inbox.NextTurn()); !slices.Equal(got, []llm.MessageID{prefixed.ID, first.ID}) {
		t.Fatalf("next-turn %v", got)
	}
	if ok, err := inbox.Remove(second.ID); ok || err != nil {
		t.Fatalf("remove %v %v", ok, err)
	}
	if err := inbox.Append(coreagent.NextStep, first); err == nil || err.Error() != fmt.Sprintf(`message "%s" is already pending`, first.ID) {
		t.Fatalf("err %v", err)
	}
	// An out-of-range start clamps to the end (DSH Infinity / large starts).
	if _, err := inbox.Splice(coreagent.NextTurn, infinity, 5, []llm.Message{second}); err != nil {
		t.Fatal(err)
	}
	if got := ids(inbox.NextTurn()); !slices.Equal(got, []llm.MessageID{prefixed.ID, first.ID, second.ID}) {
		t.Fatalf("next-turn %v", got)
	}
}

func TestClearsBothPendingListsAsDurableCancellations(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "clear-inbox", nil)
	var discarded []llm.MessageID
	if _, err := coreagent.OnInboxDiscarded(h.root, func(p coreagent.InboxDiscardedPayload) error {
		discarded = append(discarded, p.Message.ID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	nextTurn, nextStep := userMessage("turn"), userMessage("step")
	must(t, a.Inbox().Append(coreagent.NextTurn, nextTurn))
	must(t, a.Inbox().Append(coreagent.NextStep, nextStep))
	before := len(a.Session().Events())
	must(t, a.Inbox().Clear())
	if len(a.Inbox().NextTurn()) != 0 || len(a.Inbox().NextStep()) != 0 {
		t.Fatal("not cleared")
	}
	if !slices.Equal(discarded, []llm.MessageID{nextStep.ID, nextTurn.ID}) {
		t.Fatalf("discarded %v", discarded)
	}
	var data []string
	for _, event := range a.Session().Events()[before:] {
		encoded, _ := json.Marshal(event.Data)
		data = append(data, string(encoded))
	}
	want := []string{
		`{"target":"next-step","start":0,"removedCount":1,"inserted":[],"outcome":"canceled"}`,
		`{"target":"next-turn","start":0,"removedCount":1,"inserted":[],"outcome":"canceled"}`,
	}
	if !slices.Equal(data, want) {
		t.Fatalf("data %v", data)
	}
	must(t, a.Inbox().Clear())
	if len(a.Session().Events()) != before+2 {
		t.Fatal("empty clear logged")
	}
}

// --- projection fold ---

func scratchSession(t *testing.T) *session.Session {
	t.Helper()
	s, err := session.NewSession("inbox-scratch", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, nil)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func foldInbox(events []session.SessionEvent, from *InboxProjectionState) *InboxProjectionState {
	definition := InboxProjectionDefinition()
	state := from
	if state == nil {
		state = definition.Init(session.SessionHeader{}, 0)
	}
	for _, event := range events {
		state = definition.Apply(state, event)
	}
	return state
}

func TestInboxProjectionReturnsTheSameStateForUninterestingEvents(t *testing.T) {
	s := scratchSession(t)
	definition := InboxProjectionDefinition()
	from := definition.Init(session.SessionHeader{}, 0)
	for _, event := range []session.SessionEvent{
		appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}),
		appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}),
		appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}),
	} {
		if definition.Apply(from, event) != from {
			t.Fatalf("%s changed the state", event.Type)
		}
	}
}

func TestInboxProjectionReusesTheQueueObjectAcrossClaimOnlyChanges(t *testing.T) {
	s := scratchSession(t)
	queued := userMessage("queued")
	state := foldInbox([]session.SessionEvent{
		appendEvent(t, s, coreagent.EventInboxSpliced, coreagent.InboxSplicedData{Target: coreagent.NextTurn, Inserted: []llm.Message{queued, userMessage("b")}}),
		appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}),
		appendEvent(t, s, coreagent.EventInboxSpliced, coreagent.InboxSplicedData{Target: coreagent.NextTurn, RemovedCount: new(1), Inserted: []llm.Message{}}),
	}, nil)
	if len(state.Claim.Pending) != 1 || state.Claim.Pending[0].ID != queued.ID {
		t.Fatalf("claim %+v", state.Claim)
	}
	definition := InboxProjectionDefinition()
	settled := definition.Apply(state, appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}))
	if settled == state || definition.Wire.View(settled) != definition.Wire.View(state) || len(settled.Claim.Pending) != 0 {
		t.Fatal("claim-only change republished the view")
	}
}

func TestInboxProjectionRejectsInvalidSplicesWithTheEventSeq(t *testing.T) {
	a := userMessage("a")
	for name, tc := range map[string]struct {
		setup  []coreagent.InboxSplicedData
		splice coreagent.InboxSplicedData
	}{
		"start past the queue end":               {[]coreagent.InboxSplicedData{{Target: coreagent.NextTurn, Inserted: []llm.Message{a}}}, coreagent.InboxSplicedData{Target: coreagent.NextTurn, Start: 2, Inserted: []llm.Message{}}},
		"removal past the queue end":             {[]coreagent.InboxSplicedData{{Target: coreagent.NextTurn, Inserted: []llm.Message{a}}}, coreagent.InboxSplicedData{Target: coreagent.NextTurn, RemovedCount: new(2), Inserted: []llm.Message{}}},
		"a negative start":                       {nil, coreagent.InboxSplicedData{Target: coreagent.NextTurn, Start: -1, Inserted: []llm.Message{}}},
		"an identity pending in the other queue": {[]coreagent.InboxSplicedData{{Target: coreagent.NextStep, Inserted: []llm.Message{a}}}, coreagent.InboxSplicedData{Target: coreagent.NextTurn, Inserted: []llm.Message{a}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := scratchSession(t)
			var events []session.SessionEvent
			for _, splice := range tc.setup {
				events = append(events, appendEvent(t, s, coreagent.EventInboxSpliced, splice))
			}
			state := foldInbox(events, nil)
			raw, err := json.Marshal(tc.splice)
			if err != nil {
				t.Fatal(err)
			}
			var data any
			_ = json.Unmarshal(raw, &data)
			event := session.SessionEvent{Type: coreagent.EventInboxSpliced, Seq: 7}
			event.Data, _ = session.ToJSONValue(data)
			defer func() {
				r := recover()
				err, _ := r.(error)
				if err == nil || !strings.HasPrefix(err.Error(), "invalid persisted inbox splice at session seq 7") {
					t.Fatalf("recovered %v", r)
				}
			}()
			InboxProjectionDefinition().Apply(state, event)
		})
	}
}

func claimedInput(t *testing.T) (*session.Session, llm.Message) {
	t.Helper()
	s := scratchSession(t)
	queued := userMessage("queued")
	appendEvent(t, s, coreagent.EventInboxSpliced, coreagent.InboxSplicedData{Target: coreagent.NextTurn, Inserted: []llm.Message{queued}})
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1})
	appendEvent(t, s, coreagent.EventInboxSpliced, coreagent.InboxSplicedData{Target: coreagent.NextTurn, RemovedCount: new(1), Inserted: []llm.Message{}})
	return s, queued
}

func TestRecoversClaimsAfterTheLastStartedStepWhenATurnIsInterrupted(t *testing.T) {
	s, _ := claimedInput(t)
	appendEvent(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1})
	appendEvent(t, s, session.EventStepEnd, session.StepData{Turn: 1, Step: 1})
	next := userMessage("next step")
	appendEvent(t, s, coreagent.EventInboxSpliced, coreagent.InboxSplicedData{Target: coreagent.NextStep, Inserted: []llm.Message{next}})
	appendEvent(t, s, coreagent.EventInboxSpliced, coreagent.InboxSplicedData{Target: coreagent.NextStep, RemovedCount: new(1), Inserted: []llm.Message{}})
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndInterrupted}})
	if got := foldInbox(s.Events(), nil).Claim.Interrupted; !slices.Equal(ids(got), []llm.MessageID{next.ID}) {
		t.Fatalf("interrupted %v", got)
	}
}

func TestRecoversTheSameClaimFromACheckpointAndAFullReplay(t *testing.T) {
	s, queued := claimedInput(t)
	before := len(s.Events())
	encoded, err := json.Marshal(foldInbox(s.Events(), nil))
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := InboxProjectionDefinition().StateSchema(encoded)
	if err != nil {
		t.Fatal(err)
	}
	appendEvent(t, s, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndInterrupted}})
	events := s.Events()
	state := foldInbox(events[before:], checkpoint)
	full := foldInbox(events, nil)
	left, _ := json.Marshal(state)
	right, _ := json.Marshal(full)
	if string(left) != string(right) || len(state.Claim.Interrupted) != 1 || state.Claim.Interrupted[0].ID != queued.ID || len(state.Claim.Pending) != 0 {
		t.Fatalf("checkpoint %s full %s", left, right)
	}
}

func TestKeepsAClaimRecoverableWhenStopInterruptsPreStep(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "stop-pre-step", nil)
	if _, err := coreagent.OnPreStep(h.root, func(c contextT, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		_ = p.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, &coreagent.CancelOptions{KeepInbox: true})
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	message := send(t, a, "keep me")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndAborted {
		t.Fatalf("reason %+v", reason)
	}
	if got := ids(a.Inbox().NextTurn()); !slices.Equal(got, []llm.MessageID{message.ID}) {
		t.Fatalf("next-turn %v", got)
	}
}

func TestDiscardsTheClaimWhenStopClearsTheQueueDuringPreStep(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "clear-pre-step", nil)
	if _, err := coreagent.OnPreStep(h.root, func(c contextT, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		_ = p.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "drop me")
	waitIdle(t, a)
	if len(a.Inbox().NextTurn()) != 0 {
		t.Fatalf("next-turn %v", a.Inbox().NextTurn())
	}
}

func TestReturnsAPromptOnEveryFailureSoItRunsOnceTheCauseIsFixed(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("finally")), chunksEntry(textResponse("again")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "return-prompt", &coreagent.AgentOptions{})
	message := send(t, a, "eventually")
	waitIdle(t, a)
	if reason := lastTurnEnd(t, a.Session()); reason.Kind != session.TurnEndError {
		t.Fatalf("reason %+v", reason)
	}
	if got := ids(a.Inbox().NextTurn()); !slices.Equal(got, []llm.MessageID{message.ID}) {
		t.Fatalf("next-turn %v", got)
	}
	must(t, a.Model().Select(coreagent.ModelSelection{Provider: "mock", Model: "mock"}))
	send(t, a, "now")
	waitIdle(t, a)
	// The returned prompt runs first; the new one waits for its own turn.
	if got := userTexts(t, a.Session()); !slices.Equal(got, []string{"eventually", "now"}) {
		t.Fatalf("texts %v", got)
	}
}

type contextT = context.Context

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// --- concurrency (Go-only; see PARITY.md deviation 2) ---

// TestSerializesConcurrentInboxMutations stresses the facade from several
// goroutines at once — steer-shaped deliveries, claims and splices — and then
// requires the whole session log to fold back into the live projection. The
// pre-fix facade computed a splice from a state that another caller had already
// moved, so the log could hold an event no replay can fold: every resume after
// it panicked.
func TestSerializesConcurrentInboxMutations(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "inbox-stress", nil)
	inbox := a.LoopInbox()
	before := len(a.Session().Events())

	const workers, rounds = 6, 40
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workers*rounds)
	report := func(err error) {
		if err != nil {
			failures <- err
		}
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for round := 0; round < rounds; round++ {
				message := userMessage(fmt.Sprintf("w%d-r%d", worker, round))
				switch worker % 6 {
				case 0:
					// A steer-shaped delivery (queued for the next step, no wake).
					report(a.Inject(message))
				case 1:
					report(inbox.Append(coreagent.NextTurn, message))
				case 2:
					_, err := inbox.Claim(coreagent.NextTurn, round)
					report(err)
				case 3:
					_, err := inbox.Splice(coreagent.NextStep, -1, 1, nil)
					report(err)
				case 4:
					report(inbox.Prepend(coreagent.NextTurn, message))
				case 5:
					// Remove or replace one of this worker's own deliveries; it
					// may already be claimed, which reports false.
					_, err := inbox.Remove(message.ID)
					report(err)
				}
			}
		}(worker)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent mutation failed: %v", err)
	}
	if len(a.Session().Events()) <= before {
		t.Fatal("the stress recorded nothing")
	}
	if folded := foldInbox(a.Session().Events(), nil); !sameInboxState(t, folded, inbox.readState()) {
		t.Fatal("the live projection does not match a replay of its log")
	}
}

// TestRefusesAStaleSpliceSoTheLogKeepsItsLastEvent is the regression for the
// recorded bad event: a splice normalized against a queue the log has already
// moved past must be refused at commit time, leaving the log (and its last
// event) untouched, so the session never becomes unrecoverable.
func TestRefusesAStaleSpliceSoTheLogKeepsItsLastEvent(t *testing.T) {
	h := newHarness(t, newMockAdapter(), nil)
	a := h.create(t, "stale-splice", nil)
	inbox := a.LoopInbox()
	for _, text := range []string{"first", "second", "third"} {
		must(t, inbox.Append(coreagent.NextTurn, userMessage(text)))
	}
	// Normalized against three queued messages: remove two from the head.
	stale := coreagent.InboxSplicedData{Target: coreagent.NextTurn, RemovedCount: new(2), Inserted: []llm.Message{}}
	// The queue moves on before that splice can commit.
	must(t, inbox.Clear())
	events := a.Session().Events()
	before := len(events)
	last := events[before-1]
	if _, err := a.Session().Append(coreagent.EventInboxSpliced, stale, nil); err == nil {
		t.Fatal("the Session accepted a splice its own log cannot fold")
	}
	after := a.Session().Events()
	if len(after) != before {
		t.Fatalf("refused splice entered the log: %d events, %d before", len(after), before)
	}
	if tail := after[before-1]; tail.Seq != last.Seq || tail.Type != last.Type {
		t.Fatalf("last event changed: %s@%d, %s@%d before", tail.Type, tail.Seq, last.Type, last.Seq)
	}
	if len(inbox.NextTurn()) != 0 || len(inbox.NextStep()) != 0 {
		t.Fatal("a refused splice changed the queue")
	}
	// The log still replays to the live state.
	if folded := foldInbox(a.Session().Events(), nil); !sameInboxState(t, folded, inbox.readState()) {
		t.Fatal("the log no longer replays to the live projection")
	}
}

// sameInboxState compares two projection states by their serialized shape.
func sameInboxState(t *testing.T, left, right *InboxProjectionState) bool {
	t.Helper()
	leftJSON, err := json.Marshal(left)
	if err != nil {
		t.Fatal(err)
	}
	rightJSON, err := json.Marshal(right)
	if err != nil {
		t.Fatal(err)
	}
	return string(leftJSON) == string(rightJSON)
}
