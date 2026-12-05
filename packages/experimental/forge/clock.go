// Go seam for DSH's wall clock and timers.
//
// DSH's spec suspends real time with the test runner's fake timers, so its
// polling is deterministic. Go has no equivalent, so the clock is an explicit
// seam: production uses SystemClock, and tests supply a manually advanced
// clock. Nothing in this package observes wall time except through Clock.

package forge

import stdtime "time"

// Timer is one armed wakeup.
type Timer interface {
	// Stop cancels the timer; false when it already fired.
	Stop() bool
}

// Clock is the wall clock and timer source of the polling registry.
type Clock interface {
	// Now is `Date.now()` in epoch milliseconds.
	Now() int64
	// AfterFunc schedules fn once after the delay.
	AfterFunc(delay stdtime.Duration, fn func()) Timer
}

// SystemClock is the process clock: wall time plus real timers.
type SystemClock struct{}

// Now implements Clock.
func (SystemClock) Now() int64 { return stdtime.Now().UnixMilli() }

// AfterFunc implements Clock.
func (SystemClock) AfterFunc(delay stdtime.Duration, fn func()) Timer {
	return systemTimer{stdtime.AfterFunc(delay, fn)}
}

type systemTimer struct{ timer *stdtime.Timer }

func (t systemTimer) Stop() bool { return t.timer.Stop() }
