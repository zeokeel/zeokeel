// Port of DSH packages/api/session-controller/src/control.ts.
//
// Live Session projection state with reconnect baselines: one Host-wide
// stream that opens with a complete baseline and then broadcasts one
// replacement frame per committed event that changed a client-visible
// projection.

package sessioncontroller

import (
	"context"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// SessionControlController owns the Host-wide Session control stream.
type SessionControlController struct {
	ctx cordis.Context

	mu      sync.Mutex
	streams map[*controlQueue]struct{}
	closed  bool
}

// NewSessionControlController builds the control owner and subscribes it to
// projection changes for its lifetime (DSH constructor + `ctx.effect`).
func NewSessionControlController(ctx cordis.Context) (*SessionControlController, error) {
	c := &SessionControlController{ctx: ctx, streams: map[*controlQueue]struct{}{}}
	projections, ok := cordis.Get(ctx, sp.Key)
	if !ok || projections == nil {
		return nil, fmt.Errorf("session-controller: sessionProjections service is unavailable")
	}
	if _, err := projections.OnEventChanged(ctx, func(s *session.Session, changes []sp.ProjectionChange, seq session.SessionSeq) {
		updates := make([]SessionProjectionUpdateChange, len(changes))
		for i, change := range changes {
			updates[i] = SessionProjectionUpdateChange{Key: change.Key, Val: change.Val}
		}
		c.broadcast(NewControlProjectionFrame(s.ID(), int(seq), updates))
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("session-controller.control", func() cordis.Effect {
		return cordis.Effect{func() {
			c.mu.Lock()
			c.closed = true
			streams := c.streams
			c.streams = map[*controlQueue]struct{}{}
			c.mu.Unlock()
			for stream := range streams {
				stream.end()
			}
		}}
	}); err != nil {
		return nil, err
	}
	return c, nil
}

// Control opens one generation of Host-wide live control state: exactly one
// complete baseline followed by live replacement frames.
func (c *SessionControlController) Control(signal context.Context, yield func(SessionControlFrame) error) error {
	if err := aborted(signal); err != nil {
		return err
	}
	queue := newControlQueue()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.streams[queue] = struct{}{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.streams, queue)
		c.mu.Unlock()
		queue.end()
	}()
	if err := yield(NewControlBaselineFrame(c.baseline())); err != nil {
		return err
	}
	return queue.iterate(signal, yield)
}

// baseline reads the complete current state of every live Session.
func (c *SessionControlController) baseline() SessionControlBaseline {
	sessions, ok := cordis.Get(c.ctx, session.Key)
	blocks := SessionProjectionBlocks{}
	if !ok || sessions == nil {
		return SessionControlBaseline{Projections: blocks}
	}
	projections, ok := cordis.Get(c.ctx, sp.Key)
	if !ok || projections == nil {
		return SessionControlBaseline{Projections: blocks}
	}
	order := projections.Keys()
	for _, live := range sessions.List() {
		snapshot, err := projections.Snapshot(live, nil)
		if err != nil {
			// DSH lets the throw escape: a snapshot that fails is a Host fault.
			continue
		}
		blocks.Set(live.ID(), SessionProjectionBaseline{
			AsOfSeq: snapshot.AsOfSeq,
			Values:  mapSessionProjectionValues(snapshot.Values, order),
		})
	}
	return SessionControlBaseline{Projections: blocks}
}

// broadcast pushes one frame to every open generation.
func (c *SessionControlController) broadcast(frame SessionControlFrame) {
	c.mu.Lock()
	streams := make([]*controlQueue, 0, len(c.streams))
	for stream := range c.streams {
		streams = append(streams, stream)
	}
	c.mu.Unlock()
	for _, stream := range streams {
		stream.push(frame)
	}
}

// controlQueue is one generation's unbounded frame buffer with a wake signal
// (DSH `ControlQueue`).
type controlQueue struct {
	mu     sync.Mutex
	buffer []SessionControlFrame
	done   bool
	wake   chan struct{}
}

func newControlQueue() *controlQueue { return &controlQueue{} }

// push appends one frame and wakes an idle reader.
func (q *controlQueue) push(frame SessionControlFrame) {
	q.mu.Lock()
	if q.done {
		q.mu.Unlock()
		return
	}
	q.buffer = append(q.buffer, frame)
	wake := q.wake
	q.wake = nil
	q.mu.Unlock()
	if wake != nil {
		close(wake)
	}
}

// end stops the generation; buffered frames stay readable.
func (q *controlQueue) end() {
	q.mu.Lock()
	if q.done {
		q.mu.Unlock()
		return
	}
	q.done = true
	wake := q.wake
	q.wake = nil
	q.mu.Unlock()
	if wake != nil {
		close(wake)
	}
}

func (q *controlQueue) pop() (SessionControlFrame, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.buffer) == 0 {
		return nil, false
	}
	frame := q.buffer[0]
	q.buffer = q.buffer[1:]
	return frame, true
}

// take atomically pops a buffered frame or installs the reader's wake
// channel, so a push racing an idle reader can never be missed (DSH sets
// `wake` inside the promise executor, which its single-threaded event loop
// makes atomic with the buffer check).
func (q *controlQueue) take() (frame SessionControlFrame, ok bool, wake chan struct{}, done bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.buffer) > 0 {
		frame := q.buffer[0]
		q.buffer = q.buffer[1:]
		return frame, true, nil, q.done
	}
	if q.done {
		return nil, false, nil, true
	}
	if q.wake == nil {
		q.wake = make(chan struct{})
	}
	return nil, false, q.wake, false
}

// iterate yields buffered frames as they arrive until the stream ends or the
// caller cancels, then drains what is left after an end.
func (q *controlQueue) iterate(signal context.Context, yield func(SessionControlFrame) error) error {
	for {
		// DSH checks `!this.done && !signal.aborted` before each pop, so a
		// cancelled generation never yields a frame buffered afterwards.
		if aborted(signal) != nil {
			return nil
		}
		frame, ok, wake, done := q.take()
		if ok {
			if err := yield(frame); err != nil {
				return err
			}
			continue
		}
		if done || aborted(signal) != nil {
			break
		}
		select {
		case <-wake:
		case <-signal.Done():
		}
	}
	for {
		if aborted(signal) != nil {
			return nil
		}
		frame, ok := q.pop()
		if !ok {
			return nil
		}
		if err := yield(frame); err != nil {
			return err
		}
	}
}
