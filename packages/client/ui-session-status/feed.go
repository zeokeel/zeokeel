// Port of DSH packages/client/ui-session-status/src/feed.ts.
//
// Cancellation-owned queue for a reading-state follow generation.

package uisessionstatus

import (
	"context"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/deque"
)

// SessionReadFollower is one follower's ordered committed updates.
type SessionReadFollower struct {
	mu       sync.Mutex
	frames   *deque.Deque[SessionReadFrame]
	wake     chan struct{}
	closed   chan struct{}
	isClosed bool
	failure  error
}

// NewSessionReadFollower creates an open follower.
func NewSessionReadFollower() *SessionReadFollower {
	return &SessionReadFollower{frames: deque.New[SessionReadFrame](), wake: make(chan struct{}, 1), closed: make(chan struct{})}
}

// Done is closed when this follower closes, including while its consumer is
// paused (DSH `signal`).
func (f *SessionReadFollower) Done() <-chan struct{} { return f.closed }

// Push enqueues one update for an active follower.
func (f *SessionReadFollower) Push(frame SessionReadFrame) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.isClosed {
		return
	}
	f.frames.PushBack(frame)
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Close wakes the reader and ends this generation, preserving the first
// close reason. Queued frames are discarded; the next generation supplies a
// complete baseline.
func (f *SessionReadFollower) Close(failure error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.isClosed {
		return
	}
	f.isClosed = true
	f.failure = failure
	close(f.closed)
}

// Read consumes queued changes until cancellation, teardown, or stream
// failure; it returns the first terminal stream failure.
func (f *SessionReadFollower) Read(signal context.Context, yield func(SessionReadFrame) error) error {
	stop := context.AfterFunc(signal, func() { f.Close(nil) })
	defer stop()
	for {
		f.mu.Lock()
		if signal.Err() != nil || f.isClosed {
			failure := f.failure
			f.mu.Unlock()
			return failure
		}
		frame, ok := f.frames.PopFront()
		f.mu.Unlock()
		if ok {
			if err := yield(frame); err != nil {
				return err
			}
			continue
		}
		select {
		case <-f.wake:
		case <-f.closed:
		}
	}
}
