// Port of tests/continuation.host.spec.ts (nine cases, two of them
// parameterised tables): the constant-size continuation fold that offers a
// manual new turn after a retryable failed settlement, and its checkpoint
// round-trip.
//
// The DSH fixture builds one settled turn from literal events; the Go fixture
// appends the same six events to a real Session log, so the fold sees the same
// committed envelopes (including surface markers).

package sessioncontroller

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// continuationTurnEvents appends one settled turn with the given turn/end
// reason and ordinary user input, returning its six committed events.
func continuationTurnEvents(t *testing.T, s *session.Session, turn int, reason map[string]any) []session.SessionEvent {
	t.Helper()
	return continuationTurnWithInput(t, s, turn, reason, llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("task")}, llm.MessageSource{Kind: llm.SourceUser}))
}

// continuationTurnWithInput appends one settled turn whose user message is
// input (nil skips the input event entirely).
func continuationTurnWithInput(
	t *testing.T, s *session.Session, turn int, reason map[string]any, input llm.Message,
) []session.SessionEvent {
	t.Helper()
	start := s.Seq()
	appendEvent := func(eventType string, data any, surface *session.SurfaceIntent) {
		t.Helper()
		if _, err := s.Append(eventType, data, surface); err != nil {
			t.Fatalf("%s: %v", eventType, err)
		}
	}
	appendEvent(session.EventTurnStart, map[string]any{"turn": turn}, nil)
	appendEvent(session.EventStepStart, map[string]any{"turn": turn, "step": 1}, nil)
	appendEvent(session.EventUserMessage, input, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendEvent(session.EventAssistantAttempt, map[string]any{"turn": turn, "step": 1, "stream": []any{}}, nil)
	appendEvent(session.EventStepEnd, map[string]any{"turn": turn, "step": 1}, nil)
	appendEvent(session.EventTurnEnd, map[string]any{"turn": turn, "reason": reason}, nil)
	return s.SnapshotEvents(start, -1)
}

// failedReason is the spec's `failed(code)` turn ending.
func failedReason(code string) map[string]any {
	return map[string]any{"kind": "error", "error": map[string]any{"code": code, "message": code}}
}

// foldContinuation folds one event slice through the definition.
func foldContinuation(events []session.SessionEvent) *continuationState {
	state := ContinuationProjectionDefinition.Init(session.SessionHeader{}, 0)
	for _, event := range events {
		state = ContinuationProjectionDefinition.Apply(state, event)
	}
	return state
}

// continuationSession creates one Session for one fold scenario.
func continuationSession(t *testing.T, id string) *session.Session {
	t.Helper()
	h := newTestHost(t, Options{})
	return h.createSession(t, id, &session.SessionHeaderMeta{Cwd: "/workspace"})
}

func TestContinuationOffersANewTurnAfterRetryableFailures(t *testing.T) {
	// continuation.host.spec.ts "offers a manual new turn after %s
	// independently of automatic retries" (seven retryable codes).
	codes := []string{"RATE_LIMIT", "SERVER", "TIMEOUT", "TRANSPORT", "EMPTY_RESPONSE", "STREAM_CLOSED",
		"INVALID_TOOL_ARGUMENTS"}
	for _, code := range codes {
		t.Run(code, func(t *testing.T) {
			s := continuationSession(t, "continued")
			events := continuationTurnEvents(t, s, 1, failedReason(code))
			view := ContinuationProjectionDefinition.Wire.View(foldContinuation(events))
			if view != session.SessionSeq(5) {
				t.Fatalf("view = %v, want 5", view)
			}
		})
	}
}

func TestContinuationLeavesOtherFailuresToTheirOwnRecovery(t *testing.T) {
	// continuation.host.spec.ts "leaves %s to its own recovery action" (twelve
	// non-retryable codes).
	codes := []string{"AUTH", "QUOTA", "ACCOUNT_QUOTA", "MISSING_CREDENTIAL", "INVALID_CREDENTIAL",
		"UNKNOWN_MODEL", "INVALID_REQUEST", "CONTEXT_WINDOW_EXCEEDED", "TOOL_ACTIVATION_FAILED",
		"MALFORMED_RESPONSE", "PI_AI_ERROR", "UNKNOWN"}
	for _, code := range codes {
		t.Run(code, func(t *testing.T) {
			s := continuationSession(t, "continued")
			events := continuationTurnEvents(t, s, 1, failedReason(code))
			if view := ContinuationProjectionDefinition.Wire.View(foldContinuation(events)); view != nil {
				t.Fatalf("view = %v, want nil", view)
			}
		})
	}
}

func TestContinuationLeavesSettledTurnsUnchanged(t *testing.T) {
	// continuation.host.spec.ts "leaves a $kind turn unchanged".
	reasons := []struct {
		name   string
		reason map[string]any
	}{
		{"completed", map[string]any{"kind": "completed"}},
		{"max-tokens", map[string]any{"kind": "max-tokens"}},
		{"blocked", map[string]any{"kind": "blocked"}},
		{"interrupted", map[string]any{"kind": "interrupted"}},
		{"forked", map[string]any{"kind": "forked"}},
		{"aborted", map[string]any{"kind": "aborted", "reason": map[string]any{"kind": "user"}}},
	}
	for _, testCase := range reasons {
		t.Run(testCase.name, func(t *testing.T) {
			s := continuationSession(t, "continued")
			events := continuationTurnEvents(t, s, 1, testCase.reason)
			if view := ContinuationProjectionDefinition.Wire.View(foldContinuation(events)); view != nil {
				t.Fatalf("view = %v, want nil", view)
			}
		})
	}
}

func TestContinuationRequiresAdmittedInputAndAFailedLastStep(t *testing.T) {
	// continuation.host.spec.ts "requires admitted human input and a failed
	// settlement in the last step".
	baseSession := func(t *testing.T) *session.Session {
		t.Helper()
		s := continuationSession(t, "continued")
		continuationTurnEvents(t, s, 1, failedReason("TIMEOUT"))
		return s
	}
	without := func(t *testing.T, drop string) []session.SessionEvent {
		t.Helper()
		s := baseSession(t)
		events := []session.SessionEvent{}
		for _, event := range s.Events() {
			if event.Type != drop {
				events = append(events, event)
			}
		}
		return events
	}

	t.Run("without human input", func(t *testing.T) {
		if state := foldContinuation(without(t, session.EventUserMessage)); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("without a failed attempt", func(t *testing.T) {
		if state := foldContinuation(without(t, session.EventAssistantAttempt)); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("human input landed as a replacement", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnEvents(t, s, 1, failedReason("TIMEOUT"))
		user := events[2]
		replacement := user
		op := session.ReplaceOp(0, 1)
		replacement.SurfaceOp = &op
		events[2] = replacement
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("an injected context message", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnWithInput(t, s, 1, failedReason("TIMEOUT"), llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("mode context")}, llm.MessageSource{Kind: "user-approval"}))
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("a further step after the settlement", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnEvents(t, s, 1, failedReason("TIMEOUT"))
		step, err := s.Append(session.EventStepStart, map[string]any{"turn": 1, "step": 2}, nil)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events[:len(events)-1], step, events[len(events)-1])
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("a successful assistant message after the settlement", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnEvents(t, s, 1, failedReason("TIMEOUT"))
		message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("done")},
			llm.AssistantProviderMetadata{Provider: "test", Model: "test"})
		success, err := s.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: 1, Step: 1, Message: message, Stream: []llm.AssistantStreamRecord{},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		if err != nil {
			t.Fatal(err)
		}
		events = append(events[:len(events)-1], success, events[len(events)-1])
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
}

func TestContinuationKeepsUnrelatedEventsReferenceStable(t *testing.T) {
	// continuation.host.spec.ts "keeps unrelated events and repeated
	// settlements reference-stable".
	s := continuationSession(t, "continued")
	events := continuationTurnEvents(t, s, 1, failedReason("SERVER"))
	state := foldContinuation(events[:len(events)-1])
	for _, index := range []int{2, 3, 4} {
		if next := ContinuationProjectionDefinition.Apply(state, events[index]); next != state {
			t.Fatalf("event %d changed the state", index)
		}
	}
	init := ContinuationProjectionDefinition.Init(session.SessionHeader{}, 0)
	if next := ContinuationProjectionDefinition.Apply(init, events[1]); next != init {
		t.Fatal("step/start changed the empty state")
	}
	reset := ContinuationProjectionDefinition.Apply(state, events[1])
	if reset.FailedAttempt {
		t.Fatal("step/start did not clear the failed attempt")
	}
}

func TestContinuationRestoresACheckpointLikeAFullReplay(t *testing.T) {
	// continuation.host.spec.ts "restores a checkpoint plus suffix identically
	// to full replay and retires on a new turn".
	s := continuationSession(t, "continued")
	events := continuationTurnEvents(t, s, 1, failedReason("SERVER"))
	prefix := foldContinuation(events[:3])
	encoded, err := json.Marshal(prefix)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := ContinuationProjectionDefinition.StateSchema(encoded)
	if err != nil {
		t.Fatal(err)
	}
	suffix := restored
	for _, event := range events[3:] {
		suffix = ContinuationProjectionDefinition.Apply(suffix, event)
	}
	if want := foldContinuation(events); !reflect.DeepEqual(suffix, want) {
		t.Fatalf("restored fold = %#v, want %#v", suffix, want)
	}
	ended := foldContinuation(events)
	turnStart, err := s.Append(session.EventTurnStart, map[string]any{"turn": 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if next := ContinuationProjectionDefinition.Apply(ended, turnStart); next.Ending != nil {
		t.Fatal("a new turn did not retire the ending")
	}
	if err := ContinuationProjectionDefinition.Wire.ViewSchema(ended.Ending); err != nil {
		t.Fatalf("view schema rejected the ending: %v", err)
	}
	if _, err := ContinuationProjectionDefinition.StateSchema(json.RawMessage(`{"admitted":false,"failedAttempt":false,"ending":-1}`)); err == nil {
		t.Fatal("a negative ending was accepted")
	}
	if err := ContinuationProjectionDefinition.Wire.ViewSchema("5"); err == nil {
		t.Fatal("a string view was accepted")
	}
}

func TestContinuationAdmitsOnlyEmptyRetryMessages(t *testing.T) {
	// continuation.host.spec.ts "admits empty retry messages while ignoring
	// empty ordinary and non-empty retry messages".
	t.Run("empty ordinary input", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnWithInput(t, s, 1, failedReason("SERVER"), llm.CreateUserMessage(
			nil, llm.MessageSource{Kind: llm.SourceUser}))
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("non-empty retry input", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnWithInput(t, s, 1, failedReason("SERVER"), llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("not an empty retry")},
			llm.MessageSource{Kind: "retry", Raw: []byte(`{"kind":"retry","rpcId":"retry"}`)}))
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("replacement retry input", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnWithInput(t, s, 1, failedReason("SERVER"), llm.CreateUserMessage(
			nil, llm.MessageSource{Kind: "retry", Raw: []byte(`{"kind":"retry","rpcId":"retry"}`)}))
		// DSH rewrites the surface marker on the same event; a replacement
		// carries no admitted human input.
		replacement := events[2]
		op := session.ReplaceOp(0, 1)
		replacement.SurfaceOp = &op
		events[2] = replacement
		if state := foldContinuation(events); state.Ending != nil {
			t.Fatalf("ending = %v, want nil", *state.Ending)
		}
	})
	t.Run("an appended empty retry is admitted once", func(t *testing.T) {
		s := continuationSession(t, "continued")
		events := continuationTurnWithInput(t, s, 1, failedReason("SERVER"), llm.CreateUserMessage(
			nil, llm.MessageSource{Kind: "retry", Raw: []byte(`{"kind":"retry","rpcId":"retry"}`)}))
		retry := events[2]
		state := foldContinuation(events)
		if state.Ending == nil || *state.Ending != 5 {
			t.Fatalf("ending = %v, want 5", state.Ending)
		}
		admitted := ContinuationProjectionDefinition.Apply(
			ContinuationProjectionDefinition.Init(session.SessionHeader{}, 0), retry)
		if next := ContinuationProjectionDefinition.Apply(admitted, retry); next != admitted {
			t.Fatal("a second retry message changed the admitted state")
		}
	})
	_ = fmt.Sprint
}
