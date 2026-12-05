// Port of DSH packages/session-query/session-query-sqlite/src/schema.ts:
// SQLite schema for the disposable session full-text read model.

package sessionquerysqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// SessionQuerySqliteSchemaVersion is the current derived-index schema
// version. Incompatible versions reset in place.
const SessionQuerySqliteSchemaVersion = 8

// SessionQuerySqliteApplicationID is the SQLite application id protecting
// unrelated databases from derived resets.
const SessionQuerySqliteApplicationID = 0x44534851

// JournalMode is a supported SQLite journal mode.
type JournalMode = string

var derivedUserTables = map[string]bool{
	"search_state":           true,
	"persisted_sessions":     true,
	"persisted_docs":         true,
	"persisted_docs_data":    true,
	"persisted_docs_idx":     true,
	"persisted_docs_content": true,
	"persisted_docs_docsize": true,
	"persisted_docs_config":  true,
}

// createDatabaseFile exclusively creates a missing database file with
// owner-only permissions; existing files retain their modes.
func createDatabaseFile(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	return file.Close()
}

// openSearchDatabase opens, validates, and initializes persistent and
// connection-local schemas. path is a dedicated derived-index path or
// `:memory:`; missing filesystem paths are created owner-only.
func openSearchDatabase(path string, journalMode JournalMode) (*conn, error) {
	actual := path
	if actual != ":memory:" {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		actual = absolute
		if err := os.MkdirAll(filepath.Dir(actual), 0o700); err != nil {
			return nil, err
		}
		if err := createDatabaseFile(actual); err != nil {
			return nil, err
		}
	}
	db, err := openConn(actual)
	if err != nil {
		return nil, err
	}
	if err := initializeSearchDatabase(db, actual, journalMode); err != nil {
		_ = db.close()
		return nil, err
	}
	return db, nil
}

func initializeSearchDatabase(db *conn, actual string, journalMode JournalMode) error {
	application, err := db.get("PRAGMA application_id")
	if err != nil {
		return err
	}
	version, err := db.get("PRAGMA user_version")
	if err != nil {
		return err
	}
	applicationID, userVersion := application.int("application_id"), version.int("user_version")
	userTables, err := listUserTables(db)
	if err != nil {
		return err
	}
	if applicationID != 0 && applicationID != SessionQuerySqliteApplicationID {
		return fmt.Errorf("session-search database at \"%s\" belongs to another application", actual)
	}
	if applicationID == 0 && len(userTables) > 0 {
		return fmt.Errorf("session-search database at \"%s\" is not an empty or recognized derived index", actual)
	}
	if applicationID == SessionQuerySqliteApplicationID {
		if err := assertDerivedUserTables(actual, userTables); err != nil {
			return err
		}
		if userVersion != SessionQuerySqliteSchemaVersion {
			if err := resetDerivedSchema(db, userTables); err != nil {
				return err
			}
		}
	}
	// Apply mutating pragmas only after refusing foreign or canonical files.
	// journalMode is a validated closed union, not caller-controlled SQL.
	if err := db.exec("PRAGMA journal_mode = " + strings.ToUpper(journalMode)); err != nil {
		return err
	}
	if err := ensurePersistentSchema(db); err != nil {
		return err
	}
	return ensureTemporarySchema(db)
}

func listUserTables(db *conn) ([]string, error) {
	rows, err := db.all("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT GLOB 'sqlite_*' ORDER BY name")
	if err != nil {
		return nil, err
	}
	names := make([]string, len(rows))
	for i, r := range rows {
		names[i] = r.str("name")
	}
	return names, nil
}

func assertDerivedUserTables(path string, userTables []string) error {
	unknown := []string{}
	for _, name := range userTables {
		if !derivedUserTables[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("session-search database at \"%s\" has unrecognized user tables: %s", path, strings.Join(unknown, ", "))
	}
	return nil
}

func resetDerivedSchema(db *conn, userTables []string) error {
	for _, name := range userTables {
		if err := db.exec("DROP TABLE IF EXISTS " + quoteIdentifier(name)); err != nil {
			return err
		}
	}
	return db.exec("PRAGMA user_version = 0")
}

func ensurePersistentSchema(db *conn) error {
	for _, statement := range []string{
		"PRAGMA application_id = " + strconv.Itoa(SessionQuerySqliteApplicationID),
		`
    CREATE TABLE IF NOT EXISTS search_state (
      singleton         INTEGER PRIMARY KEY CHECK (singleton = 1),
      global_generation INTEGER NOT NULL
    ) STRICT
  `,
		"INSERT OR IGNORE INTO search_state (singleton, global_generation) VALUES (1, 0)",
		`
    CREATE TABLE IF NOT EXISTS persisted_sessions (
      id             TEXT PRIMARY KEY,
      version        INTEGER NOT NULL,
      created_at     INTEGER NOT NULL,
      cwd            TEXT,
      parent_session TEXT,
      seed_length    INTEGER,
      delegation_depth INTEGER,
      agent_preset  TEXT,
      revision       TEXT NOT NULL,
      generation     INTEGER NOT NULL
    ) STRICT
  `,
		`
    CREATE VIRTUAL TABLE IF NOT EXISTS persisted_docs USING fts5(
      text,
      session_id UNINDEXED,
      seq UNINDEXED,
      type UNINDEXED,
      time UNINDEXED,
      surface UNINDEXED,
      codepoint_length UNINDEXED,
      tokenize = 'unicode61'
    )
  `,
		"PRAGMA user_version = " + strconv.Itoa(SessionQuerySqliteSchemaVersion),
	} {
		if err := db.exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func ensureTemporarySchema(db *conn) error {
	for _, statement := range []string{`
    CREATE TEMP TABLE IF NOT EXISTS live_sessions (
      id             TEXT PRIMARY KEY,
      version        INTEGER NOT NULL,
      created_at     INTEGER NOT NULL,
      cwd            TEXT,
      parent_session TEXT,
      seed_length    INTEGER,
      delegation_depth INTEGER,
      agent_preset  TEXT,
      fingerprint    TEXT NOT NULL,
      persisted      INTEGER NOT NULL CHECK (persisted IN (0, 1)),
      generation     INTEGER NOT NULL
    ) STRICT
  `, `
    CREATE VIRTUAL TABLE IF NOT EXISTS temp.live_docs USING fts5(
      text,
      session_id UNINDEXED,
      seq UNINDEXED,
      type UNINDEXED,
      time UNINDEXED,
      surface UNINDEXED,
      codepoint_length UNINDEXED,
      tokenize = 'unicode61'
    )
  `} {
		if err := db.exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
