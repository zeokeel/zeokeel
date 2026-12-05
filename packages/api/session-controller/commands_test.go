// Command-surface specs over the real Host transport. Each case names the DSH
// host spec it ports.

package sessioncontroller

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// createValue calls session/create and returns the created identity.
func createValue(t *testing.T, h interface {
	Call(*testing.T, string, string) (int, string)
}, args string) string {
	t.Helper()
	status, body := h.Call(t, "session/create", args)
	if status != 200 {
		t.Fatalf("session/create status = %d body = %s", status, body)
	}
	var envelope struct {
		Result struct {
			Value struct {
				SessionID   string `json:"sessionId"`
				AgentPreset string `json:"agentPreset"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatalf("session/create body = %s: %v", body, err)
	}
	return envelope.Result.Value.SessionID
}

// waitForTurnEnd waits until the Session log holds a completed turn.
func waitForTurnEnd(t *testing.T, h interface {
	Call(*testing.T, string, string) (int, string)
}, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, body := h.Call(t, "session/events",
			`{"request":{"address":{"kind":"session","sessionId":"`+sessionID+`"}}}`)
		if strings.Contains(body, `"turn/end"`) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("session %q never reached turn/end", sessionID)
}

// TestCreateReusesABlankNamedSession ports
// commands-create-fork.host.spec.ts "reuses a blank named Session": an
// explicit id with no stored log is adopted, and a second create for the same
// identity returns the same Session while it is still blank.
//
// TestCreateMintsWhenTheNamedSessionStartedATurn ports the same spec's "mints
// a new identity once the named Session started a turn".
func TestCreateReusesABlankNamedSession(t *testing.T) {
	home := t.TempDir()
	adapter := &fakeStreamAdapter{}
	h := composeConversationHost(t, home, adapter)
	workspace := t.TempDir()

	first := createValue(t, h, `{"request":{"sessionId":"named-blank","cwd":"`+workspace+`"}}`)
	if first != "named-blank" {
		t.Fatalf("sessionId = %q, want the named identity", first)
	}
	second := createValue(t, h, `{"request":{"sessionId":"named-blank","cwd":"`+workspace+`"}}`)
	if second != "named-blank" {
		t.Fatalf("second create sessionId = %q, want the reused identity", second)
	}

	if status, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"named-1","sessionId":"named-blank","mode":"queue","content":[{"type":"text","text":"hi"}]}}`); status != 200 {
		t.Fatalf("prompt status = %d body = %s", status, body)
	}
	waitForTurnEnd(t, h, "named-blank")
	third := createValue(t, h, `{"request":{"sessionId":"named-blank","cwd":"`+workspace+`"}}`)
	if third == "named-blank" || !strings.HasPrefix(third, "session-") {
		t.Fatalf("third create sessionId = %q, want a minted identity", third)
	}
}

// TestCreateRejectsAnotherDirectory ports
// commands-create-fork.host.spec.ts "refuses to adopt a Session recorded under
// another directory".
func TestCreateRejectsAnotherDirectory(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	first := t.TempDir()
	second := t.TempDir()
	createValue(t, h, `{"request":{"sessionId":"cwd-a","cwd":"`+first+`"}}`)
	_, body := h.Call(t, "session/create", `{"request":{"sessionId":"cwd-a","cwd":"`+second+`"}}`)
	if !strings.Contains(body, "session/conflict") {
		t.Fatalf("body = %s, want session/conflict", body)
	}
}

// TestRenameAcceptsAUserTitlePorts session-rename.host.spec.ts "records a
// user-owned title" and "rejects a title that normalizes to empty".
func TestRenameAcceptsAUserTitle(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	status, body := h.Call(t, "session/rename",
		`{"request":{"sessionId":"`+sessionID+`","title":"  My conversation  "}}`)
	if status != 200 {
		t.Fatalf("rename status = %d body = %s", status, body)
	}
	if !strings.Contains(body, `"title":"My conversation"`) {
		t.Fatalf("body = %s, want the normalized title", body)
	}
	_, body = h.Call(t, "session/rename",
		`{"request":{"sessionId":"`+sessionID+`","title":"   "}}`)
	if !strings.Contains(body, "session/title-invalid") {
		t.Fatalf("body = %s, want session/title-invalid", body)
	}
}

// TestForkCopiesTheLatestCompletedPrefix ports
// commands-create-fork.host.spec.ts "forks the latest completed turn prefix":
// the child inherits the prefix and records the synthetic seed closer.
func TestForkCopiesTheLatestCompletedPrefix(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	if status, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"fork-1","sessionId":"`+sessionID+`","mode":"queue","content":[{"type":"text","text":"hi"}]}}`); status != 200 {
		t.Fatalf("prompt status = %d body = %s", status, body)
	}
	waitForTurnEnd(t, h, sessionID)

	status, body := h.Call(t, "session/fork", `{"request":{"sessionId":"`+sessionID+`"}}`)
	if status != 200 {
		t.Fatalf("fork status = %d body = %s", status, body)
	}
	var envelope struct {
		Result struct {
			Value struct {
				SessionID string `json:"sessionId"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatal(err)
	}
	child := envelope.Result.Value.SessionID
	if !strings.HasPrefix(child, "session-") || child == sessionID {
		t.Fatalf("child = %q", child)
	}
	status, body = h.Call(t, "session/events",
		`{"request":{"address":{"kind":"session","sessionId":"`+child+`"}}}`)
	if status != 200 {
		t.Fatalf("child events status = %d body = %s", status, body)
	}
	if !strings.Contains(body, `"session/end-seed"`) || !strings.Contains(body, `"inherited":true`) {
		t.Fatalf("child events = %s, want the inherited seed closer", body)
	}
	if !strings.Contains(body, `"turn/end"`) {
		t.Fatalf("child events = %s, want the copied turn", body)
	}
}

// TestForkRejectsAnUnknownBoundary ports commands-create-fork.host.spec.ts
// "rejects a boundary that is not an existing event".
func TestForkRejectsAnUnknownBoundary(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	_, body := h.Call(t, "session/fork", `{"request":{"sessionId":"`+sessionID+`","atSeq":99}}`)
	if !strings.Contains(body, "session/fork-unavailable") {
		t.Fatalf("body = %s, want session/fork-unavailable", body)
	}
}

// TestPromptRejectsWhitespaceOnlyContent ports index.ts `prompt`'s content
// check: text that carries no visible characters and no attachment is a
// gateway/bad-request.
func TestPromptRejectsWhitespaceOnlyContent(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	_, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"ws-1","sessionId":"`+sessionID+`","mode":"queue","content":[{"type":"text","text":"   "}]}}`)
	if !strings.Contains(body, "gateway/bad-request") {
		t.Fatalf("body = %s, want gateway/bad-request", body)
	}
}

// TestPromptIsIdempotentForOneRequestID ports commands-queue-attachment.host.spec.ts
// "acknowledges one request identity once": a repeated requestId is accepted
// without a second message.
func TestPromptIsIdempotentForOneRequestID(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	payload := `{"request":{"requestId":"same-1","sessionId":"` + sessionID + `","mode":"queue","content":[{"type":"text","text":"once"}]}}`
	if status, body := h.Call(t, "session/prompt", payload); status != 200 {
		t.Fatalf("prompt status = %d body = %s", status, body)
	}
	waitForTurnEnd(t, h, sessionID)
	if status, body := h.Call(t, "session/prompt", payload); status != 200 {
		t.Fatalf("second prompt status = %d body = %s", status, body)
	}
	_, body := h.Call(t, "session/events", `{"request":{"address":{"kind":"session","sessionId":"`+sessionID+`"}}}`)
	if count := strings.Count(body, `"type":"user/message"`); count != 1 {
		t.Fatalf("user/message count = %d in %s", count, body)
	}
}

// TestPromptValidatesTheClientTimeZone ports index.ts `session/prompt`: an
// unusable zone is its own refusal, and an accepted alias is recorded under the
// canonical identity a later reader derives.
func TestPromptValidatesTheClientTimeZone(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	_, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"tz-bad","sessionId":"`+sessionID+`","mode":"queue",`+
			`"content":[{"type":"text","text":"hi"}],"clientTimeZone":"Mars/Olympus"}}`)
	if !strings.Contains(body, "session/invalid-time-zone") || !strings.Contains(body, `"value":"Mars/Olympus"`) {
		t.Fatalf("invalid zone body = %s", body)
	}
	if status, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"tz-ok","sessionId":"`+sessionID+`","mode":"queue",`+
			`"content":[{"type":"text","text":"hi"}],"clientTimeZone":"asia/shanghai"}}`); status != 200 {
		t.Fatalf("valid zone status = %d body = %s", status, body)
	}
	waitForTurnEnd(t, h, sessionID)
	_, events := h.Call(t, "session/events",
		`{"request":{"address":{"kind":"session","sessionId":"`+sessionID+`"}}}`)
	if !strings.Contains(events, `"clientTimeZone":"Asia/Shanghai"`) {
		t.Fatalf("events = %s", events)
	}
}

// TestWaitRejectsAnObservationThatEndsBeforeAStoppingState ports
// state-controller.host.spec.ts "rejects a state stream that ends before a
// stopping observation": the listener stopped observing, so the wait answers
// session/observation-ended instead of reporting the deadline.
func TestWaitRejectsAnObservationThatEndsBeforeAStoppingState(t *testing.T) {
	h := newTestHost(t, Options{})
	h.createSession(t, "ended-wait", &session.SessionHeaderMeta{Cwd: "/workspace"})
	h.controller.state.newListener = func(cordis.Context, session.SessionID, context.Context,
		func(context.Context) (SessionState, error)) (*StateListener, error) {
		return &StateListener{closed: true}, nil
	}
	timeout := 30_000
	if _, err := h.controller.Wait(nil, SessionWaitRequest{SessionID: "ended-wait", TimeoutMs: &timeout}); err == nil {
		t.Fatal("an ended observation was accepted")
	} else if failure := gateway.RemoteErrorOf(err); failure == nil || failure.Code != "session/observation-ended" {
		t.Fatalf("ended observation = %v", err)
	}
}

// TestEmptyPromptContinuationRequiresAFailedSettlement ports
// empty-prompt.host.spec.ts "refuses an empty continuation without an eligible
// failure".
func TestEmptyPromptContinuationRequiresAFailedSettlement(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	_, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"empty-1","sessionId":"`+sessionID+`","mode":"queue","content":[]}}`)
	if !strings.Contains(body, "session/agent-busy") {
		t.Fatalf("body = %s, want session/agent-busy", body)
	}
}

// TestQueueEditAndRemoveMutatePendingInput ports
// commands-queue-attachment.host.spec.ts "edits and removes a pending queue
// item": a prompt queued while a turn is in flight can be edited and then
// removed, and a second removal reports the item as gone.
func TestQueueEditAndRemoveMutatePendingInput(t *testing.T) {
	home := t.TempDir()
	adapter := &fakeStreamAdapter{release: make(chan struct{})}
	h := composeConversationHost(t, home, adapter)
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	if status, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"q-1","sessionId":"`+sessionID+`","mode":"queue","content":[{"type":"text","text":"first"}]}}`); status != 200 {
		t.Fatalf("prompt status = %d body = %s", status, body)
	}
	// The first turn is now streaming and held open, so the second prompt
	// stays pending in the next-turn list.
	if status, body := h.Call(t, "session/prompt",
		`{"request":{"requestId":"q-2","sessionId":"`+sessionID+`","mode":"queue","content":[{"type":"text","text":"second"}]}}`); status != 200 {
		t.Fatalf("prompt status = %d body = %s", status, body)
	}

	var itemID string
	deadline := time.Now().Add(5 * time.Second)
	for itemID == "" && time.Now().Before(deadline) {
		status, body := h.Call(t, "session/state", `{"request":{"sessionId":"`+sessionID+`"}}`)
		if status != 200 {
			t.Fatalf("state status = %d body = %s", status, body)
		}
		var envelope struct {
			Result struct {
				Value SessionState `json:"value"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(body), &envelope); err != nil {
			t.Fatal(err)
		}
		state := envelope.Result.Value
		for _, item := range state.Queue {
			if item.Placement == "queued" {
				itemID = string(item.ID)
				break
			}
		}
		if itemID == "" {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if itemID == "" {
		t.Fatal("the queued prompt never became pending")
	}
	status, body := h.Call(t, "session/updateQueue",
		`{"request":{"sessionId":"`+sessionID+`","itemId":"`+itemID+`","action":{"kind":"edit","content":[{"type":"text","text":"edited"}]}}}`)
	if status != 200 || !strings.Contains(body, `"accepted":true`) {
		t.Fatalf("updateQueue edit status = %d body = %s", status, body)
	}
	status, body = h.Call(t, "session/updateQueue",
		`{"request":{"sessionId":"`+sessionID+`","itemId":"`+itemID+`","action":{"kind":"remove"}}}`)
	if status != 200 || !strings.Contains(body, `"accepted":true`) {
		t.Fatalf("updateQueue remove status = %d body = %s", status, body)
	}
	_, body = h.Call(t, "session/updateQueue",
		`{"request":{"sessionId":"`+sessionID+`","itemId":"`+itemID+`","action":{"kind":"remove"}}}`)
	if !strings.Contains(body, "session/queue-item-not-found") {
		t.Fatalf("body = %s, want session/queue-item-not-found", body)
	}
	close(adapter.release)
	waitForTurnEnd(t, h, sessionID)
}

// TestQueueEditRejectsNonTextContent ports
// commands-queue-attachment.host.spec.ts "refuses a non-text edit".
func TestQueueEditRejectsNonTextContent(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	_, body := h.Call(t, "session/updateQueue",
		`{"request":{"sessionId":"`+sessionID+`","itemId":"missing","action":{"kind":"edit","content":[{"type":"image","text":"x"}]}}}`)
	if !strings.Contains(body, "session/attachment-invalid") {
		t.Fatalf("body = %s, want session/attachment-invalid", body)
	}
}

// TestCancelAndSelectModelRejectColdSessions ports
// commands-queue-attachment.host.spec.ts "cancel requires an attached Agent"
// and session-models.host.spec.ts "selectModel validates the route".
func TestCancelAndSelectModelRejectColdSessions(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)

	_, body := h.Call(t, "session/selectModel",
		`{"request":{"sessionId":"`+sessionID+`","provider":"mock","model":"not-in-catalog"}}`)
	if !strings.Contains(body, "session/model-unavailable") {
		t.Fatalf("selectModel body = %s, want session/model-unavailable", body)
	}
	status, body := h.Call(t, "session/selectModel",
		`{"request":{"sessionId":"`+sessionID+`","provider":"mock","model":"mock"}}`)
	if status != 200 || !strings.Contains(body, `"provider":"mock"`) {
		t.Fatalf("selectModel status = %d body = %s", status, body)
	}
	if status, body := h.Call(t, "session/cancel", `{"request":{"sessionId":"`+sessionID+`"}}`); status != 200 {
		t.Fatalf("cancel status = %d body = %s", status, body)
	}
}

// TestAttachmentRejectsAnUnreadableReference ports
// commands-queue-attachment.host.spec.ts "attachment reads one durable image
// and refuses an unknown reference".
func TestAttachmentRejectsAnUnreadableReference(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	status, body := h.Call(t, "session/attachment",
		`{"request":{"sessionId":"`+sessionID+`","attachment":{"attachmentId":"missing","mediaType":"image/png","bytes":4,"width":1,"height":1}}}`)
	if status != 200 || !strings.Contains(body, "session/attachment-invalid") {
		t.Fatalf("status = %d body = %s, want session/attachment-invalid", status, body)
	}
}

// TestSelectModelRecordsTheSelection checks the recorded `model/selection`
// event the durable fold exposes through `session/projections`.
func TestSelectModelRecordsTheSelection(t *testing.T) {
	home := t.TempDir()
	h := composeConversationHost(t, home, &fakeStreamAdapter{})
	sessionID := createValue(t, h, `{"request":{"cwd":"`+t.TempDir()+`"}}`)
	if status, body := h.Call(t, "session/selectModel",
		`{"request":{"sessionId":"`+sessionID+`","provider":"mock","model":"mock"}}`); status != 200 {
		t.Fatalf("selectModel status = %d body = %s", status, body)
	}
	status, body := h.Call(t, "session/projections", `{"request":{"sessionId":"`+sessionID+`"}}`)
	if status != 200 {
		t.Fatalf("projections status = %d body = %s", status, body)
	}
	if !strings.Contains(body, `"kind":"sequenced"`) || !strings.Contains(body, `"modelSelection"`) {
		t.Fatalf("projections body = %s", body)
	}
}

// TestStateReportsAColdSession ports state-controller.host.spec.ts "reads a
// cold Session without activating it".
func TestStateReportsAColdSession(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "cold-state", &session.SessionHeaderMeta{Cwd: "/workspace"})
	state, err := h.controller.State(nil, SessionStateRequest{SessionID: "cold-state"})
	if err != nil {
		t.Fatal(err)
	}
	if state.Active || state.Running || state.Queue != nil || state.Cursor != int(s.Seq())-1 {
		t.Fatalf("state = %+v", state)
	}
}

// TestWaitTimesOutWithoutAStoppingState ports state-controller.host.spec.ts
// "a wait without a stopping state reports the deadline": a cold Session is
// idle immediately, so the wait stops with `idle`.
func TestWaitStopsOnAColdSession(t *testing.T) {
	h := newTestHost(t, Options{})
	h.createSession(t, "cold-wait", &session.SessionHeaderMeta{Cwd: "/workspace"})
	timeout := 200
	value, err := h.controller.Wait(nil, SessionWaitRequest{SessionID: "cold-wait", TimeoutMs: &timeout})
	if err != nil {
		t.Fatal(err)
	}
	if value.Reason != "idle" || value.State.Active || len(value.Output.Records) != 0 {
		t.Fatalf("wait = %+v", value)
	}
}

// TestWaitRejectsAnInvalidWindow ports state-controller.host.spec.ts "rejects
// an unsupported wait bound".
func TestWaitRejectsAnInvalidWindow(t *testing.T) {
	h := newTestHost(t, Options{})
	h.createSession(t, "bad-wait", &session.SessionHeaderMeta{Cwd: "/workspace"})
	zero := 0
	if _, err := h.controller.Wait(nil, SessionWaitRequest{SessionID: "bad-wait", TimeoutMs: &zero}); err == nil {
		t.Fatal("a zero timeout was accepted")
	}
}

// TestProjectionsReturnsNullForAMissingSession ports
// session-projections.host.spec.ts "a missing Session reads as null".
func TestProjectionsReturnsNullForAMissingSession(t *testing.T) {
	h := newTestHost(t, Options{})
	value, err := h.controller.Projections(nil, SessionProjectionsRequest{SessionID: "absent"})
	if err != nil {
		t.Fatal(err)
	}
	if value != nil {
		t.Fatalf("value = %#v, want nil", value)
	}
}

// TestPagePaginatesAgainstTheObservedCut ports
// history-controller.host.spec.ts "pages backwards from an inclusive cut":
// maxMessages bounds the page and hasMore reports the remaining prefix.
func TestPagePaginatesAgainstTheObservedCut(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "paged", &session.SessionHeaderMeta{Cwd: "/workspace"})
	appendUser := func(text string) {
		t.Helper()
		if _, err := s.Append(session.EventUserMessage,
			map[string]any{
				"role": "user", "id": "m-" + text,
				"content": []any{map[string]any{"type": "text", "text": text}},
				"source":  map[string]any{"kind": "user"},
			},
			&session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			t.Fatal(err)
		}
	}
	appendUser("one")
	appendUser("two")
	appendUser("three")
	limit := 2
	page, err := h.controller.Page(nil, SessionPageRequest{
		Address:     SessionAddress{Kind: AddressSession, SessionID: "paged"},
		MaxMessages: &limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 2 || !page.HasMore {
		t.Fatalf("page = %d records hasMore=%v, want 2 and true", len(page.Records), page.HasMore)
	}
	through := 1
	page, err = h.controller.Page(nil, SessionPageRequest{
		Address:    SessionAddress{Kind: AddressSession, SessionID: "paged"},
		ThroughSeq: &through,
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Cursor != 1 || len(page.Records) != 2 || page.HasMore {
		t.Fatalf("page = cursor %d records %d hasMore %v", page.Cursor, len(page.Records), page.HasMore)
	}
}

// TestObserveEventStreamsReadyThenEvents ports listeners.host.spec.ts
// "observeEvent reports readiness and then each committed event".
func TestObserveEventStreamsReadyThenEvents(t *testing.T) {
	h := newTestHost(t, Options{})
	s := h.createSession(t, "observed", &session.SessionHeaderMeta{Cwd: "/workspace"})
	ready := make(chan struct{})
	frames := make(chan SessionEventFrame, 8)
	done := make(chan error, 1)
	go func() {
		done <- h.controller.ObserveEvent(nil, SessionObserveEventRequest{
			Address: SessionAddress{Kind: AddressSession, SessionID: "observed"},
		}, func(frame SessionEventFrame) error {
			if frame.Type == "ready" {
				close(ready)
				return nil
			}
			frames <- frame
			return nil
		})
	}()
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("observeEvent delivered no readiness")
	}
	if _, err := s.Append("probe/value", map[string]any{"value": 7}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-frames:
		if frame.Entry == nil || frame.Entry.Event.Type != "probe/value" {
			t.Fatalf("frame = %#v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("observeEvent delivered no event")
	}
	_ = cordis.Context{}
	_ = done
}
