// Port of the DSH session-persistence-sqlite/tests/storage-failures.spec.ts cases
// that need a fault injection the earlier port did not have: a failed writer
// barrier and disposal aggregate, a lease release failure joined into the
// writer's close, a database close failure reported after a clean drain, and a
// failed planner-statistics refresh that does not hide the close.
//
// DSH spies on SessionWriteLease.prototype.release and
// DatabaseSync.prototype.close; the Go peers are setLeaseReleaseSeam and
// setCloseSeam. Statement failures use the real schema's triggers, as the spec
// does.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// failInserts installs a trigger that aborts every event insert on the
// fixture's own connection, as the cases do with a second DatabaseSync.
func failInserts(t *testing.T, path, message string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.Exec("CREATE TRIGGER fail_append BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, '" + message + "'); END")
	must(t, err)
}

// aggregateMembers returns the members of an AggregateError-shaped failure.
func aggregateMembers(t *testing.T, err error) []error {
	t.Helper()
	var aggregate interface{ Unwrap() []error }
	if !errors.As(err, &aggregate) {
		t.Fatalf("failure %v (%T), want an AggregateError", err, err)
	}
	return aggregate.Unwrap()
}

// TestCloseAggregatesDrainAndReleaseFailures pins DSH's "aggregates drain and
// release failures on close": the writer's close reports the failed drain and
// the failed lease release together.
func TestCloseAggregatesDrainAndReleaseFailures(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	failInserts(t, store.Path, "drain failed")
	failure := errors.New("release failed")
	setLeaseReleaseSeam(func(inner func() error) error {
		if err := inner(); err != nil {
			return err
		}
		return failure
	})
	t.Cleanup(func() { setLeaseReleaseSeam(nil) })

	if err := writer.receive(groupEvent(t, 0)); err != nil {
		t.Fatalf("receive: %v", err)
	}
	closeErr := writer.Close()
	members := aggregateMembers(t, closeErr)
	joined := make([]string, len(members))
	for index, member := range members {
		joined[index] = member.Error()
	}
	text := strings.Join(joined, "\n")
	if !strings.Contains(text, "drain failed") {
		t.Fatalf("close failures %q, want the failed drain", text)
	}
	if !strings.Contains(text, "release failed") {
		t.Fatalf("close failures %q, want the failed release", text)
	}
}

// TestCloseReportsADatabaseCloseFailure pins DSH's "reports a database close
// failure after draining and releasing the writer": the writer's own close is
// clean; only the store's disposal reports the connection close.
func TestCloseReportsADatabaseCloseFailure(t *testing.T) {
	root := t.TempDir()
	store := NewSqliteStore(rawStoreOptions(root))
	writer, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	failure := &connectionCloseError{message: "database close failed"}
	setCloseSeam(func(inner func() error) error {
		_ = inner()
		return failure
	})
	t.Cleanup(func() { setCloseSeam(nil) })

	closeErr := store.Close()
	members := aggregateMembers(t, closeErr)
	if len(members) != 1 || !errors.Is(members[0], failure) {
		t.Fatalf("disposal failures %v, want the connection close failure", members)
	}
	if !strings.Contains(closeErr.Error(), "SQLite disposal failed") {
		t.Fatalf("disposal message %q", closeErr.Error())
	}
}

// TestCloseReportsAFailedStatisticsRefresh pins DSH's "reports a failure to
// refresh planner statistics on close without hiding the close".
func TestCloseReportsAFailedStatisticsRefresh(t *testing.T) {
	root := t.TempDir()
	store := NewSqliteStore(rawStoreOptions(root))
	writer, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	failure := errors.New("statistics refresh failed")
	setExecSeams(func(query string) error {
		if strings.Contains(query, "PRAGMA optimize") {
			return failure
		}
		return nil
	}, nil)
	t.Cleanup(func() { setExecSeams(nil, nil) })

	closeErr := store.Close()
	members := aggregateMembers(t, closeErr)
	if len(members) != 1 || !errors.Is(members[0], failure) {
		t.Fatalf("disposal failures %v, want the statistics refresh failure alone", members)
	}
	if !strings.Contains(closeErr.Error(), "SQLite disposal failed") {
		t.Fatalf("disposal message %q", closeErr.Error())
	}
}

// TestProviderAggregatesFlushAndDisposalFailures pins DSH's "aggregates failed
// writer barriers and disposal failures without losing their cause".
func TestStoreAggregatesFlushAndDisposalFailures(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	failInserts(t, root+"/sessions.sqlite", "persistent failure")
	if err := writer.receive(groupEvent(t, 0)); err != nil {
		t.Fatalf("receive: %v", err)
	}

	flushErr := store.Flush(bg)
	if flushErr == nil || !strings.Contains(flushErr.Error(), "SQLite flush failed") {
		t.Fatalf("flush error %v, want the flush aggregate", flushErr)
	}
	if members := aggregateMembers(t, flushErr); len(members) == 0 {
		t.Fatalf("flush aggregate carries no cause")
	}
	disposeErr := store.Close()
	if disposeErr == nil || !strings.Contains(disposeErr.Error(), "SQLite disposal failed") {
		t.Fatalf("disposal error %v, want the disposal aggregate", disposeErr)
	}
	if members := aggregateMembers(t, disposeErr); len(members) == 0 {
		t.Fatalf("disposal aggregate carries no cause")
	}
}

// rawStoreOptions is the Go peer of the spec's `sqliteLogs` fixture defaults.
func rawStoreOptions(root string) SqliteStoreOptions {
	sqlFiles := SqlFiles{}
	return SqliteStoreOptions{
		Path:                 root + "/events.sqlite",
		LegacyRoot:           root,
		Compression:          CompressionNone,
		SQL:                  sqlFiles,
		Derivations:          BuiltinDerivations(sqlFiles),
		Publish:              func(session.SessionID) error { return nil },
		AcquireCreationLease: func(session.SessionHeader) (releaser, error) { return releaseFunc(func() error { return nil }), nil },
		Report:               func(session.SessionID, error) {},
		ReportDerivation:     func(DerivationFailure) {},
		ReportUpgrade:        func(int, int) {},
		ReportSetAside:       func(string, error) {},
		ReportRecovery:       func(string) {},
		ReportArchive:        func(error) {},
	}
}

// connectionCloseError is a coded connection close failure.
type connectionCloseError struct{ message string }

func (e *connectionCloseError) Error() string { return e.message }
func (e *connectionCloseError) Code() string  { return "EIO" }
