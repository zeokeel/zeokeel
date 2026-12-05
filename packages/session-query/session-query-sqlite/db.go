// Go-only: the node:sqlite `DatabaseSync` surface this backend needs, over
// one modernc.org/sqlite connection (one *sql.Conn keeps TEMP tables and
// transaction state on exactly one SQLite connection, as DatabaseSync does).

package sessionquerysqlite

import (
	"context"
	"database/sql"
	"errors"

	_ "modernc.org/sqlite"
)

var bg = context.Background()

type conn struct {
	db   *sql.DB
	conn *sql.Conn
}

func openConn(path string) (*conn, error) {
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
	return &conn{db: db, conn: c}, nil
}

func (c *conn) exec(query string, args ...any) error {
	_, err := c.conn.ExecContext(bg, query, args...)
	return err
}

type row map[string]any

func (c *conn) all(query string, args ...any) ([]row, error) {
	rows, err := c.conn.QueryContext(bg, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []row{}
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
	return out, rows.Err()
}

func (c *conn) get(query string, args ...any) (row, error) {
	rows, err := c.all(query, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (c *conn) close() error { return errors.Join(c.conn.Close(), c.db.Close()) }

func (r row) int(name string) int64 {
	switch v := r[name].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}

func (r row) str(name string) string {
	switch v := r[name].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func (r row) nullableStr(name string) (string, bool) {
	if r[name] == nil {
		return "", false
	}
	return r.str(name), true
}
