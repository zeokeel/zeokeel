// Port of DSH packages/interaction/user-questions/src/timed-wait.ts.
//
// Foreground question lifetime and Client claims; durable question state
// stays in the projection.

package userquestions

import (
	"context"
	"sync"
	"time"
)

// now is the Host clock (a seam for tests).
var now = time.Now

// TimedQuestionWait is one live foreground wait, counted by the Host only
// while no answer UI holds it.
type TimedQuestionWait struct {
	// Deadline is the Host-clock deadline used while no Client holds the wait.
	Deadline time.Time

	signal     context.Context
	abort      context.CancelCauseFunc
	completion chan struct{}
	timeout    error
	stopParent func() bool

	mu     sync.Mutex
	claims map[*byte]func()
	timer  *time.Timer
	closed bool
}

// NewTimedQuestionWait starts a wait. parent is the calling Turn's
// cancellation (nil = none); timeout is the business error used to settle an
// unattended wait.
func NewTimedQuestionWait(deadline time.Time, parent context.Context, timeout error) *TimedQuestionWait {
	signal, abort := context.WithCancelCause(context.Background())
	w := &TimedQuestionWait{Deadline: deadline, signal: signal, abort: abort, completion: make(chan struct{}), timeout: timeout, claims: map[*byte]func(){}}
	if parent != nil {
		if parent.Err() != nil {
			w.Close(context.Cause(parent))
			return w
		}
		stop := context.AfterFunc(parent, func() { w.Close(context.Cause(parent)) })
		w.mu.Lock()
		w.stopParent = stop
		w.mu.Unlock()
	}
	w.mu.Lock()
	w.scheduleLocked()
	w.mu.Unlock()
	return w
}

// Signal is the cancellation shared with the foreground waterfall, not with
// the calling Turn.
func (w *TimedQuestionWait) Signal() context.Context { return w.signal }

// Done closes when the wait is cancelled, expires, or is disposed.
func (w *TimedQuestionWait) Done() <-chan struct{} { return w.completion }

func (w *TimedQuestionWait) scheduleLocked() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	if w.closed || len(w.claims) > 0 {
		return
	}
	w.timer = time.AfterFunc(max(0, w.Deadline.Sub(now())), func() { w.Close(w.timeout) })
}

// Attach holds the wait for one answer UI until signal closes or the question
// settles: it yields one remaining-duration frame (milliseconds), then
// blocks; completion releases the claim. A cancelled or expired wait yields
// nothing.
func (w *TimedQuestionWait) Attach(signal context.Context, yield func(remainingMs int64) error) error {
	if signal == nil {
		signal = context.Background()
	}
	w.mu.Lock()
	if signal.Err() != nil || w.closed {
		w.mu.Unlock()
		return nil
	}
	if len(w.claims) == 0 && !now().Before(w.Deadline) {
		w.mu.Unlock()
		w.Close(w.timeout)
		return nil
	}
	key := new(byte) // non-zero-size: distinct claim identities
	ended := make(chan struct{})
	var once sync.Once
	release := func() {
		once.Do(func() {
			w.mu.Lock()
			delete(w.claims, key)
			w.scheduleLocked()
			w.mu.Unlock()
			close(ended)
		})
	}
	w.claims[key] = release
	w.scheduleLocked()
	w.mu.Unlock()
	stopSignal := context.AfterFunc(signal, release)
	stopWait := context.AfterFunc(w.signal, release)
	defer func() {
		stopSignal()
		stopWait()
		release()
	}()
	if err := yield(max(0, w.Deadline.Sub(now()).Milliseconds())); err != nil {
		return err
	}
	<-ended
	return nil
}

// Close releases timers, parent cancellation, and all Client claims; reason
// is the cancellation delivered to the foreground waterfall.
func (w *TimedQuestionWait) Close(reason error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	stopParent := w.stopParent
	w.mu.Unlock()
	if stopParent != nil {
		stopParent()
	}
	w.abort(reason)
	close(w.completion)
}
