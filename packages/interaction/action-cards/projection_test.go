// Port of DSH packages/interaction/action-cards/tests/projection.spec.ts
// (fold and wire cases; the checkpoint/restore case is checkpoint_test.go).

package actioncards

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var cardArgs = map[string]any{"action": "test_action", "title": "Counter", "brief": "Keep count visible", "details": map[string]any{"value": "a"}}

func block(value any, language string) string {
	text, ok := value.(string)
	if !ok {
		data, _ := json.Marshal(value)
		text = string(data)
	}
	if language == "" {
		language = "action-card"
	}
	return "```" + language + "\n" + text + "\n```"
}

type folder struct {
	t   *testing.T
	seq session.SessionSeq
}

func (f *folder) event(eventType string, data any) session.SessionEvent {
	f.t.Helper()
	s, _ := session.NewSession("fold", nil, nil, nil, nil)
	var surface *session.SurfaceIntent
	if eventType == session.EventAssistantMessage || eventType == session.EventUserMessage {
		surface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	event, err := s.Append(eventType, data, surface)
	if err != nil {
		f.t.Fatal(err)
	}
	event.Seq = f.seq
	f.seq++
	return event
}

func (f *folder) answer(turn int, interrupted bool, blocks ...llm.ContentBlock) (session.SessionEvent, ActionCardId) {
	message := llm.CreateAssistantMessage(blocks, llm.AssistantProviderMetadata{Provider: "test", Model: "test"})
	data := session.AssistantMessageData{Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{}, Message: message, Interrupted: interrupted}
	return f.event(session.EventAssistantMessage, data), ActionCardId(message.ID)
}

func text(s string) llm.ContentBlock { return llm.ContentBlock{Type: llm.BlockText, Text: s} }

func fold(state *ActionCardState, events ...session.SessionEvent) *ActionCardState {
	for _, e := range events {
		state = ApplyEvent(state, e)
	}
	return state
}

func initState(inherited int, origin session.SessionOrigin) *ActionCardState {
	return InitState(session.SessionHeader{Version: session.SessionFormatVersion, ID: "cards", Origin: origin}, session.SessionLogOffset(inherited))
}

func TestAdmitsOnlyTheFirstValidBlockOfATurn(t *testing.T) {
	f := &folder{t: t}
	offered, id := f.answer(1, false, text("Here is an option.\n\n"+block(cardArgs, "")+"\n"))
	again, _ := f.answer(1, false, text(block(cardArgs, "")))
	state := fold(initState(0, ""), offered, again)
	if len(state.View.Proposals) != 1 || state.View.Proposals[string(id)].Title != "Counter" || state.View.Proposals[string(id)].Turn != 1 {
		t.Fatalf("%+v", state.View.Proposals)
	}
	blank := map[string]any{"action": "test_action", "title": " ", "brief": "b", "details": map[string]any{}}
	padded := map[string]any{"action": "test_action", "title": "  Second  ", "brief": "b", "details": map[string]any{}}
	second, id2 := f.answer(2, false, text(block("{broken", "")+"\n"+block(blank, "")+"\n"+block(padded, "")))
	if got := fold(initState(0, ""), second).View.Proposals[string(id2)].Title; got != "Second" {
		t.Fatal(got)
	}
	split, id3 := f.answer(1, false, text("No card yet."), text(block(map[string]any{"action": "a", "title": "Later block", "brief": "b", "details": map[string]any{}}, "")))
	if got := fold(initState(0, ""), split).View.Proposals[string(id3)].Title; got != "Later block" {
		t.Fatal(got)
	}
	for _, content := range []string{
		"Plain answer.", block(cardArgs, "json"),
		block(map[string]any{"action": "a", "title": "t", "brief": "b", "details": "text"}, ""),
		block(map[string]any{"action": "a", "title": "t", "brief": "", "details": map[string]any{}}, ""),
		block(map[string]any{"title": "Counter", "brief": "b", "details": map[string]any{}}, ""),
	} {
		state := initState(0, "")
		event, _ := f.answer(1, false, text(content))
		if fold(state, event) != state {
			t.Errorf("%q created a card", content)
		}
	}
	reasoning, _ := f.answer(1, false, llm.ContentBlock{Type: llm.BlockReasoning, Text: block(cardArgs, "")}, text("Answer without a card."))
	if len(fold(initState(0, ""), reasoning).View.Proposals) != 0 {
		t.Fatal("read reasoning")
	}
}

func TestCreatesNoCardFromInterruptedSubagentOrInheritedAnswers(t *testing.T) {
	f := &folder{t: t}
	state := initState(0, "")
	interrupted, _ := f.answer(1, true, text(block(cardArgs, "")))
	if fold(state, interrupted) != state {
		t.Fatal("interrupted answer offered a card")
	}
	sub := initState(0, session.OriginSubagent)
	offered, _ := f.answer(2, false, text(block(cardArgs, "")))
	if fold(sub, offered) != sub {
		t.Fatal("subagent offered a card")
	}
	inherited := initState(int(f.seq), "")
	if fold(inherited, interrupted, offered) != inherited {
		t.Fatal("inherited events folded")
	}
	own, id := f.answer(3, false, text(block(cardArgs, "")))
	forked := fold(inherited, own)
	if _, ok := forked.View.Proposals[string(id)]; !ok || len(forked.View.Proposals) != 1 {
		t.Fatal(forked.View.Proposals)
	}
}

func TestRecordsValidDecisionsAsPendingUntilANoticeAcknowledgesThem(t *testing.T) {
	f := &folder{t: t}
	created := f.event(EventDecision, map[string]any{"cardId": "a", "action": "test_action", "phase": "creating", "data": map[string]any{"value": 1}})
	malformed := f.event(EventDecision, map[string]any{"cardId": "a", "action": "test_action", "phase": ""})
	dismissed := f.event(EventDecision, map[string]any{"cardId": "b", "action": "test_action", "phase": "dismissed"})
	state := fold(initState(0, ""), created, malformed, dismissed)
	mustJSON(t, state.View.Decisions, `{"a":{"cardId":"a","action":"test_action","phase":"creating","data":{"value":1}},"b":{"cardId":"b","action":"test_action","phase":"dismissed"}}`)
	if state.PendingStatus["a"] != created.Seq || state.PendingStatus["b"] != dismissed.Seq {
		t.Fatal(state.PendingStatus)
	}
	notice := llm.CreateUserMessage([]llm.ContentBlock{text("status")}, llm.MessageSource{Kind: "action-cards", Raw: json.RawMessage(`{"kind":"action-cards","through":` + itoa(int(created.Seq)) + `,"form":"notice","summary":"status"}`)})
	acked := ApplyEvent(state, f.event(session.EventUserMessage, notice))
	if len(acked.PendingStatus) != 1 || acked.PendingStatus["b"] != dismissed.Seq {
		t.Fatal(acked.PendingStatus)
	}
	user := llm.CreateUserMessage([]llm.ContentBlock{text("hi")}, llm.MessageSource{Kind: llm.SourceUser})
	if ApplyEvent(state, f.event(session.EventUserMessage, user)) != state {
		t.Fatal("user message changed state")
	}
}

func TestReadsLegacyPluginRecords(t *testing.T) {
	s, _ := session.NewSession("legacy", nil, nil, nil, nil)
	if _, err := session.AppendPluginRecord(s, "plugin:action-cards/decision", map[string]any{"cardId": "a", "action": "test_action", "phase": "dismissed"}); err != nil {
		t.Fatal(err)
	}
	state := fold(initState(0, ""), s.Events()...)
	mustJSON(t, state.View.Decisions, `{"a":{"cardId":"a","action":"test_action","phase":"dismissed"}}`)
	if _, ok := state.PendingStatus["a"]; !ok {
		t.Fatal(state.PendingStatus)
	}
}

func itoa(n int) string { data, _ := json.Marshal(n); return string(data) }

func TestPublishesOneViewReusedAcrossInternalStateChanges(t *testing.T) {
	f := &folder{t: t}
	turn := f.event(session.EventTurnStart, session.TurnStartData{Turn: 1})
	answer, _ := f.answer(1, false, text(block(cardArgs, "")))
	state := fold(initState(0, ""), turn, answer)
	definition := Projection()
	view := definition.Wire.View(state)
	if view != any(state.View) {
		t.Fatal("view is not the state's view")
	}
	if err := definition.Wire.ViewSchema(view); err != nil {
		t.Fatal(err)
	}
	notice := llm.CreateUserMessage([]llm.ContentBlock{text("status")}, llm.MessageSource{Kind: "action-cards", Raw: json.RawMessage(`{"kind":"action-cards","through":0,"form":"notice","summary":"status"}`)})
	next := definition.Apply(state, f.event(session.EventUserMessage, notice))
	if next == state || definition.Wire.View(next) != view {
		t.Fatal("internal-only change replaced the view")
	}
	raw, _ := json.Marshal(state)
	parsed, err := definition.StateSchema(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(parsed)
	if string(again) != string(raw) {
		t.Fatalf("\n got %s\nwant %s", again, raw)
	}
	if _, err := definition.StateSchema(json.RawMessage(`{"inheritedEventCount":0,"offers":true,"view":{"proposals":{},"decisions":{}},"pendingStatus":{}}`)); err == nil {
		t.Fatal("state without admittedTurn accepted")
	}
}
