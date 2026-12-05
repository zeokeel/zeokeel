// Port of DSH packages/experimental/hook-protocol/src/detached.ts.
//
// Quiescence tracking for emit-shaped hook runs that no extension point awaits.
// Bridges track the run plus its continuation, pass the tracker signal into
// execution, and drain on disposal so no process or late callback outlives the
// fiber.

package hookprotocol

import (
	"context"
	"errors"
	"sync"
)

// ErrHookBridgeDisposed is the cause Drain assigns to the tracker signal
// (DSH `new Error('hook bridge disposed')`).
var ErrHookBridgeDisposed = errors.New("hook bridge disposed")

// DetachedRuns is the in-flight registry for one bridge's detached hook runs.
type DetachedRuns interface {
	// Signal is the abort signal every tracked run must hand to RunHook (via
	// its Signal option). Drain fires it so a still-running hook process is
	// killed rather than awaited out to its timeout (default 10 minutes).
	Signal() context.Context
	// Track registers one detached run until it settles. Pass the FULL chain —
	// the hook run and its continuation/error handler — so Drain waits for the
	// side effects (an inject, a warn), not just the process exit. A failing
	// chain is absorbed here (settlement bookkeeping only), but failure handling
	// is still the caller's job: an untracked handler is what turns a failure
	// into a logged warning instead of silence.
	Track(run func() error)
	// Drain aborts Signal, then returns once every tracked chain has settled —
	// including chains tracked while the drain is in progress. The bridge
	// registers this as its effect disposer, so fiber disposal resolving means
	// the bridge's detached work is quiescent. A run tracked AFTER Drain returns
	// is not awaited by anyone — by then the bridge's listeners are disposed, so
	// nothing can start one.
	Drain()
}

// detachedRuns implements DetachedRuns: an active count plus the channel closed
// when it reaches zero, so a run tracked during a drain wave is still awaited.
type detachedRuns struct {
	lifetime context.Context
	cancel   context.CancelCauseFunc

	mu      sync.Mutex
	active  int
	settled chan struct{}
}

// CreateDetachedRuns creates a DetachedRuns tracker (one per bridge apply());
// settled runs are pruned so a long-lived session does not accumulate them.
func CreateDetachedRuns() DetachedRuns {
	lifetime, cancel := context.WithCancelCause(context.Background())
	return &detachedRuns{lifetime: lifetime, cancel: cancel, settled: closedChannel()}
}

func closedChannel() chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func (d *detachedRuns) Signal() context.Context { return d.lifetime }

func (d *detachedRuns) Track(run func() error) {
	d.mu.Lock()
	if d.active == 0 {
		d.settled = make(chan struct{})
	}
	d.active++
	d.mu.Unlock()
	go func() {
		// A failing chain is absorbed by the settlement bookkeeping; the
		// caller's own handler decides what the failure means.
		_ = run()
		d.mu.Lock()
		d.active--
		if d.active == 0 {
			close(d.settled)
		}
		d.mu.Unlock()
	}()
}

func (d *detachedRuns) Drain() {
	d.cancel(ErrHookBridgeDisposed)
	// Re-check after each wave: a chain can be tracked while a prior wave is
	// settling; loop until the registry is observed empty.
	for {
		d.mu.Lock()
		wait := d.settled
		d.mu.Unlock()
		<-wait
		d.mu.Lock()
		empty := d.active == 0
		d.mu.Unlock()
		if empty {
			return
		}
	}
}
