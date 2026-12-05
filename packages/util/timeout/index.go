// Port of DSH packages/util/timeout/src/index.ts.
//
// Shared timeout arithmetic, signal fusion, and classification. The library
// only notifies through cancellation; each capability still owns the
// mechanism that stops its work and translates timeout reasons into public
// outcomes.

package timeout

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"
)

// TimeoutReason is the internal abort reason carrying a capability-owned code
// and the elapsed deadline. Providers translate it through TimeoutOf before
// returning to callers. It is the context.Cause of a timed-out Deadline or
// IdleWatchdog signal.
type TimeoutReason struct {
	// Code is the capability-owned timeout code (e.g. `BASH_TIMEOUT`).
	Code string
	// TimeoutMs is the deadline that elapsed, in milliseconds.
	TimeoutMs float64
}

// NewTimeoutReason builds a TimeoutReason.
func NewTimeoutReason(code string, timeoutMs float64) *TimeoutReason {
	return &TimeoutReason{Code: code, TimeoutMs: timeoutMs}
}

// Name is the JS error name.
func (r *TimeoutReason) Name() string { return "TimeoutReason" }

// Error is `${code} after ${timeoutMs}ms`.
func (r *TimeoutReason) Error() string {
	return r.Code + " after " + formatMs(r.TimeoutMs) + "ms"
}

func formatMs(ms float64) string { return strconv.FormatFloat(ms, 'f', -1, 64) }

// MaxTimerDelayMs is the largest delay Node schedules without clamping it to
// one millisecond; the Go port keeps the same bound.
const MaxTimerDelayMs = 2_147_483_647

func assertTimerDelay(timeoutMs float64, name string) error {
	if math.IsNaN(timeoutMs) || math.IsInf(timeoutMs, 0) || timeoutMs <= 0 || timeoutMs > MaxTimerDelayMs {
		return fmt.Errorf("%s must be a positive finite number no greater than %d", name, MaxTimerDelayMs)
	}
	return nil
}

func millis(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// ClampTimeout validates a caller's optional timeout hint, uses the backend
// default, then caps it: `min(requested ?? def, max)`. Supplied values must be
// positive and finite; zero is not a public disable-timeout sentinel. name is
// the field name used in the error (DSH default `timeoutMs`); empty uses the
// default.
func ClampTimeout(requested *float64, def, maxMs float64, name string) (float64, error) {
	if name == "" {
		name = "timeoutMs"
	}
	value := def
	if requested != nil {
		r := *requested
		if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
			return 0, fmt.Errorf("%s must be a positive finite number", name)
		}
		value = r
	}
	return math.Min(value, maxMs), nil
}

// fused is a cancellable signal linked to an optional upstream. The link is
// an AfterFunc registration (not a child context), so disposal releases it.
type fused struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	stop   func() bool
}

func fuse(upstream context.Context) fused {
	base := context.Background()
	if upstream != nil {
		base = context.WithoutCancel(upstream)
	}
	ctx, cancel := context.WithCancelCause(base)
	f := fused{ctx: ctx, cancel: cancel, stop: func() bool { return false }}
	if upstream != nil {
		if upstream.Err() != nil {
			// A pre-aborted upstream is forwarded immediately.
			cancel(context.Cause(upstream))
		} else {
			f.stop = context.AfterFunc(upstream, func() { cancel(context.Cause(upstream)) })
		}
	}
	return f
}

// Deadline is a deadline signal plus the cleanup that clears its timer.
type Deadline struct {
	// Signal is cancelled on upstream cancellation OR on timeout (the timeout
	// carries a *TimeoutReason as its context.Cause).
	Signal  context.Context
	dispose func()
}

// Dispose clears the timer; safe to call more than once. The port also
// releases the upstream link (DSH's GC-managed AbortSignal.any keeps it), so
// a disposed signal no longer follows upstream cancellation.
func (d *Deadline) Dispose() {
	if d.dispose != nil {
		d.dispose()
	}
}

// NewDeadline fuses upstream cancellation with an identifiable timeout
// (DSH `deadline`). timeoutMs <= 0 is the internal no-timer sentinel: the
// result forwards only upstream (or never cancels when upstream is nil). The
// signal only notifies, so callers must stop their own work. Whichever source
// fires first decides the cause: TimeoutOf reads a TimeoutReason only when the
// timeout won.
func NewDeadline(upstream context.Context, timeoutMs float64, code string) (*Deadline, error) {
	if timeoutMs <= 0 {
		if upstream == nil {
			upstream = context.Background()
		}
		return &Deadline{Signal: upstream, dispose: func() {}}, nil
	}
	if err := assertTimerDelay(timeoutMs, "deadline timeoutMs"); err != nil {
		return nil, err
	}
	f := fuse(upstream)
	reason := NewTimeoutReason(code, timeoutMs)
	timer := time.AfterFunc(millis(timeoutMs), func() { f.cancel(reason) })
	var once sync.Once
	return &Deadline{Signal: f.ctx, dispose: func() {
		once.Do(func() {
			timer.Stop()
			f.stop()
		})
	}}, nil
}

// ErrWatchdogDisposed and ErrWatchdogOutstanding are IdleWatchdog misuse
// errors (DSH messages verbatim).
var (
	ErrWatchdogDisposed    = errors.New("idleWatchdog is disposed")
	ErrWatchdogOutstanding = errors.New("idleWatchdog next is already outstanding")
)

// IdleWatchdog is a rearmable timeout around one outstanding iterator demand.
type IdleWatchdog struct {
	// Signal is stable for the whole call and is cancelled by upstream
	// cancellation or this watchdog's timeout.
	Signal context.Context

	timeoutMs float64
	reason    *TimeoutReason
	link      fused

	mu          sync.Mutex
	timer       *time.Timer
	generation  uint64
	outstanding bool
	disposed    bool
	timedOut    bool
	expired     chan struct{}
}

// NewIdleWatchdog creates a rearmable idle watchdog (DSH `idleWatchdog`). The
// timer exists only while Next is outstanding, so consumer think time does not
// count as provider idle time.
func NewIdleWatchdog(upstream context.Context, timeoutMs float64, code string) (*IdleWatchdog, error) {
	if err := assertTimerDelay(timeoutMs, "idleWatchdog timeoutMs"); err != nil {
		return nil, err
	}
	link := fuse(upstream)
	return &IdleWatchdog{
		Signal:    link.ctx,
		timeoutMs: timeoutMs,
		reason:    NewTimeoutReason(code, timeoutMs),
		link:      link,
	}, nil
}

// arm (re)starts the idle timer; callers hold mu.
func (w *IdleWatchdog) arm() {
	if w.timer != nil {
		w.timer.Stop()
	}
	w.generation++
	generation := w.generation
	w.timer = time.AfterFunc(millis(w.timeoutMs), func() { w.fire(generation) })
}

func (w *IdleWatchdog) fire(generation uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation != w.generation || w.timer == nil || w.timedOut {
		// Stale arm, cleared timer, or the timeout controller already
		// aborted (an abort fires its listeners once).
		return
	}
	w.timedOut = true
	w.link.cancel(w.reason)
	if w.expired != nil {
		close(w.expired)
		w.expired = nil
	}
}

func (w *IdleWatchdog) clearTimer() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

// Next awaits one iterator demand while the idle timer is armed (DSH
// `next(iterator)`; `iterator.next()` is the next function). The deadline
// settles the demand even when the awaited work ignores its cancellation: it
// returns the watchdog's *TimeoutReason when the idle interval elapses first.
// Only that deadline settles the demand — an upstream cancellation reaches the
// work through Signal and never shortens the wait. The abandoned demand stays
// running until it observes Signal. Dispose clears the timer without settling
// an outstanding demand.
func (w *IdleWatchdog) Next[T any](next func() (T, error)) (T, error) {
	var zero T
	w.mu.Lock()
	if w.disposed {
		w.mu.Unlock()
		return zero, ErrWatchdogDisposed
	}
	if w.outstanding {
		w.mu.Unlock()
		return zero, ErrWatchdogOutstanding
	}
	w.outstanding = true
	expired := make(chan struct{})
	w.expired = expired
	w.arm()
	w.mu.Unlock()

	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := next()
		done <- result{value, err}
	}()
	defer func() {
		w.mu.Lock()
		w.clearTimer()
		w.outstanding = false
		if w.expired == expired {
			w.expired = nil
		}
		w.mu.Unlock()
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-expired:
		return zero, w.reason
	}
}

// Pulse rearms an outstanding demand after transport activity that yields no
// iterator value; otherwise a no-op.
func (w *IdleWatchdog) Pulse() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.disposed || !w.outstanding {
		return
	}
	w.arm()
}

// Dispose clears an armed timer; safe to call more than once. Like Deadline,
// it also releases the upstream link.
func (w *IdleWatchdog) Dispose() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.disposed {
		return
	}
	w.disposed = true
	w.clearTimer()
	w.link.stop()
}

// TimeoutOf recovers a timeout reason from a reason-bearing value: a context
// (its context.Cause) or an error chain (DSH: an AbortSignal or any
// `{ reason }` carrier). A non-empty code distinguishes this deadline from a
// nested upstream deadline; a foreign code follows the ordinary cancellation
// path. It returns nil when there is no matching reason.
func TimeoutOf(x any, code string) *TimeoutReason {
	var reason error
	switch v := x.(type) {
	case context.Context:
		if v == nil || v.Err() == nil {
			return nil
		}
		reason = context.Cause(v)
	case error:
		reason = v
	default:
		return nil
	}
	var timeout *TimeoutReason
	if !errors.As(reason, &timeout) {
		return nil
	}
	if code == "" || timeout.Code == code {
		return timeout
	}
	return nil
}
