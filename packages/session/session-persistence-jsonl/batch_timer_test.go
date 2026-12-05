// Regression test for the live batch timer (AUDIT-2026-12-03 #8).
//
// DSH arms `this.batchTimer = setTimeout(...)` and its callback clears the
// field unconditionally, which is sound in a single-threaded runtime. In Go the
// callback can be scheduled after `drainLive` already stopped it and armed a
// new timer; clearing unconditionally would forget that new timer, so every
// later enqueue would arm another one and the handle would accumulate duplicate
// timers. The callback must therefore only clear the field while it still holds
// its own timer.

package sessionpersistencejsonl

import (
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// TestBatchTimerCallbackKeepsNewerTimer covers the race the audit describes:
// the expired timer's callback runs while a newer timer is already armed.
func TestBatchTimerCallbackKeepsNewerTimer(t *testing.T) {
	handle := newHandle(nil, "s", session.BuildSessionHeader("s", nil), sessionpersistence.AccessWrite, storageHandleState{}, nil)

	newer := time.NewTimer(time.Hour)
	defer newer.Stop()

	handle.batchTimer = newer
	handle.batchGeneration = 2
	handle.clearBatchTimerFor(1)

	if handle.batchTimer != newer {
		t.Fatal("expired timer's callback cleared the newly armed batch timer")
	}
}

// TestBatchTimerCallbackClearsOwnTimer is the ordinary path: the callback is
// still the armed timer, so it must drop the field (otherwise no later enqueue
// would ever arm a timer again).
func TestBatchTimerCallbackClearsOwnTimer(t *testing.T) {
	handle := newHandle(nil, "s", session.BuildSessionHeader("s", nil), sessionpersistence.AccessWrite, storageHandleState{}, nil)

	own := time.NewTimer(time.Hour)
	defer own.Stop()

	handle.batchTimer = own
	handle.batchGeneration = 7
	handle.clearBatchTimerFor(7)

	if handle.batchTimer != nil {
		t.Fatal("callback left its own expired timer armed")
	}
}

// TestLiveBatchTimerSurvivesRepeatedArming checks the surrounding behaviour on
// a real handle: events keep landing while the batch timer is armed and drained
// concurrently, and no event is lost or duplicated.
func TestLiveBatchTimerSurvivesRepeatedArming(t *testing.T) {
	root := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(Plugin{}, map[string]any{"root": root, "compression": "none"}); err != nil {
		t.Fatal(err)
	}
	store, ok := ctx.Get(session.Key)
	if !ok {
		t.Fatal("session service missing")
	}
	persistence, ok := ctx.Get(sessionpersistence.Key)
	if !ok {
		t.Fatal("persistence service missing")
	}

	header := session.BuildSessionHeader("batch", nil)
	handle, err := persistence.Create(bg, header, nil)
	must(t, err)
	live, err := store.Create(ctx, "batch", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &header.CreatedAt}})
	must(t, err)

	const total = 24
	for i := 0; i < total; i++ {
		turn := i/2 + 1
		var err error
		if i%2 == 0 {
			_, err = live.Append(session.EventTurnStart, map[string]any{"turn": turn}, nil)
		} else {
			_, err = live.Append(session.EventTurnEnd, map[string]any{"turn": turn, "reason": map[string]any{"kind": "completed"}}, nil)
		}
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		// Flush every third event: this stops the armed timer, arms a new one on
		// the following append, and interleaves with the timer callback.
		if i%3 == 0 {
			if _, err := store.Flush(bg, live); err != nil {
				t.Fatalf("flush %d: %v", i, err)
			}
		}
	}
	if _, err := store.Flush(bg, live); err != nil {
		t.Fatal(err)
	}

	seqs := readSeqs(t, persistence, "batch")
	if len(seqs) != total {
		t.Fatalf("persisted %d events, want %d: %v", len(seqs), total, seqs)
	}
	seen := make(map[int]bool, total)
	for _, seq := range seqs {
		if seen[seq] {
			t.Fatalf("duplicate sequence %d: %v", seq, seqs)
		}
		seen[seq] = true
	}
	must(t, handle.Close())
}
