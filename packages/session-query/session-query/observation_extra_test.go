// Backfilled cases of DSH
// packages/session-query/session-query/tests/observation.spec.ts: the live
// cut, pinned prepared-cache sweeps, live attach during a stat, and failure
// mapping.

package sessionquery

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

func TestLiveObservationCutIsFixedAndEventsAreShared(t *testing.T) {
	h := newHarness(t, false, Config{})
	s := h.live(t, "live-fixed-cut", 1, ev(t, `{"type":"turn/start","seq":0,"time":10,"data":{"turn":1}}`))
	observation, err := h.engine.ObserveSession("live-fixed-cut", SessionObservationOptions{ProjectionMode: ProjectionModeNone})
	if err != nil {
		t.Fatal(err)
	}
	retained, err := observation.Retain()
	if err != nil {
		t.Fatal(err)
	}
	if observation.Cursor != 1 || retained.Cursor != 1 {
		t.Fatal(observation.Cursor, retained.Cursor)
	}
	// The log grows before either lease reads its events.
	if _, err := s.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	first := observation.Events()
	if len(first) != 2 || first[0].Type != session.EventTurnStart {
		t.Fatal(first)
	}
	// Both leases share the materialized cut.
	if reflect.ValueOf(first).Pointer() != reflect.ValueOf(retained.Events()).Pointer() {
		t.Fatal("leases do not share the materialized events")
	}
	later, err := h.engine.ObserveSession("live-fixed-cut", SessionObservationOptions{ProjectionMode: ProjectionModeNone})
	if err != nil || later.Cursor != 2 || len(later.Events()) != 3 || later.Events()[2].Type != session.EventTurnEnd {
		t.Fatal(later, err)
	}
}

func TestColdObservationPinningSweeps(t *testing.T) {
	newCache := func(t *testing.T, ids ...string) (*harness, func(string) *SessionObservation) {
		t.Helper()
		h := newHarness(t, true, Config{PreparedSessionCacheSize: intp(1)})
		for _, id := range ids {
			h.disk.put(header(id, 1), eventLog(t, id), "r")
		}
		observe := func(id string) *SessionObservation {
			observation, err := h.engine.ObserveSession(session.SessionID(id), SessionObservationOptions{ProjectionMode: ProjectionModeNone})
			if err != nil {
				t.Fatal(err)
			}
			return observation
		}
		return h, observe
	}

	t.Run("keeps pinned entries cached past the capacity", func(t *testing.T) {
		h, observe := newCache(t, "pinned-a", "pinned-b")
		pinnedA := observe("pinned-a")
		pinnedB := observe("pinned-b")
		hitA := observe("pinned-a")
		hitB := observe("pinned-b")
		if h.disk.readCount("pinned-a") != 1 || h.disk.readCount("pinned-b") != 1 {
			t.Fatal(h.disk.readsByID)
		}
		if reflect.ValueOf(hitA.Events()).Pointer() != reflect.ValueOf(pinnedA.Events()).Pointer() ||
			reflect.ValueOf(hitB.Events()).Pointer() != reflect.ValueOf(pinnedB.Events()).Pointer() {
			t.Fatal("cached leases lost their shared cut")
		}
		hitA.Dispose()
		hitB.Dispose()
		pinnedA.Dispose()
		pinnedB.Dispose()
	})

	t.Run("continues evicting past pinned entries to the bound", func(t *testing.T) {
		h, observe := newCache(t, "sweep-a", "sweep-b", "sweep-c")
		pinnedA := observe("sweep-a")
		observe("sweep-b").Dispose()
		observe("sweep-c").Dispose()
		if h.disk.readCount("sweep-a") != 1 || h.disk.readCount("sweep-b") != 1 || h.disk.readCount("sweep-c") != 1 {
			t.Fatal(h.disk.readsByID)
		}
		hitA := observe("sweep-a")
		if h.disk.readCount("sweep-a") != 1 {
			t.Fatal("pinned entry was re-read")
		}
		rereadB := observe("sweep-b")
		if h.disk.readCount("sweep-b") != 2 {
			t.Fatal("evicted entry was served from the cache")
		}
		hitA.Dispose()
		rereadB.Dispose()
		pinnedA.Dispose()
	})

	t.Run("evicts on lease release when pins forced the cache over its bound", func(t *testing.T) {
		h, observe := newCache(t, "release-a", "release-b")
		pinnedA := observe("release-a")
		observe("release-b").Dispose()
		if h.disk.readCount("release-b") != 1 {
			t.Fatal(h.disk.readsByID)
		}
		rereadB := observe("release-b")
		if h.disk.readCount("release-b") != 2 {
			t.Fatal("the just-unpinned entry stayed resident")
		}
		rereadB.Dispose()
		pinnedA.Dispose()
	})

	t.Run("a release sweep keeps evicting while the cache stays over its bound", func(t *testing.T) {
		h, observe := newCache(t, "sweep-release-a", "sweep-release-b", "sweep-release-c")
		pinnedA := observe("sweep-release-a")
		pinnedB := observe("sweep-release-b")
		pinnedC := observe("sweep-release-c")
		pinnedB.Dispose()
		pinnedC.Dispose()
		if h.disk.readCount("sweep-release-b") != 1 {
			t.Fatal(h.disk.readsByID)
		}
		rereadB := observe("sweep-release-b")
		if h.disk.readCount("sweep-release-b") != 2 {
			t.Fatal("the release sweep left an evictable entry resident")
		}
		rereadB.Dispose()
		pinnedA.Dispose()
	})
}

func TestColdObservationPrefersLiveAttachingDuringStat(t *testing.T) {
	h := newHarness(t, true, Config{})
	shared := header("attach-during-stat", 1)
	h.disk.put(shared, eventLog(t, "persisted"), "r")
	h.disk.statHook = func(context.Context, session.SessionID) error {
		h.disk.statHook = nil
		h.live(t, "attach-during-stat", 1, eventLog(t, "live"))
		return nil
	}
	observation, err := h.engine.ObserveSession("attach-during-stat", SessionObservationOptions{ProjectionMode: ProjectionModeNone})
	if err != nil || observation.Source != ObservationLive || observation.Events()[1].Type != session.EventUserMessage {
		t.Fatal(observation, err)
	}
	if h.disk.readCount("attach-during-stat") != 0 {
		t.Fatal("read the stored log despite a live owner")
	}
}

// mismatchedPersistence reports a snapshot under a foreign id.
type mismatchedPersistence struct {
	*memoryPersistence
	reported session.SessionID
}

func (m *mismatchedPersistence) Stat(c context.Context, id session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
	snapshot, err := m.memoryPersistence.Stat(c, id)
	if snapshot != nil {
		snapshot.Header.ID = m.reported
	}
	return snapshot, err
}

func TestObservationMapsHeaderMismatchAndFailures(t *testing.T) {
	t.Run("header id mismatch is a source conflict", func(t *testing.T) {
		h := newHarness(t, false, Config{})
		disk := &mismatchedPersistence{memoryPersistence: newMemoryPersistence(), reported: "other"}
		disk.put(header("shared", 1), eventLog(t, "hello"), "r")
		if _, err := h.root.Provide(persistence.Key, persistence.SessionPersistence(disk)); err != nil {
			t.Fatal(err)
		}
		_, err := h.engine.ObserveSession("shared", SessionObservationOptions{})
		mustCode(t, err, CodeSourceConflict)
	})

	t.Run("stat failure is a persistence failure and stat cancellation is aborted", func(t *testing.T) {
		h := newHarness(t, true, Config{})
		h.disk.put(header("stat-error", 1), eventLog(t, "hello"), "r")
		h.disk.statHook = func(context.Context, session.SessionID) error { return errors.New("stat failed") }
		_, err := h.engine.ObserveSession("stat-error", SessionObservationOptions{})
		mustCode(t, err, CodePersistenceFailed)

		ctx, cancel := context.WithCancelCause(context.Background())
		h.disk.statHook = func(context.Context, session.SessionID) error {
			cancel(errors.New("cancelled during stat"))
			return nil
		}
		_, err = h.engine.ObserveSession("stat-error", SessionObservationOptions{Signal: ctx})
		mustCode(t, err, CodeAborted)
	})

	t.Run("read failure is a persistence failure and read cancellation is aborted", func(t *testing.T) {
		h := newHarness(t, true, Config{})
		h.disk.put(header("read-error", 1), eventLog(t, "hello"), "r")
		h.disk.readHook = func(context.Context) error { return errors.New("read failed") }
		_, err := h.engine.ObserveSession("read-error", SessionObservationOptions{})
		mustCode(t, err, CodePersistenceFailed)

		ctx, cancel := context.WithCancelCause(context.Background())
		h.disk.readHook = func(context.Context) error {
			cancel(errors.New("cancelled during read"))
			return nil
		}
		_, err = h.engine.ObserveSession("read-error", SessionObservationOptions{Signal: ctx})
		mustCode(t, err, CodeAborted)
	})
}
func TestTitleBatchPreservesLiveResultsAcrossPersistenceChanges(t *testing.T) {
	// A live-only batch resolves live titles; a missing id is rejected.
	h := newHarness(t, false, Config{})
	h.live(t, "batch-title-live", 1, ev(t, titleEvent(0, 10, "Live")))
	results, err := h.engine.ReadTitleSnapshots(nil, []session.SessionID{"batch-title-live", "batch-title-live"})
	if err != nil || len(results) != 1 || results[0].Status != StatusFulfilled || results[0].Value.Session.ID != "batch-title-live" {
		t.Fatal(results, err)
	}
	results, err = h.engine.ReadTitleSnapshots(nil, []session.SessionID{"batch-title-live", "batch-title-no-persistence"})
	if err != nil || results[1].Status != StatusRejected {
		t.Fatal(results, err)
	}
	mustCode(t, results[1].Reason, CodeSessionNotFound)
	if _, err := h.engine.ReadTitleSnapshot(nil, "batch-title-no-persistence"); QueryErrorCode(err) != CodeSessionNotFound {
		t.Fatal(err)
	}

	// A live owner attaching during the listing still resolves in one batch.
	mixed := newHarness(t, true, Config{})
	mixed.live(t, "batch-title-mixed-live", 1, ev(t, titleEvent(0, 10, "Mixed")))
	persisted := header("batch-title-persisted", 1)
	mixed.disk.put(persisted, nil, "r")
	var once sync.Once
	mixed.disk.listHook = func(context.Context) error {
		once.Do(func() { mixed.live(t, "batch-title-late", 2, ev(t, titleEvent(0, 20, "Late"))) })
		return nil
	}
	results, err = mixed.engine.ReadTitleSnapshots(nil, []session.SessionID{"batch-title-mixed-live", persisted.ID, "batch-title-late"})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if result.Status != StatusFulfilled {
			t.Fatalf("%+v", results)
		}
	}
	if results[2].Value.Title.Title != "Late" {
		t.Fatal(results[2].Value.Title)
	}

	// A listing failure leaves live results intact and rejects persisted ids.
	failedList := newHarness(t, true, Config{})
	failedList.live(t, "batch-title-list-live", 1, ev(t, titleEvent(0, 10, "Survives")))
	failedList.disk.listErr = errors.New("title listing failed")
	results, err = failedList.engine.ReadTitleSnapshots(nil, []session.SessionID{"batch-title-list-live", "batch-title-no-persistence"})
	if err != nil || results[0].Status != StatusFulfilled || results[1].Status != StatusRejected {
		t.Fatal(results, err)
	}
	mustCode(t, results[1].Reason, CodePersistenceFailed)
}
