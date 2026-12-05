// Port of the two sqlite.spec.ts cases that need an internal seam:
// "uses the reconciled persistence binding through the query boundary" and
// "retries if the persistence binding changes while live sessions are
// observed".

package sessionquerysqlite

import (
	"context"
	"sync"
	"testing"
	"time"

	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// TestUsesTheReconciledPersistenceBindingThroughTheQueryBoundary ports "uses
// the reconciled persistence binding through the query boundary": the source
// unmounts right after reconciliation, and the search still answers from the
// captured binding. The next search has no source and reports absence.
func TestUsesTheReconciledPersistenceBindingThroughTheQueryBoundary(t *testing.T) {
	durable := header("post-reconcile-unmount", 1)
	p := newTestPersistence()
	p.set(durable, messageEvents(t, "durable needle", "durable needle again"))
	e := mustEnv(t, memory("defaultLimit", 1, "maxLimit", 2))
	disposer := e.mount(t, p)

	original := afterReconcile
	t.Cleanup(func() { afterReconcile = original })
	unmounted := false
	afterReconcile = func() {
		if unmounted {
			return
		}
		unmounted = true
		disposer.Dispose()
	}
	limit := 1
	page, err := e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{
		SessionID: durable.ID, Query: "needle", Limit: &limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !unmounted {
		t.Fatal("the seam did not unmount the source")
	}
	if len(page.Items) != 1 || page.Items[0].SessionID != durable.ID || page.NextCursor == "" {
		t.Fatalf("%+v", page)
	}
	afterReconcile = original
	_, err = e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: durable.ID, Query: "needle"})
	mustCode(t, err, sq.CodeSessionNotFound)
}

// TestRetriesWhenThePersistenceBindingChangesWhileLiveSessionsAreObserved
// ports "retries if the persistence binding changes while live sessions are
// observed": the binding identity is replaced during the observation, so the
// attempted batch is discarded and re-observed from the replacement binding.
func TestRetriesWhenThePersistenceBindingChangesWhileLiveSessionsAreObserved(t *testing.T) {
	durable := header("live-boundary-retry", 1)
	p := newTestPersistence()
	p.set(durable, messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	engine := e.engine()

	var mu sync.Mutex
	bumped := false
	p.listHook = func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if bumped {
			return nil
		}
		bumped = true
		binding := engine.currentBinding()
		engine.mu.Lock()
		engine.binding = persistenceBinding{identity: &bindingIdentity{}, service: binding.service}
		engine.mu.Unlock()
		return nil
	}
	page, err := engine.SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	observed := bumped
	mu.Unlock()
	if !observed {
		t.Fatal("the binding was never replaced")
	}
	if len(page.Items) != 1 || page.Items[0].Header.ID != durable.ID {
		t.Fatalf("%+v", page)
	}
	if reads := p.readCount(durable.ID); reads != 2 {
		t.Fatalf("reads = %d, want 2 (the discarded batch and the retry)", reads)
	}
}

// TestChecksCancellationAfterReconciliationBeforeSQLite ports "checks
// cancellation after readiness before reconciliation accesses SQLite" at the
// one deterministic Go boundary: the search is cancelled right after its
// binding is reconciled, before any SQL runs. DSH additionally asserts the
// microtask window inside its `_ensureReady` spy; Go's readiness is a channel
// handshake with an abort check at every step, so that window does not exist.
func TestChecksCancellationAfterReconciliationBeforeSQLite(t *testing.T) {
	durable := header("cancelled-after-reconcile", 1)
	p := newTestPersistence()
	p.set(durable, messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)

	original := afterReconcile
	t.Cleanup(func() { afterReconcile = original })
	c, cancel := context.WithCancel(context.Background())
	afterReconcile = cancel
	_, err := e.engine().SearchSessions(c, sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeAborted)
	afterReconcile = original
	// Reconciliation had already observed the stored log (that read belongs to
	// reconciliation, as in DSH); the cancellation stops the SQL statements.
	if reads := p.readCount(durable.ID); reads != 1 {
		t.Fatalf("reads = %d, want 1", reads)
	}
	// The index itself is untouched: an unaborted search still answers.
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
}

// TestDisposalAwaitsTheOptionalPersistenceQuiescence ports the host behaviour
// of "awaits optional-persistence child-fiber quiescence on disposal": this
// port resolves the optional persistence per call (deviation), so there is no
// child fiber; the equivalent observable is that unmounting the engine waits
// for an in-flight search to settle instead of dropping it.
func TestDisposalAwaitsTheOptionalPersistenceQuiescence(t *testing.T) {
	p := newTestPersistence()
	p.set(header("quiesce", 1), messageEvents(t, "needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	p.listGate = gate
	p.listStarted = func() { started <- struct{}{} }

	done := make(chan error, 1)
	go func() {
		_, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never reached the source")
	}
	disposed := make(chan struct{})
	go func() {
		e.fiber.Dispose()
		close(disposed)
	}()
	select {
	case <-disposed:
		t.Fatal("disposal returned while the source observation was still open")
	case <-time.After(100 * time.Millisecond):
	}
	close(gate)
	select {
	case <-disposed:
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not settle after the search was released")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("search after disposal = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the search did not settle")
	}
}
