// Port of DSH session-persistence-sqlite/tests/group-commit.spec.ts:
// concurrent checkpoint commits share one transaction per round, an admitted
// batch is never split across groups, a batch that fails on its own terms
// rejects alone, a transaction-ending error rejects the whole group, an
// unknown COMMIT outcome poisons the store, and publication runs per batch.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// newRawStore builds the store directly (DSH's `sqliteLogs` fixture).
func newRawStore(t *testing.T, root string, overrides func(*SqliteStoreOptions)) *SqliteStore {
	t.Helper()
	sql := SqlFiles{}
	options := SqliteStoreOptions{
		Path:                 filepath.Join(root, "sessions.sqlite"),
		LegacyRoot:           root,
		Compression:          CompressionNone,
		SQL:                  sql,
		Derivations:          BuiltinDerivations(sql),
		Publish:              func(session.SessionID) error { return nil },
		AcquireCreationLease: func(session.SessionHeader) (releaser, error) { return releaseFunc(func() error { return nil }), nil },
		Report:               func(session.SessionID, error) {},
		ReportDerivation:     func(DerivationFailure) {},
		ReportUpgrade:        func(int, int) {},
		ReportSetAside:       func(string, error) {},
		ReportRecovery:       func(string) {},
		ReportArchive:        func(error) {},
	}
	if overrides != nil {
		overrides(&options)
	}
	store := NewSqliteStore(options)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func groupEvent(t *testing.T, seq int) session.SessionEvent {
	t.Helper()
	if seq%2 == 0 {
		return persistencetest.Events(t, fmt.Sprintf(`{"type":"turn/start","seq":%d,"time":0,"data":{"turn":%d}}`, seq, seq/2+1))[0]
	}
	return persistencetest.Events(t, fmt.Sprintf(`{"type":"turn/end","seq":%d,"time":0,"data":{"turn":%d,"reason":{"kind":"completed"}}}`, seq, (seq+1)/2))[0]
}

func groupBatch(t *testing.T, count int) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, count)
	for index := range out {
		out[index] = groupEvent(t, index+1)
	}
	return out
}

// pinGroups makes one upcoming group deterministic: the drain keeps polling a
// stable queue until every writer of the round has been admitted (DSH's single
// event-loop yield), and is ungated afterwards.
func pinGroups(t *testing.T, count int) {
	t.Helper()
	taken := false
	appendGroupBarrier = func(queued int) bool {
		if taken || queued >= count {
			taken = true
			return true
		}
		return false
	}
	t.Cleanup(func() { appendGroupBarrier = nil })
}

// commitCounter counts COMMIT statements through the store's exec seam.
func commitCounter(t *testing.T) *int64 {
	t.Helper()
	var commits int64
	setExecSeams(func(query string) error {
		if query == "COMMIT" {
			atomic.AddInt64(&commits, 1)
		}
		return nil
	}, nil)
	t.Cleanup(func() { setExecSeams(nil, nil) })
	return &commits
}

// groupFixture creates writers and appends their initial event.
func groupFixture(t *testing.T, count int, overrides func(*SqliteStoreOptions)) (*SqliteStore, []*SqliteSessionHandle) {
	t.Helper()
	store := newRawStore(t, t.TempDir(), overrides)
	writers := make([]*SqliteSessionHandle, count)
	for index := range writers {
		handle, err := store.Create(bg, persistencetest.Meta(fmt.Sprintf("writer-%d", index), ""), nil)
		must(t, err)
		writers[index] = handle
	}
	var wg sync.WaitGroup
	for _, writer := range writers {
		wg.Add(1)
		go func(writer *SqliteSessionHandle) {
			defer wg.Done()
			if err := writer.Append(bg, []session.SessionEvent{groupEvent(t, 0)}); err != nil {
				t.Errorf("initial append: %v", err)
			}
		}(writer)
	}
	wg.Wait()
	return store, writers
}

// parallel runs fn for every writer concurrently and collects the results.
func parallel(writers int, fn func(index int) error) []error {
	results := make([]error, writers)
	var wg sync.WaitGroup
	for index := 0; index < writers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index] = fn(index)
		}(index)
	}
	wg.Wait()
	return results
}

func readSeqsSQLite(t *testing.T, handle *SqliteSessionHandle) []int {
	t.Helper()
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	seqs := make([]int, len(result.Events))
	for index, event := range result.Events {
		seqs[index] = int(event.Seq)
	}
	return seqs
}

func TestGroupCommitSharesOneCommitPerRound(t *testing.T) {
	store, writers := groupFixture(t, 16, nil)
	commits := commitCounter(t)
	for seq := 1; seq <= 8; seq++ {
		pinGroups(t, len(writers))
		current := seq
		if errs := parallel(len(writers), func(index int) error {
			if err := writers[index].receive(groupEvent(t, current)); err != nil {
				return err
			}
			return writers[index].Flush(bg)
		}); hasFailure(errs) {
			t.Fatalf("round %d: %v", seq, errs)
		}
		if got := atomic.LoadInt64(commits); got != int64(seq) {
			t.Fatalf("round %d committed %d times, want %d", seq, got, seq)
		}
	}
	_ = store
	for index, writer := range writers {
		seqs := readSeqsSQLite(t, writer)
		want := make([]int, 0, 9)
		for seq := 0; seq <= 8; seq++ {
			want = append(want, seq)
		}
		if fmt.Sprint(seqs) != fmt.Sprint(want) {
			t.Fatalf("writer-%d history %v", index, seqs)
		}
	}
}

func TestGroupCommitSequentialSingleWriterCheckpointsSeparately(t *testing.T) {
	_, writers := groupFixture(t, 1, nil)
	commits := commitCounter(t)
	for seq := 1; seq <= 3; seq++ {
		if err := writers[0].receive(groupEvent(t, seq)); err != nil {
			t.Fatal(err)
		}
		if err := writers[0].Flush(bg); err != nil {
			t.Fatal(err)
		}
		if got := atomic.LoadInt64(commits); got != int64(seq) {
			t.Fatalf("checkpoint %d committed %d times, want %d", seq, got, seq)
		}
	}
	if seqs := readSeqsSQLite(t, writers[0]); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1, 2, 3}) {
		t.Fatalf("history %v", seqs)
	}
}

func TestGroupCommitSplitsEventCappedGroupsWithoutSplittingABatch(t *testing.T) {
	for _, sizes := range [][]int{{512, 512, 1}, {1025, 1}} {
		t.Run(fmt.Sprint(sizes), func(t *testing.T) {
			_, writers := groupFixture(t, len(sizes), nil)
			pinGroups(t, len(writers))
			commits := commitCounter(t)
			if errs := parallel(len(writers), func(index int) error {
				return writers[index].Append(bg, groupBatch(t, sizes[index]))
			}); hasFailure(errs) {
				t.Fatalf("%v", errs)
			}
			if got := atomic.LoadInt64(commits); got != 2 {
				t.Fatalf("committed %d times, want 2", got)
			}
			for index, writer := range writers {
				want := []int{0}
				for seq := 1; seq <= sizes[index]; seq++ {
					want = append(want, seq)
				}
				if seqs := readSeqsSQLite(t, writer); fmt.Sprint(seqs) != fmt.Sprint(want) {
					t.Fatalf("writer-%d history %v", index, seqs)
				}
			}
		})
	}
}

func TestGroupCommitRejectsANoncontiguousBatchAndCommitsItsPeer(t *testing.T) {
	_, writers := groupFixture(t, 2, nil)
	pinGroups(t, 2)
	commits := commitCounter(t)
	errs := parallel(2, func(index int) error {
		if index == 0 {
			return writers[0].Append(bg, []session.SessionEvent{groupEvent(t, 2)})
		}
		return writers[1].Append(bg, []session.SessionEvent{groupEvent(t, 1)})
	})
	if errs[0] == nil || errs[1] != nil {
		t.Fatalf("results %v", errs)
	}
	if got := atomic.LoadInt64(commits); got != 1 {
		t.Fatalf("committed %d times, want 1", got)
	}
	if seqs := readSeqsSQLite(t, writers[0]); fmt.Sprint(seqs) != fmt.Sprint([]int{0}) {
		t.Fatalf("refused writer history %v", seqs)
	}
	if seqs := readSeqsSQLite(t, writers[1]); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1}) {
		t.Fatalf("committed writer history %v", seqs)
	}
	// A corrected retry succeeds.
	must(t, writers[0].Append(bg, []session.SessionEvent{groupEvent(t, 1)}))
	if seqs := readSeqsSQLite(t, writers[0]); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1}) {
		t.Fatalf("retried writer history %v", seqs)
	}
}

// trigger installs one DDL statement on the store's own connection.
func trigger(t *testing.T, store *SqliteStore, statement string) {
	t.Helper()
	db, err := store.database()
	must(t, err)
	if _, err := db.exec(statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func refuseBatchTrigger(t *testing.T, store *SqliteStore, verb string) {
	t.Helper()
	trigger(t, store, fmt.Sprintf("CREATE TRIGGER refuse_batch BEFORE INSERT ON events WHEN NEW.segment_id = "+
		"(SELECT head_segment_id FROM sessions WHERE session_id = 'writer-1') BEGIN SELECT RAISE(%s, 'batch refused'); END", verb))
}

func dropTrigger(t *testing.T, store *SqliteStore) {
	t.Helper()
	trigger(t, store, "DROP TRIGGER refuse_batch")
}

// eventCount reads the committed row count through the store's own connection
// when it has one (the committing connection always observes its commit), and
// through a fresh connection otherwise. It works after the store is poisoned.
func eventCount(t *testing.T, store *SqliteStore) int {
	t.Helper()
	store.initMu.Lock()
	db := store.db
	store.initMu.Unlock()
	if db != nil {
		raw, err := db.get("SELECT count(*) AS count FROM events")
		must(t, err)
		count, _ := raw.int("count")
		return int(count)
	}
	fresh, err := sql.Open("sqlite", "file:"+store.Path)
	must(t, err)
	defer fresh.Close()
	fresh.SetMaxOpenConns(1)
	var count int
	must(t, fresh.QueryRow("SELECT count(*) FROM events").Scan(&count))
	return count
}

func TestGroupCommitRollsBackOnlyARefusedLiveBatch(t *testing.T) {
	store, writers := groupFixture(t, 3, nil)
	refuseBatchTrigger(t, store, "ABORT")
	pinGroups(t, 3)
	commits := commitCounter(t)
	errs := parallel(3, func(index int) error {
		if err := writers[index].receive(groupEvent(t, 1)); err != nil {
			return err
		}
		return writers[index].Flush(bg)
	})
	if errs[0] != nil || errs[1] == nil || errs[2] != nil {
		t.Fatalf("results %v", errs)
	}
	if !strings.Contains(errs[1].Error(), "batch refused") {
		t.Fatalf("refusal %v", errs[1])
	}
	if got := atomic.LoadInt64(commits); got != 1 {
		t.Fatalf("committed %d times, want 1", got)
	}
	if count := eventCount(t, store); count != 5 {
		t.Fatalf("event count %d, want 5", count)
	}
	// The refused batch is retained and lands at the next checkpoint.
	dropTrigger(t, store)
	pinGroups(t, 3)
	if errs := parallel(3, func(index int) error { return writers[index].Flush(bg) }); hasFailure(errs) {
		t.Fatalf("retry: %v", errs)
	}
	for _, writer := range writers {
		if seqs := readSeqsSQLite(t, writer); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1}) {
			t.Fatalf("history %v", seqs)
		}
	}
}

func TestGroupCommitRejectsTheWholeGroupAfterTransactionRollback(t *testing.T) {
	store, writers := groupFixture(t, 3, nil)
	refuseBatchTrigger(t, store, "ROLLBACK")
	pinGroups(t, 3)
	commits := commitCounter(t)
	errs := parallel(3, func(index int) error {
		if err := writers[index].receive(groupEvent(t, 1)); err != nil {
			return err
		}
		return writers[index].Flush(bg)
	})
	for index, err := range errs {
		if err == nil || !strings.Contains(err.Error(), "batch refused") {
			t.Fatalf("result %d: %v", index, err)
		}
	}
	if got := atomic.LoadInt64(commits); got != 0 {
		t.Fatalf("committed %d times, want 0", got)
	}
	if count := eventCount(t, store); count != 3 {
		t.Fatalf("event count %d, want 3", count)
	}
	dropTrigger(t, store)
	pinGroups(t, 3)
	if errs := parallel(3, func(index int) error { return writers[index].Flush(bg) }); hasFailure(errs) {
		t.Fatalf("retry: %v", errs)
	}
	for _, writer := range writers {
		if seqs := readSeqsSQLite(t, writer); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1}) {
			t.Fatalf("history %v", seqs)
		}
	}
}

func TestGroupCommitRejectsEveryBatchWhenSavepointRollbackFails(t *testing.T) {
	store, writers := groupFixture(t, 2, nil)
	refuseBatchTrigger(t, store, "ABORT")
	pinGroups(t, 2)
	setExecSeams(func(query string) error {
		if query == "ROLLBACK TO batch; RELEASE batch" {
			return errors.New("savepoint rollback refused")
		}
		return nil
	}, nil)
	t.Cleanup(func() { setExecSeams(nil, nil) })
	errs := parallel(2, func(index int) error {
		return writers[index].Append(bg, []session.SessionEvent{groupEvent(t, 1)})
	})
	for index, err := range errs {
		members, ok := err.(interface{ Unwrap() []error })
		if !ok || len(members.Unwrap()) != 2 {
			t.Fatalf("result %d: %T %v", index, err, err)
		}
		if !strings.Contains(members.Unwrap()[0].Error(), "batch refused") ||
			!strings.Contains(members.Unwrap()[1].Error(), "savepoint rollback refused") {
			t.Fatalf("result %d members %v", index, members.Unwrap())
		}
	}
	if count := eventCount(t, store); count != 2 {
		t.Fatalf("event count %d, want 2", count)
	}
	setExecSeams(nil, nil)
	dropTrigger(t, store)
	pinGroups(t, 2)
	if errs := parallel(2, func(index int) error {
		return writers[index].Append(bg, []session.SessionEvent{groupEvent(t, 1)})
	}); hasFailure(errs) {
		t.Fatalf("retry: %v", errs)
	}
	for _, writer := range writers {
		if seqs := readSeqsSQLite(t, writer); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1}) {
			t.Fatalf("history %v", seqs)
		}
	}
}

func TestGroupCommitUnknownOutcomePoisonsTheStore(t *testing.T) {
	store, writers := groupFixture(t, 3, nil)
	pinGroups(t, 3)
	var committed atomic.Bool
	inGroup := false
	// Refuse only a group commit's COMMIT before it runs (a background rebuild
	// may commit on the same connection too), so the transaction outcome is
	// unknown rather than actually committed.
	setExecSeams(func(query string) error {
		if query == "SAVEPOINT batch" {
			inGroup = true
			return nil
		}
		if query != "COMMIT" {
			return nil
		}
		fail := inGroup && !committed.Load()
		inGroup = false
		if fail {
			committed.Store(true)
			return errors.New("commit result unavailable")
		}
		return nil
	}, nil)
	t.Cleanup(func() { setExecSeams(nil, nil) })
	errs := parallel(3, func(index int) error {
		size := 512
		if index == 2 {
			size = 1
		}
		return writers[index].Append(bg, groupBatch(t, size))
	})
	first := errs[0]
	if first == nil || HarnessCode(first) != "SESSION_STORAGE_UNKNOWN" {
		t.Fatalf("first result %T %v", first, first)
	}
	for index, err := range errs {
		if err == nil || err.Error() != first.Error() || HarnessCode(err) != "SESSION_STORAGE_UNKNOWN" {
			t.Fatalf("result %d: %v", index, err)
		}
	}
	if count := eventCount(t, store); count != 3 {
		t.Fatalf("event count %d, want 3", count)
	}
	for index := range writers {
		id := session.SessionID(fmt.Sprintf("writer-%d", index))
		if _, err := store.Stat(bg, id); err == nil || err.Error() != first.Error() {
			t.Fatalf("stat %s: %v", id, err)
		}
	}
	for index, writer := range writers {
		if err := writer.Flush(bg); err == nil || err.Error() != first.Error() {
			t.Fatalf("flush %d: %v", index, err)
		}
	}
}

func TestGroupCommitPublishesOnlyCommittedBatches(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var hold atomic.Bool
	var once sync.Once
	store, writers := groupFixture(t, 2, func(options *SqliteStoreOptions) {
		options.Publish = func(id session.SessionID) error {
			if hold.Load() && id == "writer-0" {
				once.Do(func() { close(entered) })
				<-release
				return errors.New("publication refused")
			}
			return nil
		}
	})
	hold.Store(true)
	pinGroups(t, 2)
	commits := commitCounter(t)
	first := make(chan error, 1)
	peer := make(chan error, 1)
	go func() { first <- writers[0].Append(bg, []session.SessionEvent{groupEvent(t, 1)}) }()
	go func() { peer <- writers[1].Append(bg, []session.SessionEvent{groupEvent(t, 1)}) }()
	<-entered
	if got := atomic.LoadInt64(commits); got != 1 {
		t.Fatalf("committed %d times, want 1", got)
	}
	// The peer finishes while the other publication is still pending. The wait
	// is groupCommitCaseTimeout, not the coalesce deadline's order: the peer's
	// batch may legitimately sit in a coalesce wait for commitCoalesceMax first.
	select {
	case err := <-peer:
		if err != nil {
			t.Fatalf("peer append: %v", err)
		}
	case <-time.After(groupCommitCaseTimeout):
		t.Fatal("peer did not finish while publication was pending")
	}
	for index := range writers {
		id := session.SessionID(fmt.Sprintf("writer-%d", index))
		snapshot, err := store.Stat(bg, id)
		must(t, err)
		if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 2 {
			t.Fatalf("stat %s: %+v", id, snapshot)
		}
	}
	hold.Store(false)
	close(release)
	var publication error
	select {
	case publication = <-first:
	case <-time.After(groupCommitCaseTimeout):
		t.Fatal("publication refusal never returned")
	}
	if publication == nil || HarnessCode(publication) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("publication refusal %T %v", publication, publication)
	}
	if err := writers[0].Close(); err == nil || HarnessCode(err) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("close after publication refusal: %v", err)
	}
	must(t, writers[1].Append(bg, []session.SessionEvent{groupEvent(t, 2)}))
	if seqs := readSeqsSQLite(t, writers[1]); fmt.Sprint(seqs) != fmt.Sprint([]int{0, 1, 2}) {
		t.Fatalf("peer history %v", seqs)
	}
}

func hasFailure(errs []error) bool {
	for _, err := range errs {
		if err != nil {
			return true
		}
	}
	return false
}
