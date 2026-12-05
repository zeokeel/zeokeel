// Go-only helper: the wall clock and timers DSH reads through Date.now and
// setTimeout. Tests substitute a manual clock (DSH uses vitest fake timers).

package timeline

import (
	"sync"
	"time"
)

// Clock is the wall clock and one-shot timer source.
type Clock interface {
	// Now is Unix epoch milliseconds (Date.now()).
	Now() float64
	// AfterFunc runs f once after d (setTimeout).
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is a pending timer.
type Timer interface {
	// Stop cancels the timer; false when it already fired or stopped.
	Stop() bool
}

type realClock struct{}

func (realClock) Now() float64 { return float64(time.Now().UnixMilli()) }

func (realClock) AfterFunc(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }

var (
	clockMu sync.RWMutex
	clock   Clock = realClock{}
)

func now() float64 {
	clockMu.RLock()
	defer clockMu.RUnlock()
	return clock.Now()
}

func afterFunc(d time.Duration, f func()) Timer {
	clockMu.RLock()
	defer clockMu.RUnlock()
	return clock.AfterFunc(d, f)
}

// SetClock replaces the package clock (tests); it returns a restore function.
func SetClock(next Clock) func() {
	clockMu.Lock()
	previous := clock
	clock = next
	clockMu.Unlock()
	return func() {
		clockMu.Lock()
		clock = previous
		clockMu.Unlock()
	}
}
