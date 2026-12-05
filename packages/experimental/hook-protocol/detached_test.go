// Port of DSH packages/experimental/hook-protocol/tests/detached.spec.ts.

package hookprotocol_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	hookprotocol "github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
)

// deferred is a run settled from outside, so a test controls exactly when a
// tracked run finishes.
type deferred struct {
	release chan error
}

func newDeferred() *deferred { return &deferred{release: make(chan error, 1)} }

// run is the tracked chain.
func (d *deferred) run() error { return <-d.release }

func (d *deferred) resolve()         { d.release <- nil }
func (d *deferred) reject(err error) { d.release <- err }

func TestCreateDetachedRunsSignalStartsUnfired(t *testing.T) {
	detached := hookprotocol.CreateDetachedRuns()
	if detached.Signal().Err() != nil {
		t.Fatalf("signal already cancelled: %v", detached.Signal().Err())
	}
	detached.Drain()
	if detached.Signal().Err() == nil {
		t.Fatal("drain did not fire the signal")
	}
	if cause := context.Cause(detached.Signal()); cause == nil || cause.Error() != "hook bridge disposed" {
		t.Fatalf("cause = %v", cause)
	}
}

func TestDrainWithNothingTrackedResolvesImmediately(t *testing.T) {
	hookprotocol.CreateDetachedRuns().Drain()
}

func TestDrainWaitsForATrackedRunToSettle(t *testing.T) {
	detached := hookprotocol.CreateDetachedRuns()
	run := newDeferred()
	detached.Track(run.run)
	var mu sync.Mutex
	drained := false
	done := make(chan struct{})
	go func() {
		detached.Drain()
		mu.Lock()
		drained = true
		mu.Unlock()
		close(done)
	}()
	// Give the drain every chance to (wrongly) resolve before the run settles.
	time.Sleep(10 * time.Millisecond)
	mu.Lock()
	if drained {
		t.Fatal("drain resolved before the run settled")
	}
	mu.Unlock()
	run.resolve()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if !drained {
		t.Fatal("drain did not resolve")
	}
}

func TestDrainWaitsForARunTrackedWhileAPriorWaveWasSettling(t *testing.T) {
	detached := hookprotocol.CreateDetachedRuns()
	first := newDeferred()
	second := newDeferred()
	// The late run enters the registry from the first run's own continuation —
	// after Drain snapshotted its first wave.
	detached.Track(func() error {
		err := first.run()
		detached.Track(second.run)
		return err
	})
	var mu sync.Mutex
	drained := false
	done := make(chan struct{})
	go func() {
		detached.Drain()
		mu.Lock()
		drained = true
		mu.Unlock()
		close(done)
	}()
	first.resolve()
	time.Sleep(10 * time.Millisecond)
	mu.Lock()
	if drained {
		t.Fatal("drain resolved before the late run settled")
	}
	mu.Unlock()
	second.resolve()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if !drained {
		t.Fatal("drain did not resolve")
	}
}

func TestAFailingTrackedRunIsAbsorbedByTheSettlementBookkeeping(t *testing.T) {
	detached := hookprotocol.CreateDetachedRuns()
	run := newDeferred()
	detached.Track(run.run)
	// The caller-side handler every bridge attaches; the tracker's own
	// bookkeeping must not depend on it.
	run.reject(errors.New("hook run boom"))
	detached.Drain()
}
