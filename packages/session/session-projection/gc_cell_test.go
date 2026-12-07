package sessionprojection

import (
	"runtime"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// The cells map is keyed by the Session object (DSH WeakMap), so a caller that
// still holds the Session must always see its cell — including after the unit
// is released, which is what `checkpoint` serves until the key registers again.
//
// This pins the contract directly at the registry: with the Session kept alive
// the released unit's row must never be missing, however aggressively the
// collector runs.
func TestReleasedUnitKeepsTheCellForALiveSession(t *testing.T) {
	ctx, r, s := harness(t)
	unit := mustRegister(t, ctx, marksUnit())
	mark(t, s, "kept")
	unit.Dispose()

	for iteration := 0; iteration < 8; iteration++ {
		runtime.GC()
		runtime.GC()
		checkpoint, err := r.Checkpoint(s)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := checkpoint["test/marks"]; !ok {
			t.Fatalf("iteration %d: the released unit lost a live session's cell: %+v", iteration, checkpoint)
		}
	}
	runtime.KeepAlive(s)
}

// A session the caller only reaches through the store keeps its cell for the
// same reason: the store owns it.
func TestReleasedUnitKeepsTheCellForAStoreOwnedSession(t *testing.T) {
	ctx, r, _ := harness(t)
	store, _ := ctx.Get(session.Key)
	unit := mustRegister(t, ctx, marksUnit())
	s, err := store.Create(ctx, "kept-session", nil)
	if err != nil {
		t.Fatal(err)
	}
	mark(t, s, "kept")
	unit.Dispose()
	for iteration := 0; iteration < 8; iteration++ {
		runtime.GC()
		runtime.GC()
		again, ok := store.Get("kept-session")
		if !ok {
			t.Fatal("the store lost the session")
		}
		checkpoint, err := r.Checkpoint(again)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := checkpoint["test/marks"]; !ok {
			t.Fatalf("iteration %d: the released unit lost a store-owned session's cell: %+v", iteration, checkpoint)
		}
	}
}

// Releasing a unit and registering it again (the forge-session rebuild path)
// installs a fresh unit. Until that new unit folds the Session, the released
// predecessor is the only thing that can serve the row — and DSH's comment on
// the swap says "the released handle stays readable until the swap". A caller
// that checkpoints between the two must still see the last cell.
func TestRegisteringAgainKeepsTheReleasedPredecessorsCells(t *testing.T) {
	ctx, r, s := harness(t)
	first := mustRegister(t, ctx, marksUnit())
	mark(t, s, "kept")
	first.Dispose()

	// The predecessor now serves the row.
	before, err := r.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before["test/marks"]; !ok {
		t.Fatalf("released unit lost the row before re-registration: %+v", before)
	}

	// Re-registering the same key replaces the unit in the table.
	second := mustRegister(t, ctx, marksUnit())
	after, err := r.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after["test/marks"]; !ok {
		t.Fatalf("re-registering dropped the row: %+v", after)
	}
	second.Dispose()
}
