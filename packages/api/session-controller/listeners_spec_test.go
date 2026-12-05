// Port of tests/listeners.host.spec.ts (17 cases; eleven portable here). The
// Go buffer has no per-input transform and guarantees a single consumer
// structurally rather than at runtime (PARITY 偏差 9), so the transform and
// second-consumer assertions are recorded as deviations instead of tests.

package sessioncontroller

import (
	"context"
	"errors"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestListenerBufferOrdersLazilyAndPrepends(t *testing.T) {
	// listeners.host.spec.ts "orders heterogeneous inputs lazily, supports
	// prepend, and admits only one consumer" (the ordering half; the transform
	// and second-consumer halves are PARITY deviations 9 and the missing
	// per-input transform).
	h := newTestHost(t, Options{})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	buffer, err := newListenerBuffer(h.root, signal)
	if err != nil {
		t.Fatal(err)
	}
	defer buffer.close()
	buffer.append("n:2")
	buffer.prepend("first")
	first, ok, err := buffer.next(signal)
	if err != nil || !ok || first != "first" {
		t.Fatalf("first = %v ok=%v err=%v", first, ok, err)
	}
	second, _, _ := buffer.next(signal)
	if second != "n:2" {
		t.Fatalf("second = %v", second)
	}
	pending := make(chan any, 1)
	go func() {
		value, _, _ := buffer.next(signal)
		pending <- value
	}()
	time.Sleep(10 * time.Millisecond)
	buffer.append("n:3")
	if value := <-pending; value != "n:3" {
		t.Fatalf("pending = %v", value)
	}
}

func TestListenerBufferPropagatesCapturedFailure(t *testing.T) {
	// listeners.host.spec.ts "propagates captured failure both before and during
	// transformation" (the captured-failure half).
	h := newTestHost(t, Options{})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	buffer, err := newListenerBuffer(h.root, signal)
	if err != nil {
		t.Fatal(err)
	}
	defer buffer.close()
	buffer.capture(func() error { return errors.New("captured") })
	if _, _, err := buffer.next(signal); err == nil || err.Error() != "captured" {
		t.Fatalf("next error = %v", err)
	}
}

func TestEventListenerStartsAtTheFirstNotification(t *testing.T) {
	// listeners.host.spec.ts "starts at the first notification without
	// acquiring a snapshot".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := newEventListener(h.root, "listener-target", signal, nil)
	if err != nil {
		t.Fatal(err)
	}
	event, err := s.Append("turn/start", map[string]any{"turn": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, ok, err := listener.buffer.next(signal)
	if err != nil || !ok {
		t.Fatalf("next ok=%v err=%v", ok, err)
	}
	entry, isEntry := value.(SessionEventEntry)
	if !isEntry || entry.Event.Seq != event.Seq {
		t.Fatalf("entry = %#v", value)
	}
	cancel()
	if _, ok, _ := listener.buffer.next(signal); ok {
		t.Fatal("the buffer stayed open after cancellation")
	}
	listener.dispose()
}

func TestEventListenerFollowsASessionCreatedAfterBinding(t *testing.T) {
	// listeners.host.spec.ts "subscribes before an empty Session is created and
	// follows its first later event".
	h := newTestHost(t, Options{})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := newEventListener(h.root, "created-after-bind", signal, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.dispose()
	created := h.createSession(t, "created-after-bind", &session.SessionHeaderMeta{Cwd: "/listeners"})
	event, err := created.Append("turn/start", map[string]any{"turn": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("the created Session's first event never arrived")
		default:
		}
		value, ok, err := listener.buffer.next(signal)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Fatal("the buffer closed early")
		}
		entry, isEntry := value.(SessionEventEntry)
		if isEntry && entry.Event.Seq == event.Seq {
			return
		}
	}
}

func TestEventListenerFiltersBufferedEventsThroughTheCursor(t *testing.T) {
	// listeners.host.spec.ts "filters buffered events through a supplied cursor".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := newEventListener(h.root, "listener-target", signal, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.dispose()
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	end, err := s.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	listener.setCursor(0)
	value, ok, err := listener.buffer.next(signal)
	if err != nil || !ok {
		t.Fatalf("next ok=%v err=%v", ok, err)
	}
	entry := value.(SessionEventEntry)
	if entry.Event.Seq != end.Seq {
		t.Fatalf("entry seq = %d, want %d", entry.Event.Seq, end.Seq)
	}
}

func TestEventListenerKeepsAnExternalBufferOpen(t *testing.T) {
	// listeners.host.spec.ts "leaves an external buffer open and drops
	// notifications after listener disposal".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue, err := newListenerBuffer(h.root, signal)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := newEventListener(h.root, "listener-target", signal, queue)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	value, ok, err := queue.next(signal)
	if err != nil || !ok {
		t.Fatalf("queue ok=%v err=%v", ok, err)
	}
	_ = value
	listener.dispose()
	if _, err := s.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, ok, _ := queue.next(signal); ok {
		t.Fatal("the external buffer yielded after disposal and cancellation")
	}
	queue.close()
}

func TestEventItemHandlesRawAndNoncontiguousCreationItems(t *testing.T) {
	// listeners.host.spec.ts "handles raw events and rejects a noncontiguous
	// supplied creation prefix".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	event, err := s.Append("turn/start", map[string]any{"turn": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	events, next, err := eventItemEvents(eventItem{kind: eventItemEvent, session: s, event: event}, nil)
	if err != nil || len(events) != 1 || events[0].Seq != event.Seq || next == nil || *next != 1 {
		t.Fatalf("event item = %#v next=%v err=%v", events, next, err)
	}
	empty, next, err := eventItemEvents(eventItem{kind: eventItemCreated, session: s, end: 0}, nil)
	if err != nil || len(empty) != 0 || next != nil {
		t.Fatalf("empty creation = %#v next=%v err=%v", empty, next, err)
	}
	// A supplied cursor that does not match the next committed seq is refused.
	// (The spec also feeds a mocked one-event creation snapshot; a real Go log
	// cannot skip its own first seq, so the same guard is exercised through the
	// raw-event path.)
	skipping, next, err := eventItemEvents(eventItem{kind: eventItemEvent, session: s, event: event}, intPtr(-1))
	if err == nil {
		t.Fatalf("a noncontiguous supplied cursor was accepted: %#v next=%v", skipping, next)
	}
	remoteCode(t, err, "gateway/internal")
	all, next, err := eventItemEvents(eventItem{kind: eventItemCreated, session: s, end: 1}, nil)
	if err != nil || len(all) != 1 || next == nil || *next != 1 {
		t.Fatalf("creation item = %#v next=%v err=%v", all, next, err)
	}
}

func TestProjectionListenerEmitsChangesForTheSelectedSession(t *testing.T) {
	// listeners.host.spec.ts "emits one change per event only for the selected
	// Session".
	h := newTestHost(t, Options{})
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
		Wire:         &sp.Wire[*historyProbeState]{View: func(state *historyProbeState) any { return state.Value }},
		StateVersion: 1,
	}
	handle, err := sp.Register(h.root, definition)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Dispose()
	target := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	other := h.createSession(t, "other", &session.SessionHeaderMeta{Cwd: "/listeners"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := newProjectionListener(h.root, "listener-target", signal)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.dispose()
	if _, err := other.Append("probe/value", map[string]any{"value": "ignored"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Append("probe/value", map[string]any{"value": "renamed"}, nil); err != nil {
		t.Fatal(err)
	}
	value, ok, err := listener.buffer.next(signal)
	if err != nil || !ok {
		t.Fatalf("next ok=%v err=%v", ok, err)
	}
	frame, isFrame := value.(SessionProjectionChangeFrame)
	if !isFrame {
		t.Fatalf("frame = %#v", value)
	}
	if frame.Seq != 0 || len(frame.Changes) != 1 || frame.Changes[0].Key != historyProbeKey ||
		frame.Changes[0].Val != "renamed" {
		t.Fatalf("frame = %+v", frame)
	}
}

func TestProjectionListenerRequiresTheRegistry(t *testing.T) {
	// listeners.host.spec.ts "releases its buffer when projection subscription
	// fails" (the unavailable-registry half).
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := newProjectionListener(root, "listener-target", signal); err == nil {
		t.Fatal("a projection listener was built without the registry")
	}
}

func TestAssistantStreamListenerCutsBaselineCoveredArrivals(t *testing.T) {
	// listeners.host.spec.ts "cuts baseline-covered arrivals and clears
	// reconnect state on Agent disposal".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	live := &stateStubAgent{id: "listener-target", session: s, status: agent.StatusIdle, inbox: &queueInbox{}}
	streams, err := newSessionAssistantStreamsListener(h.root)
	if err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue, err := newListenerBuffer(h.root, signal)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := streams.bind(h.root, "listener-target", signal, queue)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func() SessionAssistantStreamBaseline {
		streams.mu.Lock()
		defer streams.mu.Unlock()
		if stream := streams.streams["listener-target"]; stream != nil {
			return stream.snapshot()
		}
		return SessionAssistantStreamBaseline{}
	}
	emit := func(frame agent.AssistantStreamFrame) {
		h.root.Emit(agent.EventAssistantStream, agent.AssistantStreamPayload{Agent: live, Frame: frame})
	}
	if baseline, ordinal := listener.snapshotState(snapshot); baseline.Revision != 0 || ordinal != 0 {
		t.Fatalf("empty baseline = %+v ordinal %d", baseline, ordinal)
	}
	emit(agent.AssistantStreamFrame{Type: agent.FrameStart, AttemptID: "attempt", Revision: 1, Turn: 1, Step: 1})
	if baseline, ordinal := listener.snapshotState(snapshot); baseline.Revision != 1 || ordinal != 1 {
		t.Fatalf("baseline = %+v ordinal %d", baseline, ordinal)
	}
	listener.setOrdinalCut(1)
	endFrame := agent.AssistantStreamFrame{
		Type: agent.FrameEnd, AttemptID: "attempt", Revision: 2, Index: 0,
		Outcome: &agent.AssistantOutcome{Kind: "abandoned"},
	}
	emit(endFrame)
	value, ok, err := queue.next(signal)
	if err != nil || !ok {
		t.Fatalf("next ok=%v err=%v", ok, err)
	}
	wire, isWire := value.(SessionAssistantStreamFrameWire)
	if !isWire || wire.Frame.Type != agent.FrameEnd || wire.Frame.Revision != 2 {
		t.Fatalf("wire = %#v", value)
	}
	h.root.Emit(agent.EventDisposed, agent.DisposedPayload{Agent: live})
	if baseline, ordinal := listener.snapshotState(snapshot); baseline.Revision != 0 || ordinal != 2 {
		t.Fatalf("disposed baseline = %+v ordinal %d", baseline, ordinal)
	}
	cancel()
	if _, ok, _ := queue.next(signal); ok {
		t.Fatal("the queue yielded after cancellation")
	}
	listener.dispose()
}

func TestAssistantStreamListenerRecordsTheDurableCursor(t *testing.T) {
	// listeners.host.spec.ts "records the durable cursor for an attempt started
	// after a committed event".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	live := &stateStubAgent{id: "listener-target", session: s, status: agent.StatusRunning, inbox: &queueInbox{}}
	streams, err := newSessionAssistantStreamsListener(h.root)
	if err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue, err := newListenerBuffer(h.root, signal)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := streams.bind(h.root, "listener-target", signal, queue)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.dispose()
	h.root.Emit(agent.EventAssistantStream, agent.AssistantStreamPayload{
		Agent: live, Frame: agent.AssistantStreamFrame{Type: agent.FrameStart, AttemptID: "attempt", Revision: 1, Turn: 1, Step: 1},
	})
	listener.setOrdinalCut(0)
	value, ok, err := queue.next(signal)
	if err != nil || !ok {
		t.Fatalf("next ok=%v err=%v", ok, err)
	}
	wire := value.(SessionAssistantStreamFrameWire)
	if wire.Frame.Type != agent.FrameStart || wire.Frame.StartedAfterSeq != 0 {
		t.Fatalf("start frame = %+v", wire.Frame)
	}
}

func TestAssistantStreamListenerDropsNotificationsAfterUnbinding(t *testing.T) {
	// listeners.host.spec.ts "leaves queue ownership intact and drops
	// notifications after unbinding".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "listener-target", &session.SessionHeaderMeta{Cwd: "/listeners"})
	live := &stateStubAgent{id: "listener-target", session: s, status: agent.StatusRunning, inbox: &queueInbox{}}
	streams, err := newSessionAssistantStreamsListener(h.root)
	if err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue, err := newListenerBuffer(h.root, signal)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := streams.bind(h.root, "listener-target", signal, queue)
	if err != nil {
		t.Fatal(err)
	}
	h.root.Emit(agent.EventAssistantStream, agent.AssistantStreamPayload{
		Agent: live, Frame: agent.AssistantStreamFrame{Type: agent.FrameStart, AttemptID: "attempt", Revision: 1, Turn: 1, Step: 1},
	})
	listener.dispose()
	// A notification after unbinding must not reach the queue; the only
	// possible remaining value is the pre-disposal frame.
	h.root.Emit(agent.EventAssistantStream, agent.AssistantStreamPayload{
		Agent: live, Frame: agent.AssistantStreamFrame{Type: agent.FrameStart, AttemptID: "attempt", Revision: 2, Turn: 1, Step: 1},
	})
	cancel()
	for {
		value, ok, err := queue.next(signal)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return
		}
		if wire, isWire := value.(SessionAssistantStreamFrameWire); isWire && wire.Frame.Revision == 2 {
			t.Fatal("a notification after unbinding reached the queue")
		}
	}
}
