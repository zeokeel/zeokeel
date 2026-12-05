// Port of DSH packages/api/session-controller/src/assistant-stream.ts and
// src/history/assistant-stream.ts.
//
// Process-local assistant presentation state retained for reconnecting Web
// followers: one accumulator per live Session, the reconnect baseline it
// materializes, and the per-connection subscription that forwards live frames.

package sessioncontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SessionAssistantStreamAttempt is one active assistant attempt in a
// reconnect opening snapshot.
type SessionAssistantStreamAttempt struct {
	// AttemptID is the attempt identity.
	AttemptID llm.LlmAttemptID `json:"attemptId"`
	// StartedAfterSeq is the last durable Session seq observed when the
	// attempt started.
	StartedAfterSeq int `json:"startedAfterSeq"`
	// Turn is the turn number.
	Turn int `json:"turn"`
	// Step is the step number.
	Step int `json:"step"`
	// NextIndex is the dense position expected for the next live chunk frame.
	NextIndex int `json:"nextIndex"`
	// Stream is the compact detached stream accumulated at this revision.
	Stream []llm.AssistantStreamRecord `json:"stream"`
}

// SessionAssistantStreamBaseline is the complete process-local assistant state
// at one follow opening.
type SessionAssistantStreamBaseline struct {
	// Revision is the accepted frame revision.
	Revision int `json:"revision"`
	// ActiveAttempt is the attempt still streaming, when one is open.
	ActiveAttempt *SessionAssistantStreamAttempt `json:"activeAttempt,omitempty"`
}

// SessionAssistantStreamFrame is one browser wire form of a process-local
// assistant frame.
type SessionAssistantStreamFrame struct {
	// Type is start, chunk or end.
	Type string
	// AttemptID is the attempt identity.
	AttemptID llm.LlmAttemptID
	// Revision is the accepted frame revision.
	Revision int
	// StartedAfterSeq is the durable cut observed when a `start` arrived.
	StartedAfterSeq int
	// Turn and Step locate a `start`.
	Turn int
	Step int
	// Index is the dense chunk position (`chunk`, `end`).
	Index int
	// Time is the chunk arrival time (`chunk`).
	Time int64
	// Chunk is the streamed chunk (`chunk`).
	Chunk *llm.StreamChunk
	// Outcome is the terminal outcome (`end`).
	Outcome *agent.AssistantOutcome
}

// MarshalJSON writes the frame in DSH's per-type member order.
func (f SessionAssistantStreamFrame) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("type", f.Type)
	w.field("attemptId", string(f.AttemptID))
	w.field("revision", f.Revision)
	switch f.Type {
	case agent.FrameStart:
		w.field("startedAfterSeq", f.StartedAfterSeq)
		w.field("turn", f.Turn)
		w.field("step", f.Step)
	case agent.FrameChunk:
		w.field("index", f.Index)
		w.field("time", f.Time)
		if f.Chunk != nil {
			w.raw("chunk", mustMarshalJSON(f.Chunk))
		} else {
			w.raw("chunk", json.RawMessage("null"))
		}
	case agent.FrameEnd:
		w.field("index", f.Index)
		if f.Outcome != nil {
			w.raw("outcome", mustMarshalJSON(f.Outcome))
		}
	}
	return w.bytes()
}

// mutableAttempt is one attempt being accumulated.
type mutableAttempt struct {
	attemptID       llm.LlmAttemptID
	startedAfterSeq int
	turn            int
	step            int
	stream          *llm.AssistantStreamAccumulator
	nextIndex       int
}

// SessionAssistantStreamAccumulator folds dense Agent frames and materializes
// one shared immutable reconnect baseline per accepted revision.
type SessionAssistantStreamAccumulator struct {
	mu            sync.Mutex
	activeAttempt *mutableAttempt
	revision      int
	snapshotValue SessionAssistantStreamBaseline
	dirty         bool
}

// newSessionAssistantStreamAccumulator builds an empty accumulator.
func newSessionAssistantStreamAccumulator() *SessionAssistantStreamAccumulator {
	return &SessionAssistantStreamAccumulator{}
}

// accept folds one trusted frame from the current attached Agent lifecycle.
func (a *SessionAssistantStreamAccumulator) accept(frame agent.AssistantStreamFrame, durableCursor int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if frame.Type == agent.FrameStart && frame.Revision == 1 && a.revision != 0 {
		a.activeAttempt = nil
		a.revision = 0
	}
	if frame.Revision != a.revision+1 {
		a.activeAttempt = nil
		a.revision = frame.Revision
		a.dirty = true
		return
	}
	a.revision = frame.Revision
	switch frame.Type {
	case agent.FrameStart:
		a.activeAttempt = &mutableAttempt{
			attemptID:       frame.AttemptID,
			startedAfterSeq: durableCursor,
			turn:            frame.Turn,
			step:            frame.Step,
			stream:          &llm.AssistantStreamAccumulator{},
			nextIndex:       0,
		}
	case agent.FrameChunk:
		attempt := a.activeAttempt
		if attempt == nil || attempt.attemptID != frame.AttemptID || frame.Index != attempt.nextIndex {
			a.activeAttempt = nil
			break
		}
		if frame.Chunk != nil {
			_, _ = attempt.stream.Push(llm.TimedStreamChunk{Time: frame.Time, Chunk: *frame.Chunk})
		}
		attempt.nextIndex++
	case agent.FrameEnd:
		a.activeAttempt = nil
	}
	a.dirty = true
}

// snapshot reads the cached reconnect baseline, materializing it after a state
// change.
func (a *SessionAssistantStreamAccumulator) snapshot() SessionAssistantStreamBaseline {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.dirty {
		return a.snapshotValue
	}
	baseline := SessionAssistantStreamBaseline{Revision: a.revision}
	if attempt := a.activeAttempt; attempt != nil {
		baseline.ActiveAttempt = &SessionAssistantStreamAttempt{
			AttemptID:       attempt.attemptID,
			StartedAfterSeq: attempt.startedAfterSeq,
			Turn:            attempt.turn,
			Step:            attempt.step,
			NextIndex:       attempt.nextIndex,
			Stream:          attempt.stream.Snapshot(),
		}
	}
	a.snapshotValue = baseline
	a.dirty = false
	return baseline
}

// SessionAssistantStreamsListener keeps one accumulator per live Session,
// shared by every subscription bound to it.
type SessionAssistantStreamsListener struct {
	mu      sync.Mutex
	streams map[session.SessionID]*SessionAssistantStreamAccumulator
}

// newSessionAssistantStreamsListener subscribes to the assistant-stream feed.
func newSessionAssistantStreamsListener(ctx cordis.Context) (*SessionAssistantStreamsListener, error) {
	l := &SessionAssistantStreamsListener{streams: map[session.SessionID]*SessionAssistantStreamAccumulator{}}
	if _, err := globalOn(ctx, agent.EventAssistantStream, func(args []cordis.Value) {
		if len(args) < 1 {
			return
		}
		payload, ok := args[0].(agent.AssistantStreamPayload)
		if !ok {
			return
		}
		id := payload.Agent.Session().ID()
		l.mu.Lock()
		stream := l.streams[id]
		if stream == nil {
			stream = newSessionAssistantStreamAccumulator()
			l.streams[id] = stream
		}
		l.mu.Unlock()
		seq := payload.Agent.Session().Seq()
		cursor := -1
		if seq != 0 {
			cursor = int(seq) - 1
		}
		stream.accept(payload.Frame, cursor)
	}); err != nil {
		return nil, err
	}
	if _, err := globalOn(ctx, agent.EventDisposed, func(args []cordis.Value) {
		if len(args) < 1 {
			return
		}
		payload, ok := args[0].(agent.DisposedPayload)
		if !ok {
			return
		}
		l.mu.Lock()
		delete(l.streams, payload.Agent.Session().ID())
		l.mu.Unlock()
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("session-controller.assistant-streams", func() cordis.Effect {
		return cordis.Effect{func() {
			l.mu.Lock()
			l.streams = map[session.SessionID]*SessionAssistantStreamAccumulator{}
			l.mu.Unlock()
		}}
	}); err != nil {
		return nil, err
	}
	return l, nil
}

// bind binds one connection to a Session assistant stream.
func (l *SessionAssistantStreamsListener) bind(
	ctx cordis.Context,
	sessionID session.SessionID,
	signal context.Context,
	queue *listenerBuffer,
) (*AssistantStreamListener, error) {
	return newAssistantStreamListener(ctx, sessionID, signal, func() SessionAssistantStreamBaseline {
		l.mu.Lock()
		stream := l.streams[sessionID]
		l.mu.Unlock()
		if stream == nil {
			return SessionAssistantStreamBaseline{}
		}
		return stream.snapshot()
	}, queue)
}

// AssistantStreamListener writes assistant notifications into the connection's
// shared queue.
type AssistantStreamListener struct {
	mu       sync.Mutex
	disposes []func()
	ordinal  int
	cut      int
	queue    *listenerBuffer
}

// newAssistantStreamListener registers the forwarding listener.
func newAssistantStreamListener(
	ctx cordis.Context,
	sessionID session.SessionID,
	signal context.Context,
	snapshot func() SessionAssistantStreamBaseline,
	queue *listenerBuffer,
) (*AssistantStreamListener, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	l := &AssistantStreamListener{queue: queue}
	dispose, err := globalOn(ctx, agent.EventAssistantStream, func(args []cordis.Value) {
		if len(args) < 1 {
			return
		}
		payload, ok := args[0].(agent.AssistantStreamPayload)
		if !ok || payload.Agent.Session().ID() != sessionID {
			return
		}
		frame := payload.Frame
		queue.capture(func() error {
			l.mu.Lock()
			l.ordinal++
			ordinal := l.ordinal
			l.mu.Unlock()
			if ordinal <= l.cut {
				return nil
			}
			wire := SessionAssistantStreamFrame{
				Type: frame.Type, AttemptID: frame.AttemptID, Revision: frame.Revision,
				Turn: frame.Turn, Step: frame.Step, Index: frame.Index, Time: frame.Time,
				Chunk: frame.Chunk, Outcome: frame.Outcome,
			}
			if frame.Type == agent.FrameStart {
				seq := payload.Agent.Session().Seq()
				if seq == 0 {
					wire.StartedAfterSeq = -1
				} else {
					wire.StartedAfterSeq = int(seq) - 1
				}
			}
			queue.append(SessionAssistantStreamFrameWire{Frame: wire, ordinal: ordinal})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	l.disposes = append(l.disposes, dispose)
	return l, nil
}

// SessionAssistantStreamFrameWire is the follow frame carrying one assistant
// frame.
type SessionAssistantStreamFrameWire struct {
	Frame SessionAssistantStreamFrame
	// ordinal is the listener-local arrival ordinal (not on the wire); the
	// opening snapshot cut uses it to drop already-covered arrivals.
	ordinal int
}

// MarshalJSON writes `{type:"assistant-stream",frame}`.
func (w SessionAssistantStreamFrameWire) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteString(`{"type":"assistant-stream","frame":`)
	encoded, err := json.Marshal(w.Frame)
	if err != nil {
		return nil, err
	}
	out.Write(encoded)
	out.WriteByte('}')
	return out.Bytes(), nil
}

// snapshot returns the baseline at the listener's arrival cut.
func (l *AssistantStreamListener) snapshotState(snapshot func() SessionAssistantStreamBaseline) (SessionAssistantStreamBaseline, int) {
	l.mu.Lock()
	ordinal := l.ordinal
	l.mu.Unlock()
	return snapshot(), ordinal
}

// setOrdinalCut sets the local snapshot cut before queue consumption and drops
// frames the opening snapshot already covers.
func (l *AssistantStreamListener) setOrdinalCut(ordinal int) {
	l.mu.Lock()
	l.cut = ordinal
	l.mu.Unlock()
	if l.queue != nil {
		l.queue.dropAssistantThrough(ordinal)
	}
}

func (l *AssistantStreamListener) dispose() {
	l.mu.Lock()
	disposes := l.disposes
	l.disposes = nil
	l.mu.Unlock()
	for i := len(disposes) - 1; i >= 0; i-- {
		disposes[i]()
	}
}

// mustMarshalJSON encodes a value the caller guarantees is JSON-encodable.
func mustMarshalJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return encoded
}
