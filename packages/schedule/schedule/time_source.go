// Port of DSH packages/schedule/schedule/src/time-source.ts.
//
// Internal wall-clock wakeups submitted to the owning Schedule runtime.
//
// DSH suspends real time with the test runner's fake timers, so its spec
// drives every wakeup deterministically. Go has no equivalent, so the clock is
// an explicit seam: production uses SystemClock, and tests supply a
// manually-advanced clock. Nothing else in the port observes wall time except
// through this interface.

package schedule

import (
	"sync"
	stdtime "time"
)

// MaxTimerDelayMs is the largest delay Node timers represent without
// clamping.
const MaxTimerDelayMs = 2147483647

// Timer is one armed wakeup.
type Timer interface {
	// Stop cancels the timer; false when it already fired.
	Stop() bool
}

// Clock is the wall-clock and timer source of the Schedule runtime.
type Clock interface {
	// Now is `Date.now()`.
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

// systemTimer adapts *time.Timer to Timer.
type systemTimer struct{ timer *stdtime.Timer }

// Stop implements Timer.
func (t systemTimer) Stop() bool { return t.timer.Stop() }

// TimeSource is one segmented timer and a coalesced sequence of acknowledged
// time signals.
type TimeSource struct {
	clock         Clock
	onTime        func() error
	reportFailure func(error)

	mu        sync.Mutex
	timer     Timer
	running   bool
	requested bool
	closing   bool
	done      chan struct{}
}

// NewTimeSource builds a time source.
//
// onTime resolves when the due-task scan has settled; reportFailure reports a
// failed callback without retrying it and must not throw.
func NewTimeSource(clock Clock, onTime func() error, reportFailure func(error)) *TimeSource {
	if clock == nil {
		clock = SystemClock{}
	}
	return &TimeSource{clock: clock, onTime: onTime, reportFailure: reportFailure}
}

// Request requests a time signal without waiting for its callback; requests
// during a callback coalesce into one next signal.
func (t *TimeSource) Request() {
	t.mu.Lock()
	if t.closing {
		t.mu.Unlock()
		return
	}
	t.requested = true
	t.mu.Unlock()
	t.Arm(nil)
	t.mu.Lock()
	if !t.running {
		t.running = true
		t.done = make(chan struct{})
		go t.dispatch(t.done)
	}
	t.mu.Unlock()
}

// Arm replaces the timer without waiting for an in-flight callback. Each
// long-wait segment produces a time signal. A nil next cancels the timer.
func (t *TimeSource) Arm(next *int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closing {
		return
	}
	t.clearTimer()
	if next == nil {
		return
	}
	delay := *next - t.clock.Now()
	if delay < 0 {
		delay = 0
	}
	if delay > MaxTimerDelayMs {
		delay = MaxTimerDelayMs
	}
	t.timer = t.clock.AfterFunc(stdtime.Duration(delay)*stdtime.Millisecond, func() {
		t.mu.Lock()
		t.timer = nil
		t.mu.Unlock()
		t.Request()
	})
}

// Dispose stops new wakeups immediately, then awaits the accepted callback;
// repeated calls join the same cleanup.
func (t *TimeSource) Dispose() error {
	t.mu.Lock()
	if t.closing {
		done := t.done
		t.mu.Unlock()
		if done != nil {
			<-done
		}
		return nil
	}
	t.requested = false
	t.clearTimer()
	t.closing = true
	done := t.done
	t.mu.Unlock()
	if done != nil {
		<-done
	}
	return nil
}

// clearTimer cancels the armed timer; the caller holds mu.
func (t *TimeSource) clearTimer() {
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = nil
}

// dispatch drains coalesced signals until none remain.
func (t *TimeSource) dispatch(done chan struct{}) {
	defer func() {
		t.mu.Lock()
		t.running = false
		again := t.requested
		t.mu.Unlock()
		close(done)
		if again {
			t.Request()
		}
	}()
	for {
		t.mu.Lock()
		if !t.requested {
			t.mu.Unlock()
			return
		}
		t.requested = false
		t.clearTimer()
		t.mu.Unlock()
		if err := t.onTime(); err != nil {
			if t.reportFailure != nil {
				t.reportFailure(err)
			}
			return
		}
	}
}
