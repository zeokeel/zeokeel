// Port of DSH packages/test-support/remote-mock/src/streams.ts.
//
// Stream scripts and the pushable, abort-aware stream a script drives.

package remotemock

import (
	"context"
	"errors"
	"sync"
)

// StreamHandle is the test-side control over one open stream.
type StreamHandle struct {
	stream *mockStream
}

// Push queues one item for the consumer.
func (h *StreamHandle) Push(item any) { h.stream.push(item) }

// End ends the stream after the queued items drain.
func (h *StreamHandle) End() { h.stream.end() }

// Fail fails the consumer's next read with err after the queued items drain.
func (h *StreamHandle) Fail(err error) { h.stream.fail(err) }

// Signal reports cancellation of the opening signal or early consumer exit.
func (h *StreamHandle) Signal() context.Context { return h.stream.signal }

// Uplink is what the script reads as the client's uplink.
func (h *StreamHandle) Uplink() <-chan any { return h.stream.uplink }

// StreamScript answers one stream open.
type StreamScript func(args []any, stream *StreamHandle)

// Frames yields items, then ends.
func Frames(items []any) StreamScript {
	return func(_ []any, stream *StreamHandle) {
		for _, item := range items {
			stream.Push(item)
		}
		stream.End()
	}
}

// OpenStream yields initial items and stays open.
func OpenStream(initial []any) StreamScript {
	return func(_ []any, stream *StreamHandle) {
		for _, item := range initial {
			stream.Push(item)
		}
	}
}

// streamError is a failed stream's terminal error.
type streamError struct{ err error }

// Error implements error.
func (e *streamError) Error() string { return e.err.Error() }

// Unwrap exposes the failure.
func (e *streamError) Unwrap() error { return e.err }

// ErrNoStreamConsumer marks a stream nobody reads.
var ErrNoStreamConsumer = errors.New("remote-mock: the stream was never consumed")

// mockStream is one open stream: a queue the script pushes into and a single
// consumer reads from.
type mockStream struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []any
	settled bool
	failure error
	signal  context.Context
	cancel  context.CancelCauseFunc
	uplink  chan any
	record  *LoggedStream
	onClose func()
}

// newMockStream creates one open stream.
func newMockStream(parent context.Context, record *LoggedStream, onClose func()) *mockStream {
	signal, cancel := context.WithCancelCause(parent)
	stream := &mockStream{
		signal: signal, cancel: cancel, uplink: make(chan any, 1024), record: record, onClose: onClose,
	}
	stream.cond = sync.NewCond(&stream.mu)
	return stream
}

// push queues one item.
func (s *mockStream) push(item any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return
	}
	s.queue = append(s.queue, item)
	s.record.Pushed++
	s.cond.Broadcast()
}

// end ends the stream after the queue drains.
func (s *mockStream) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return
	}
	s.settled = true
	s.record.State = StreamEnded
	s.cond.Broadcast()
	s.closeLocked()
}

// fail fails the consumer's next read after the queue drains.
func (s *mockStream) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return
	}
	s.settled = true
	s.failure = err
	s.record.State = StreamFailed
	s.cond.Broadcast()
	s.closeLocked()
}

// closeLocked closes the uplink and fires the close hook.
func (s *mockStream) closeLocked() {
	close(s.uplink)
	s.cancel(nil)
	if s.onClose != nil {
		s.onClose()
	}
}

// Next reads the next item, blocking until one is queued or the stream settles.
func (s *mockStream) Next() (any, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if len(s.queue) > 0 {
			item := s.queue[0]
			s.queue = s.queue[1:]
			return item, true, nil
		}
		if s.settled {
			if s.failure != nil {
				return nil, false, &streamError{err: s.failure}
			}
			return nil, false, nil
		}
		if err := s.signal.Err(); err != nil {
			return nil, false, context.Cause(s.signal)
		}
		s.cond.Wait()
	}
}

// Cancel aborts the stream because the consumer left early.
func (s *mockStream) Cancel() {
	s.mu.Lock()
	if s.settled {
		s.mu.Unlock()
		return
	}
	s.settled = true
	s.record.State = StreamCancelled
	s.cond.Broadcast()
	s.closeLocked()
	s.mu.Unlock()
}

// drained reports whether a consumer pulled everything pushed so far and
// either the stream is settled with an empty queue or a consumer waits.
func (s *mockStream) drained(waiting bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) > 0 {
		return false
	}
	if s.settled {
		return true
	}
	return waiting
}

// getContext lets a mock stream double as its own cancellation context.
func (s *mockStream) getContext() context.Context { return s.signal }
