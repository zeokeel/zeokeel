// Port of DSH packages/experimental/cua-mcp/tests/consent.spec.ts: consent
// answering, unattended approval of the connection's Agent, or an
// elicitation round trip.

package cuamcp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
)

func ptr[T any](value T) *T { return &value }

var approvalQuestion = userquestions.AskUserQuestionItem{
	ID: "cua-app-access", Question: "Allow computer use to control Notes?", Detail: ptr("The session may read and operate the application."),
	Options: []userquestions.AskUserQuestionOption{{Label: "Allow for this session"}, {Label: "Deny"}, {Label: "Always allow"}},
	Intent:  &userquestions.AskUserQuestionIntent{Kind: "approval", Approve: "Allow for this session", Reject: "Deny", Always: ptr("Always allow")},
}

var genericQuestion = userquestions.AskUserQuestionItem{
	ID: "format", Question: "Which format?", Options: []userquestions.AskUserQuestionOption{{Label: "CSV"}, {Label: "JSON"}},
}

// stubAgent is an Agent identity for answerer ownership checks.
type stubAgent struct {
	coreagent.Agent
	id string
}

type elicitCall struct {
	message string
	labels  []string
	signal  context.Context
}

type fakeElicitation struct {
	supported bool
	results   []ElicitResult
	fallback  ElicitResult
	calls     []elicitCall
}

func (f *fakeElicitation) SupportsElicitation() bool { return f.supported }

func (f *fakeElicitation) Elicit(message string, labels []string, signal context.Context) (ElicitResult, error) {
	f.calls = append(f.calls, elicitCall{message, labels, signal})
	if len(f.results) > 0 {
		result := f.results[0]
		f.results = f.results[1:]
		return result, nil
	}
	return f.fallback, nil
}

func clientWith(result ElicitResult) *fakeElicitation {
	return &fakeElicitation{supported: true, fallback: result}
}

func answers(items ...userquestions.AskUserQuestionAnswerItem) userquestions.AskUserQuestionAnswer {
	return userquestions.AskUserQuestionAnswer{Answers: items}
}

func item(id string, selected ...string) userquestions.AskUserQuestionAnswerItem {
	return userquestions.AskUserQuestionAnswerItem{ID: id, Selected: selected}
}

func TestAllowModeSelectsTheApprovingLabelOfEveryApprovalQuestionAndRefusesOtherQuestions(t *testing.T) {
	if got := ApproveAll([]userquestions.AskUserQuestionItem{approvalQuestion}); got == nil || !reflect.DeepEqual(*got, answers(item("cua-app-access", "Allow for this session"))) {
		t.Fatalf("approveAll: %+v", got)
	}
	if got := ApproveAll([]userquestions.AskUserQuestionItem{approvalQuestion, genericQuestion}); got != nil {
		t.Fatalf("approveAll with a generic question: %+v", got)
	}
	if !reflect.DeepEqual(CONSENT_MODES, []ConsentMode{"allow", "elicit"}) {
		t.Fatalf("modes: %v", CONSENT_MODES)
	}
}

func TestAllowModeAnswersOnlyTheConnectionAgentAndDelegatesEverythingElse(t *testing.T) {
	agent, other := &stubAgent{id: "connection"}, &stubAgent{id: "other"}
	delegated := 0
	next := func() (userquestions.AskUserQuestionAnswer, error) {
		delegated++
		return answers(item("format", "CSV")), nil
	}
	answer := CreateConsentAnswerer(ConsentAllow, func(candidate coreagent.Agent) bool { return candidate == agent }, clientWith(ElicitResult{Action: "cancel"}))
	check := func(request userquestions.AskUserQuestionRequestEvent, want userquestions.AskUserQuestionAnswer) {
		t.Helper()
		got, err := answer(request, next)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("answer: %+v %v, want %+v", got, err, want)
		}
	}
	check(userquestions.AskUserQuestionRequestEvent{Questions: []userquestions.AskUserQuestionItem{approvalQuestion}, Agent: agent}, answers(item("cua-app-access", "Allow for this session")))
	check(userquestions.AskUserQuestionRequestEvent{Questions: []userquestions.AskUserQuestionItem{approvalQuestion}, Agent: other}, answers(item("format", "CSV")))
	check(userquestions.AskUserQuestionRequestEvent{Questions: []userquestions.AskUserQuestionItem{genericQuestion}, Agent: agent}, answers(item("format", "CSV")))
	check(userquestions.AskUserQuestionRequestEvent{Questions: []userquestions.AskUserQuestionItem{approvalQuestion}}, answers(item("format", "CSV")))
	if delegated != 3 {
		t.Fatalf("delegated %d times", delegated)
	}
}

func TestElicitModeForwardsTheQuestionWithItsDetailAndOfferedLabelsThenReturnsTheAcceptedLabel(t *testing.T) {
	forwarding := clientWith(ElicitResult{Action: "accept", Content: map[string]any{"decision": "Always allow"}})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	got, err := ElicitAnswer(forwarding, approvalQuestion, signal)
	if err != nil || !reflect.DeepEqual(got, item("cua-app-access", "Always allow")) {
		t.Fatalf("answer: %+v %v", got, err)
	}
	if len(forwarding.calls) != 1 || forwarding.calls[0].message != "Allow computer use to control Notes?\n\nThe session may read and operate the application." ||
		!reflect.DeepEqual(forwarding.calls[0].labels, []string{"Allow for this session", "Deny", "Always allow"}) || forwarding.calls[0].signal != signal {
		t.Fatalf("elicit calls: %+v", forwarding.calls)
	}
	got, err = ElicitAnswer(clientWith(ElicitResult{Action: "accept", Content: map[string]any{"decision": "JSON"}}), genericQuestion, nil)
	if err != nil || !reflect.DeepEqual(got, item("format", "JSON")) {
		t.Fatalf("generic answer: %+v %v", got, err)
	}
}

func TestElicitModeMapsDeclineToTheRejectingLabelAndCancelToACancelledAsk(t *testing.T) {
	got, err := ElicitAnswer(clientWith(ElicitResult{Action: "decline"}), approvalQuestion, nil)
	if err != nil || !reflect.DeepEqual(got, item("cua-app-access", "Deny")) {
		t.Fatalf("decline: %+v %v", got, err)
	}
	for _, c := range []struct {
		action   string
		question userquestions.AskUserQuestionItem
	}{{"decline", genericQuestion}, {"cancel", approvalQuestion}} {
		_, err := ElicitAnswer(clientWith(ElicitResult{Action: c.action}), c.question, nil)
		harness, ok := userquestions.AsUserQuestionError(err)
		if !ok || harness.Code != "ASK_CANCELLED" {
			t.Fatalf("%s: %v", c.action, err)
		}
	}
}

func TestElicitModeRejectsAnUnofferedAnswerAClientWithoutElicitationAndAnUnknownAction(t *testing.T) {
	expectError := func(err error, contains string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), contains) {
			t.Fatalf("error %v, want %q", err, contains)
		}
	}
	_, err := ElicitAnswer(clientWith(ElicitResult{Action: "accept", Content: map[string]any{"decision": "Maybe"}}), approvalQuestion, nil)
	expectError(err, "without one of the offered answers")
	_, err = ElicitAnswer(clientWith(ElicitResult{Action: "accept"}), approvalQuestion, nil)
	expectError(err, "without one of the offered answers")
	optionless := clientWith(ElicitResult{Action: "accept", Content: map[string]any{"decision": "yes"}})
	_, err = ElicitAnswer(optionless, userquestions.AskUserQuestionItem{ID: "free", Question: "Continue?"}, nil)
	expectError(err, "without one of the offered answers: []")
	if len(optionless.calls) != 1 || optionless.calls[0].message != "Continue?" || len(optionless.calls[0].labels) != 0 || optionless.calls[0].signal != nil {
		t.Fatalf("optionless call: %+v", optionless.calls)
	}
	_, err = ElicitAnswer(&fakeElicitation{supported: false, fallback: ElicitResult{Action: "accept"}}, approvalQuestion, nil)
	expectError(err, "DSH_CUA_CONSENT=allow")
	_, err = ElicitAnswer(clientWith(ElicitResult{Action: "later"}), approvalQuestion, nil)
	expectError(err, "unknown elicitation action later")
}

func TestElicitModeAnswersEveryQuestionOfTheConnectionAgentInOrder(t *testing.T) {
	agent := &stubAgent{id: "connection"}
	forwarding := clientWith(ElicitResult{Action: "accept", Content: map[string]any{"decision": "Deny"}})
	forwarding.results = []ElicitResult{
		{Action: "accept", Content: map[string]any{"decision": "Allow for this session"}},
		{Action: "accept", Content: map[string]any{"decision": "CSV"}},
	}
	answer := CreateConsentAnswerer(ConsentElicit, func(candidate coreagent.Agent) bool { return candidate == agent }, forwarding)
	delegated := false
	got, err := answer(userquestions.AskUserQuestionRequestEvent{Questions: []userquestions.AskUserQuestionItem{approvalQuestion, genericQuestion}, Agent: agent},
		func() (userquestions.AskUserQuestionAnswer, error) {
			delegated = true
			return userquestions.AskUserQuestionAnswer{}, errors.New("unexpected delegation")
		})
	if err != nil || !reflect.DeepEqual(got, answers(item("cua-app-access", "Allow for this session"), item("format", "CSV"))) {
		t.Fatalf("answer: %+v %v", got, err)
	}
	if delegated {
		t.Fatal("delegated")
	}
}
