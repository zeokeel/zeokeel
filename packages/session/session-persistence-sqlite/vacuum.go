// Port of DSH packages/session/session-persistence-sqlite/src/vacuum.ts and
// src/worker.ts.
//
// Explicit SQLite compaction on a separate connection. DSH runs it in a
// worker thread so the Host event loop stays free; Go runs it on its own
// connection in the calling goroutine, which blocks only that caller.

package sessionpersistencesqlite

import (
	"errors"
	"os"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SessionStorageCompaction is the byte measurement of one compaction run.
type SessionStorageCompaction struct {
	// BeforeBytes is the database plus WAL bytes before compaction.
	BeforeBytes int64 `json:"beforeBytes"`
	// AfterBytes is the database plus WAL bytes after compaction.
	AfterBytes int64 `json:"afterBytes"`
	// CheckpointPending: the rewrite succeeded while an active reader
	// prevented final journal truncation.
	CheckpointPending bool `json:"checkpointPending"`
}

const compactionBusyTimeoutMs = 1000

// databaseStorageBytes measures the main file plus any active WAL file.
func databaseStorageBytes(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	size := info.Size()
	if wal, err := os.Stat(path + "-wal"); err == nil {
		size += wal.Size()
	}
	return size, nil
}

// compactionResponse mirrors the worker's structured reply.
type compactionResponse struct {
	status  string // done | locked | failed
	result  SessionStorageCompaction
	message string
}

// runCompaction executes one rewrite and WAL checkpoint on an isolated
// connection.
func runCompaction(path string, sql SqlFiles) compactionResponse {
	response, err := func() (compactionResponse, error) {
		identity, err := os.Stat(path)
		if err != nil {
			return compactionResponse{}, err
		}
		before, err := databaseStorageBytes(path)
		if err != nil {
			return compactionResponse{}, err
		}
		db, err := openConn(path, compactionBusyTimeoutMs)
		if err != nil {
			return compactionResponse{}, err
		}
		defer db.close()
		opened, err := os.Stat(path)
		if err != nil {
			return compactionResponse{}, err
		}
		app, err := db.get("PRAGMA application_id")
		if err != nil {
			return compactionResponse{}, err
		}
		version, err := db.get("PRAGMA user_version")
		if err != nil {
			return compactionResponse{}, err
		}
		appID, _ := app.int("application_id")
		userVersion, _ := version.int("user_version")
		if !os.SameFile(identity, opened) || appID != ApplicationID || userVersion != SchemaVersion {
			return compactionResponse{}, errors.New("Database identity changed before compaction")
		}
		if _, err := db.exec("PRAGMA synchronous = FULL"); err != nil {
			return compactionResponse{}, err
		}
		checkpoint := func() (int64, error) {
			r, err := db.get(sql.Text("store/checkpoint"))
			if err != nil {
				return 0, err
			}
			busy, _ := r.int("busy")
			return busy, nil
		}
		if busy, err := checkpoint(); err != nil {
			return compactionResponse{}, err
		} else if busy != 0 {
			return compactionResponse{status: "locked"}, nil
		}
		if _, err := db.exec(sql.Text("store/vacuum")); err != nil {
			return compactionResponse{}, err
		}
		busy, err := checkpoint()
		if err != nil {
			return compactionResponse{}, err
		}
		after, err := databaseStorageBytes(path)
		if err != nil {
			return compactionResponse{}, err
		}
		return compactionResponse{status: "done", result: SessionStorageCompaction{BeforeBytes: before, AfterBytes: after, CheckpointPending: busy != 0}}, nil
	}()
	if err != nil {
		if sqliteCode(err) == sqliteBusy {
			return compactionResponse{status: "locked"}
		}
		return compactionResponse{status: "failed", message: jsErrorString(err)}
	}
	return response
}

// vacuumStorage compacts a validated SQLite store.
func vacuumStorage(path string, sql SqlFiles) (SessionStorageCompaction, error) {
	response := runCompaction(path, sql)
	switch response.status {
	case "done":
		return response.result, nil
	case "locked":
		return SessionStorageCompaction{}, dsherror.New("Another SQLite connection prevents compaction; close it and retry", "SESSION_STORAGE_LOCKED", nil)
	}
	return SessionStorageCompaction{}, dsherror.New("SQLite compaction did not complete; check disk space and storage access",
		"SESSION_STORAGE_COMPACTION_FAILED", errors.New(response.message))
}

// jsErrorString mirrors JS String(error): "Error: <message>".
func jsErrorString(err error) string {
	if err == nil {
		return "undefined"
	}
	return "Error: " + err.Error()
}
