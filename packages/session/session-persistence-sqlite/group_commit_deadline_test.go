// Go-only regression case for the commit coalesce deadline.
//
// DSH has no coalesce deadline to port: its drain awaits one event-loop turn
// (setImmediate) per group and never waits on other writers, so a pinned round
// is impossible there. Go has no single event loop, so the drain waits for
// concurrent appends and must be bounded by commitCoalesceMax; without the
// bound a round the barrier never reports complete spins forever and the whole
// package binary hangs.

package sessionpersistencesqlite

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// commitCoalesceSlack is the grace a forced group may add on top of
// commitCoalesceMax: the poll that observed the expired deadline, the group's
// own transaction and publication, and — the dominant term on a loaded machine
// — the scheduling delay before the drain goroutine is allowed to run again.
//
// It is the wall-clock budget of the *observation*, not of the product, so the
// -race build scales it (see race_enabled_test.go). The grace is one full
// deadline: a machine that stalls for a second or two inside the wait is
// normal (this repository's CI box runs several race builds at once), and no
// smaller grace can distinguish "the deadline ended the wait a moment ago" from
// "the goroutine was swapped out". What the case pins is unchanged and does not
// read this value: the barrier never satisfies, so the deadline is the only
// exit, and the lower bound below still requires the wait to last the full,
// unscaled commitCoalesceMax.
const commitCoalesceSlack = commitCoalesceMax

// groupCommitCaseTimeout is a case's own deadline, an order of magnitude above
// commitCoalesceMax. A coalesce wait is allowed to hold a batch for the full
// commitCoalesceMax before committing it, so no case may give up on that scale:
// a batch abandoned at the same order as the coalesce deadline could land
// afterwards and be read back by a later case as a duplicate. This case waits on
// it scaled by the build (race_enabled_test.go) — it is a wall-clock budget for
// observing the drain, not a product deadline.
const groupCommitCaseTimeout = 10 * time.Second

// TestGroupCommitCoalesceDeadlineForcesTheGroup pins the drain inside the
// coalesce wait with a barrier that never reports the round complete and
// asserts, synchronously, that the deadline ends the wait and commits the batch
// that is already queued exactly once.
func TestGroupCommitCoalesceDeadlineForcesTheGroup(t *testing.T) {
	store, writers := groupFixture(t, 1, nil)
	commits := commitCounter(t)

	// polled is closed from inside the drain's coalesce loop, so the case knows
	// the wait started without sleeping; firstPoll dates that poll.
	polled := make(chan struct{})
	var firstPoll time.Time
	var opened sync.Once
	var released atomic.Bool
	appendGroupBarrier = func(int) bool {
		opened.Do(func() {
			firstPoll = time.Now()
			close(polled)
		})
		// Never satisfied: only the deadline may end this wait.
		return released.Load()
	}

	appended := make(chan error, 1)
	finished := make(chan struct{})
	start := time.Now()
	go func() {
		appended <- writers[0].Append(bg, []session.SessionEvent{groupEvent(t, 1)})
		close(finished)
	}()
	// Cleanups run in reverse order, so this one runs before the store closes.
	// Released first, so a regressed build fails here instead of hanging; then
	// the case waits for the drain to leave the coalesce loop before clearing
	// the seam, because the drain is its only reader.
	t.Cleanup(func() {
		released.Store(true)
		<-finished
		appendGroupBarrier = nil
	})

	select {
	case <-polled:
	case <-time.After(scaledWallClock(groupCommitCaseTimeout)):
		t.Fatal("the commit drain never entered the coalesce wait")
	}
	var err error
	select {
	case err = <-appended:
	case <-time.After(scaledWallClock(groupCommitCaseTimeout)):
		t.Fatalf("append still pinned %v into the coalesce wait: commitCoalesceMax (%v) must force the group", scaledWallClock(groupCommitCaseTimeout), commitCoalesceMax)
	}
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	// The upper bound is the deadline plus the scaled observation grace; the
	// lower bound below is the deadline itself, unscaled.
	maxWait := commitCoalesceMax + scaledWallClock(commitCoalesceSlack)
	if waited := time.Since(firstPoll); waited > maxWait {
		t.Fatalf("coalesce waited %v on a barrier that never satisfies, want <= %v (commitCoalesceMax %v plus %v grace)", waited, maxWait, commitCoalesceMax, scaledWallClock(commitCoalesceSlack))
	}
	if elapsed := time.Since(start); elapsed < commitCoalesceMax {
		t.Fatalf("append returned after %v, want the pinned wait to last commitCoalesceMax (%v) first", elapsed, commitCoalesceMax)
	}
	t.Logf("the deadline forced the group after %v (commitCoalesceMax %v)", time.Since(firstPoll), commitCoalesceMax)
	if got := atomic.LoadInt64(commits); got != 1 {
		t.Fatalf("committed %d times, want the forced group to commit exactly once", got)
	}
	// The forced group is committed, not dropped: the batch is readable.
	if seqs := readSeqsSQLite(t, writers[0]); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1}) {
		t.Fatalf("history %v, want [0 1] from the forced group", seqs)
	}
	// Closed here, while the exec seams are still installed: the store's
	// teardown waits for its background work instead of leaving a goroutine to
	// read a seam a cleanup has already cleared.
	must(t, store.Close())
}
