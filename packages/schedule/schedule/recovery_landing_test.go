// Port of DSH packages/schedule/schedule/tests/recovery.spec.ts
// `create/delete results land before the ancestor unloads`.
//
// DSH spies on `agents.withoutInitiator` to hold the ancestor's disposal open
// and then observes the storage domain; the Go port observes the same landing
// through the durable store itself: the service row is disposed, its Context is
// torn down, and a fresh boot over the same directory still sees the committed
// create (and the committed delete).

package schedule

import (
	"testing"
)

// bootOver opens one fresh harness over an existing directory.
func bootOver(t *testing.T, dir string) *scheduleHarness {
	t.Helper()
	h := boot(t, dir, nil)
	t.Cleanup(func() { _ = h.ctx.DisposeAll() })
	return h
}

// TestCreateAndDeleteResultsLandBeforeAnAncestorUnloads is DSH's
// `create/delete results land before the ancestor unloads`.
func TestCreateAndDeleteResultsLandBeforeAnAncestorUnloads(t *testing.T) {
	dir := t.TempDir()
	first := bootLifecycle(t, dir, nil, nil, true)
	first.persistence.add("landed")
	created, err := first.service.Create(ScheduleCreateRequest{
		Title:  "Landed",
		Prompt: "Landed",
		Timing: timingFromJSON(t, `{"kind":"after","after_seconds":60}`),
		Target: &ScheduleTargetRequest{Kind: TargetSession, SessionID: "landed"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The row that produced the result unloads before anything is flushed.
	first.disposeService(t)
	if err := first.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	reopened := bootOver(t, dir)
	page, listErr := reopened.service.List(ScheduleListRequest{})
	if listErr != nil {
		t.Fatal(listErr)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != created.ID {
		t.Fatalf("the created task did not land: %+v", page)
	}

	// The same holds for a delete.
	if _, deleteErr := reopened.service.Edit(ScheduleEditRequest{ID: created.ID, Action: EditDelete}, nil); deleteErr != nil {
		t.Fatal(deleteErr)
	}
	if err := reopened.ctx.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	third := bootOver(t, dir)
	final, finalErr := third.service.List(ScheduleListRequest{})
	if finalErr != nil {
		t.Fatal(finalErr)
	}
	if final.Total != 0 {
		t.Fatalf("the delete did not land: %+v", final)
	}
}
