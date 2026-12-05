// Port of DSH packages/storage/storage-sqlite/src/schema.ts.
//
// Schema + open-time helpers for the SQLite storage backend: the physical
// layout version, the database open/configure sequence (permissions, pragmas,
// version stamp/reject), and the unit metadata tables. Unit record tables are
// created per descriptor in unit.go.

package storagesqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // node:sqlite replacement (driver "sqlite")

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// StorageSqliteSchemaVersion is the on-disk physical layout version, stored
// in `PRAGMA user_version`. Orthogonal to each unit's own `version`. Bumped
// only on a breaking change to the table layout; any other stamped version
// rejects — this unreleased format has no migrations.
const StorageSqliteSchemaVersion = 1

// JournalMode is a journal mode the backend runs under: `wal` (default), or
// a rollback-journal mode (`delete`/`truncate`/`persist`) for filesystems
// where WAL's shared-memory files do not work.
type JournalMode string

// Journal modes.
const (
	JournalWAL      JournalMode = "wal"
	JournalDelete   JournalMode = "delete"
	JournalTruncate JournalMode = "truncate"
	JournalPersist  JournalMode = "persist"
)

// database is one open connection: a single *sql.Conn, so transaction state
// lives on exactly one SQLite connection as in node:sqlite's DatabaseSync.
type database struct {
	db   *sql.DB
	conn *sql.Conn
}

// execHook is a Go-only test seam standing in for vitest's
// `vi.spyOn(DatabaseSync.prototype, 'exec')`.
var execHook func(query string) error

func (d *database) exec(query string, args ...any) (sql.Result, error) {
	if hook := execHook; hook != nil {
		if err := hook(query); err != nil {
			return nil, err
		}
	}
	return d.conn.ExecContext(context.Background(), query, args...)
}

// isTransaction mirrors `DatabaseSync.isTransaction`: a BEGIN inside an open
// transaction fails, outside it starts one that is rolled back at once.
func (d *database) isTransaction() bool {
	ctx := context.Background()
	if _, err := d.conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		return strings.Contains(err.Error(), "within a transaction")
	}
	_, _ = d.conn.ExecContext(ctx, "ROLLBACK")
	return false
}

func (d *database) close() error {
	err := d.conn.Close()
	return errors.Join(err, d.db.Close())
}

// createDatabaseFile exclusively creates a missing database file with
// owner-only permissions. Existing files retain their modes, and errors
// other than EEXIST propagate.
func createDatabaseFile(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	return file.Close()
}

// openDatabase opens the database and applies its schema and pragmas.
// Missing directories and database files are created owner-only (`:memory:`
// skips filesystem setup). A zero `user_version` is stamped with
// StorageSqliteSchemaVersion; every other non-current version rejects.
func openDatabase(path string, journalMode JournalMode) (*database, error) {
	actual := path
	if path != ":memory:" {
		if strings.ContainsRune(path, 0) {
			return nil, &fs.PathError{Op: "open", Path: path, Err: errors.New("path must be a string without null bytes")}
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		actual = abs
		if err := os.MkdirAll(filepath.Dir(actual), 0o700); err != nil {
			return nil, err
		}
		if err := createDatabaseFile(actual); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", actual)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	handle := &database{db: db, conn: conn}
	if err := configureDatabase(handle, actual, journalMode); err != nil {
		_ = handle.close()
		return nil, err
	}
	return handle, nil
}

func configureDatabase(db *database, path string, journalMode JournalMode) error {
	if _, err := db.exec("PRAGMA foreign_keys = ON"); err != nil {
		return err
	}
	// The validated union is safe to interpolate into a non-bindable PRAGMA.
	if _, err := db.exec("PRAGMA journal_mode = " + strings.ToUpper(string(journalMode))); err != nil {
		return err
	}
	var onDisk int
	if err := db.conn.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&onDisk); err != nil {
		return err
	}
	if onDisk != 0 && onDisk != StorageSqliteSchemaVersion {
		return storage.NewStorageError(storage.CodeVersionMismatch,
			fmt.Sprintf(`storage database at "%s" has schema version %d, incompatible with this build (%d)`, path, onDisk, StorageSqliteSchemaVersion), nil)
	}
	if _, err := db.exec(`
    CREATE TABLE IF NOT EXISTS units (
      name    TEXT PRIMARY KEY,
      version INTEGER NOT NULL
    ) STRICT
  `); err != nil {
		return err
	}
	if _, err := db.exec(`
    CREATE TABLE IF NOT EXISTS unit_globals (
      unit  TEXT PRIMARY KEY REFERENCES units(name),
      value TEXT NOT NULL
    ) STRICT
  `); err != nil {
		return err
	}
	if onDisk == 0 {
		// Stamp fresh databases LAST: the stamp asserts the layout is complete,
		// so a failure above must leave the medium unstamped.
		if _, err := db.exec(fmt.Sprintf("PRAGMA user_version = %d", StorageSqliteSchemaVersion)); err != nil {
			return err
		}
	}
	return nil
}

// recordTableName is the physical table name for one unit table. Both
// segments are validated against UnitNameRE before reaching this.
func recordTableName(unit, table string) string {
	return "u_" + unit + "_" + table
}
