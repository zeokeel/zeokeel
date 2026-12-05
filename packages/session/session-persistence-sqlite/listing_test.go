// Port of DSH session-persistence-sqlite/tests/listing.spec.ts: the pending
// creation snapshot and the durable listing share one identity policy — a
// Session materialized after the snapshot is listed once, a corrupt or
// unsupported stored header is omitted from the listing and refused by stat,
// and listing 201 Sessions costs one metadata query with no payload reads.
//
// DSH replaces `SqliteStore.prototype.exists` for the first scan and counts
// DatabaseSync prepares; the Go peers are setScanExistsSeam and setPreparedSpy.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// materializeInsideScan lines up the deferred materialization DSH's listing
// cases install: the store's existence probe runs the materialization once,
// after the pending snapshot was taken, and then probes the real database.
func materializeInsideScan(t *testing.T, materialize func()) {
	t.Helper()
	var once sync.Once
	setScanExistsSeam(func(probed *SqliteStore) (bool, error) {
		once.Do(materialize)
		return probed.exists()
	})
	t.Cleanup(func() { setScanExistsSeam(nil) })
}

// storeDatabasePath is the plugin's database location under one root.
func storeDatabasePath(root string) string {
	return filepath.Join(root, ".segments", "sessions.sqlite")
}

// rewriteStoredHeader replaces one Session's stored header through its own
// connection, as the cases do with a second DatabaseSync.
func rewriteStoredHeader(t *testing.T, root string, id session.SessionID, header string) {
	t.Helper()
	db, err := sql.Open("sqlite", storeDatabasePath(root))
	must(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.Exec("UPDATE sessions SET header = ? WHERE session_id = ?", header, string(id))
	must(t, err)
}

func TestListingEmitsAnIdentityOnceWhenMaterializationCompletesDuringScan(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	id := session.SessionID("public-list-once")
	writer, err := m.persistence.Create(bg, persistencetest.Meta(string(id), ""), nil)
	must(t, err)

	var writing error
	materializeInsideScan(t, func() {
		writing = writer.Append(bg, []session.SessionEvent{groupEvent(t, 0)})
	})
	entries, err := m.persistence.List(bg)
	must(t, err)
	if writing != nil {
		t.Fatalf("materialization: %v", writing)
	}
	if len(entries) != 1 || entries[0].Header.ID != id {
		t.Fatalf("listing %v, want exactly %q", entryIDs(entries), id)
	}
	must(t, writer.Close())
}

func TestListingOmitsDamagedHeadersThatLandAfterTheSnapshot(t *testing.T) {
	for _, kind := range []string{"corrupt", "unsupported"} {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			m := mount(t, root, nil)
			t.Cleanup(func() { _ = m.root.DisposeAll() })
			id := session.SessionID("omitted")
			header := persistencetest.Meta(string(id), "")
			writer, err := m.persistence.Create(bg, header, nil)
			must(t, err)
			materializeInsideScan(t, func() {
				must(t, writer.Append(bg, []session.SessionEvent{groupEvent(t, 0)}))
				if kind == "corrupt" {
					rewriteStoredHeader(t, root, id, "{invalid")
					return
				}
				rewriteStoredHeader(t, root, id,
					`{"version":`+itoa(session.SessionFormatVersion+1)+`,"id":"omitted","createdAt":0,"isSeeded":false}`)
			})

			entries, err := m.persistence.List(bg)
			must(t, err)
			if len(entries) != 0 {
				t.Fatalf("damaged header was listed: %v", entryIDs(entries))
			}
			// A later listing sees the same damaged row and still omits it.
			entries, err = m.persistence.List(bg)
			must(t, err)
			if len(entries) != 0 {
				t.Fatalf("later listing reported the damaged header: %v", entryIDs(entries))
			}
			_, err = m.persistence.Stat(bg, id)
			if err == nil {
				t.Fatalf("stat accepted a damaged header")
			}
			if kind == "corrupt" {
				var corrupt *sessionpersistence.SessionPersistenceCorruptionError
				if !errors.As(err, &corrupt) {
					t.Fatalf("stat error %v (%T), want SessionPersistenceCorruptionError", err, err)
				}
			} else {
				var unsupported *sessionpersistence.SessionFormatUnsupportedError
				if !errors.As(err, &unsupported) {
					t.Fatalf("stat error %v (%T), want SessionFormatUnsupportedError", err, err)
				}
			}
			must(t, writer.Close())
		})
	}
}

func TestListingReads201SessionsWithOneMetadataQuery(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	ids := make([]session.SessionID, 0, 201)
	for index := 0; index < 201; index++ {
		ids = append(ids, session.SessionID("session-"+pad3(index)))
	}
	writer, err := m.persistence.Create(bg, persistencetest.Meta(string(ids[0]), ""), nil)
	must(t, err)
	must(t, writer.Append(bg, []session.SessionEvent{groupEvent(t, 0)}))
	must(t, writer.Close())

	// Populate unrelated durable rows in one fixture transaction; the listing
	// must not decode their payloads.
	db, err := sql.Open("sqlite", storeDatabasePath(root))
	must(t, err)
	defer func() { _ = db.Close() }()
	tx, err := db.Begin()
	must(t, err)
	for _, id := range ids[1:] {
		result, err := tx.Exec(`INSERT INTO segments (segment_uuid, parent_id, base_seq) VALUES (?, NULL, 0)`, "fixture-"+string(id))
		must(t, err)
		head, err := result.LastInsertId()
		must(t, err)
		header := `{"version":4,"id":"` + string(id) + `","createdAt":0,"isSeeded":false}`
		_, err = tx.Exec(`INSERT INTO sessions (session_id, header, head_segment_id, inherited_count) VALUES (?, ?, ?, 0)`, string(id), header, head)
		must(t, err)
		_, err = tx.Exec(`INSERT INTO events (segment_id, seq, type, time, codec, data) VALUES (?, 0, 'turn/start', 0, 0, 'invalid data must remain unread')`, head)
		must(t, err)
	}
	must(t, tx.Commit())

	var queries []string
	var mu sync.Mutex
	setPreparedSpy(func(query string) {
		mu.Lock()
		queries = append(queries, query)
		mu.Unlock()
	})
	entries, err := m.persistence.List(bg)
	setPreparedSpy(nil)
	must(t, err)
	if len(entries) != 201 {
		t.Fatalf("listed %d Sessions, want 201", len(entries))
	}
	for index, entry := range entries {
		if entry.Header.ID != ids[index] {
			t.Fatalf("entry %d is %q, want %q", index, entry.Header.ID, ids[index])
		}
		if entry.EventCount == nil || *entry.EventCount != 1 {
			t.Fatalf("entry %q counts %v events, want 1", entry.Header.ID, entry.EventCount)
		}
	}
	if len(queries) != 1 {
		t.Fatalf("listing prepared %d statements, want 1: %v", len(queries), queries)
	}
	if strings.Contains(strings.ToLower(queries[0]), "data") {
		t.Fatalf("metadata query reads event payloads: %s", queries[0])
	}
}

func entryIDs(entries []sessionpersistence.SessionPersistenceSnapshot) []session.SessionID {
	out := make([]session.SessionID, len(entries))
	for index, entry := range entries {
		out[index] = entry.Header.ID
	}
	return out
}

func pad3(value int) string {
	if value < 10 {
		return "00" + itoa(value)
	}
	if value < 100 {
		return "0" + itoa(value)
	}
	return itoa(value)
}
