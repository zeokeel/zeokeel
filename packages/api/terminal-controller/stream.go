// Port of DSH packages/api/terminal-controller/src/stream.ts.
//
// A bounded output queue for one Remote stream generation. Slow followers
// fail explicitly; a later attachment recovers from the screen.

package terminalcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
)

type queuedFrame struct {
	frame TerminalFrame
	bytes int64
}

// TerminalFollower is one attachment's output queue.
type TerminalFollower struct {
	maxBytes int64

	mu       sync.Mutex
	queue    []queuedFrame
	bytes    int64
	closed   bool
	finished bool
	failure  error
	wake     chan struct{}
}

func newTerminalFollower(maxBytes int64) *TerminalFollower {
	return &TerminalFollower{maxBytes: maxBytes, wake: make(chan struct{}, 1)}
}

func (f *TerminalFollower) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Active reports whether this attachment still accepts input and output.
func (f *TerminalFollower) Active() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.closed && !f.finished
}

// Push queues a frame or fails this follower when its byte limit is exceeded.
func (f *TerminalFollower) Push(frame TerminalFrame) {
	encoded, _ := json.Marshal(frame)
	bytes := int64(len(encoded))
	f.mu.Lock()
	if f.closed || f.finished {
		f.mu.Unlock()
		return
	}
	if f.bytes+bytes > f.maxBytes {
		f.mu.Unlock()
		f.Fail(errors.New("Terminal output consumer exceeded its buffer; reconnect to recover the current screen"))
		return
	}
	f.queue = append(f.queue, queuedFrame{frame, bytes})
	f.bytes += bytes
	f.mu.Unlock()
	f.signal()
}

// Fail fails this attachment without stopping its terminal; failures after
// finish or close are ignored.
func (f *TerminalFollower) Fail(err error) {
	f.mu.Lock()
	if f.closed || f.finished {
		f.mu.Unlock()
		return
	}
	f.failure = err
	f.mu.Unlock()
	f.Close()
}

// Finish finishes after delivering every queued frame.
func (f *TerminalFollower) Finish() {
	f.mu.Lock()
	f.finished = true
	f.mu.Unlock()
	f.signal()
}

// Close stops this follower without stopping its terminal.
func (f *TerminalFollower) Close() {
	f.mu.Lock()
	f.closed = true
	f.queue = nil
	f.bytes = 0
	f.mu.Unlock()
	f.signal()
}

// Read drains until detached or failed.
func (f *TerminalFollower) Read(signal context.Context, yield func(TerminalFrame) error) error {
	defer f.Close()
	for {
		f.mu.Lock()
		if f.closed {
			failure := f.failure
			f.mu.Unlock()
			return failure
		}
		if len(f.queue) > 0 {
			next := f.queue[0]
			f.queue = f.queue[1:]
			f.bytes -= next.bytes
			f.mu.Unlock()
			if err := yield(next.frame); err != nil {
				return err
			}
			continue
		}
		finished := f.finished
		f.mu.Unlock()
		if finished {
			return nil
		}
		select {
		case <-f.wake:
		case <-signal.Done():
			f.Close()
			return nil
		}
	}
}
