// Port of DSH packages/api/session-controller/src/history/listener.ts.
//
// Passive per-Session streams: one buffered listener per connection that
// never acquires a Session observation, the event listener that turns
// `session/*` notifications into gap-free journal entries, and the projection
// listener that turns committed events into change frames.

package sessioncontroller

import (
	"context"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// listenerBuffer owns buffering, callback failure and registration cleanup for
// one consumer (DSH `ListenerBuffer`).
type listenerBuffer struct {
	ctx cordis.Context

	mu       sync.Mutex
	items    []any
	wake     chan struct{}
	closed   bool
	failure  error
	consumed bool
	cleanups []func()
	stop     func() bool
}

// newListenerBuffer builds one buffer that closes with signal and with ctx.
func newListenerBuffer(ctx cordis.Context, signal context.Context) (*listenerBuffer, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	b := &listenerBuffer{ctx: ctx}
	b.stop = context.AfterFunc(signal, func() { b.close() })
	disposer, err := ctx.EffectLabeled("session-controller.listener-buffer", func() cordis.Effect {
		return cordis.Effect{func() { b.close() }}
	})
	if err != nil {
		b.close()
		return nil, err
	}
	b.own(func() { disposer.Dispose() })
	return b, nil
}

// own registers cleanup, or runs it immediately when already closed.
func (b *listenerBuffer) own(dispose func()) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		dispose()
		return
	}
	b.cleanups = append(b.cleanups, dispose)
	b.mu.Unlock()
}

// capture contains one producer operation: a failure closes the buffer and
// wakes the consumer with that failure.
func (b *listenerBuffer) capture(action func() error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	if err := action(); err != nil {
		b.mu.Lock()
		b.failure = err
		b.mu.Unlock()
		b.close()
	}
}

// append adds one already-transformed output value.
func (b *listenerBuffer) append(value any) { b.push(value, false) }

// prepend adds one already-transformed output value ahead of the queue.
func (b *listenerBuffer) prepend(value any) { b.push(value, true) }

func (b *listenerBuffer) push(value any, front bool) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if front {
		b.items = append([]any{value}, b.items...)
	} else {
		b.items = append(b.items, value)
	}
	wake := b.wake
	b.wake = nil
	b.mu.Unlock()
	if wake != nil {
		close(wake)
	}
}

// next dequeues one value, blocking until one arrives, the buffer closes, or
// signal cancels. ok is false once the buffer is closed.
func (b *listenerBuffer) next(signal context.Context) (any, bool, error) {
	// DSH's `items()` generator refuses a second consumer. Here one loop owns
	// the buffer by construction, so `next` may be called repeatedly; the
	// single-consumer guarantee is structural. See PARITY.md.
	b.mu.Lock()
	b.consumed = true
	b.mu.Unlock()
	for {
		b.mu.Lock()
		if b.failure != nil {
			err := b.failure
			b.mu.Unlock()
			return nil, false, err
		}
		if b.closed {
			b.mu.Unlock()
			return nil, false, nil
		}
		if len(b.items) > 0 {
			value := b.items[0]
			b.items = b.items[1:]
			b.mu.Unlock()
			return value, true, nil
		}
		if b.wake == nil {
			b.wake = make(chan struct{})
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-wake:
		case <-signal.Done():
			return nil, false, nil
		}
	}
}

// dropThrough removes buffered event entries at or below an inclusive cut.
func (b *listenerBuffer) dropThrough(cursor int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.items[:0]
	for _, item := range b.items {
		if entry, ok := item.(SessionEventEntry); ok && int(entry.Event.Seq) <= cursor {
			continue
		}
		kept = append(kept, item)
	}
	b.items = kept
}

// dropAssistantThrough removes buffered assistant frames at or below an
// ordinal cut.
func (b *listenerBuffer) dropAssistantThrough(cut int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.items[:0]
	for _, item := range b.items {
		if frame, ok := item.(SessionAssistantStreamFrameWire); ok && frame.ordinal <= cut {
			continue
		}
		kept = append(kept, item)
	}
	b.items = kept
}

// close ends the buffer once.
func (b *listenerBuffer) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.items = nil
	wake := b.wake
	b.wake = nil
	cleanups := b.cleanups
	b.cleanups = nil
	b.mu.Unlock()
	if wake != nil {
		close(wake)
	}
	for i := len(cleanups) - 1; i >= 0; i-- {
		cleanups[i]()
	}
	if b.stop != nil {
		b.stop()
	}
}

// eventItem is one buffered notification before an opening cut is known.
type eventItemKind string

const (
	eventItemEvent   eventItemKind = "event"
	eventItemCreated eventItemKind = "created"
)

type eventItem struct {
	kind    eventItemKind
	session *session.Session
	event   session.SessionEvent
	end     session.SessionLogOffset
}

// EventListener buffers one Session's notifications for a consumer that either
// reads no history or sets an opening cut first (DSH `EventListener`).
type EventListener struct {
	target session.SessionID
	buffer *listenerBuffer

	mu               sync.Mutex
	disposes         []func()
	firstReceivedSeq *int
	nextExpectedSeq  *int
}

// newEventListener registers the listener on ctx.
func newEventListener(ctx cordis.Context, sessionID session.SessionID, signal context.Context, queue *listenerBuffer) (*EventListener, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	l := &EventListener{target: sessionID}
	if queue == nil {
		buffer, err := newListenerBuffer(ctx, signal)
		if err != nil {
			return nil, err
		}
		l.buffer = buffer
	} else {
		l.buffer = queue
	}
	buffer := l.buffer
	disposeEvent, err := globalOn(ctx, session.EventSessionEvent, func(args []cordis.Value) {
		if len(args) < 2 {
			return
		}
		target, ok := args[0].(*session.Session)
		event, ok2 := args[1].(session.SessionEvent)
		if !ok || !ok2 || target == nil || target.ID() != sessionID {
			return
		}
		buffer.capture(func() error {
			l.recordFirst(int(event.Seq))
			entries, err := l.transform(eventItem{kind: eventItemEvent, session: target, event: event})
			if err != nil {
				return err
			}
			for _, entry := range entries {
				buffer.append(entry)
			}
			return nil
		})
	})
	if err != nil {
		l.dispose()
		return nil, err
	}
	l.disposes = append(l.disposes, disposeEvent)
	disposeCreated, err := globalOn(ctx, session.EventSessionCreated, func(args []cordis.Value) {
		if len(args) < 1 {
			return
		}
		target, ok := args[0].(*session.Session)
		if !ok || target == nil || target.ID() != sessionID {
			return
		}
		buffer.capture(func() error {
			if int(target.FirstLiveSeq()) < int(target.Seq()) {
				l.recordFirst(int(target.FirstLiveSeq()))
			}
			entries, err := l.transform(eventItem{kind: eventItemCreated, session: target, end: target.Seq()})
			if err != nil {
				return err
			}
			for _, entry := range entries {
				buffer.prepend(entry)
			}
			return nil
		})
	})
	if err != nil {
		l.dispose()
		return nil, err
	}
	l.disposes = append(l.disposes, disposeCreated)
	if queue == nil {
		buffer.own(l.dispose)
	}
	return l, nil
}

// transform selects the uncovered events one notification represents.
func (l *EventListener) transform(item eventItem) ([]SessionEventEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.nextExpectedSeq == nil {
		l.nextExpectedSeq = l.firstReceivedSeq
	}
	events, next, err := eventItemEvents(item, l.nextExpectedSeq)
	if err != nil {
		l.nextExpectedSeq = next
		return nil, err
	}
	l.nextExpectedSeq = next
	out := make([]SessionEventEntry, len(events))
	for i, event := range events {
		out[i] = entryFor(event)
	}
	return out, nil
}

// eventItemEvents converts one buffered notification to its uncovered events
// and next required seq (DSH `eventItem`).
func eventItemEvents(item eventItem, next *int) ([]session.SessionEvent, *int, error) {
	if item.kind == eventItemEvent {
		if next != nil && int(item.event.Seq) < *next {
			return nil, next, nil
		}
		if next != nil && int(item.event.Seq) != *next {
			return nil, next, gateway.NewRemoteError("gateway/internal",
				fmt.Sprintf("session event stream skipped seq %d", *next), map[string]any{})
		}
		value := int(item.event.Seq) + 1
		return []session.SessionEvent{item.event}, &value, nil
	}
	start := int(item.session.FirstLiveSeq())
	if next != nil {
		start = *next
	}
	if start >= int(item.end) {
		return nil, next, nil
	}
	events := item.session.SnapshotEvents(session.SessionLogOffset(start), item.end)
	cursor := next
	for _, event := range events {
		if cursor != nil && int(event.Seq) != *cursor {
			return nil, cursor, gateway.NewRemoteError("gateway/internal",
				fmt.Sprintf("session event stream skipped seq %d", *cursor), map[string]any{})
		}
		value := int(event.Seq) + 1
		cursor = &value
	}
	return events, cursor, nil
}

// setCursor sets the inclusive opening cut for buffered notifications and
// drops entries the opening page already covers, so an event that raced the
// page read is not delivered twice.
func (l *EventListener) setCursor(cursor int) {
	l.mu.Lock()
	next := cursor + 1
	l.nextExpectedSeq = &next
	l.mu.Unlock()
	l.buffer.dropThrough(cursor)
}

func (l *EventListener) recordFirst(seq int) {
	l.mu.Lock()
	if l.firstReceivedSeq == nil || seq < *l.firstReceivedSeq {
		value := seq
		l.firstReceivedSeq = &value
	}
	l.mu.Unlock()
}

func (l *EventListener) dispose() {
	l.mu.Lock()
	disposes := l.disposes
	l.disposes = nil
	l.mu.Unlock()
	for i := len(disposes) - 1; i >= 0; i-- {
		disposes[i]()
	}
	if l.buffer != nil {
		l.buffer.close()
	}
}

// ProjectionListener emits one change frame per committed event that changed a
// projection of the observed Session (DSH `ProjectionListener`).
type ProjectionListener struct {
	buffer *listenerBuffer
}

// newProjectionListener registers the listener on ctx.
func newProjectionListener(ctx cordis.Context, sessionID session.SessionID, signal context.Context) (*ProjectionListener, error) {
	buffer, err := newListenerBuffer(ctx, signal)
	if err != nil {
		return nil, err
	}
	projections, ok := cordis.Get(ctx, sp.Key)
	if !ok || projections == nil {
		buffer.close()
		return nil, fmt.Errorf("session-controller: sessionProjections service is unavailable")
	}
	dispose, err := projections.OnEventChanged(ctx, func(target *session.Session, changes []sp.ProjectionChange, seq session.SessionSeq) {
		if target.ID() != sessionID {
			return
		}
		buffer.capture(func() error {
			updates := make([]SessionProjectionUpdateChange, len(changes))
			for i, change := range changes {
				updates[i] = SessionProjectionUpdateChange{Key: change.Key, Val: change.Val}
			}
			buffer.append(SessionProjectionChangeFrame{Type: "projection", Seq: int(seq), Changes: updates})
			return nil
		})
	})
	if err != nil {
		buffer.close()
		return nil, err
	}
	buffer.own(dispose)
	return &ProjectionListener{buffer: buffer}, nil
}

func (l *ProjectionListener) dispose() { l.buffer.close() }

// globalOn registers one unscope-filtered listener for an event carrying the
// scope carrier (DSH `ctx.on(name, listener, { global: true })`).
func globalOn(ctx cordis.Context, name string, listener func(args []cordis.Value)) (func(), error) {
	disposer, err := scope.OnWithOptions(ctx, name, cordis.EventOptions{Global: true}, func(args []cordis.Value) cordis.EventResult {
		listener(args)
		return cordis.Continue()
	})
	if err != nil {
		return nil, err
	}
	return disposer.Dispose, nil
}
