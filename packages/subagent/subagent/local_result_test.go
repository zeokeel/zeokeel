// Port of DSH packages/subagent/subagent/tests/local-result.spec.ts.
//
// Errors a local child's event fold cannot read reach the result capture. DSH
// folds throw, so each fold keeps its first thrown error and capture rethrows
// it; the Go decoders return an error, so the folds retain that instead (see
// PARITY.md 偏差 3).

package subagent

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// localResultActivation builds the epoch record result folding reads.
func localResultActivation(failureAt *session.SessionLogOffset) *activation {
	return &activation{kind: RegistrationLocal, output: &AssistantOutputFold{}, failureAt: failureAt}
}

// rawEvent builds one event `Session.append` accepts whose payload this fold
// cannot read.
func rawEvent(t *testing.T, eventType, payload string) session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(payload))
	if err != nil {
		t.Fatalf("parse payload %s: %v", payload, err)
	}
	return session.SessionEvent{Type: eventType, Data: value}
}

// unreadableByOutput is an assistant attempt record whose stream is not a
// chunk list: the event envelope is acceptable, the payload is not decodable.
var unreadableByOutput = `{"turn":1,"step":1,"stream":"not-a-chunk-list"}`

// answerEvent is one ordinary assistant message.
var answerEvent = `{"stream":[],"message":{"content":[{"type":"text","text":"answer"}]}}`

// TestLocalResultSettlesWithoutEvents proves an epoch that committed no event
// settles as completed with no output.
func TestLocalResultSettlesWithoutEvents(t *testing.T) {
	result, err := captureLocalResult(localResultActivation(nil))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if result.StopReason != StopCompleted || len(result.Output) != 0 {
		t.Fatalf("result = %+v", result)
	}
}

// TestLocalResultKeepsTheFirstOutputFailure proves the first unreadable event
// is retained, later events are not folded, and capture reports it.
func TestLocalResultKeepsTheFirstOutputFailure(t *testing.T) {
	subject := localResultActivation(nil)
	foldLocalResult(subject, rawEvent(t, session.EventAssistantAttempt, unreadableByOutput))
	first := subject.outputFailure
	if first == nil {
		t.Fatal("the fold failure must be retained")
	}
	foldLocalResult(subject, rawEvent(t, session.EventAssistantAttempt, unreadableByOutput))
	if subject.outputFailure != first {
		t.Fatal("a later failure must not replace the first")
	}
	if _, err := captureLocalResult(subject); err == nil {
		t.Fatal("capture must report the retained failure")
	} else if !strings.Contains(err.Error(), "stream") && !strings.Contains(err.Error(), "attempt") {
		// The decoder's message identifies the unreadable field.
		t.Fatalf("capture error = %v", err)
	}
}

// TestLocalResultKeepsFoldingOutputAfterALiveFailure proves output folded after
// a retained live failure still reaches the result, which settles as an error.
// The stop-reason fold has no Go failure channel (its input is typed), so the
// "skips that fold after a live failure" half of the DSH case is expressed by
// the retained failure position alone.
func TestLocalResultKeepsFoldingOutputAfterALiveFailure(t *testing.T) {
	at := session.SessionLogOffset(0)
	subject := localResultActivation(&at)
	foldLocalResult(subject, rawEvent(t, session.EventAssistantMessage, answerEvent))
	result, err := captureLocalResult(subject)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if len(result.Output) != 1 || result.Output[0].Type != llm.BlockText || result.Output[0].Text != "answer" {
		t.Fatalf("output = %+v", result.Output)
	}
	if result.StopReason != StopError {
		t.Fatalf("stop = %q", result.StopReason)
	}
}

// TestLocalResultReportsAnOutputFailureAheadOfTheResult proves the output fold
// failure wins: capture reports it instead of settling a clean result.
func TestLocalResultReportsAnOutputFailureAheadOfTheResult(t *testing.T) {
	subject := localResultActivation(nil)
	foldLocalResult(subject, rawEvent(t, session.EventAssistantAttempt, unreadableByOutput))
	foldLocalResult(subject, rawEvent(t, session.EventAssistantMessage, answerEvent))
	if _, err := captureLocalResult(subject); err == nil {
		t.Fatal("the output failure must win over the folded answer")
	}
}
