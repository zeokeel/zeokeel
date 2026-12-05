// Port of DSH packages/storage/storage-sqlite/tests/sqlite-backend.spec.ts
// (the backend-specific cases; the shared contract is contract_test.go).

package storagesqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"modernc.org/sqlite"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

var specimen = storage.KvUnitDescriptor{Name: "specimen", Version: 1, Tables: []string{"records"}, HasGlobal: true}

func freshDBPath(t *testing.T) string { return filepath.Join(t.TempDir(), "storage.db") }

func backendAt(t *testing.T, path string) *SqliteStorageBackend {
	b := NewSqliteStorageBackend(Config{Path: path})
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func observer(t *testing.T, path string) *database {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d := &database{db: db, conn: conn}
	t.Cleanup(func() { _ = d.close() })
	return d
}

func (d *database) mustExec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := d.conn.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (d *database) intOf(t *testing.T, query string, args ...any) int {
	t.Helper()
	var v int
	if err := d.conn.QueryRowContext(context.Background(), query, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func withExecHook(t *testing.T, hook func(string) error) {
	execHook = hook
	t.Cleanup(func() { execHook = nil })
}

func mutate(unit storage.KvUnit, operation string) error {
	if operation == "putRecord" {
		return unit.PutRecord("records", "new", raw(`{"n":2}`))
	}
	return unit.DeleteRecords("records", []string{"saved", "missing", "saved"})
}

func sqliteCode(err error) int {
	var e *sqlite.Error
	if errors.As(err, &e) {
		return e.Code() & 0xff
	}
	return -1
}

func TestOpensInMemoryDatabase(t *testing.T) {
	b := backendAt(t, ":memory:")
	unit := open(t, b, specimen)
	ok(t, unit.PutRecord("records", "k", raw(`{"n":1}`)))
	if got := tableDump(t, unit, "records"); got != `{"k":{"n":1}}` {
		t.Fatal(got)
	}
}

func TestRestoresBatchDeleteAfterRaise(t *testing.T) {
	for _, action := range []string{"ABORT", "ROLLBACK"} {
		path := freshDBPath(t)
		b := backendAt(t, path)
		unit := open(t, b, specimen)
		ok(t, unit.PutRecord("records", "a", raw(`{"n":1}`)))
		ok(t, unit.PutRecord("records", "b", raw(`{"n":2}`)))
		db := observer(t, path)
		db.mustExec(t, `CREATE TRIGGER block_b BEFORE DELETE ON "u_specimen_records" WHEN old.key = 'b' BEGIN SELECT RAISE(`+action+`, 'blocked'); END`)
		if err := unit.DeleteRecords("records", []string{"a", "b"}); err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Fatal(action, err)
		}
		if got := tableDump(t, unit, "records"); got != `{"a":{"n":1},"b":{"n":2}}` {
			t.Fatal(action, got)
		}
		db.mustExec(t, "DROP TRIGGER block_b")
		ok(t, unit.DeleteRecords("records", []string{"a", "b"}))
		if got := tableDump(t, unit, "records"); got != `{}` {
			t.Fatal(got)
		}
		ok(t, b.Close())
	}
}

func TestUnknownStateWhenRollbackFails(t *testing.T) {
	path := freshDBPath(t)
	b := backendAt(t, path)
	unit := open(t, b, specimen)
	ok(t, unit.PutRecord("records", "a", raw(`{"n":1}`)))
	ok(t, unit.PutRecord("records", "b", raw(`{"n":2}`)))
	db := observer(t, path)
	db.mustExec(t, `CREATE TRIGGER block_b BEFORE DELETE ON "u_specimen_records" WHEN old.key = 'b' BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	withExecHook(t, func(q string) error {
		if q == "ROLLBACK" {
			return errors.New("rollback denied")
		}
		return nil
	})
	expectCode(t, unit.DeleteRecords("records", []string{"a", "b"}), storage.CodeUnknownState)
	expectCode(t, unit.PutRecord("records", "c", raw(`{"n":3}`)), storage.CodeUnknownState)
	_, err := unit.LoadAll()
	expectCode(t, err, storage.CodeUnknownState)
	execHook = nil
	ok(t, unit.Close())
	ok(t, b.Close())
}

func TestBeginFailureLeavesBatchUnapplied(t *testing.T) {
	b := backendAt(t, freshDBPath(t))
	unit := open(t, b, specimen)
	ok(t, unit.PutRecord("records", "a", raw(`{"n":1}`)))
	beginErr := errors.New("begin denied")
	withExecHook(t, func(q string) error {
		if strings.HasPrefix(q, "BEGIN") {
			return beginErr
		}
		return nil
	})
	if err := unit.DeleteRecords("records", []string{"a"}); err != beginErr {
		t.Fatal(err)
	}
	if got := tableDump(t, unit, "records"); got != `{"a":{"n":1}}` {
		t.Fatal(got)
	}
	execHook = nil
	ok(t, unit.DeleteRecords("records", []string{"a"}))
	if got := tableDump(t, unit, "records"); got != `{}` {
		t.Fatal(got)
	}
}

func TestMaterializesStrictTablesAndStampsSchema(t *testing.T) {
	path := freshDBPath(t)
	b := backendAt(t, path)
	ok(t, open(t, b, specimen).PutRecord("records", "k", raw(`{"n":1}`)))
	ok(t, b.Close())
	db := observer(t, path)
	if v := db.intOf(t, "PRAGMA user_version"); v != StorageSqliteSchemaVersion {
		t.Fatal(v)
	}
	var ddl string
	if err := db.conn.QueryRowContext(context.Background(), "SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'u_specimen_records'").Scan(&ddl); err != nil || !strings.Contains(ddl, "STRICT") {
		t.Fatal(ddl, err)
	}
	if v := db.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 1 {
		t.Fatal(v)
	}
}

func TestRejectsMismatchedSchemaVersion(t *testing.T) {
	path := freshDBPath(t)
	db := observer(t, path)
	db.mustExec(t, "PRAGMA user_version = 999")
	ok(t, db.close())
	_, err := backendAt(t, path).KV().Open(specimen)
	expectCode(t, err, storage.CodeVersionMismatch)
}

func TestBusyBeginPreservesStamp(t *testing.T) {
	for _, layout := range []string{"single", "per-record"} {
		for _, operation := range []string{"putRecord", "deleteRecords"} {
			path := freshDBPath(t)
			first := backendAt(t, path)
			ok(t, open(t, first, specimen).PutRecord("records", "saved", raw(`{"n":1}`)))
			ok(t, first.Close())
			obs := observer(t, path)
			b := backendAt(t, path)
			d := with(specimen, 2, 1)
			d.Layout = layout
			unit := open(t, b, d)
			ok(t, unit.DeleteRecord("records", "missing"))
			if v := obs.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 1 {
				t.Fatal(v)
			}
			obs.mustExec(t, "BEGIN IMMEDIATE")
			if err := mutate(unit, operation); sqliteCode(err) != 5 {
				t.Fatal(layout, operation, err)
			}
			if !obs.isTransaction() {
				t.Fatal("observer lost its transaction")
			}
			if v := obs.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 1 {
				t.Fatal(v)
			}
			if got := tableDump(t, unit, "records"); got != `{"saved":{"n":1}}` {
				t.Fatal(got)
			}
			obs.mustExec(t, "ROLLBACK")
			ok(t, mutate(unit, operation))
			if v := obs.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 2 {
				t.Fatal(v)
			}
			want := `{}`
			if operation == "putRecord" {
				want = `{"saved":{"n":1},"new":{"n":2}}`
			}
			if got := tableDump(t, unit, "records"); got != want {
				t.Fatal(got)
			}
			ok(t, b.Close())
			old := backendAt(t, path)
			od := specimen
			od.Layout = layout
			_, err := old.KV().Open(od)
			expectCode(t, err, storage.CodeVersionMismatch)
		}
	}
}

func TestFailedVersionUpdatePreservesDataAndStamp(t *testing.T) {
	for _, action := range []string{"ABORT", "ROLLBACK"} {
		for _, operation := range []string{"putRecord", "deleteRecords"} {
			path := freshDBPath(t)
			first := backendAt(t, path)
			ok(t, open(t, first, specimen).PutRecord("records", "saved", raw(`{"n":1}`)))
			ok(t, first.Close())
			obs := observer(t, path)
			b := backendAt(t, path)
			physical := obs.intOf(t, "PRAGMA user_version")
			obs.mustExec(t, "CREATE TRIGGER reject_unit_version BEFORE UPDATE ON units BEGIN SELECT RAISE("+action+", 'version write failed'); END")
			unit := open(t, b, with(specimen, 2, 1))
			if err := mutate(unit, operation); err == nil || !strings.Contains(err.Error(), "version write failed") {
				t.Fatal(err)
			}
			if v := obs.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 1 {
				t.Fatal(v)
			}
			if got := tableDump(t, unit, "records"); got != `{"saved":{"n":1}}` {
				t.Fatal(got)
			}
			obs.mustExec(t, "DROP TRIGGER reject_unit_version")
			ok(t, mutate(unit, operation))
			if v := obs.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 2 {
				t.Fatal(v)
			}
			if v := obs.intOf(t, "PRAGMA user_version"); v != physical {
				t.Fatal(v)
			}
			ok(t, b.Close())
		}
	}
}

func TestFailedRollbackPoisonsBackend(t *testing.T) {
	for _, operation := range []string{"putRecord", "deleteRecords"} {
		path := freshDBPath(t)
		sibling := specimen
		sibling.Name = "sibling"
		first := backendAt(t, path)
		ok(t, open(t, first, specimen).PutRecord("records", "saved", raw(`{"n":1}`)))
		ok(t, open(t, first, sibling).Close())
		ok(t, first.Close())
		obs := observer(t, path)
		b := backendAt(t, path)
		obs.mustExec(t, "CREATE TRIGGER reject_unit_version BEFORE UPDATE ON units BEGIN SELECT RAISE(ABORT, 'version write failed'); END")
		unit := open(t, b, with(specimen, 2, 1))
		sib := open(t, b, sibling)
		rollbackErr := errors.New("rollback failed")
		withExecHook(t, func(q string) error {
			if q == "ROLLBACK" {
				return rollbackErr
			}
			return nil
		})
		failure := mutate(unit, operation)
		var se *storage.StorageError
		if !errors.As(failure, &se) || se.Code != storage.CodeUnknownState {
			t.Fatal(failure)
		}
		var agg *aggregateError
		if !errors.As(se.Cause, &agg) || len(agg.errs) != 2 || !strings.Contains(agg.errs[0].Error(), "version write failed") || agg.errs[1] != rollbackErr {
			t.Fatal(se.Cause)
		}
		if err := sib.PutRecord("records", "acknowledged", raw(`{"n":3}`)); err != failure {
			t.Fatal(err)
		}
		if _, err := sib.LoadAll(); err != failure {
			t.Fatal(err)
		}
		if _, err := unit.LoadAll(); err != failure {
			t.Fatal(err)
		}
		later := specimen
		later.Name = "later"
		if _, err := b.KV().Open(later); err != failure {
			t.Fatal(err)
		}
		execHook = nil
		ok(t, b.Close())
		if v := obs.intOf(t, "SELECT version FROM units WHERE name = ?", "specimen"); v != 1 {
			t.Fatal(v)
		}
		if v := obs.intOf(t, "SELECT count(*) FROM u_sibling_records"); v != 0 {
			t.Fatal(v)
		}
		if v := obs.intOf(t, "SELECT count(*) FROM u_specimen_records WHERE key = 'saved'"); v != 1 {
			t.Fatal(v)
		}
	}
}

func TestRejectsInvalidNamesAndDoubleOpen(t *testing.T) {
	b := backendAt(t, ":memory:")
	bad := specimen
	bad.Name = "Bad-Name"
	if _, err := b.KV().Open(bad); err == nil || !strings.Contains(err.Error(), "violates /^[a-z][a-z0-9_]*$/") {
		t.Fatal(err)
	}
	bad = specimen
	bad.Tables = []string{"ok", "1bad"}
	if _, err := b.KV().Open(bad); err == nil || !strings.Contains(err.Error(), "violates") {
		t.Fatal(err)
	}
	unit := open(t, b, specimen)
	if _, err := b.KV().Open(specimen); err == nil || !strings.Contains(err.Error(), "already open") {
		t.Fatal(err)
	}
	ok(t, unit.Close())
	again := open(t, b, specimen)
	ok(t, again.PutRecord("records", "k", 1))
	ok(t, b.Close())
	_, err := b.KV().Open(specimen)
	expectCode(t, err, storage.CodeClosed)
}

func TestPrototypePollutingKeys(t *testing.T) {
	b := backendAt(t, ":memory:")
	unit := open(t, b, specimen)
	ok(t, unit.PutRecord("records", "__proto__", raw(`{"evil":true}`)))
	ok(t, unit.PutRecord("records", "constructor", raw(`{"n":1}`)))
	if got := tableDump(t, unit, "records"); got != `{"__proto__":{"evil":true},"constructor":{"n":1}}` {
		t.Fatal(got)
	}
}

func TestFailedMaterializationStaysUnstamped(t *testing.T) {
	path := freshDBPath(t)
	setup := observer(t, path)
	setup.mustExec(t, "CREATE TABLE squatter (x TEXT)")
	setup.mustExec(t, "CREATE INDEX unit_globals ON squatter(x)")
	ok(t, setup.close())
	broken := backendAt(t, path)
	if _, err := broken.KV().Open(specimen); err == nil || !strings.Contains(err.Error(), "already an index") {
		t.Fatal(err)
	}
	ok(t, broken.Close())
	repair := observer(t, path)
	if v := repair.intOf(t, "PRAGMA user_version"); v != 0 {
		t.Fatal(v)
	}
	repair.mustExec(t, "DROP INDEX unit_globals")
	ok(t, repair.close())
	b := backendAt(t, path)
	unit := open(t, b, specimen)
	ok(t, unit.PutRecord("records", "k", raw(`{"n":1}`)))
	if got := tableDump(t, unit, "records"); got != `{"k":{"n":1}}` {
		t.Fatal(got)
	}
}

func TestUnparsableStoredJSONIsMalformed(t *testing.T) {
	for _, slot := range []string{"record", "global"} {
		path := freshDBPath(t)
		b := backendAt(t, path)
		unit := open(t, b, specimen)
		ok(t, unit.PutRecord("records", "good", raw(`{"n":1}`)))
		ok(t, unit.SetGlobal(raw(`{"g":1}`)))
		ok(t, b.Close())
		db := observer(t, path)
		if slot == "record" {
			db.mustExec(t, "UPDATE u_specimen_records SET value = ? WHERE key = ?", "{not json", "good")
		} else {
			db.mustExec(t, "UPDATE unit_globals SET value = ? WHERE unit = ?", "][", "specimen")
		}
		reopened := backendAt(t, path)
		_, err := open(t, reopened, specimen).LoadAll()
		expectCode(t, err, storage.CodeMalformedMedium)
	}
}

func TestUndeclaredGlobalAndTable(t *testing.T) {
	b := backendAt(t, ":memory:")
	d := specimen
	d.HasGlobal = false
	unit := open(t, b, d)
	if err := unit.SetGlobal(raw(`{"g":1}`)); err == nil || !strings.Contains(err.Error(), "declared no global slot") {
		t.Fatal(err)
	}
	if err := unit.PutRecord("undeclared", "k", 1); err == nil || !strings.Contains(err.Error(), "declared no table") {
		t.Fatal(err)
	}
	if s := must[storage.Snapshot](t)(unit.LoadAll()); s.Global != nil {
		t.Fatal(string(s.Global))
	}
}

func TestFailedOpenDoesNotReserveName(t *testing.T) {
	path := freshDBPath(t)
	first := backendAt(t, path)
	ok(t, open(t, first, specimen).Close())
	ok(t, first.Close())
	b := backendAt(t, path)
	_, err := b.KV().Open(with(specimen, 99))
	expectCode(t, err, storage.CodeVersionMismatch)
	ok(t, open(t, b, specimen).Close())
	ok(t, b.Close())
}

func TestFilesystemErrorsPropagate(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not bind on this platform/user")
	}
	dir := t.TempDir()
	ok(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err := backendAt(t, filepath.Join(dir, "storage.db")).KV().Open(specimen)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
}

func TestInvalidFilenameRejectsBeforeOpening(t *testing.T) {
	_, err := backendAt(t, freshDBPath(t)+"\x00invalid").KV().Open(specimen)
	if err == nil || !strings.Contains(err.Error(), "null bytes") {
		t.Fatal(err)
	}
}

func TestPreservesExistingFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	path := freshDBPath(t)
	ok(t, os.WriteFile(path, nil, 0o644))
	b := backendAt(t, path)
	ok(t, open(t, b, specimen).PutRecord("records", "k", 1))
	ok(t, b.Close())
	info, err := os.Stat(path)
	ok(t, err)
	if info.Mode().Perm() != 0o644 {
		t.Fatal(info.Mode())
	}
}

func TestCreatesOwnerOnlyDatabase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	path := filepath.Join(t.TempDir(), "nested", "storage.db")
	b := backendAt(t, path)
	ok(t, open(t, b, specimen).Close())
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		info, err := os.Stat(p)
		ok(t, err)
		if info.Mode().Perm() != want {
			t.Fatal(p, info.Mode())
		}
	}
}

func TestRegistersOnHubAndClosesOnDispose(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(storage.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, map[string]any{"path": ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	hub, _ := root.Get(storage.Key)
	if provided, found := root.Get(storage.BackendServiceKey(BackendName)); !found || provided == nil {
		t.Fatal("backend service not provided")
	}
	backend, err := hub.Backend.Get(BackendName)
	ok(t, err)
	unit := must[storage.KvUnit](t)(backend.KV().Open(specimen))
	ok(t, unit.PutRecord("records", "k", raw(`{"n":1}`)))
	ok(t, fiber.Dispose())
	if names := hub.Backend.Names(); len(names) != 0 {
		t.Fatal(names)
	}
	_, err = backend.KV().Open(specimen)
	expectCode(t, err, storage.CodeClosed)
}
