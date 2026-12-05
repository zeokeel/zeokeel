// Tests for SessionControlController, ported from
// packages/api/session-controller/tests/control-queue.host.spec.ts and the
// control cases of tests/controller.host.spec.ts. The DSH fixture drives a
// real Agent loop; here one local projection unit stands in for the durable
// units the control stream projects, which is the only thing the controller
// itself reads.

package sessioncontroller

import (
	"context"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// probeState is one test projection's state.
type probeState struct {
	Count int `json:"count"`
}

// registerProbe registers a wire unit that advances on `probe/value`.
func (h *testHost) registerProbe(t *testing.T) {
	t.Helper()
	if _, err := sp.Register(h.root, sp.ProjectionDefinition[*probeState]{
		Key: "probe",
		Init: func(session.SessionHeader, session.SessionLogOffset) *probeState {
			return &probeState{}
		},
		Apply: func(state *probeState, event session.SessionEvent) *probeState {
			if event.Type != "probe/value" {
				return state
			}
			return &probeState{Count: state.Count + 1}
		},
		Wire: &sp.Wire[*probeState]{
			View: func(state *probeState) any { return state },
		},
		StateVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
}

// controlReader is one open control generation read from a goroutine.
type controlReader struct {
	frames chan SessionControlFrame
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// openControl starts one control generation.
func openControl(t *testing.T, controller *SessionControlController) *controlReader {
	t.Helper()
	signal, cancel := context.WithCancel(context.Background())
	reader := &controlReader{frames: make(chan SessionControlFrame, 16), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(reader.done)
		defer close(reader.frames)
		reader.err = controller.Control(signal, func(frame SessionControlFrame) error {
			reader.frames <- frame
			return nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-reader.done
	})
	return reader
}

// next reads one frame or fails.
func (r *controlReader) next(t *testing.T) SessionControlFrame {
	t.Helper()
	select {
	case frame, ok := <-r.frames:
		if !ok {
			t.Fatal("the control stream ended early")
		}
		return frame
	case <-time.After(5 * time.Second):
		t.Fatal("no frame arrived")
		return nil
	}
}

// expectEnd asserts the stream closed without another frame.
func (r *controlReader) expectEnd(t *testing.T) {
	t.Helper()
	select {
	case frame, ok := <-r.frames:
		if ok {
			t.Fatalf("expected the stream to end, got %#v", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the control stream did not end")
	}
}

// TestControlBaselineThenProjectionFrames ports control-queue.host.spec.ts
// "projects both pending lists in baselines and live replacement frames": one
// complete baseline followed by one replacement per changed key.
func TestControlBaselineThenProjectionFrames(t *testing.T) {
	h := newTestHost(t, Options{})
	h.registerProbe(t)
	s := h.createSession(t, "control-session", &session.SessionHeaderMeta{Cwd: "/workspace"})

	reader := openControl(t, h.controller.control)
	opened, ok := reader.next(t).(SessionControlBaselineFrame)
	if !ok {
		t.Fatal("the generation did not open with a baseline")
	}
	block, found := opened.Value.Projections.Get("control-session")
	if !found {
		t.Fatal("the baseline carries no block for the live Session")
	}
	keys := block.Values.Keys()
	// The continuation projection registers with the command surface, before
	// the list owner's imageLimits, so a baseline carries it in slot 2.
	want := []sp.ProjectionKey{ProjectionKeySessionListMetadata, ProjectionKeyConversationContinuation, ProjectionKeyImageLimits, "probe"}
	if len(keys) != len(want) {
		t.Fatalf("baseline keys = %v, want %v in registration order", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("baseline keys = %v, want %v in registration order", keys, want)
		}
	}
	if block.AsOfSeq != -1 {
		t.Fatalf("asOfSeq = %d, want -1 for an empty log", block.AsOfSeq)
	}

	if _, err := s.Append("probe/value", map[string]any{"value": 1}, nil); err != nil {
		t.Fatal(err)
	}
	frame, ok := reader.next(t).(SessionControlProjectionFrame)
	if !ok {
		t.Fatal("the change was not a projection frame")
	}
	if frame.SessionID != "control-session" {
		t.Fatalf("sessionId = %q", frame.SessionID)
	}
	if frame.Seq != 0 {
		t.Fatalf("seq = %d, want 0", frame.Seq)
	}
	if len(frame.Changes) != 1 || frame.Changes[0].Key != "probe" {
		t.Fatalf("changes = %+v, want only the probe key", frame.Changes)
	}
	probe, ok := frame.Changes[0].Val.(*probeState)
	if !ok || probe.Count != 1 {
		t.Fatalf("probe value = %#v, want count 1", frame.Changes[0].Val)
	}
}

// TestControlBaselineCoversEveryLiveSession ports control-queue.host.spec.ts
// "projects inbox state for live and cold sessions": every live Session
// carries a block, even one nothing has observed yet.
func TestControlBaselineCoversEveryLiveSession(t *testing.T) {
	h := newTestHost(t, Options{})
	first := h.createSession(t, "first", &session.SessionHeaderMeta{Cwd: "/workspace"})
	h.createSession(t, "cold", &session.SessionHeaderMeta{Cwd: "/workspace"})

	reader := openControl(t, h.controller.control)
	opened := reader.next(t).(SessionControlBaselineFrame)
	if opened.Value.Projections.Len() != 2 {
		t.Fatalf("baseline blocks = %d, want 2", opened.Value.Projections.Len())
	}
	block, _ := opened.Value.Projections.Get("cold")
	// A baseline carries every registered client-visible key, including the
	// summary-excluded imageLimits (DSH `projectionBaseline`).
	if values := block.Values.Keys(); len(values) != 3 || values[0] != ProjectionKeySessionListMetadata ||
		values[1] != ProjectionKeyConversationContinuation || values[2] != ProjectionKeyImageLimits {
		t.Fatalf("cold block keys = %v", values)
	}
	if _, err := first.Append("probe/value", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
}

// TestControlCancellationEndsTheGeneration ports control-queue.host.spec.ts
// "drops broadcasts after cancellation has ended its queue".
func TestControlCancellationEndsTheGeneration(t *testing.T) {
	h := newTestHost(t, Options{})
	h.registerProbe(t)
	s := h.createSession(t, "cancel", &session.SessionHeaderMeta{Cwd: "/workspace"})
	reader := openControl(t, h.controller.control)
	reader.next(t)
	reader.cancel()
	// A change committed after cancellation never reaches the generation.
	if _, err := s.Append("probe/value", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	reader.expectEnd(t)
}

// TestControlDisposalDrainsBufferedFrames ports control-queue.host.spec.ts
// "ends active streams on context disposal after flushing buffered frames".
func TestControlDisposalDrainsBufferedFrames(t *testing.T) {
	h := newTestHost(t, Options{})
	h.registerProbe(t)
	s := h.createSession(t, "drain", &session.SessionHeaderMeta{Cwd: "/workspace"})
	streams := h.controller.control
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan SessionControlFrame, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(frames)
		_ = streams.Control(signal, func(frame SessionControlFrame) error {
			frames <- frame
			return nil
		})
	}()
	<-frames // baseline
	if _, err := s.Append("probe/value", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("probe/value", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	// Dispose the owner: the generation ends after its buffered frames.
	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the control stream did not end on disposal")
	}
	counts := 0
	for frame := range frames {
		if projection, ok := frame.(SessionControlProjectionFrame); ok && len(projection.Changes) == 1 && projection.Changes[0].Key == "probe" {
			counts++
			state, _ := projection.Changes[0].Val.(*probeState)
			if state == nil || state.Count != counts {
				t.Fatalf("buffered change %d = %#v", counts, projection.Changes[0].Val)
			}
		}
	}
	if counts != 2 {
		t.Fatalf("flushed %d buffered probe frames, want 2", counts)
	}
}
