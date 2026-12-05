// Port of tests/history-controller.host.spec.ts (ten cases): passive history
// reads, per-event projection changes, the assistant-output window, the
// shadowed append copy, and the Follow activation boundary.

package sessioncontroller

import (
	"context"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// historyProbeKey is a wire projection unit the history cases observe.
const historyProbeKey sp.ProjectionKey = "test/history-probe"

// historyProbeState is one probe unit state.
type historyProbeState struct {
	Value string `json:"value"`
}

func TestObserveEventStreamsReadyThenDurableEvents(t *testing.T) {
	// history-controller.host.spec.ts "subscribes without reading an
	// Observation and emits later durable events".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	ready := make(chan struct{})
	frames := make(chan SessionEventFrame, 4)
	done := make(chan error, 1)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		done <- h.controller.history.ObserveEvent(
			SessionObserveEventRequest{Address: SessionAddress{Kind: AddressSession, SessionID: "history-target"}},
			signal, func(frame SessionEventFrame) error {
				if frame.Type == "ready" {
					close(ready)
					return nil
				}
				frames <- frame
				return nil
			})
	}()
	<-ready
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-frames:
		if frame.Entry == nil || frame.Entry.Event.Seq != 0 {
			t.Fatalf("frame = %#v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no durable event frame arrived")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("observeEvent = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stream did not end after cancellation")
	}
}

func TestObserveProjectionsEmitsPerEventChanges(t *testing.T) {
	// history-controller.host.spec.ts "subscribes to per-event projection
	// changes without an Observation".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	definition := sp.ProjectionDefinition[*historyProbeState]{
		Key: historyProbeKey,
		Init: func(session.SessionHeader, session.SessionLogOffset) *historyProbeState {
			return &historyProbeState{}
		},
		Apply: func(state *historyProbeState, event session.SessionEvent) *historyProbeState {
			if event.Type != "probe/value" {
				return state
			}
			var payload struct {
				Value string `json:"value"`
			}
			if err := event.DecodeData(&payload); err != nil {
				return state
			}
			return &historyProbeState{Value: payload.Value}
		},
		Wire: &sp.Wire[*historyProbeState]{View: func(state *historyProbeState) any {
			return map[string]any{"value": state.Value}
		}},
		StateVersion: 1,
	}
	handle, err := sp.Register(h.root, definition)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Dispose()

	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	changes := make(chan SessionProjectionFrame, 4)
	done := make(chan error, 1)
	go func() {
		done <- h.controller.history.ObserveProjections(
			SessionProjectionsRequest{SessionID: "history-target"}, signal, func(frame SessionProjectionFrame) error {
				if frame.Type == "ready" {
					close(ready)
					return nil
				}
				changes <- frame
				return nil
			})
	}()
	<-ready
	if _, err := s.Append("probe/value", map[string]any{"value": "new"}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-changes:
		if frame.Seq != 0 || len(frame.Changes) != 1 || frame.Changes[0].Key != historyProbeKey {
			t.Fatalf("frame = %+v", frame)
		}
		value, ok := frame.Changes[0].Val.(map[string]any)
		if !ok || value["value"] != "new" {
			t.Fatalf("change value = %#v", frame.Changes[0].Val)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no projection change frame arrived")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("observeProjections = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the projection stream did not end after cancellation")
	}
}

func TestAssistantOutputWindowAndTruncation(t *testing.T) {
	// history-controller.host.spec.ts "reads newest assistant messages within
	// the exclusive/inclusive interval and detects actual truncation".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	appendAssistant := func(step int, text string) session.SessionEvent {
		t.Helper()
		message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text)},
			llm.AssistantProviderMetadata{Provider: "p", Model: "m"})
		event, err := s.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: 1, Step: step, Message: message, Stream: []llm.AssistantStreamRecord{},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	first := appendAssistant(1, "first")
	second := appendAssistant(2, "second")
	if _, err := s.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	all, err := h.controller.history.AssistantOutput("history-target", -1, 3, 2, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Records) != 2 || all.Records[0].Event.Seq != second.Seq || all.Records[1].Event.Seq != first.Seq || all.Truncated {
		t.Fatalf("all = %+v", all)
	}
	limited, err := h.controller.history.AssistantOutput("history-target", -1, 3, 1, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(limited.Records) != 1 || limited.Records[0].Event.Seq != second.Seq || !limited.Truncated {
		t.Fatalf("limited = %+v", limited)
	}
	interval, err := h.controller.history.AssistantOutput(
		"history-target", int(first.Seq), int(second.Seq), 2, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(interval.Records) != 1 || interval.Records[0].Event.Seq != second.Seq {
		t.Fatalf("interval = %+v", interval)
	}
	if _, err := h.controller.history.AssistantOutput("history-target", -1, 9, 2, context.Background()); err == nil {
		t.Fatal("an out-of-range throughSeq was accepted")
	} else {
		remoteCode(t, err, "gateway/internal")
	}
}

func TestEventsReadAtTheObservedLogEnd(t *testing.T) {
	// history-controller.host.spec.ts "reads at the observed log end when
	// throughSeq is omitted".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("latest")},
		llm.AssistantProviderMetadata{Provider: "p", Model: "m"})
	if _, err := s.Append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Message: message, Stream: []llm.AssistantStreamRecord{},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	page, err := h.controller.history.Events(SessionPageRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: "history-target"},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if page.Cursor != int(s.Seq())-1 || len(page.Records) == 0 ||
		int(page.Records[len(page.Records)-1].Event.Seq) != int(s.Seq())-1 {
		t.Fatalf("page = cursor %d records %d", page.Cursor, len(page.Records))
	}
}

func TestAssistantOutputKeepsTheShadowedAppendCopy(t *testing.T) {
	// history-controller.host.spec.ts "keeps the append copy a model-facing
	// replacement shadowed".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("visible")},
		llm.AssistantProviderMetadata{Provider: "p", Model: "m"})
	replaced, err := s.Append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1, Message: message, Stream: []llm.AssistantStreamRecord{},
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	compacted := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted")},
		llm.MessageSource{Kind: llm.SourceUser})
	op := session.ReplaceOp(replaced.Seq, replaced.Seq)
	replacement, err := s.Append(session.EventUserMessage, compacted,
		&session.SurfaceIntent{SurfaceOp: op, SourceEventSeqs: []session.SessionSeq{replaced.Seq}})
	if err != nil {
		t.Fatal(err)
	}
	output, err := h.controller.history.AssistantOutput(
		"history-target", -1, int(replacement.Seq), 5, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Records) != 1 || output.Records[0].Event.Seq != replaced.Seq {
		t.Fatalf("output = %+v", output)
	}
}

func TestFollowRejectsAMissingSubagentChild(t *testing.T) {
	// history-controller.host.spec.ts "maps missing subagent Follow reads
	// through the Address error".
	h := newTestHost(t, Options{})
	h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	web := NewWebController(h.root, h.controller.history, func(*sessionquery.SessionObservation) {})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := web.Follow(SessionFollowRequest{Address: SessionAddress{
		Kind: AddressSubagent, ParentSessionID: "history-target", ChildSessionID: "missing-child", Mode: "continuable",
	}}, signal, func(any) error { return nil })
	remoteCode(t, err, "subagent/not-found")
}

func TestFollowDoesNotPromoteALiveSession(t *testing.T) {
	// history-controller.host.spec.ts "does not promote a live Session when
	// activation was requested".
	h := newTestHost(t, Options{})
	h.createSession(t, "history-target", &session.SessionHeaderMeta{Cwd: "/history-test"})
	promoted := make(chan struct{}, 1)
	web := NewWebController(h.root, h.controller.history, func(*sessionquery.SessionObservation) {
		promoted <- struct{}{}
	})
	signal, cancel := context.WithCancel(context.Background())
	frames := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- web.Follow(SessionFollowRequest{
			Address: SessionAddress{Kind: AddressSession, SessionID: "history-target"}, Activate: true,
		}, signal, func(frame any) error {
			switch value := frame.(type) {
			case SessionFollowSnapshot:
				frames <- value.Type
			}
			return nil
		})
	}()
	select {
	case kind := <-frames:
		if kind == "" {
			t.Fatal("the follow opening carried no type")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("follow opened no snapshot")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("follow = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the follow stream did not stop")
	}
	select {
	case <-promoted:
		t.Fatal("a live Session was promoted")
	case <-time.After(50 * time.Millisecond):
	}
}
