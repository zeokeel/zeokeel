// Port of DSH packages/api/job-controller/src/wake.ts.
//
// Wake bookkeeping shared by the two observation generators: a wake-flag
// waiter that never loses a wake between waits, and an abortable sleep that
// coalesces bursts into bounded frames.

package jobcontroller

import (
	"context"
	"time"
)

// OutputWaiter is a wake-flag waiter: a wake between waits is never lost.
type OutputWaiter struct{ dirty chan struct{} }

// NewOutputWaiter builds a waiter.
func NewOutputWaiter() *OutputWaiter { return &OutputWaiter{dirty: make(chan struct{}, 1)} }

// Wake records one wake; releases a pending wait or arms the next one.
func (w *OutputWaiter) Wake() {
	select {
	case w.dirty <- struct{}{}:
	default:
	}
}

// Wait returns on the next wake, immediately when one already arrived, or on abort.
func (w *OutputWaiter) Wait(signal context.Context) {
	select {
	case <-w.dirty:
	case <-signal.Done():
		select {
		case <-w.dirty:
		default:
		}
	}
}

// sleep waits for the coalescing window, or returns at once when aborted.
func sleep(ms int64, signal context.Context) {
	if signal.Err() != nil {
		return
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-signal.Done():
	}
}
