// Port of DSH session-persistence-sqlite/tests/write-deadline.spec.ts: the live
// batching window keeps its fixed deadline while a preceding commit is still in
// flight, a follow-up batch is scheduled during drain settlement, and an
// immediate close keeps the settlement event that was already published.
//
// DSH needs fake timers and a promise-queue barrier because its caller can read
// `pending`; Go has real timers and a per-handle operation mutex, so the cases
// pin the same contracts by blocking the connection inside its first BEGIN and
// counting committed groups through the statement seams.

package sessionpersistencesqlite

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// writeDeadlineCaseTimeout bounds one case; the batching deadline is 200 ms.
const writeDeadlineCaseTimeout = 10 * time.Second

// commitGate holds the store's first transaction open and counts what ran.
type commitGate struct {
	entered   chan struct{}
	release   chan struct{}
	releaseOn sync.Once
	commits   atomic.Int64
	batches   atomic.Int64
}

// open releases the held transaction.
func (g *commitGate) open() { g.releaseOn.Do(func() { close(g.release) }) }

// installCommitGate blocks the first append group's transaction — at its
// SAVEPOINT batch, which every append group executes and no other transaction
// does — until the case opens it, counts COMMITs and SAVEPOINT batches, and
// lets the case expand the fault injection with one extra pre-statement hook.
//
// Gating on the append group rather than on the first BEGIN matters because a
// derived-table rebuild can start its own empty transaction after a flush: with
// a BEGIN gate the rebuild could take the gate and the case would admit its
// follow-up batch before the group under test had taken anything.
func installCommitGate(t *testing.T, extraBefore func(query string, gate *commitGate) error) *commitGate {
	t.Helper()
	gate := &commitGate{entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	setExecSeams(func(query string) error {
		if query == "SAVEPOINT batch" {
			var held bool
			once.Do(func() { held = true })
			if held {
				close(gate.entered)
				<-gate.release
			}
		}
		if extraBefore != nil {
			if err := extraBefore(query, gate); err != nil {
				return err
			}
		}
		return nil
	}, func(query string) error {
		switch query {
		case "COMMIT":
			gate.commits.Add(1)
		case "SAVEPOINT batch":
			gate.batches.Add(1)
		}
		return nil
	})
	t.Cleanup(func() {
		gate.open()
		setExecSeams(nil, nil)
	})
	return gate
}

// TestFollowUpBatchIsScheduledDuringDrainSettlement pins DSH's "schedules a
// threshold batch during drain settlement": the second wave is admitted while
// the first threshold commit is held, and every event still lands in sequence.
// The failure variant rejects the follow-up group once and proves a later flush
// retries it instead of dropping it.
func TestFollowUpBatchIsScheduledDuringDrainSettlement(t *testing.T) {
	for _, fail := range []bool{false, true} {
		fail := fail
		t.Run(fmt.Sprintf("failure=%t", fail), func(t *testing.T) {
			reported := make(chan error, 1)
			store := newRawStore(t, t.TempDir(), func(options *SqliteStoreOptions) {
				options.Report = func(_ session.SessionID, err error) {
					select {
					case reported <- err:
					default:
					}
				}
			})
			writer, err := store.Create(bg, persistencetest.Meta("settlement", ""), nil)
			must(t, err)
			var rejected atomic.Bool
			gate := installCommitGate(t, func(query string, gate *commitGate) error {
				// Reject the follow-up group's own batch exactly once.
				if !fail || rejected.Load() || query != "SAVEPOINT batch" {
					return nil
				}
				if gate.batches.Load() >= 1 {
					rejected.Store(true)
					return errors.New("follow-up rejected")
				}
				return nil
			})

			for seq := 0; seq < liveWriteBatchMaxEvents; seq++ {
				if err := writer.receive(groupEvent(t, seq)); err != nil {
					t.Fatalf("receive %d: %v", seq, err)
				}
			}
			select {
			case <-gate.entered:
			case <-time.After(writeDeadlineCaseTimeout):
				t.Fatal("the first threshold batch never reached the connection")
			}
			// This wave is admitted while the first commit still owns the connection.
			var wg sync.WaitGroup
			var admissionErr error
			wg.Add(1)
			go func() {
				defer wg.Done()
				for seq := liveWriteBatchMaxEvents; seq < 2*liveWriteBatchMaxEvents; seq++ {
					if err := writer.receive(groupEvent(t, seq)); err != nil {
						admissionErr = err
						return
					}
				}
			}()
			gate.open()
			wg.Wait()
			if admissionErr != nil {
				t.Fatalf("admission: %v", admissionErr)
			}
			if fail {
				// The rejected follow-up settles first; the later flush is a new
				// attempt that retries the retained batch.
				select {
				case err := <-reported:
					if err == nil {
						t.Fatal("the rejected follow-up reported no failure")
					}
				case <-time.After(writeDeadlineCaseTimeout):
					t.Fatal("the rejected follow-up was never reported")
				}
			}
			must(t, writer.Flush(bg))
			want := make([]int, 0, 2*liveWriteBatchMaxEvents)
			for seq := 0; seq < 2*liveWriteBatchMaxEvents; seq++ {
				want = append(want, seq)
			}
			if got := readSeqsSQLite(t, writer); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("stored %d events, want every admitted event in order", len(got))
			}
			must(t, writer.Close())
		})
	}
}

// TestFollowUpWriteStartsAfterItsOwnDeadlineElapsed pins DSH's "starts a
// follow-up write once its own batching deadline elapsed during the preceding
// commit": the deadline does not start a second transaction while the first
// still owns the connection, and the follow-up commits right after it.
func TestFollowUpWriteStartsAfterItsOwnDeadlineElapsed(t *testing.T) {
	store := newRawStore(t, t.TempDir(), nil)
	writer, err := store.Create(bg, persistencetest.Meta("deadline", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	gate := installCommitGate(t, nil)

	// Two events arm the batching deadline; the group then blocks in its transaction.
	must(t, writer.receive(groupEvent(t, 0)))
	must(t, writer.receive(groupEvent(t, 1)))
	select {
	case <-gate.entered:
	case <-time.After(writeDeadlineCaseTimeout):
		t.Fatal("the deadline never started the first commit")
	}
	must(t, writer.receive(groupEvent(t, 2)))
	// The follow-up deadline expires while the first append group still owns the
	// connection; no second append batch may commit yet. Only append groups are
	// counted here: a derived-table rebuild runs on its own goroutine and may
	// commit an empty transaction meanwhile, which DSH's single event loop has
	// no equivalent of.
	time.Sleep(2 * liveWriteBatchMaxDelay)
	if got := gate.batches.Load(); got != 0 {
		t.Fatalf("%d append batches committed while the first was held", got)
	}
	gate.open()
	must(t, writer.drainLive())
	if got := gate.batches.Load(); got != 2 {
		t.Fatalf("committed %d batches, want the deadline batch and its follow-up", got)
	}
	if got := readSeqsSQLite(t, writer); fmt.Sprint(got) != fmt.Sprint([]int{0, 1, 2}) {
		t.Fatalf("history %v, want [0 1 2]", got)
	}
	must(t, writer.Close())
}

// TestImmediateCloseRetainsThePublishedSettlementEvent pins DSH's "retains the
// published settlement event under an immediate-close interleaving": an append
// and a close queued behind the in-flight drain both land, in order.
func TestImmediateCloseRetainsThePublishedSettlementEvent(t *testing.T) {
	store := newRawStore(t, t.TempDir(), nil)
	writer, err := store.Create(bg, persistencetest.Meta("close-settlement", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	gate := installCommitGate(t, nil)

	must(t, writer.receive(groupEvent(t, 0)))
	draining := make(chan error, 1)
	go func() { draining <- writer.drainLive() }()
	select {
	case <-gate.entered:
	case <-time.After(writeDeadlineCaseTimeout):
		t.Fatal("the drain never reached the connection")
	}
	closing := make(chan error, 1)
	go func() {
		// Queue an explicit append behind the in-flight drain, then close.
		if err := writer.Append(bg, []session.SessionEvent{groupEvent(t, 1)}); err != nil {
			closing <- err
			return
		}
		closing <- writer.Close()
	}()
	gate.open()
	if err := <-draining; err != nil {
		t.Fatalf("drain: %v", err)
	}
	if err := <-closing; err != nil {
		t.Fatalf("append and close: %v", err)
	}
	reopened, err := store.Open(bg, "close-settlement", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reopened.Close() }()
	result, err := reopened.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	types := make([]string, len(result.Events))
	for index, event := range result.Events {
		types[index] = event.Type
	}
	if fmt.Sprint(types) != "[turn/start turn/end]" {
		t.Fatalf("events %v, want the start and the settlement end", types)
	}
}
