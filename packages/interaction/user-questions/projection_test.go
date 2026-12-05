// Port of DSH packages/interaction/user-questions/tests/projection.spec.ts.

package userquestions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const callID = llm.ToolCallID("call_ask_1")

const toolArguments = `{"questions":[{"id":"scope","question":"Which scope?","header":"Scope","options":[{"label":"Tool only","description":"Only the tool package."},{"label":"Everything"}],"multi_select":true}]}`

const questionsJSON = `[{"id":"scope","question":"Which scope?","header":"Scope","options":[{"label":"Tool only","description":"Only the tool package."},{"label":"Everything"}],"multiSelect":true}]`

func mkEvent(t *testing.T, seq int, typ string, data any) session.SessionEvent {
	t.Helper()
	raw, ok := data.(string)
	if !ok {
		encoded, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(encoded)
	}
	value, err := sf.ParseJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return session.SessionEvent{Type: typ, Seq: session.SessionSeq(seq), Time: int64(seq), Data: value}
}

const (
	legacySchema = `{"name":"ask_user_question","description":"Ask the user a concise question.","parameters":{"type":"object","properties":{"questions":{"type":"array"}}}}`
	timedSchema  = `{"name":"ask_user_question","description":"Ask brief questions.","parameters":{"type":"object","properties":{"questions":{"type":"array"},"timeout":{"type":"integer"}}}}`
	bashSchema   = `{"name":"bash","description":"Run a command.","parameters":{"type":"object","properties":{}}}`
)

func header(t *testing.T, seq int, tools ...string) session.SessionEvent {
	toolsMember := ""
	if tools != nil {
		toolsMember = `,"tools":[` + strings.Join(tools, ",") + `]`
	}
	return mkEvent(t, seq, session.EventRequestHeader, `{"header":{"config":{"provider":"deepseek-official","model":"deepseek-v4-flash"}`+toolsMember+`},"reason":"initial"}`)
}

func asked(t *testing.T) session.SessionEvent {
	return mkEvent(t, 1, session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: callID, Name: ASK_USER_QUESTION_TOOL, Arguments: toolArguments})
}

func resulted(t *testing.T, text string, errCode ...string) session.SessionEvent {
	data := session.ToolResultData{Turn: 1, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: []llm.ContentBlock{llm.TextBlock(text)}, IsError: len(errCode) > 0})}
	if len(errCode) > 0 {
		data.Error = &session.ToolResultError{Name: errCode[0], Code: errCode[1]}
	}
	return mkEvent(t, 2, session.EventToolResult, data)
}

func replyMessage(id llm.ToolCallID, content ...llm.ContentBlock) llm.Message {
	raw, _ := json.Marshal(map[string]any{"kind": SourceUserQuestionReply, "callId": id, "outcome": "answered"})
	if content == nil {
		content = []llm.ContentBlock{}
	}
	return llm.CreateUserMessage(content, llm.MessageSource{Kind: SourceUserQuestionReply, Raw: raw})
}

func reply(text string) llm.Message { return replyMessage(callID, llm.TextBlock(text)) }

const answerBatch = `[{"id":"scope","selected":["Tool only"],"custom":"also docs"}]`

var answeredText = `{"kind":"answer_to_pending_question","tool":"ask_user_question","callId":"call_ask_1","questions":` + questionsJSON + `,"answers":` + answerBatch + `}`

const empty = `{"active":[],"settled":[]}`

func jsonEq(t *testing.T, got any, want string) {
	t.Helper()
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(encoded, &a)
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("bad want: %v", err)
	}
	ae, _ := json.Marshal(a)
	be, _ := json.Marshal(b)
	if string(ae) != string(be) {
		t.Fatalf("got  %s\nwant %s", ae, be)
	}
}

func fold(events ...session.SessionEvent) *UserQuestionProjectionView {
	return FoldUserQuestions(events)
}

func openView(id llm.ToolCallID, state string) string {
	return `{"active":[{"callId":"` + string(id) + `","questions":` + questionsJSON + `,"state":"` + state + `"}],"settled":[]}`
}

func TestIsTimedAskUserQuestionSchema(t *testing.T) {
	read := func(schema string) (string, json.RawMessage) {
		var s struct {
			Name       string          `json:"name"`
			Parameters json.RawMessage `json:"parameters"`
		}
		_ = json.Unmarshal([]byte(schema), &s)
		return s.Name, s.Parameters
	}
	if !IsTimedAskUserQuestionSchema(read(timedSchema)) {
		t.Fatal("timed")
	}
	if IsTimedAskUserQuestionSchema(read(legacySchema)) {
		t.Fatal("legacy")
	}
	_, params := read(timedSchema)
	if IsTimedAskUserQuestionSchema("bash", params) || IsTimedAskUserQuestionSchema(ASK_USER_QUESTION_TOOL, json.RawMessage(`{"type":"object"}`)) {
		t.Fatal("non-timed accepted")
	}
}

func TestFoldOpensTimedQuestion(t *testing.T) {
	jsonEq(t, fold(header(t, 0, bashSchema, timedSchema), asked(t)), openView(callID, "open"))
}

func TestFoldNeverTracksLegacyCalls(t *testing.T) {
	legacy := header(t, 0, bashSchema, legacySchema)
	jsonEq(t, fold(legacy, asked(t)), empty)
	jsonEq(t, fold(legacy, asked(t), resulted(t, `{"answers":[{"id":"scope","selected":["Tool only"]}]}`)), empty)
	jsonEq(t, fold(legacy, asked(t), resulted(t, "The tool call was interrupted after it was recorded.", "SessionFormatError", session.ToolOutcomeUnknown)), empty)
	jsonEq(t, fold(asked(t)), empty)
	jsonEq(t, fold(header(t, 0), asked(t)), empty)
	jsonEq(t, fold(mkEvent(t, 0, session.EventRequestHeader, `{"header":{"config":{},"tools":"{{tools}}"},"reason":"initial"}`), asked(t)), empty)
}

func TestFoldFollowsLatestHeader(t *testing.T) {
	later := mkEvent(t, 3, session.EventToolCall, session.ToolCallData{Turn: 2, Step: 1, CallID: "call_ask_2", Name: ASK_USER_QUESTION_TOOL, Arguments: toolArguments})
	jsonEq(t, fold(header(t, 0, bashSchema, legacySchema), asked(t), header(t, 2, timedSchema), later), openView("call_ask_2", "open"))
	jsonEq(t, fold(header(t, 0, bashSchema, timedSchema), asked(t), header(t, 2, legacySchema), later), openView(callID, "open"))
}

func TestFoldSettlesAnswerAndDropsFailures(t *testing.T) {
	timed := header(t, 0, bashSchema, timedSchema)
	jsonEq(t, fold(timed, asked(t), resulted(t, `{"answers":[{"id":"scope","selected":["Tool only"]}]}`)),
		`{"active":[],"settled":[{"callId":"call_ask_1","answers":[{"id":"scope","selected":["Tool only"]}]}]}`)
	jsonEq(t, fold(timed, asked(t), resulted(t, "cancelled", "UserQuestionError", "ASK_CANCELLED")), empty)
	jsonEq(t, fold(timed, asked(t), resulted(t, "aborted", "UserQuestionError", "ASK_ABORTED")), empty)
	jsonEq(t, fold(timed, asked(t), resulted(t, "boom", "Error", "UNEXPECTED")), empty)
	jsonEq(t, fold(timed, asked(t), resulted(t, "not json at all")), empty)
	jsonEq(t, fold(timed, asked(t), resulted(t, `{"answers":"nope"}`)), empty)
	errored := mkEvent(t, 2, session.EventToolResult, session.ToolResultData{Turn: 1, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: []llm.ContentBlock{llm.TextBlock(`{"answers":[]}`)}, IsError: true})})
	jsonEq(t, fold(timed, asked(t), errored), empty)
}

func TestFoldKeepsPendingContinued(t *testing.T) {
	timed := header(t, 0, bashSchema, timedSchema)
	jsonEq(t, fold(timed, asked(t), resulted(t, `{"pending":true,"callId":"call_ask_1"}`)), openView(callID, "continued"))
	jsonEq(t, fold(timed, asked(t), resulted(t, "The tool call was interrupted after it was recorded.", "SessionFormatError", session.ToolOutcomeUnknown)), openView(callID, "continued"))
}

func spliced(t *testing.T, seq int, data string) session.SessionEvent {
	return mkEvent(t, seq, "agent/inbox/spliced", data)
}

func TestFoldClosesOnlyOnAdmittedReply(t *testing.T) {
	continued := []session.SessionEvent{header(t, 0, bashSchema, timedSchema), asked(t), resulted(t, `{"pending":true,"callId":"call_ask_1"}`)}
	inserted, _ := json.Marshal(reply("{}"))
	got := fold(append(append([]session.SessionEvent{}, continued...),
		spliced(t, 3, `{"target":"next-step","start":0,"inserted":[`+string(inserted)+`]}`),
		spliced(t, 4, `{"target":"next-step","start":0,"removedCount":1,"inserted":[],"outcome":"canceled"}`))...)
	jsonEq(t, got, openView(callID, "continued"))
	jsonEq(t, fold(append(continued, mkEvent(t, 3, session.EventUserMessage, reply("{}")))...), `{"active":[],"settled":[{"callId":"call_ask_1","answers":[]}]}`)
}

func TestFoldRecordsReplyAnswersOnce(t *testing.T) {
	replied := reply(answeredText)
	settled := `{"active":[],"settled":[{"callId":"call_ask_1","answers":` + answerBatch + `}]}`
	continued := func() []session.SessionEvent {
		return []session.SessionEvent{header(t, 0, bashSchema, timedSchema), asked(t), resulted(t, `{"pending":true,"callId":"call_ask_1"}`)}
	}
	jsonEq(t, fold(append(continued(), mkEvent(t, 3, session.EventUserMessage, replied))...), settled)
	inserted, _ := json.Marshal(replied)
	jsonEq(t, fold(append(continued(),
		spliced(t, 3, `{"target":"next-step","start":0,"inserted":[`+string(inserted)+`]}`),
		mkEvent(t, 4, session.EventUserMessage, replied))...), settled)
}

func TestFoldContinuesPendingPTCSubCall(t *testing.T) {
	subCallID := "run_1:ptc:1"
	dispatchData := func(arguments, content string, isError bool) string {
		data := map[string]any{
			"rootCallId": "run_1", "parentCallId": "run_1", "subCallId": subCallID,
			"name": "ask_user_question", "arguments": json.RawMessage(arguments), "isError": isError,
			"content": json.RawMessage(content),
		}
		encoded, _ := json.Marshal(data)
		return string(encoded)
	}
	pending := `[{"type":"text","text":"{\"pending\":true,\"callId\":\"run_1:ptc:1\"}"}]`
	dispatch := mkEvent(t, 2, EventToolPtcDispatch, dispatchData(toolArguments, pending, false))
	runCode := header(t, 0, `{"name":"run_code","description":"Run code.","parameters":{"type":"object"}}`)
	want := openView(llm.ToolCallID(subCallID), "continued")
	jsonEq(t, fold(runCode, dispatch), want)
	jsonEq(t, fold(runCode, dispatch, dispatch), want)
	jsonEq(t, fold(runCode, mkEvent(t, 2, EventToolPtcDispatch, dispatchData(`{"questions":"invalid"}`, pending, false))), empty)
	jsonEq(t, fold(runCode, mkEvent(t, 2, EventToolPtcDispatch, dispatchData(toolArguments, pending, true))), empty)
	jsonEq(t, fold(runCode, mkEvent(t, 2, EventToolPtcDispatch, dispatchData(toolArguments, `[{"type":"text","text":"{\"answers\":[]}"}]`, false))), empty)
}

func TestFoldSettlesWithNoUsableAnswers(t *testing.T) {
	continued := func() []session.SessionEvent {
		return []session.SessionEvent{header(t, 0, bashSchema, timedSchema), asked(t), resulted(t, `{"pending":true,"callId":"call_ask_1"}`)}
	}
	settled := `{"active":[],"settled":[{"callId":"call_ask_1","answers":[]}]}`
	jsonEq(t, fold(append(continued(), mkEvent(t, 3, session.EventUserMessage, reply("no json here")))...), settled)
	jsonEq(t, fold(append(continued(), mkEvent(t, 3, session.EventUserMessage, reply(`{"answers":"nope"}`)))...), settled)
	jsonEq(t, fold(append(continued(), mkEvent(t, 3, session.EventUserMessage, replyMessage(callID)))...), settled)
}

func TestFoldReturnsSameFoldForUnrelatedEvents(t *testing.T) {
	f := UserQuestionFold{Questions: emptyView}
	for _, e := range []session.SessionEvent{header(t, 0, bashSchema, timedSchema), asked(t)} {
		f = ApplyUserQuestionEvent(f, e)
	}
	same := func(e session.SessionEvent) {
		t.Helper()
		if ApplyUserQuestionEvent(f, e) != f {
			t.Fatalf("event %s changed the fold", e.Type)
		}
	}
	same(mkEvent(t, 5, session.EventTurnStart, `{"turn":2}`))
	same(header(t, 5, timedSchema))
	same(mkEvent(t, 5, session.EventToolCall, session.ToolCallData{Turn: 1, Step: 2, CallID: "other", Name: "bash", Arguments: "{}"}))
	same(mkEvent(t, 5, session.EventToolCall, session.ToolCallData{Turn: 1, Step: 2, CallID: "broken", Name: ASK_USER_QUESTION_TOOL, Arguments: "{not json"}))
	user := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hi")}, llm.MessageSource{Kind: "user", Raw: json.RawMessage(`{"kind":"user"}`)})
	inserted, _ := json.Marshal(user)
	same(spliced(t, 5, `{"target":"next-step","start":0,"inserted":[`+string(inserted)+`]}`))
	same(mkEvent(t, 5, session.EventUserMessage, user))
	same(mkEvent(t, 5, session.EventUserMessage, replyMessage("other", llm.TextBlock("{}"))))
	same(mkEvent(t, 2, session.EventToolResult, session.ToolResultData{Turn: 1, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "other", Content: []llm.ContentBlock{llm.TextBlock("{}")}})}))
}

func TestFoldTracksSeveralCallsAndReasksInPlace(t *testing.T) {
	other := mkEvent(t, 3, session.EventToolCall, session.ToolCallData{Turn: 1, Step: 2, CallID: "call_ask_2", Name: ASK_USER_QUESTION_TOOL, Arguments: `{"questions":[{"id":"name","question":"Name?"}]}`})
	f := UserQuestionFold{Questions: emptyView}
	for _, e := range []session.SessionEvent{header(t, 0, bashSchema, timedSchema), asked(t), other} {
		f = ApplyUserQuestionEvent(f, e)
	}
	ids := func(f UserQuestionFold) string {
		var out []string
		for _, q := range f.Questions.Active {
			out = append(out, string(q.CallID)+":"+string(q.State))
		}
		return strings.Join(out, ",")
	}
	if got := ids(f); got != "call_ask_1:open,call_ask_2:open" {
		t.Fatal(got)
	}
	continued := ApplyUserQuestionEvent(f, resulted(t, `{"pending":true,"callId":"call_ask_1"}`))
	if got := ids(continued); got != "call_ask_1:continued,call_ask_2:open" {
		t.Fatal(got)
	}
	if got := ids(ApplyUserQuestionEvent(continued, asked(t))); got != "call_ask_2:open,call_ask_1:open" {
		t.Fatal(got)
	}
}

func TestFoldClosesCallWithNoText(t *testing.T) {
	noText := mkEvent(t, 2, session.EventToolResult, session.ToolResultData{Turn: 1, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: []llm.ContentBlock{}})})
	jsonEq(t, fold(header(t, 0, bashSchema, timedSchema), asked(t), noText), empty)
}

func TestProjectionRestoresCheckpointAndRefusesDuplicates(t *testing.T) {
	full := `{"callId":"call_ask_1","questions":[{"id":"plan","question":"Approve?","detail":"# Plan","header":"Review","options":[{"label":"Approve","description":"Ship it."},{"label":"Refuse"}],"multiSelect":false},{"id":"bare","question":"Anything else?"}],"state":"continued"}`
	view := `{"active":[` + full + `],"settled":[{"callId":"call_ask_0","answers":` + answerBatch + `}]}`
	definition := ProjectionDefinition()
	restored, err := definition.StateSchema(json.RawMessage(`{"inheritedEventCount":3,"timed":true,"questions":` + view + `}`))
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, restored, `{"inheritedEventCount":3,"timed":true,"questions":`+view+`}`)
	if restored.Questions.Active[0].Questions[1].Options != nil {
		t.Fatal("bare question gained options")
	}
	dup := strings.Replace(full, `"continued"`, `"open"`, 1)
	if _, err := readView(json.RawMessage(`{"active":[` + full + `,` + dup + `],"settled":[]}`)); err == nil || !strings.Contains(err.Error(), "callIds must be unique") {
		t.Fatalf("duplicate accepted: %v", err)
	}
	if _, err := readView(json.RawMessage(`{"active":[` + strings.Replace(full, `"call_ask_1"`, `""`, 1) + `],"settled":[]}`)); err == nil {
		t.Fatal("empty callId accepted")
	}
}

func TestQuestionsOfReadsOnlyWellFormedBatches(t *testing.T) {
	for _, bad := range []string{`{"questions":[]}`, `{"questions":[{"id":"x"}]}`, `[]`} {
		if _, ok := QuestionsOf(bad); ok {
			t.Fatalf("accepted %s", bad)
		}
	}
	got, ok := QuestionsOf(`{"questions":[{"id":"x","question":"Q?"}]}`)
	if !ok {
		t.Fatal("rejected")
	}
	jsonEq(t, got, `[{"id":"x","question":"Q?"}]`)
}

func TestProjectionSkipsInheritedAndExposesView(t *testing.T) {
	definition := ProjectionDefinition()
	inherited := definition.Init(session.SessionHeader{}, 2)
	if definition.Apply(inherited, header(t, 0, bashSchema, timedSchema)) != inherited || definition.Apply(inherited, asked(t)) != inherited {
		t.Fatal("inherited events applied")
	}
	fresh := definition.Init(session.SessionHeader{}, 0)
	armed := definition.Apply(fresh, header(t, 0, bashSchema, timedSchema))
	if !armed.Timed || armed.InheritedEventCount != 0 {
		t.Fatal("not armed")
	}
	if definition.Wire.View(armed) != definition.Wire.View(fresh) {
		t.Fatal("view not shared")
	}
	opened := definition.Apply(armed, asked(t))
	if opened == armed {
		t.Fatal("not opened")
	}
	jsonEq(t, definition.Wire.View(opened), openView(callID, "open"))
	if definition.Apply(opened, mkEvent(t, 5, session.EventTurnStart, `{"turn":2}`)) != opened {
		t.Fatal("unrelated event changed state")
	}
	if definition.StateVersion != 2 {
		t.Fatal("stateVersion")
	}
	if err := definition.Wire.ViewSchema(definition.Wire.View(opened)); err != nil {
		t.Fatal(err)
	}
}
