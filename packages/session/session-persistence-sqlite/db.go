// Go-only: the node:sqlite `DatabaseSync` surface the store needs, over one
// modernc.org/sqlite connection. A single *sql.Conn keeps transaction state
// on exactly one SQLite connection, as DatabaseSync does.

package sessionpersistencesqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"

	"modernc.org/sqlite"
)

var bg = context.Background()

// conn is one open SQLite connection (DSH `DatabaseSync`).
type conn struct {
	db   *sql.DB
	conn *sql.Conn
}

// execSeams holds the Go-only test seams standing in for vitest exec spies:
// before refuses before the statement runs, after lets it run and then reports
// a failure (a COMMIT whose outcome is unknown).
//
// They live behind a lock because a store's derived-table rebuild can execute
// statements on its own goroutine: assigning a plain package variable from a
// test raced with those statements under -race (and a hook pair that keeps
// state across the two callbacks, as the unknown-outcome cases do, needs one
// statement's hooks and the statement itself to stay together).
var execSeams struct {
	mu     sync.RWMutex
	before func(query string) error
	after  func(query string) error
	serial sync.Mutex
}

// setExecSeams installs or clears both exec spies as one step; it is the only
// writer of the pair so a background statement never observes half of it.
func setExecSeams(before, after func(query string) error) {
	execSeams.mu.Lock()
	defer execSeams.mu.Unlock()
	execSeams.before, execSeams.after = before, after
}

func execSpies() (before, after func(query string) error) {
	execSeams.mu.RLock()
	defer execSeams.mu.RUnlock()
	return execSeams.before, execSeams.after
}

// dbSeams are Go-only seams standing in for the vitest spies the sqlite specs
// install on `DatabaseSync.prototype.prepare` and `DatabaseSync.prototype.close`:
// a prepared-statement observer (listing query counts) and a replaceable
// connection close (disposal aggregation). Both are nil in production.
var dbSeams struct {
	mu       sync.RWMutex
	prepared func(query string)
	close    func(inner func() error) error
}

// setPreparedSpy installs or clears the prepared-statement observer.
func setPreparedSpy(hook func(query string)) {
	dbSeams.mu.Lock()
	defer dbSeams.mu.Unlock()
	dbSeams.prepared = hook
}

// setCloseSeam installs or clears the connection-close override.
func setCloseSeam(hook func(inner func() error) error) {
	dbSeams.mu.Lock()
	defer dbSeams.mu.Unlock()
	dbSeams.close = hook
}

// querySeams is a Go-only seam standing in for the vitest spies over
// `StatementSync.get`/`all` (structure.spec.ts's `countSqliteReads`): it reports
// each read with the number of rows it returned, so a case can count event-row
// reads and Segment queries. Nil in production.
var querySeams struct {
	mu   sync.RWMutex
	hook func(query string, rows int)
}

// setQuerySeam installs or clears the read observer.
func setQuerySeam(hook func(query string, rows int)) {
	querySeams.mu.Lock()
	defer querySeams.mu.Unlock()
	querySeams.hook = hook
}

func noteQuery(query string, rows int) {
	querySeams.mu.RLock()
	hook := querySeams.hook
	querySeams.mu.RUnlock()
	if hook != nil {
		hook(query, rows)
	}
}

func notePrepared(query string) {
	dbSeams.mu.RLock()
	hook := dbSeams.prepared
	dbSeams.mu.RUnlock()
	if hook != nil {
		hook(query)
	}
}

// openConn opens path with node:sqlite's `timeout` option as busy_timeout.
func openConn(path string, timeoutMs int) (*conn, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	c, err := db.Conn(bg)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	out := &conn{db: db, conn: c}
	if _, err := c.ExecContext(bg, "PRAGMA busy_timeout = "+itoa(timeoutMs)); err != nil {
		_ = out.close()
		return nil, err
	}
	return out, nil
}

func (c *conn) exec(query string, args ...any) (sql.Result, error) {
	before, after := execSpies()
	if before != nil || after != nil {
		// Installed only by tests: keep one statement's hooks and the statement
		// itself from interleaving with another statement's.
		execSeams.serial.Lock()
		defer execSeams.serial.Unlock()
	}
	if before != nil {
		if err := before(query); err != nil {
			return nil, err
		}
	}
	result, err := c.conn.ExecContext(bg, query, args...)
	if after != nil {
		if hookErr := after(query); hookErr != nil {
			return result, hookErr
		}
	}
	return result, err
}

// run executes one prepared-statement text and reports changed rows.
func (c *conn) run(query string, args ...any) (int64, error) {
	result, err := c.conn.ExecContext(bg, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// insert executes one INSERT and returns its rowid.
func (c *conn) insert(query string, args ...any) (int64, error) {
	result, err := c.conn.ExecContext(bg, query, args...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// row is one selected row by column name (StatementSync.get/all shape).
type row map[string]any

// all returns every row of a query.
func (c *conn) all(query string, args ...any) ([]row, error) {
	notePrepared(query)
	rows, err := c.conn.QueryContext(bg, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []row
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		r := row{}
		for i, name := range columns {
			r[name] = values[i]
		}
		out = append(out, r)
	}
	noteQuery(query, len(out))
	return out, rows.Err()
}

// get returns the first row or nil.
func (c *conn) get(query string, args ...any) (row, error) {
	rows, err := c.all(query, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// isTransaction mirrors `DatabaseSync.isTransaction`.
func (c *conn) isTransaction() bool {
	if _, err := c.conn.ExecContext(bg, "BEGIN DEFERRED"); err != nil {
		return strings.Contains(err.Error(), "within a transaction")
	}
	_, _ = c.conn.ExecContext(bg, "ROLLBACK")
	return false
}

func (c *conn) close() error {
	inner := func() error { return errors.Join(c.conn.Close(), c.db.Close()) }
	dbSeams.mu.RLock()
	hook := dbSeams.close
	dbSeams.mu.RUnlock()
	if hook != nil {
		return hook(inner)
	}
	return inner()
}

// sqliteCode returns the primary SQLite result code of err, or -1.
func sqliteCode(err error) int {
	var e *sqlite.Error
	if errors.As(err, &e) {
		return e.Code() & 0xff
	}
	return -1
}

// Typed column readers; STRICT tables guarantee storage classes.
func (r row) int(name string) (int64, bool) {
	v, ok := r[name].(int64)
	return v, ok
}

func (r row) str(name string) (string, bool) {
	switch v := r[name].(type) {
	case string:
		return v, true
	case []byte:
		return string(v), true
	}
	return "", false
}

func (r row) isNull(name string) bool { return r[name] == nil }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
