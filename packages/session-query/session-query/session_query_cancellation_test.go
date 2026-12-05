// Backfilled cases of DSH
// packages/session-query/session-query/tests/session-query.spec.ts:
// cancellation of listings and exact reads.

package sessionquery

import (
	"context"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func TestSessionListingPreservesExactPreAbortReason(t *testing.T) {
	for _, scope := range []string{"listSessions", "filterSessions"} {
		t.Run(scope, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			h.disk.put(header("persisted", 1), eventLog(t, "hello"), "r")
			reason := errors.New("session listing cancelled before start")
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(reason)
			var err error
			if scope == "listSessions" {
				_, err = h.engine.ListSessions(ctx)
			} else {
				_, err = h.engine.FilterSessions(ctx, nil)
			}
			if !errors.Is(err, reason) {
				t.Fatal(err)
			}
			if len(h.disk.listSignals) != 0 {
				t.Fatal("entered persistence")
			}
		})
	}
}

func TestSessionListingForwardsInFlightCancellationAndWaitsForCleanup(t *testing.T) {
	for _, scope := range []string{"listSessions", "filterSessions"} {
		t.Run(scope, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			h.disk.put(header("persisted", 1), eventLog(t, "hello"), "r")
			started := make(chan struct{})
			abortObserved := make(chan struct{})
			cleanup := make(chan struct{})
			h.disk.listHook = func(c context.Context) error {
				close(started)
				<-c.Done()
				close(abortObserved)
				<-cleanup
				return nil
			}
			reason := errors.New("session listing cancelled in flight")
			ctx, cancel := context.WithCancelCause(context.Background())
			pending := make(chan error, 1)
			go func() {
				var err error
				if scope == "listSessions" {
					_, err = h.engine.ListSessions(ctx)
				} else {
					_, err = h.engine.FilterSessions(ctx, nil)
				}
				pending <- err
			}()
			<-started
			cancel(reason)
			<-abortObserved
			select {
			case err := <-pending:
				t.Fatalf("settled before cleanup: %v", err)
			default:
			}
			if len(h.disk.listSignals) != 1 || h.disk.listSignals[0] != ctx {
				t.Fatalf("%d signals", len(h.disk.listSignals))
			}
			close(cleanup)
			if err := <-pending; !errors.Is(err, reason) {
				t.Fatal(err)
			}
		})
	}
}

func TestSessionListingPreservesCancellationAfterAnIgnoringBackend(t *testing.T) {
	for _, scope := range []string{"listSessions", "filterSessions"} {
		t.Run(scope, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			h.disk.put(header("persisted", 1), eventLog(t, "hello"), "r")
			started := make(chan struct{})
			release := make(chan struct{})
			h.disk.listHook = func(context.Context) error {
				close(started)
				<-release
				return nil
			}
			reason := errors.New("session listing cancelled before persistence returned")
			ctx, cancel := context.WithCancelCause(context.Background())
			pending := make(chan error, 1)
			go func() {
				var err error
				if scope == "listSessions" {
					_, err = h.engine.ListSessions(ctx)
				} else {
					_, err = h.engine.FilterSessions(ctx, nil)
				}
				pending <- err
			}()
			<-started
			cancel(reason)
			close(release)
			if err := <-pending; !errors.Is(err, reason) {
				t.Fatal(err)
			}
			if len(h.disk.listSignals) != 1 {
				t.Fatal(len(h.disk.listSignals))
			}
		})
	}
}

type exactRead struct {
	name     string
	inspects bool
	run      func(*harness, sessionID, context.Context) error
}

type sessionID = session.SessionID

func exactReads() []exactRead {
	return []exactRead{
		{name: "traceSession", run: func(h *harness, id sessionID, ctx context.Context) error {
			_, err := h.engine.TraceSession(ctx, id)
			return err
		}},
		{name: "traceEvent", inspects: true, run: func(h *harness, id sessionID, ctx context.Context) error {
			_, err := h.engine.TraceEvent(ctx, SessionEventTraceRequest{SessionID: id, Seq: 0})
			return err
		}},
		{name: "readEvent", inspects: true, run: func(h *harness, id sessionID, ctx context.Context) error {
			_, err := h.engine.ReadEvent(ctx, SessionEventReadRequest{SessionID: id, Seq: 0})
			return err
		}},
	}
}

func TestExactReadPreservesExactPreAbortReason(t *testing.T) {
	for _, read := range exactReads() {
		t.Run(read.name, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			persisted := header("pre-aborted-exact-read", 1)
			h.disk.put(persisted, eventLog(t, "hello"), "r")
			reason := errors.New("exact read cancelled before start")
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(reason)
			if err := read.run(h, persisted.ID, ctx); !errors.Is(err, reason) {
				t.Fatal(err)
			}
			if len(h.disk.listSignals) != 0 || len(h.disk.readSignals) != 0 {
				t.Fatalf("%d lists %d reads", len(h.disk.listSignals), len(h.disk.readSignals))
			}
		})
	}
}

func TestExactReadForwardsInFlightListCancellationAndWaitsForCleanup(t *testing.T) {
	for _, read := range exactReads() {
		t.Run(read.name, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			persisted := header("cancelled-exact-list", 1)
			h.disk.put(persisted, eventLog(t, "hello"), "r")
			started := make(chan struct{})
			abortObserved := make(chan struct{})
			cleanup := make(chan struct{})
			h.disk.listHook = func(c context.Context) error {
				close(started)
				<-c.Done()
				close(abortObserved)
				<-cleanup
				return nil
			}
			reason := errors.New("exact read list cancelled in flight")
			ctx, cancel := context.WithCancelCause(context.Background())
			pending := make(chan error, 1)
			go func() { pending <- read.run(h, persisted.ID, ctx) }()
			<-started
			cancel(reason)
			<-abortObserved
			select {
			case err := <-pending:
				t.Fatalf("settled before cleanup: %v", err)
			default:
			}
			if len(h.disk.listSignals) != 1 || len(h.disk.readSignals) != 0 {
				t.Fatalf("%d lists %d reads", len(h.disk.listSignals), len(h.disk.readSignals))
			}
			close(cleanup)
			if err := <-pending; !errors.Is(err, reason) {
				t.Fatal(err)
			}
		})
	}
}

func TestExactReadWaitsForAnIgnoringBackendBeforePreservingAbort(t *testing.T) {
	for _, read := range exactReads() {
		t.Run(read.name, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			persisted := header("ignored-exact-signal", 1)
			h.disk.put(persisted, eventLog(t, "hello"), "r")
			started := make(chan struct{})
			release := make(chan struct{})
			if read.inspects {
				h.disk.readHook = func(context.Context) error {
					close(started)
					<-release
					return nil
				}
			} else {
				h.disk.listHook = func(context.Context) error {
					close(started)
					<-release
					return nil
				}
			}
			reason := errors.New("exact read cancelled while backend ignored signal")
			ctx, cancel := context.WithCancelCause(context.Background())
			pending := make(chan error, 1)
			go func() { pending <- read.run(h, persisted.ID, ctx) }()
			<-started
			cancel(reason)
			select {
			case err := <-pending:
				t.Fatalf("settled before the backend returned: %v", err)
			default:
			}
			if len(h.disk.listSignals) != 1 {
				t.Fatalf("%d signals", len(h.disk.listSignals))
			}
			if read.inspects && (len(h.disk.readSignals) != 1 || h.disk.readSignals[0] != ctx) {
				t.Fatalf("read signals %d", len(h.disk.readSignals))
			}
			close(release)
			if err := <-pending; !errors.Is(err, reason) {
				t.Fatal(err)
			}
		})
	}
}

func TestExactReadForwardsInspectionCancellationAndWaitsForCleanup(t *testing.T) {
	for _, read := range exactReads() {
		if !read.inspects {
			continue
		}
		t.Run(read.name, func(t *testing.T) {
			h := newHarness(t, true, Config{})
			persisted := header("cancelled-exact-inspect", 1)
			h.disk.put(persisted, eventLog(t, "hello"), "r")
			started := make(chan struct{})
			abortObserved := make(chan struct{})
			cleanup := make(chan struct{})
			h.disk.readHook = func(c context.Context) error {
				close(started)
				<-c.Done()
				close(abortObserved)
				<-cleanup
				return nil
			}
			reason := errors.New("exact read inspection cancelled in flight")
			ctx, cancel := context.WithCancelCause(context.Background())
			pending := make(chan error, 1)
			go func() { pending <- read.run(h, persisted.ID, ctx) }()
			<-started
			cancel(reason)
			<-abortObserved
			select {
			case err := <-pending:
				t.Fatalf("settled before cleanup: %v", err)
			default:
			}
			if len(h.disk.listSignals) != 1 || len(h.disk.readSignals) != 1 || h.disk.readSignals[0] != ctx {
				t.Fatalf("%d lists %d reads", len(h.disk.listSignals), len(h.disk.readSignals))
			}
			close(cleanup)
			if err := <-pending; !errors.Is(err, reason) {
				t.Fatal(err)
			}
		})
	}
}
