// Port of DSH packages/interaction/user-questions/src/projection.ts.
//
// Fold of `ask_user_question` tool events into the answerable question set,
// and its Session projection.

package userquestions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// ASK_USER_QUESTION_TOOL is the tool whose calls this projection tracks.
const ASK_USER_QUESTION_TOOL = "ask_user_question"

// TIMED_WAIT_PARAMETER is the model-facing parameter only the timed
// `ask_user_question` schema declares; its presence in the logged request
// header marks the calls that follow as continuable past a timeout.
const TIMED_WAIT_PARAMETER = "timeout"

// ProjectionKey is the Session projection key.
const ProjectionKey = "userQuestions"

// EventToolPtcDispatch is the PTC sub-call settlement event (DSH
// `@deepseek-ai/dsh-tool-registry-ptc` SessionEventMap key).
const EventToolPtcDispatch = "tool/ptc-dispatch"

// UserQuestionFold is the pure fold state: whether the request header in
// effect declares the timed schema, and the question view its calls build.
type UserQuestionFold struct {
	Timed     bool
	Questions *UserQuestionProjectionView
}

// UserQuestionProjectionState is the Host projection state; Questions is the
// wire value, reused whenever an event changes nothing.
type UserQuestionProjectionState struct {
	InheritedEventCount session.SessionLogOffset    `json:"inheritedEventCount"`
	Timed               bool                        `json:"timed"`
	Questions           *UserQuestionProjectionView `json:"questions"`
}

// emptyView is shared so the wire value stays referentially stable.
var emptyView = &UserQuestionProjectionView{Active: []PendingUserQuestion{}, Settled: []SettledUserQuestion{}}

var initialFold = UserQuestionFold{Questions: emptyView}

// --- loose JSON readers (zod schemas) ---

func objectOf(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, false
	}
	return fields, true
}

func arrayOf(raw json.RawMessage) ([]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, false
	}
	return items, true
}

func stringOf(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	return s, json.Unmarshal(raw, &s) == nil
}

func boolOf(raw json.RawMessage) (bool, bool) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// optionalString reads an optional string member; ok false when present
// with another type.
func optionalString(fields map[string]json.RawMessage, key string) (*string, bool) {
	raw, present := fields[key]
	if !present {
		return nil, true
	}
	s, ok := stringOf(raw)
	if !ok {
		return nil, false
	}
	return &s, true
}

func onlyKeys(fields map[string]json.RawMessage, allowed ...string) bool {
	for key := range fields {
		found := false
		for _, a := range allowed {
			if key == a {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// readOption reads one option; strict rejects unknown members.
func readOption(raw json.RawMessage, strict bool) (AskUserQuestionOption, bool) {
	fields, ok := objectOf(raw)
	if !ok || (strict && !onlyKeys(fields, "label", "description")) {
		return AskUserQuestionOption{}, false
	}
	label, ok := stringOf(fields["label"])
	if !ok {
		return AskUserQuestionOption{}, false
	}
	description, ok := optionalString(fields, "description")
	if !ok {
		return AskUserQuestionOption{}, false
	}
	return AskUserQuestionOption{Label: label, Description: description}, true
}

// readQuestion reads one question. The tool vocabulary (strict false) spells
// multi-select `multi_select` and has no detail; the service vocabulary
// (strict true) is the persisted state's.
func readQuestion(raw json.RawMessage, strict bool) (AskUserQuestionItem, bool) {
	fields, ok := objectOf(raw)
	if !ok {
		return AskUserQuestionItem{}, false
	}
	multiKey := "multi_select"
	if strict {
		multiKey = "multiSelect"
		if !onlyKeys(fields, "id", "question", "detail", "header", "options", "multiSelect") {
			return AskUserQuestionItem{}, false
		}
	}
	id, ok1 := stringOf(fields["id"])
	question, ok2 := stringOf(fields["question"])
	header, ok3 := optionalString(fields, "header")
	if !ok1 || !ok2 || !ok3 {
		return AskUserQuestionItem{}, false
	}
	item := AskUserQuestionItem{ID: id, Question: question, Header: header}
	if strict {
		detail, ok := optionalString(fields, "detail")
		if !ok {
			return AskUserQuestionItem{}, false
		}
		item.Detail = detail
	}
	if raw, present := fields["options"]; present {
		items, ok := arrayOf(raw)
		if !ok {
			return AskUserQuestionItem{}, false
		}
		item.Options = make([]AskUserQuestionOption, 0, len(items))
		for _, entry := range items {
			option, ok := readOption(entry, strict)
			if !ok {
				return AskUserQuestionItem{}, false
			}
			item.Options = append(item.Options, option)
		}
	}
	if raw, present := fields[multiKey]; present {
		multi, ok := boolOf(raw)
		if !ok {
			return AskUserQuestionItem{}, false
		}
		item.MultiSelect = &multi
	}
	return item, true
}

// readAnswer reads one strict answer item.
func readAnswer(raw json.RawMessage) (AskUserQuestionAnswerItem, bool) {
	fields, ok := objectOf(raw)
	if !ok || !onlyKeys(fields, "id", "selected", "custom") {
		return AskUserQuestionAnswerItem{}, false
	}
	id, ok := stringOf(fields["id"])
	if !ok {
		return AskUserQuestionAnswerItem{}, false
	}
	items, ok := arrayOf(fields["selected"])
	if !ok {
		return AskUserQuestionAnswerItem{}, false
	}
	selected := make([]string, 0, len(items))
	for _, entry := range items {
		s, ok := stringOf(entry)
		if !ok {
			return AskUserQuestionAnswerItem{}, false
		}
		selected = append(selected, s)
	}
	custom, ok := optionalString(fields, "custom")
	if !ok {
		return AskUserQuestionAnswerItem{}, false
	}
	return AskUserQuestionAnswerItem{ID: id, Selected: selected, Custom: custom}, true
}

func readAnswers(raw json.RawMessage) ([]AskUserQuestionAnswerItem, bool) {
	items, ok := arrayOf(raw)
	if !ok {
		return nil, false
	}
	out := make([]AskUserQuestionAnswerItem, 0, len(items))
	for _, entry := range items {
		answer, ok := readAnswer(entry)
		if !ok {
			return nil, false
		}
		out = append(out, answer)
	}
	return out, true
}

// IsTimedAskUserQuestionSchema reports whether one logged tool schema is the
// timed `ask_user_question` tool's: only an `ask_user_question` schema whose
// parameters' properties declare TIMED_WAIT_PARAMETER.
func IsTimedAskUserQuestionSchema(name string, parameters json.RawMessage) bool {
	if name != ASK_USER_QUESTION_TOOL {
		return false
	}
	fields, ok := objectOf(parameters)
	if !ok {
		return false
	}
	properties, ok := objectOf(fields["properties"])
	if !ok {
		return false
	}
	_, declared := properties[TIMED_WAIT_PARAMETER]
	return declared
}

// QuestionsOf reads the question batch out of logged `ask_user_question`
// arguments, in service vocabulary; ok false when unreadable.
func QuestionsOf(argumentsText string) ([]AskUserQuestionItem, bool) {
	fields, ok := objectOf(json.RawMessage(argumentsText))
	if !ok {
		return nil, false
	}
	items, ok := arrayOf(fields["questions"])
	if !ok || len(items) == 0 {
		return nil, false
	}
	out := make([]AskUserQuestionItem, 0, len(items))
	for _, entry := range items {
		question, ok := readQuestion(entry, false)
		if !ok {
			return nil, false
		}
		out = append(out, question)
	}
	return out, true
}

// firstText is the first text block of content.
func firstText(content []llm.ContentBlock) (string, bool) {
	for _, block := range content {
		if block.Type == llm.BlockText {
			return block.Text, true
		}
	}
	return "", false
}

func isPendingResult(content []llm.ContentBlock) bool {
	text, ok := firstText(content)
	if !ok {
		return false
	}
	fields, ok := objectOf(json.RawMessage(text))
	return ok && string(bytes.TrimSpace(fields["pending"])) == "true"
}

// answerBatchOf reads the answer batch out of one recorded text; ok false
// when the text carries none this reader can use.
func answerBatchOf(content []llm.ContentBlock) ([]AskUserQuestionAnswerItem, bool) {
	text, ok := firstText(content)
	if !ok {
		return nil, false
	}
	fields, ok := objectOf(json.RawMessage(text))
	if !ok {
		return nil, false
	}
	return readAnswers(fields["answers"])
}

func indexOf(view *UserQuestionProjectionView, callID llm.ToolCallID) int {
	for i, question := range view.Active {
		if question.CallID == callID {
			return i
		}
	}
	return -1
}

func withoutCall(active []PendingUserQuestion, callID llm.ToolCallID) []PendingUserQuestion {
	out := make([]PendingUserQuestion, 0, len(active))
	for _, question := range active {
		if question.CallID != callID {
			out = append(out, question)
		}
	}
	return out
}

// settleQuestion closes one answerable question and keeps the answers it
// settled with; the same view when that call was not answerable.
func settleQuestion(view *UserQuestionProjectionView, callID llm.ToolCallID, answers []AskUserQuestionAnswerItem) *UserQuestionProjectionView {
	i := indexOf(view, callID)
	if i < 0 {
		return view
	}
	if answers == nil {
		answers = []AskUserQuestionAnswerItem{}
	}
	settled := append(append([]SettledUserQuestion{}, view.Settled...), SettledUserQuestion{CallID: view.Active[i].CallID, Answers: answers})
	return &UserQuestionProjectionView{Active: withoutCall(view.Active, callID), Settled: settled}
}

type requestHeaderData struct {
	Header struct {
		Tools json.RawMessage `json:"tools"`
	} `json:"header"`
}

type ptcDispatchData struct {
	Name      string             `json:"name"`
	SubCallID llm.ToolCallID     `json:"subCallId"`
	Arguments json.RawMessage    `json:"arguments"`
	Content   []llm.ContentBlock `json:"content"`
	IsError   bool               `json:"isError"`
}

type userMessageSource struct {
	CallID llm.ToolCallID `json:"callId"`
}

// replyCallID reads the call a `user-question-reply` source names.
func replyCallID(source llm.MessageSource) (llm.ToolCallID, bool) {
	if source.Kind != SourceUserQuestionReply {
		return "", false
	}
	var reply userMessageSource
	if json.Unmarshal(source.Raw, &reply) != nil {
		return "", false
	}
	return reply.CallID, true
}

// ApplyUserQuestionEvent applies one Session event to a Session's question
// fold; the same fold when the event is unrelated.
//
// A `request/header` decides, from the assembled tool schemas it records,
// whether the `ask_user_question` calls that follow are timed. A tracked
// question stays answerable as `continued` when the tool returned the
// pending payload or resume repair appended the synthetic
// TOOL_OUTCOME_UNKNOWN result. An answer batch settles it with that batch;
// any failure drops it. A PTC sub-call enters the fold when its recorded
// result is pending. A late reply settles only when the agent admits its
// user message.
func ApplyUserQuestionEvent(fold UserQuestionFold, event session.SessionEvent) UserQuestionFold {
	view := fold.Questions
	switch event.Type {
	case session.EventRequestHeader:
		data, err := session.DecodeData[requestHeaderData](event)
		if err != nil {
			return fold
		}
		timed := false
		if tools, ok := arrayOf(data.Header.Tools); ok {
			for _, tool := range tools {
				fields, ok := objectOf(tool)
				if !ok {
					continue
				}
				name, ok := stringOf(fields["name"])
				if _, isObject := objectOf(fields["parameters"]); ok && isObject && IsTimedAskUserQuestionSchema(name, fields["parameters"]) {
					timed = true
					break
				}
			}
		}
		if timed == fold.Timed {
			return fold
		}
		return UserQuestionFold{Timed: timed, Questions: view}
	case session.EventToolCall:
		data, err := session.DecodeData[session.ToolCallData](event)
		if err != nil || !fold.Timed || data.Name != ASK_USER_QUESTION_TOOL {
			return fold
		}
		questions, ok := QuestionsOf(data.Arguments)
		if !ok {
			return fold
		}
		active := append(withoutCall(view.Active, data.CallID), PendingUserQuestion{CallID: data.CallID, Questions: questions, State: StateOpen})
		return UserQuestionFold{Timed: fold.Timed, Questions: &UserQuestionProjectionView{Active: active, Settled: view.Settled}}
	case session.EventToolResult:
		data, err := session.DecodeData[session.ToolResultData](event)
		if err != nil {
			return fold
		}
		callID := data.Message.ToolCallID
		if indexOf(view, callID) < 0 {
			return fold
		}
		if isPendingResult(data.Message.Content) || (data.Error != nil && data.Error.Code == session.ToolOutcomeUnknown) {
			active := make([]PendingUserQuestion, len(view.Active))
			for i, question := range view.Active {
				if question.CallID == callID {
					question.State = StateContinued
				}
				active[i] = question
			}
			return UserQuestionFold{Timed: fold.Timed, Questions: &UserQuestionProjectionView{Active: active, Settled: view.Settled}}
		}
		var answers []AskUserQuestionAnswerItem
		readable := false
		if data.Error == nil && (data.Message.IsError == nil || !*data.Message.IsError) {
			answers, readable = answerBatchOf(data.Message.Content)
		}
		if !readable {
			return UserQuestionFold{Timed: fold.Timed, Questions: &UserQuestionProjectionView{Active: withoutCall(view.Active, callID), Settled: view.Settled}}
		}
		return UserQuestionFold{Timed: fold.Timed, Questions: settleQuestion(view, callID, answers)}
	case EventToolPtcDispatch:
		data, err := session.DecodeData[ptcDispatchData](event)
		if err != nil || data.Name != ASK_USER_QUESTION_TOOL || data.IsError || !isPendingResult(data.Content) {
			return fold
		}
		questions, ok := QuestionsOf(string(data.Arguments))
		if !ok {
			return fold
		}
		active := append(withoutCall(view.Active, data.SubCallID), PendingUserQuestion{CallID: data.SubCallID, Questions: questions, State: StateContinued})
		return UserQuestionFold{Timed: fold.Timed, Questions: &UserQuestionProjectionView{Active: active, Settled: view.Settled}}
	case session.EventUserMessage:
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			return fold
		}
		callID, ok := replyCallID(message.Source)
		if !ok {
			return fold
		}
		answers, _ := answerBatchOf(message.Content)
		questions := settleQuestion(view, callID, answers)
		if questions == view {
			return fold
		}
		return UserQuestionFold{Timed: fold.Timed, Questions: questions}
	default:
		return fold
	}
}

// FoldUserQuestions folds a whole Session log into its question state.
func FoldUserQuestions(events []session.SessionEvent) *UserQuestionProjectionView {
	fold := initialFold
	for _, event := range events {
		fold = ApplyUserQuestionEvent(fold, event)
	}
	return fold.Questions
}

// --- persisted state schema ---

func readView(raw json.RawMessage) (*UserQuestionProjectionView, error) {
	invalid := errors.New("userQuestions: invalid question view")
	fields, ok := objectOf(raw)
	if !ok || !onlyKeys(fields, "active", "settled") {
		return nil, invalid
	}
	activeItems, ok1 := arrayOf(fields["active"])
	settledItems, ok2 := arrayOf(fields["settled"])
	if !ok1 || !ok2 {
		return nil, invalid
	}
	view := &UserQuestionProjectionView{Active: []PendingUserQuestion{}, Settled: []SettledUserQuestion{}}
	seen := map[llm.ToolCallID]bool{}
	for _, entry := range activeItems {
		item, ok := objectOf(entry)
		if !ok || !onlyKeys(item, "callId", "questions", "state") {
			return nil, invalid
		}
		callID, ok := stringOf(item["callId"])
		state, ok2 := stringOf(item["state"])
		questions, ok3 := arrayOf(item["questions"])
		if !ok || !ok2 || !ok3 || callID == "" || len(questions) == 0 || (state != string(StateOpen) && state != string(StateContinued)) {
			return nil, invalid
		}
		pending := PendingUserQuestion{CallID: llm.ToolCallID(callID), State: UserQuestionState(state)}
		for _, q := range questions {
			question, ok := readQuestion(q, true)
			if !ok {
				return nil, invalid
			}
			pending.Questions = append(pending.Questions, question)
		}
		if seen[pending.CallID] {
			return nil, errors.New("userQuestions: callIds must be unique")
		}
		seen[pending.CallID] = true
		view.Active = append(view.Active, pending)
	}
	for _, entry := range settledItems {
		item, ok := objectOf(entry)
		if !ok || !onlyKeys(item, "callId", "answers") {
			return nil, invalid
		}
		callID, ok := stringOf(item["callId"])
		answers, ok2 := readAnswers(item["answers"])
		if !ok || !ok2 || callID == "" {
			return nil, invalid
		}
		view.Settled = append(view.Settled, SettledUserQuestion{CallID: llm.ToolCallID(callID), Answers: answers})
	}
	return view, nil
}

func decodeState(raw json.RawMessage) (*UserQuestionProjectionState, error) {
	fields, ok := objectOf(raw)
	if !ok || !onlyKeys(fields, "inheritedEventCount", "timed", "questions") {
		return nil, errors.New("userQuestions: invalid state")
	}
	var count float64
	if json.Unmarshal(fields["inheritedEventCount"], &count) != nil || count < 0 || count != math.Trunc(count) || count > 1<<53-1 {
		return nil, errors.New("userQuestions: inheritedEventCount must be a non-negative safe integer")
	}
	timed, ok := boolOf(fields["timed"])
	if !ok {
		return nil, errors.New("userQuestions: timed must be a boolean")
	}
	view, err := readView(fields["questions"])
	if err != nil {
		return nil, err
	}
	return &UserQuestionProjectionState{InheritedEventCount: session.SessionLogOffset(count), Timed: timed, Questions: view}, nil
}

func validateView(view any) error {
	encoded, err := json.Marshal(view)
	if err != nil {
		return err
	}
	if _, err := readView(encoded); err != nil {
		return fmt.Errorf("userQuestions view: %w", err)
	}
	return nil
}

// ProjectionDefinition is the Session projection exposing open, continued,
// and settled timed questions to every Client.
func ProjectionDefinition() sessionprojection.ProjectionDefinition[*UserQuestionProjectionState] {
	return sessionprojection.ProjectionDefinition[*UserQuestionProjectionState]{
		Key:          ProjectionKey,
		StateVersion: 2,
		StateSchema:  decodeState,
		Init: func(_ session.SessionHeader, inherited session.SessionLogOffset) *UserQuestionProjectionState {
			return &UserQuestionProjectionState{InheritedEventCount: inherited, Timed: initialFold.Timed, Questions: initialFold.Questions}
		},
		Apply: func(state *UserQuestionProjectionState, event session.SessionEvent) *UserQuestionProjectionState {
			if session.SessionLogOffset(event.Seq) < state.InheritedEventCount {
				return state
			}
			fold := UserQuestionFold{Timed: state.Timed, Questions: state.Questions}
			next := ApplyUserQuestionEvent(fold, event)
			if next == fold {
				return state
			}
			return &UserQuestionProjectionState{InheritedEventCount: state.InheritedEventCount, Timed: next.Timed, Questions: next.Questions}
		},
		Wire: &sessionprojection.Wire[*UserQuestionProjectionState]{
			ViewSchema: validateView,
			View:       func(state *UserQuestionProjectionState) any { return state.Questions },
		},
	}
}
