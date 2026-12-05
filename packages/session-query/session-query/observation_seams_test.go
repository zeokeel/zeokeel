// Port of the two observation.spec.ts cases that need an internal seam:
// "retries the live path when the store rejects preparation for a live owner"
// and "hydrates prepared projections through a mounted projection cache".

package sessionquery

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
)

// TestRetriesTheLivePathWhenTheStoreRejectsPreparationForALiveOwner ports
// "retries the live path when the store rejects preparation for a live owner":
// a racing owner claims the id between the reader's live check and its
// preparation, so the store's preparation throws and the reader prefers the
// fresher live Session.
func TestRetriesTheLivePathWhenTheStoreRejectsPreparationForALiveOwner(t *testing.T) {
	h := newHarness(t, true, Config{})
	h.disk.put(header("prepare-collision", 1), ev(t, userMessage(0, 11, "stale")), "r1")

	original := prepareRestored
	t.Cleanup(func() { prepareRestored = original })
	raced := false
	var raceErr error
	prepareRestored = func(store *session.SessionStore, id session.SessionID, options session.RestoredSessionOptions) (*session.Session, error) {
		if raced {
			return original(store, id, options)
		}
		raced = true
		// The nested create uses the store's real preparation, exactly where
		// DSH's spec creates the racing owner inside its `prepare` spy.
		createdAt := int64(1)
		_, raceErr = store.Create(h.root, id, &session.CreateSessionOptions{
			Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt},
		})
		return nil, fmt.Errorf("session %q already exists", id)
	}

	observation, err := h.engine.ObserveSession("prepare-collision", SessionObservationOptions{ProjectionMode: ProjectionModeNone})
	if err != nil {
		t.Fatal(err)
	}
	if raceErr != nil {
		t.Fatal(raceErr)
	}
	if !raced {
		t.Fatal("the store's preparation was never rejected")
	}
	if observation.Source != ObservationLive {
		t.Fatalf("source = %s", observation.Source)
	}
	if h.disk.reads != 1 {
		t.Fatalf("stored reads = %d", h.disk.reads)
	}
	observation.Dispose()
}

// composedHarness mounts the same engine over an optional real projection
// cache (storage.json + storage domain + session-projection-cache).
func composedHarness(t *testing.T, withCache bool) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must := func(_ *cordis.Fiber, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(root.Plugin(session.Plugin{}, nil))
	must(root.Plugin(sp.Plugin{}, nil))
	if withCache {
		must(root.Plugin(storage.Plugin{}, nil))
		must(root.Plugin(storagejson.Plugin{}, map[string]any{"root": t.TempDir()}))
		must(root.Plugin(storagedomain.Plugin{}, map[string]any{"backend": "json"}))
		must(root.Plugin(&sessionprojectioncache.Plugin{}, map[string]any{
			"writeEveryEvents": float64(200), "writeIntervalMs": float64(60000),
		}))
	}
	h := &harness{root: root, disk: newMemoryPersistence()}
	if _, err := root.Provide(persistence.Key, persistence.SessionPersistence(h.disk)); err != nil {
		t.Fatal(err)
	}
	must(root.Plugin(pluginFunc(func(ctx cordis.Context) error {
		engine, err := NewSessionQueryEngine(ctx, Config{}, nullBackend{})
		if err != nil {
			return err
		}
		h.engine = engine
		return engine.Provide()
	}), nil))
	if h.engine == nil {
		t.Fatal("engine not mounted")
	}
	h.store, _ = root.Get(session.Key)
	return h
}

// TestHydratesPreparedProjectionsThroughTheMountedProjectionCache ports
// "hydrates prepared projections through a mounted projection cache": with the
// real cache service live, a cold observation still hydrates the prepared log
// (the reader takes the cache branch instead of the registry fallback).
func TestHydratesPreparedProjectionsThroughTheMountedProjectionCache(t *testing.T) {
	h := composedHarness(t, true)
	if cache, ok := h.root.Get(sessionprojectioncache.Key); !ok || cache == nil {
		t.Fatal("sessionProjectionCache not live")
	}
	h.disk.put(header("cold-cache", 1), ev(t, userMessage(0, 11, "cached")), "r1")
	observation, err := h.engine.ObserveSession("cold-cache", SessionObservationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if observation.Source != ObservationPrepared || observation.Projections == nil {
		t.Fatalf("%+v", observation)
	}
	if observation.Projections.AsOfSeq != 0 {
		t.Fatalf("asOfSeq = %d", observation.Projections.AsOfSeq)
	}
	if _, ok := observation.Projections.Values["sessionListMetadata"]; !ok {
		t.Fatalf("values = %v", observation.Projections.Values)
	}
	// The same composition without the cache hydrates through the registry, so
	// the mounted and fallback paths agree on the observable projections.
	plain := composedHarness(t, false)
	plain.disk.put(header("cold-cache", 1), ev(t, userMessage(0, 11, "cached")), "r1")
	fallback, err := plain.engine.ObserveSession("cold-cache", SessionObservationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Projections == nil || fallback.Projections.AsOfSeq != observation.Projections.AsOfSeq ||
		len(fallback.Projections.Values) != len(observation.Projections.Values) {
		t.Fatalf("fallback = %+v", fallback.Projections)
	}
	observation.Dispose()
	fallback.Dispose()
}

// TestFoldsAndDiscardsEachCompletedLogBeforeItsWorkerDequeuesAnother ports
// "folds and discards each completed log before its worker dequeues another
// inspection": with four workers and five sessions, the fifth inspection only
// starts after the first one was read, folded and released. (The spec's
// additional guard observes when the retained log is first touched by a lazy
// getter; Go decodes eagerly and keeps no log after the fold, so the read
// ordering is the deterministic half.)
func TestFoldsAndDiscardsEachCompletedLogBeforeItsWorkerDequeuesAnother(t *testing.T) {
	h := newHarness(t, true, Config{PersistedReadConcurrency: intp(4)})
	ids := []session.SessionID{"project-title-0", "project-title-1", "project-title-2", "project-title-3", "project-title-4"}
	for index, id := range ids {
		h.disk.put(header(string(id), int64(index)), ev(t, userMessage(0, 11, "x"), titleEvent(1, 20, "Projected "+string(id))), "r")
	}
	var mu sync.Mutex
	releases := map[session.SessionID]chan struct{}{}
	started := make(chan session.SessionID, len(ids))
	h.disk.readGate = func(id session.SessionID) <-chan struct{} {
		gate := make(chan struct{})
		mu.Lock()
		releases[id] = gate
		mu.Unlock()
		started <- id
		return gate
	}
	release := func(id session.SessionID) {
		t.Helper()
		mu.Lock()
		gate := releases[id]
		mu.Unlock()
		if gate == nil {
			t.Fatalf("inspection %s has not started", id)
		}
		close(gate)
	}
	type outcome struct {
		results []SessionTitleObservationResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, err := h.engine.ReadTitleSnapshots(context.Background(), ids)
		done <- outcome{results, err}
	}()
	// The four workers claim the first four cursor slots, but which goroutine
	// claims which slot is up to the scheduler, so only the set is asserted
	// (DSH's pool starts each slot synchronously, in order).
	await := func(want map[session.SessionID]bool) session.SessionID {
		t.Helper()
		select {
		case got := <-started:
			if !want[got] {
				t.Fatalf("inspection started for %s, want one of %v", got, want)
			}
			return got
		case <-time.After(3 * time.Second):
			t.Fatalf("no inspection started, want one of %v", want)
			return ""
		}
	}
	first := map[session.SessionID]bool{}
	for _, id := range ids[:4] {
		first[id] = true
	}
	for range 4 {
		delete(first, await(first))
	}
	release(ids[0])
	await(map[session.SessionID]bool{ids[4]: true})
	for _, id := range ids[1:] {
		release(id)
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if len(result.results) != len(ids) {
		t.Fatalf("results = %d", len(result.results))
	}
	for index, item := range result.results {
		if item.SessionID != ids[index] || item.Status != StatusFulfilled || item.Value == nil {
			t.Fatalf("result %d = %+v", index, item)
		}
	}
	if h.disk.reads != len(ids) {
		t.Fatalf("reads = %d", h.disk.reads)
	}
}

// TestDrainsStartedTitleInspectionsAfterCancellationWithoutStartingQueuedIDs
// ports "drains started title inspections after cancellation without starting
// queued ids": two workers are blocked in their reads, cancellation settles
// them, and none of the six queued ids is ever inspected.
func TestDrainsStartedTitleInspectionsAfterCancellationWithoutStartingQueuedIDs(t *testing.T) {
	const concurrency = 2
	h := newHarness(t, true, Config{PersistedReadConcurrency: intp(concurrency)})
	ids := make([]session.SessionID, 8)
	for index := range ids {
		ids[index] = session.SessionID(fmt.Sprintf("cancel-queued-title-%d", index))
		h.disk.put(header(string(ids[index]), int64(index)), ev(t, userMessage(0, 11, "x")), "r")
	}
	var mu sync.Mutex
	releases := []chan struct{}{}
	started := make(chan session.SessionID, len(ids))
	h.disk.readGate = func(id session.SessionID) <-chan struct{} {
		gate := make(chan struct{})
		mu.Lock()
		releases = append(releases, gate)
		mu.Unlock()
		started <- id
		return gate
	}
	c, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.engine.ReadTitleSnapshots(c, ids)
		done <- err
	}()
	for range concurrency {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("inspection never started")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the batch did not settle")
	}
	if startedNow := len(started); startedNow != 0 {
		t.Fatalf("%d queued ids were inspected after cancellation", startedNow)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(releases) != concurrency {
		t.Fatalf("%d inspections started, want %d", len(releases), concurrency)
	}
	for _, gate := range releases {
		close(gate)
	}
	if h.disk.reads != concurrency {
		t.Fatalf("reads = %d", h.disk.reads)
	}
}
