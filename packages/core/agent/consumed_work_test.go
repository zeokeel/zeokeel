// Port of DSH packages/core/agent/tests/consumed-work.spec.ts.

package agent_test

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func intp(v int) *int { return &v }

func message(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
}

func newLog(id string) *session.Session {
	return must(session.NewSession(session.SessionID(id), nil, nil, nil, nil))
}

func appendEvent(s *session.Session, eventType string, data any) {
	must(s.Append(eventType, data, nil))
}

// accept logs an accepted message the way Inbox.Append does.
func accept(s *session.Session, text string) {
	appendEvent(s, agent.EventInboxSpliced, agent.InboxSplicedData{Target: agent.NextTurn, Start: 0, Inserted: []llm.Message{message(text)}})
}

// claim logs the step-boundary read of one pending message.
func claim(s *session.Session) {
	appendEvent(s, agent.EventInboxSpliced, agent.InboxSplicedData{Target: agent.NextTurn, Start: 0, RemovedCount: intp(1), Inserted: []llm.Message{}})
}

// cancelPending logs a cancellation of one pending message.
func cancelPending(s *session.Session) {
	appendEvent(s, agent.EventInboxSpliced, agent.InboxSplicedData{Target: agent.NextTurn, Start: 0, RemovedCount: intp(1), Inserted: []llm.Message{}, Outcome: agent.InboxOutcomeCanceled})
}

func turnStart(s *session.Session, turn int) {
	appendEvent(s, session.EventTurnStart, session.TurnStartData{Turn: turn})
}

func turnEnd(s *session.Session, turn int, reason session.TurnEndReason) {
	appendEvent(s, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: reason})
}

func steppedTurn(s *session.Session, turn int, reason session.TurnEndReason) {
	turnStart(s, turn)
	claim(s)
	appendEvent(s, session.EventStepStart, session.StepData{Turn: turn, Step: 1})
	appendEvent(s, session.EventStepEnd, session.StepData{Turn: turn, Step: 1})
	turnEnd(s, turn, reason)
}

func kind(k string) session.TurnEndReason { return session.TurnEndReason{Kind: k} }

func endTurn(t *testing.T, work agent.ConsumedWork) int {
	t.Helper()
	if work.End == nil {
		t.Fatal("no accounting turn")
	}
	return must(session.DecodeData[session.TurnEndData](*work.End)).Turn
}

func TestConsumedWorkReportsNothingForALogThatConsumedNoWork(t *testing.T) {
	s := newLog("empty")
	accept(s, "queued")
	if work := agent.FoldConsumedWork(s.Events()); work.End != nil || work.DroppedUnrun {
		t.Fatalf("%+v", work)
	}
}

func TestConsumedWorkReportsTheLatestTurnThatEnteredAModelStep(t *testing.T) {
	s := newLog("stepped")
	steppedTurn(s, 1, kind("completed"))
	steppedTurn(s, 2, kind("max-tokens"))
	work := agent.FoldConsumedWork(s.Events())
	data := must(session.DecodeData[session.TurnEndData](*work.End))
	if data.Turn != 2 || data.Reason.Kind != "max-tokens" {
		t.Fatalf("%+v", data)
	}
}

func TestConsumedWorkReportsAClaimingTurnThatFailedOrWasStoppedBeforeAnyStep(t *testing.T) {
	for _, reason := range []session.TurnEndReason{
		{Kind: "error", Error: &llm.LlmFailure{Message: "ENOSPC", Code: "UNKNOWN"}},
		{Kind: "aborted", Reason: &session.AgentCancelCause{Kind: "user"}},
		{Kind: "blocked"},
	} {
		s := newLog("claim")
		steppedTurn(s, 1, kind("completed"))
		turnStart(s, 2)
		claim(s)
		turnEnd(s, 2, reason)
		if got := endTurn(t, agent.FoldConsumedWork(s.Events())); got != 2 {
			t.Fatalf("%s: turn %d", reason.Kind, got)
		}
	}
}

func TestConsumedWorkIgnoresATurnStoppedFailedOrRejectedWithoutTakingInput(t *testing.T) {
	s := newLog("no-claim")
	steppedTurn(s, 1, kind("completed"))
	turnStart(s, 2)
	turnEnd(s, 2, session.TurnEndReason{Kind: "aborted", Reason: &session.AgentCancelCause{Kind: "parent"}})
	turnStart(s, 3)
	turnEnd(s, 3, session.TurnEndReason{Kind: "error", Error: &llm.LlmFailure{Message: "x", Code: "UNKNOWN"}})
	turnStart(s, 4)
	turnEnd(s, 4, kind("blocked"))
	if got := endTurn(t, agent.FoldConsumedWork(s.Events())); got != 1 {
		t.Fatal(got)
	}
}

func TestConsumedWorkIgnoresAClaimItsOwnTurnEmptied(t *testing.T) {
	s := newLog("emptied-claim")
	steppedTurn(s, 1, kind("completed"))
	turnStart(s, 2)
	claim(s)
	turnEnd(s, 2, kind("completed"))
	if got := endTurn(t, agent.FoldConsumedWork(s.Events())); got != 1 {
		t.Fatal(got)
	}
}

func TestConsumedWorkCreditsAClaimWithNoOpenTurnToNoTurn(t *testing.T) {
	s := newLog("mid-turn-suffix")
	steppedTurn(s, 1, kind("completed"))
	claim(s)
	turnEnd(s, 2, session.TurnEndReason{Kind: "aborted", Reason: &session.AgentCancelCause{Kind: "user"}})
	if got := endTurn(t, agent.FoldConsumedWork(s.Events())); got != 1 {
		t.Fatal(got)
	}
}

func TestConsumedWorkReportsWorkCancelledAfterTheLastAccountingTurn(t *testing.T) {
	s := newLog("dropped")
	steppedTurn(s, 1, kind("completed"))
	accept(s, "never runs")
	cancelPending(s)
	work := agent.FoldConsumedWork(s.Events())
	if !work.DroppedUnrun || work.End == nil || work.End.Seq != 4 {
		t.Fatalf("%+v", work)
	}
}

func TestConsumedWorkKeepsAReplacementPending(t *testing.T) {
	s := newLog("replaced")
	steppedTurn(s, 1, kind("completed"))
	appendEvent(s, agent.EventInboxSpliced, agent.InboxSplicedData{Target: agent.NextTurn, Start: 0, RemovedCount: intp(1), Inserted: []llm.Message{message("rewritten")}, Outcome: agent.InboxOutcomeCanceled})
	if agent.FoldConsumedWork(s.Events()).DroppedUnrun {
		t.Fatal("replacement counted as dropped")
	}
}

func TestConsumedWorkLetsALaterAccountingTurnAbsorbAnEarlierDrop(t *testing.T) {
	s := newLog("absorbed")
	steppedTurn(s, 1, kind("completed"))
	cancelPending(s)
	steppedTurn(s, 2, kind("completed"))
	work := agent.FoldConsumedWork(s.Events())
	if work.DroppedUnrun || endTurn(t, work) != 2 {
		t.Fatalf("%+v", work)
	}
}

func TestConsumedWorkAdvancesAFoldOneEventAtATime(t *testing.T) {
	s := newLog("stepwise")
	steppedTurn(s, 1, kind("completed"))
	turnStart(s, 2)
	cancelPending(s)
	var state *agent.ConsumedWorkFoldState
	for _, event := range s.Events() {
		state = agent.FoldConsumedWorkForEvent(state, event)
	}
	whole := agent.FoldConsumedWork(s.Events())
	if state.End.Seq != whole.End.Seq || state.DroppedUnrun != whole.DroppedUnrun || !state.DroppedUnrun {
		t.Fatalf("%+v", state)
	}
	if state.Open == nil || *state.Open != 2 || len(state.Stepped) != 0 || len(state.Claimed) != 0 {
		t.Fatalf("%+v", state)
	}
	if work := agent.FoldConsumedWork(nil); work.End != nil || work.DroppedUnrun {
		t.Fatalf("%+v", work)
	}
}
