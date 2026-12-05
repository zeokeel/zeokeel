// Port of DSH packages/storage/storage-sqlite/src/unit.ts.
//
// One opened SQLite KV unit: prepared per-table statements over the
// `u_<unit>_<table>` record tables plus this unit's row in the shared
// `unit_globals` table. The first mutation of an accepted older version
// commits its data and current version stamp in one transaction. Batch
// deletes also use one transaction; other writes remain single statements.
// Write ordering belongs to the caller per the KV contract.

package storagesqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

var bg = context.Background()

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// tableStatements are the prepared statements for one declared table.
type tableStatements struct {
	upsert    *sql.Stmt
	remove    *sql.Stmt
	selectAll *sql.Stmt
}

// sqliteKvUnit is the SQLite KvUnit. Values are stored as JSON text in the
// `value` column.
type sqliteKvUnit struct {
	backend           *SqliteStorageBackend
	descriptor        storage.KvUnitDescriptor
	tables            map[string]tableStatements
	order             []string
	globalUpsert      *sql.Stmt
	globalSelect      *sql.Stmt
	needsVersionStamp bool
	closed            bool
}

func newSqliteKvUnit(backend *SqliteStorageBackend, descriptor storage.KvUnitDescriptor, storedVersion int) (*sqliteKvUnit, error) {
	conn := backend.db.conn
	unit := &sqliteKvUnit{backend: backend, descriptor: descriptor, tables: map[string]tableStatements{},
		needsVersionStamp: storedVersion != descriptor.Version}
	prepare := func(query string) (*sql.Stmt, error) { return conn.PrepareContext(bg, query) }
	for _, table := range descriptor.Tables {
		physical := recordTableName(descriptor.Name, table)
		upsert, err := prepare(`INSERT INTO "` + physical + `" (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
		if err != nil {
			return nil, err
		}
		remove, err := prepare(`DELETE FROM "` + physical + `" WHERE key = ?`)
		if err != nil {
			return nil, err
		}
		selectAll, err := prepare(`SELECT key, value FROM "` + physical + `"`)
		if err != nil {
			return nil, err
		}
		if _, ok := unit.tables[table]; !ok {
			unit.order = append(unit.order, table)
		}
		unit.tables[table] = tableStatements{upsert: upsert, remove: remove, selectAll: selectAll}
	}
	if descriptor.HasGlobal {
		var err error
		if unit.globalUpsert, err = prepare("INSERT INTO unit_globals (unit, value) VALUES (?, ?) ON CONFLICT(unit) DO UPDATE SET value = excluded.value"); err != nil {
			return nil, err
		}
		if unit.globalSelect, err = prepare("SELECT value FROM unit_globals WHERE unit = ?"); err != nil {
			return nil, err
		}
	}
	return unit, nil
}

// LoadAll implements storage.KvUnit.
func (u *sqliteKvUnit) LoadAll() (storage.Snapshot, error) {
	var snapshot storage.Snapshot
	err := u.settle(func() error {
		tables := map[string][]storage.Entry{}
		for _, name := range u.order {
			rows, err := u.tables[name].selectAll.QueryContext(bg)
			if err != nil {
				return err
			}
			var entries []storage.Entry
			for rows.Next() {
				var key, value string
				if err := rows.Scan(&key, &value); err != nil {
					rows.Close()
					return err
				}
				parsed, err := u.parseValue(value, fmt.Sprintf("table '%s' key '%s'", name, key))
				if err != nil {
					rows.Close()
					return err
				}
				entries = append(entries, storage.Entry{Key: key, Value: parsed})
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
			// Records land in JS own-key order (DSH builds a null-prototype object).
			tables[name] = storage.OrderEntries(entries)
		}
		snapshot.Tables = tables
		if u.globalSelect != nil {
			var value string
			if err := u.globalSelect.QueryRowContext(bg, u.descriptor.Name).Scan(&value); err != nil {
				if !isNoRows(err) {
					return err
				}
			} else {
				parsed, err := u.parseValue(value, "global slot")
				if err != nil {
					return err
				}
				snapshot.Global = parsed
			}
		}
		return nil
	})
	if err != nil {
		return storage.Snapshot{}, err
	}
	return snapshot, nil
}

// parseValue parses one stored value column (JSON.parse), mapping bad JSON
// to `malformed-medium`.
func (u *sqliteKvUnit) parseValue(text, slot string) ([]byte, error) {
	parsed, err := storage.ParseJSON([]byte(text))
	if err != nil {
		return nil, storage.NewStorageError(storage.CodeMalformedMedium,
			fmt.Sprintf("kv unit '%s' holds unparsable JSON at %s", u.descriptor.Name, slot), err)
	}
	return []byte(storage.Stringify(parsed, "")), nil
}

// PutRecord implements storage.KvUnit.
func (u *sqliteKvUnit) PutRecord(table, key string, value any) error {
	return u.settle(func() error {
		statements, err := u.statementsFor(table)
		if err != nil {
			return err
		}
		text, err := storage.Normalize(value)
		if err != nil {
			return err
		}
		return u.write(func() (int64, error) { return changes(statements.upsert.ExecContext(bg, key, string(text))) }, false)
	})
}

// DeleteRecord implements storage.KvUnit.
func (u *sqliteKvUnit) DeleteRecord(table, key string) error {
	return u.settle(func() error {
		statements, err := u.statementsFor(table)
		if err != nil {
			return err
		}
		return u.write(func() (int64, error) { return changes(statements.remove.ExecContext(bg, key)) }, false)
	})
}

// DeleteRecords implements storage.KvUnit.
func (u *sqliteKvUnit) DeleteRecords(table string, keys []string) error {
	return u.settle(func() error {
		statements, err := u.statementsFor(table)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}
		return u.write(func() (int64, error) {
			var total int64
			seen := map[string]bool{}
			for _, key := range keys {
				if seen[key] {
					continue
				}
				seen[key] = true
				n, err := changes(statements.remove.ExecContext(bg, key))
				if err != nil {
					return 0, err
				}
				total += n
			}
			return total, nil
		}, true)
	})
}

// SetGlobal implements storage.KvUnit.
func (u *sqliteKvUnit) SetGlobal(value any) error {
	return u.settle(func() error {
		if u.globalUpsert == nil {
			return fmt.Errorf("kv unit '%s' declared no global slot", u.descriptor.Name)
		}
		text, err := storage.Normalize(value)
		if err != nil {
			return err
		}
		return u.write(func() (int64, error) {
			return changes(u.globalUpsert.ExecContext(bg, u.descriptor.Name, string(text)))
		}, false)
	})
}

func changes(result sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// aggregateError mirrors JS AggregateError: errors plus a leading cause.
type aggregateError struct {
	message string
	errs    []error
}

func (e *aggregateError) Error() string { return e.message }

// Name is the JS error name.
func (*aggregateError) Name() string { return "AggregateError" }

// Unwrap exposes every aggregated error.
func (e *aggregateError) Unwrap() []error { return e.errs }

// write commits batches and version updates atomically; missing-key deletes
// leave the stamp unchanged.
func (u *sqliteKvUnit) write(operation func() (int64, error), transactional bool) error {
	db := u.backend.db
	if !u.needsVersionStamp && !transactional {
		_, err := operation()
		return err
	}
	if _, err := db.exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	changed := false
	err := func() error {
		n, err := operation()
		if err != nil {
			return err
		}
		changed = n > 0
		if u.needsVersionStamp && changed {
			if _, err := db.exec("UPDATE units SET version = ? WHERE name = ?", u.descriptor.Version, u.descriptor.Name); err != nil {
				return err
			}
		}
		_, err = db.exec("COMMIT")
		return err
	}()
	if err == nil {
		if changed {
			u.needsVersionStamp = false
		}
		return nil
	}
	if db.isTransaction() {
		if _, rollbackErr := db.exec("ROLLBACK"); rollbackErr != nil {
			failure := storage.NewStorageError(storage.CodeUnknownState,
				fmt.Sprintf("kv unit '%s' write and rollback failed; the backend is unusable and must be closed and reopened", u.descriptor.Name),
				&aggregateError{message: "write and rollback failed", errs: []error{err, rollbackErr}})
			u.backend.failure = failure
			return failure
		}
	}
	return err
}

// Close implements storage.KvUnit. Idempotent.
func (u *sqliteKvUnit) Close() error {
	u.backend.mu.Lock()
	defer u.backend.mu.Unlock()
	u.closeLocked()
	return nil
}

func (u *sqliteKvUnit) closeLocked() {
	if u.closed {
		return
	}
	u.closed = true
	if current, ok := u.backend.units[u.descriptor.Name]; ok && current == u {
		delete(u.backend.units, u.descriptor.Name)
	}
}

// settle runs one primitive behind the closed guard and the backend lock.
func (u *sqliteKvUnit) settle(operation func() error) error {
	u.backend.mu.Lock()
	defer u.backend.mu.Unlock()
	if u.closed {
		return storage.NewStorageError(storage.CodeClosed, fmt.Sprintf("kv unit '%s' is closed", u.descriptor.Name), nil)
	}
	if err := u.backend.ensureUsable(); err != nil {
		return err
	}
	return operation()
}

func (u *sqliteKvUnit) statementsFor(table string) (tableStatements, error) {
	statements, ok := u.tables[table]
	if !ok {
		return tableStatements{}, fmt.Errorf("kv unit '%s' declared no table '%s'", u.descriptor.Name, table)
	}
	return statements, nil
}
