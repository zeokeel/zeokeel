// Backfilled cases of DSH
// packages/session-query/session-query-sqlite/tests/sqlite.spec.ts:
// database files, schema compatibility, and plugin initialization failures.

package sessionquerysqlite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

func TestCreatesPersistentRollbackJournalOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollback.db")
	e := mustEnv(t, map[string]any{"path": path, "journalMode": "persist"})
	eq(t, searchIDs(t, e, "needle"), []string{})
	for _, name := range []string{path, path + "-journal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", name, info.Mode().Perm())
		}
	}
	if err := e.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestPreservesExistingDatabaseFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	e := mustEnv(t, map[string]any{"path": path, "journalMode": "delete"})
	eq(t, searchIDs(t, e, "needle"), []string{})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatal(info.Mode().Perm())
	}
	if err := e.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestSurfacesFilesystemFailureWhilePrecreating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.db") + "\x00"
	e, err := newEnv(t, map[string]any{"path": path})
	if err == nil {
		t.Fatal("mount accepted a NUL path")
	}
	// The kernel re-wraps a plugin failure as `plugin failed: <message>`
	// without a cause (see PARITY.md), so assert the message.
	if !strings.Contains(err.Error(), "session-search SQLite index failed to open:") || !strings.Contains(err.Error(), "invalid argument") {
		t.Fatal(err)
	}
	if _, ok := e.root.Get(sq.Key); ok {
		t.Fatal("partial service left behind")
	}
}

func TestResetsRecognizedIncompatibleSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stale.db")
	owner := mustEnv(t, map[string]any{"path": path})
	if err := owner.engine().Close(); err != nil {
		t.Fatal(err)
	}
	if err := owner.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	db, err := openConn(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("PRAGMA user_version = " + itoa(SessionQuerySqliteSchemaVersion-1)); err != nil {
		t.Fatal(err)
	}
	_ = db.close()

	reopened := mustEnv(t, map[string]any{"path": path})
	reopened.live(t, "live", 1, messageEvents(t, "needle"))
	eq(t, searchIDs(t, reopened, "needle"), []string{"live"})
	if err := reopened.engine().Close(); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := openConn(path)
	if err != nil {
		t.Fatal(err)
	}
	version, err := rebuilt.get("PRAGMA user_version")
	if err != nil || version.int("user_version") != SessionQuerySqliteSchemaVersion {
		t.Fatal(version, err)
	}
	_ = rebuilt.close()
}

func TestRefusesUnknownOrForeignTablesWithoutMutating(t *testing.T) {
	dir := t.TempDir()
	// Unknown application id with an unrelated table.
	otherApp := filepath.Join(dir, "other-app.db")
	db, err := openConn(otherApp)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("PRAGMA application_id = 123"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	if _, err := newEnv(t, map[string]any{"path": otherApp}); err == nil {
		t.Fatal("foreign application accepted")
	}

	// A derived index augmented with a foreign table at an unknown version.
	augmented := filepath.Join(dir, "augmented.db")
	owner := mustEnv(t, map[string]any{"path": augmented})
	_ = owner.engine().Close()
	_ = owner.fiber.Dispose()
	db, err = openConn(augmented)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE unrelated(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("INSERT INTO unrelated VALUES ('safe')"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	augmentedEnv, err := newEnv(t, map[string]any{"path": augmented})
	if err == nil {
		t.Fatal("unrecognized derived tables accepted")
	}
	if !strings.Contains(err.Error(), "unrecognized user tables: unrelated") {
		t.Fatal(err)
	}
	if _, ok := augmentedEnv.root.Get(sq.Key); ok {
		t.Fatal("partial service left behind")
	}
	kept, err := openConn(augmented)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := kept.get("SELECT value FROM unrelated")
	if value.str("value") != "safe" {
		t.Fatal(value)
	}
	version, _ := kept.get("PRAGMA user_version")
	if version.int("user_version") != 999 {
		t.Fatal(version)
	}
	_ = kept.close()

	// A derived index at the current version augmented with a foreign table.
	currentAugmented := filepath.Join(dir, "current-augmented.db")
	owner = mustEnv(t, map[string]any{"path": currentAugmented})
	_ = owner.engine().Close()
	_ = owner.fiber.Dispose()
	db, err = openConn(currentAugmented)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE unrelated(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("INSERT INTO unrelated VALUES ('safe')"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	if _, err := newEnv(t, map[string]any{"path": currentAugmented, "journalMode": "delete"}); err == nil {
		t.Fatal("augmented derived index accepted")
	}
	kept, err = openConn(currentAugmented)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = kept.get("SELECT value FROM unrelated")
	if value.str("value") != "safe" {
		t.Fatal(value)
	}
	version, _ = kept.get("PRAGMA user_version")
	if version.int("user_version") != SessionQuerySqliteSchemaVersion {
		t.Fatal(version)
	}
	mode, _ := kept.get("PRAGMA journal_mode")
	if mode.str("journal_mode") != "wal" {
		t.Fatal(mode)
	}
	_ = kept.close()

	// An empty-application database holding a canonical table.
	foreign := filepath.Join(dir, "foreign.db")
	db, err = openConn(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("PRAGMA journal_mode = WAL"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE canonical(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("INSERT INTO canonical VALUES ('safe')"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	if _, err := newEnv(t, map[string]any{"path": foreign, "journalMode": "delete"}); err == nil {
		t.Fatal("foreign table accepted")
	}
	kept, err = openConn(foreign)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = kept.get("SELECT value FROM canonical")
	if value.str("value") != "safe" {
		t.Fatal(value)
	}
	mode, _ = kept.get("PRAGMA journal_mode")
	if mode.str("journal_mode") != "wal" {
		t.Fatal(mode)
	}
	_ = kept.close()

	// A table named like SQLite's own prefix is not a SQLite table.
	wildcard := filepath.Join(dir, "sqlite-wildcard.db")
	db, err = openConn(wildcard)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("PRAGMA journal_mode = WAL"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE sqliteX(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("INSERT INTO sqliteX VALUES ('safe')"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	if _, err := newEnv(t, map[string]any{"path": wildcard, "journalMode": "delete"}); err == nil {
		t.Fatal("sqliteX table accepted")
	}
	kept, err = openConn(wildcard)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = kept.get("SELECT value FROM sqliteX")
	if value.str("value") != "safe" {
		t.Fatal(value)
	}
	application, _ := kept.get("PRAGMA application_id")
	if application.int("application_id") != 0 {
		t.Fatal(application)
	}
	version, _ = kept.get("PRAGMA user_version")
	if version.int("user_version") != 0 {
		t.Fatal(version)
	}
	mode, _ = kept.get("PRAGMA journal_mode")
	if mode.str("journal_mode") != "wal" {
		t.Fatal(mode)
	}
	_ = kept.close()
}

func TestDefersInvalidDatabaseFailureOnlyInFirstSearchMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lazy-invalid.db")
	db, err := openConn(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE canonical(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()

	lazy := mustEnv(t, map[string]any{"path": path, "openAt": "first-search"})
	if lazy.plugin.Engine == nil {
		t.Fatal("first-search mode did not provide the service")
	}
	_, err = lazy.engine().SearchSessions(context.Background(), sq.SessionSearchRequest{Query: "needle"})
	mustCode(t, err, sq.CodeIndexFailed)

	eager, err := newEnv(t, map[string]any{"path": path})
	if err == nil {
		t.Fatal("eager mode accepted an invalid database")
	}
	if !strings.Contains(err.Error(), "is not an empty or recognized derived index") {
		t.Fatal(err)
	}
	if _, ok := eager.root.Get(sq.Key); ok {
		t.Fatal("partial service left behind")
	}
}

func TestNoPersistedServiceIsLeftAfterOpenFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "never-queried.db")
	db, err := openConn(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.exec("CREATE TABLE canonical(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	_ = db.close()
	e, err := newEnv(t, map[string]any{"path": path})
	if err == nil {
		t.Fatal("foreign table accepted")
	}
	if _, ok := e.root.Get(sq.Key); ok {
		t.Fatal("partial session-query service")
	}
	if _, ok := e.root.Get(session.Key); !ok {
		t.Fatal("session store was torn down")
	}
}
