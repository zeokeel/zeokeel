// Backfilled cases of DSH
// packages/session-query/session-query-sqlite/tests/sqlite.spec.ts:
// reconciliation, source lifecycle, and recovery.

package sessionquerysqlite

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

func TestRefreshesAfterExternalWriterReplacesStoredLog(t *testing.T) {
	p := newTestPersistence()
	p.set(header("repair", 1), messageEvents(t, "before repair"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	eq(t, searchIDs(t, e, "before"), []string{"repair"})
	// An external writer (resume-time torn-tail repair, or another append)
	// replaces the stored log and moves its revision.
	p.set(header("repair", 1), messageEvents(t, "repaired needle"))
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "repaired"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Header.ID != "repair" {
		t.Fatal(page, err)
	}
	if n := p.readCount("repair"); n != 2 {
		t.Fatal(n)
	}
	eq(t, searchIDs(t, e, "repaired"), []string{"repair"})
	if n := p.readCount("repair"); n != 2 {
		t.Fatal(n)
	}
}

func TestRecoversAfterSourceAndSQLiteTransactionFailures(t *testing.T) {
	p := newTestPersistence()
	p.set(header("durable", 1), messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	bg := context.Background()
	p.failure = errors.New("offline")
	_, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodePersistenceFailed)
	p.failure = nil
	if _, err := e.engine().SearchSessions(bg, sq.SessionSearchRequest{Query: "needle"}); err != nil {
		t.Fatal(err)
	}

	live := e.live(t, "live", 1, messageEvents(t, "base"))
	if _, err := e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: live.ID(), Query: "base"}); err != nil {
		t.Fatal(err)
	}
	// A read-only database refuses the reconciliation write.
	if err := e.engine().db.exec("PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := live.Append(session.EventUserMessage, userMessageData(t, "retry needle"), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	_, err = e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: live.ID(), Query: "needle"})
	mustCode(t, err, sq.CodeIndexFailed)
	if err := e.engine().db.exec("PRAGMA query_only = OFF"); err != nil {
		t.Fatal(err)
	}
	// seq 2: one-event seed, end-seed, then the live message.
	page, err := e.engine().SearchEvents(bg, sq.SessionEventSearchRequest{SessionID: live.ID(), Query: "needle"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Seq != 2 {
		t.Fatal(page, err)
	}
}

func userMessageData(t *testing.T, text string) map[string]any {
	t.Helper()
	return map[string]any{
		"id": "u1", "role": "user",
		"content": []any{map[string]any{"type": "text", "text": text}},
		"source":  map[string]any{"kind": "user"},
	}
}

func TestRetriesWhenLiveOwnerAttachesDuringObservation(t *testing.T) {
	p := newTestPersistence()
	e := mustEnv(t, memory())
	e.mount(t, p)
	var once sync.Once
	p.listHook = func(context.Context) error {
		once.Do(func() {
			e.live(t, "attached", 1, messageEvents(t, "attached needle"))
		})
		return nil
	}
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "attached"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Header.ID != "attached" || !page.Items[0].Live {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestPrefersLiveOwnerAttachingDuringPersistedRead(t *testing.T) {
	p := newTestPersistence()
	persistedEvents := messageEvents(t, "persisted needle")
	p.set(header("attach-during-read", 10), persistedEvents)
	e := mustEnv(t, memory())
	e.mount(t, p)
	var once sync.Once
	p.readHook = func(context.Context) error {
		once.Do(func() {
			e.createWithMeta(t, "attach-during-read", messageEvents(t, "live needle"), session.SessionHeaderMeta{Cwd: "/work", CreatedAt: ptr(int64(10))})
		})
		return nil
	}
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "live"})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	if !page.Items[0].Live || !page.Items[0].Persisted || page.Items[0].Header.CreatedAt != 10 {
		t.Fatalf("%+v", page.Items[0])
	}
	// The cold read is observation-only: the stored log is unchanged.
	if len(p.storedEvents("attach-during-read")) != len(persistedEvents) {
		t.Fatal("stored log mutated")
	}
}

func TestRetriesWhenOneLiveOwnerReplacesAnother(t *testing.T) {
	p := newTestPersistence()
	e := mustEnv(t, memory())
	first, err := e.store.Prepare("first", &session.CreateSessionOptions{Seed: messageEvents(t, "first needle"), Meta: &session.SessionHeaderMeta{Cwd: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	detachFirst, err := e.store.Enter(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.Announce(first); err != nil {
		t.Fatal(err)
	}
	e.mount(t, p)
	var once sync.Once
	p.listHook = func(context.Context) error {
		once.Do(func() {
			detachFirst()
			e.live(t, "second", 1, messageEvents(t, "second needle"))
		})
		return nil
	}
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "second"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Header.ID != "second" {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestDiscardsStaleListRejectionWhenPersistenceUnmounts(t *testing.T) {
	p := newTestPersistence()
	p.set(header("racing", 1), messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	unmount := e.mount(t, p)
	gate := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	p.listGate = gate
	p.listStarted = func() { once.Do(func() { close(started) }) }

	search := make(chan searchOutcome, 1)
	go func() {
		page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
		search <- searchOutcome{page: page, err: err}
	}()
	<-started
	unmount.Dispose()
	p.mu.Lock()
	p.failure = errors.New("stale backend rejection")
	p.mu.Unlock()
	close(gate)
	outcome := <-search
	if outcome.err != nil || len(outcome.page.Items) != 0 {
		t.Fatalf("%+v %v", outcome.page, outcome.err)
	}
}

type searchOutcome struct {
	page sq.SessionSearchPage[sq.SessionSearchHit]
	err  error
}

func TestRetriesAgainstReplacementAfterPriorBindingRejects(t *testing.T) {
	prior := newTestPersistence()
	prior.set(header("replacement", 1), messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	unmount := e.mount(t, prior)
	gate := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	prior.listGate = gate
	prior.listStarted = func() { once.Do(func() { close(started) }) }

	search := make(chan searchOutcome, 1)
	go func() {
		page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
		search <- searchOutcome{page: page, err: err}
	}()
	<-started
	unmount.Dispose()
	replacement := newTestPersistence()
	replacement.set(header("replacement", 1), messageEvents(t, "durable needle"))
	e.mount(t, replacement)
	prior.mu.Lock()
	prior.failure = errors.New("stale prior binding")
	prior.mu.Unlock()
	close(gate)
	outcome := <-search
	if outcome.err != nil || len(outcome.page.Items) != 1 {
		t.Fatalf("%+v %v", outcome.page, outcome.err)
	}
}

func TestReloadsReplacementSourceWhenOpaqueRevisionsCollide(t *testing.T) {
	prior := newTestPersistence()
	prior.set(header("colliding-replacement", 1), messageEvents(t, "old content"))
	e := mustEnv(t, memory())
	unmount := e.mount(t, prior)
	eq(t, searchIDs(t, e, "old"), []string{"colliding-replacement"})
	unmount.Dispose()

	replacement := newTestPersistence()
	// The same revision string as prior (both fakes start at test:1).
	replacement.set(header("colliding-replacement", 1), messageEvents(t, "new needle"))
	e.mount(t, replacement)
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "new needle"})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	if n := replacement.readCount("colliding-replacement"); n != 1 {
		t.Fatal(n)
	}
	eq(t, searchIDs(t, e, "old"), []string{})
	if n := replacement.readCount("colliding-replacement"); n != 1 {
		t.Fatal(n)
	}
}

func TestRetriesWhenSourceUnmountsDuringListing(t *testing.T) {
	p := newTestPersistence()
	p.set(header("successful-unmount", 1), messageEvents(t, "durable needle"))
	e := mustEnv(t, memory())
	unmount := e.mount(t, p)
	var lists atomic.Int64
	p.listHook = func(context.Context) error {
		if lists.Add(1) == 2 {
			unmount.Dispose()
		}
		return nil
	}
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("%+v %v", page, err)
	}
	if lists.Load() != 2 {
		t.Fatal(lists.Load())
	}
}

func TestRetriesWhenSnapshotPopulationChanges(t *testing.T) {
	p := newTestPersistence()
	p.set(header("first", 1), messageEvents(t, "first needle"))
	e := mustEnv(t, memory())
	e.mount(t, p)
	var once sync.Once
	p.listHook = func(context.Context) error {
		once.Do(func() { p.set(header("added-during-list", 1), messageEvents(t, "added needle")) })
		return nil
	}
	page, err := e.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	if err != nil || len(page.Items) != 2 {
		t.Fatal(page, err)
	}
	if p.readCount("first") != 2 || p.readCount("added-during-list") != 1 {
		t.Fatal(p.reads)
	}
}

// storedEvents reads one fake entry's events (test-only accessor).
func (p *testPersistence) storedEvents(id session.SessionID) []session.SessionEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry := p.entries[id]
	if entry == nil {
		return nil
	}
	return entry.events
}
