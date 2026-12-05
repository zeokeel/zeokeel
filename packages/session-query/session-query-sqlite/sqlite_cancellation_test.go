// Backfilled cases of DSH
// packages/session-query/session-query-sqlite/tests/sqlite.spec.ts:
// signal forwarding, cancellation cleanup, and close semantics.

package sessionquerysqlite

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

func TestForwardsOneReconciliationSignalThroughBothSnapshotLists(t *testing.T) {
	for _, scope := range []string{"sessions", "events"} {
		t.Run(scope, func(t *testing.T) {
			p := newTestPersistence()
			p.set(header("signal", 1), messageEvents(t, "signal needle"))
			e := mustEnv(t, memory())
			e.mount(t, p)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var err error
			if scope == "sessions" {
				var page sq.SessionSearchPage[sq.SessionSearchHit]
				page, err = e.engine().SearchSessions(ctx, sq.SessionSearchRequest{Query: "needle"})
				if err == nil && len(page.Items) != 1 {
					t.Fatal(page)
				}
			} else {
				var page sq.SessionEventSearchPage
				page, err = e.engine().SearchEvents(ctx, sq.SessionEventSearchRequest{SessionID: "signal", Query: "needle"})
				if err == nil && len(page.Items) != 1 {
					t.Fatal(page)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(p.listSignals) != 2 || p.listSignals[0] != ctx || p.listSignals[1] != ctx {
				t.Fatalf("list signals %#v", p.listSignals)
			}
			if len(p.readSignals) != 1 || p.readSignals[0] != ctx {
				t.Fatalf("read signals %#v", p.readSignals)
			}
		})
	}
}

func TestStartsNoObservationForPreAbortedSearch(t *testing.T) {
	for _, scope := range []string{"sessions", "events"} {
		t.Run(scope, func(t *testing.T) {
			p := newTestPersistence()
			p.set(header("pre-aborted", 1), messageEvents(t, "needle"))
			e := mustEnv(t, memory())
			e.mount(t, p)
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errors.New("pre-aborted " + scope))
			var err error
			if scope == "sessions" {
				_, err = e.engine().SearchSessions(ctx, sq.SessionSearchRequest{Query: "needle"})
			} else {
				_, err = e.engine().SearchEvents(ctx, sq.SessionEventSearchRequest{SessionID: "pre-aborted", Query: "needle"})
			}
			mustCode(t, err, sq.CodeAborted)
			if len(p.listSignals) != 0 || len(p.readSignals) != 0 {
				t.Fatalf("%d lists, %d reads", len(p.listSignals), len(p.readSignals))
			}
		})
	}
}

func TestAwaitsCooperativeListCancellationBeforeRejecting(t *testing.T) {
	p := newTestPersistence()
	p.set(header("cooperative-list-abort", 1), messageEvents(t, "needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	entered := make(chan struct{})
	abortObserved := make(chan struct{})
	cleanup := make(chan struct{})
	var once sync.Once
	p.listHook = func(ctx context.Context) error {
		once.Do(func() {
			close(entered)
			<-ctx.Done()
			close(abortObserved)
			<-cleanup
		})
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	pending := make(chan error, 1)
	go func() {
		_, err := e.engine().SearchSessions(ctx, sq.SessionSearchRequest{Query: "needle"})
		pending <- err
	}()
	<-entered
	cancel()
	<-abortObserved
	select {
	case err := <-pending:
		t.Fatalf("settled before cleanup: %v", err)
	default:
	}
	if len(p.listSignals) != 1 || len(p.readSignals) != 0 {
		t.Fatalf("%d lists, %d reads", len(p.listSignals), len(p.readSignals))
	}
	close(cleanup)
	mustCode(t, <-pending, sq.CodeAborted)
}

func TestKeepsASecondSearchSerializedWhileAnAbortIgnoringListFinishes(t *testing.T) {
	p := newTestPersistence()
	p.set(header("serialized-list-abort", 1), messageEvents(t, "needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	gate := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	p.listGate = gate
	p.listStarted = func() { once.Do(func() { close(started) }) }

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := e.engine().SearchSessions(ctx, sq.SessionSearchRequest{Query: "needle"})
		first <- err
	}()
	<-started
	second := make(chan error, 1)
	go func() {
		page, err := e.engine().SearchEvents(context.Background(), sq.SessionEventSearchRequest{SessionID: "serialized-list-abort", Query: "needle"})
		if err == nil && len(page.Items) != 1 {
			err = errors.New("expected one hit")
		}
		second <- err
	}()
	cancel()
	// Neither the aborted first search nor the queued second one may run yet.
	select {
	case err := <-first:
		t.Fatalf("first settled early: %v", err)
	default:
	}
	select {
	case err := <-second:
		t.Fatalf("second settled early: %v", err)
	default:
	}
	if len(p.listSignals) != 1 || len(p.readSignals) != 0 {
		t.Fatalf("%d lists, %d reads", len(p.listSignals), len(p.readSignals))
	}
	close(gate)
	mustCode(t, <-first, sq.CodeAborted)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}

func TestAwaitsAnAbortIgnoringInspectionWithoutStartingAnother(t *testing.T) {
	p := newTestPersistence()
	p.set(header("ignored-inspect-first", 1), messageEvents(t, "first needle"))
	p.set(header("ignored-inspect-second", 1), messageEvents(t, "second needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	started := make(chan struct{})
	cleanup := make(chan struct{})
	var once sync.Once
	p.readHook = func(ctx context.Context) error {
		once.Do(func() {
			close(started)
			<-cleanup
		})
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	pending := make(chan error, 1)
	go func() {
		_, err := e.engine().SearchSessions(ctx, sq.SessionSearchRequest{Query: "needle"})
		pending <- err
	}()
	<-started
	cancel()
	select {
	case err := <-pending:
		t.Fatalf("settled early: %v", err)
	default:
	}
	if len(p.listSignals) != 1 {
		t.Fatalf("%d lists", len(p.listSignals))
	}
	if p.readCount("ignored-inspect-first") != 1 || p.readCount("ignored-inspect-second") != 0 {
		t.Fatalf("%v", p.reads)
	}
	close(cleanup)
	mustCode(t, <-pending, sq.CodeAborted)
	if len(p.listSignals) != 1 || p.readCount("ignored-inspect-second") != 0 {
		t.Fatalf("%d lists, %v", len(p.listSignals), p.reads)
	}
}

func TestRejectsQueuedAndFutureWorkWhenCloseWaitsForAnAcceptedSearch(t *testing.T) {
	p := newTestPersistence()
	e := mustEnv(t, memory())
	e.mount(t, p)
	gate := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	p.listGate = gate
	p.listStarted = func() { once.Do(func() { close(started) }) }

	acceptedOutcome := make(chan searchOutcome, 1)
	go func() {
		page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
		acceptedOutcome <- searchOutcome{page: page, err: err}
	}()
	<-started
	queued := make(chan error, 1)
	go func() {
		_, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
		queued <- err
	}()
	closed := make(chan error, 1)
	go func() { closed <- e.engine().Close() }()
	// Wait until close has claimed the closed flag; only then release the
	// accepted operation's listing (DSH calls close synchronously).
	deadline := time.Now().Add(5 * time.Second)
	for !e.engine().isClosed() {
		if time.Now().After(deadline) {
			t.Fatal("close did not claim the engine")
		}
		time.Sleep(time.Millisecond)
	}
	close(gate)

	if outcome := <-acceptedOutcome; outcome.err != nil || len(outcome.page.Items) != 0 {
		t.Fatalf("%+v %v", outcome.page, outcome.err)
	}
	mustCode(t, <-queued, sq.CodeIndexFailed)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	_, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeIndexFailed)
	if err := e.engine().Close(); err != nil {
		t.Fatal(err)
	}
}
