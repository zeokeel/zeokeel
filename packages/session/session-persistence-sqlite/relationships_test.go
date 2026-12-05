// Port of DSH session-persistence-sqlite/tests/relationships.spec.ts: SQLite
// validates whole-artifact relationships and event-local V4 fields on a
// complete read, so a damaged stored row is refused on the second read and on
// a writable restore, while an unknown required type is classified as format
// unsupported.

package sessionpersistencesqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// relationshipsFixture stores two events, then rewrites the second one
// directly (the `events_no_update` trigger is dropped first, as in DSH).
type relationshipsFixture struct {
	store *SqliteStore
	db    *sql.DB
	id    session.SessionID
	head  int64
}

func newRelationshipsFixture(t *testing.T) *relationshipsFixture {
	t.Helper()
	store := newRawStore(t, t.TempDir(), nil)
	fixture := &relationshipsFixture{store: store, id: "v4"}
	writer, err := store.Create(bg, session.SessionHeader{Version: session.SessionFormatVersion, ID: fixture.id}, nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`,
		`{"type":"turn/start","seq":1,"time":0,"data":{"turn":2}}`,
	)))
	must(t, writer.Close())
	db, err := sql.Open("sqlite", "file:"+store.Path)
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("DROP TRIGGER events_no_update"); err != nil {
		t.Fatal(err)
	}
	var head int64
	must(t, db.QueryRow("SELECT head_segment_id FROM sessions WHERE session_id = ?", string(fixture.id)).Scan(&head))
	fixture.db, fixture.head = db, head
	// The baseline rewrite of DSH's fixture: a valid completed turn.
	fixture.replace(t, 1, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)
	return fixture
}

// replace rewrites one stored event row as plain JSON.
func (f *relationshipsFixture) replace(t *testing.T, seq int, eventType, data string) {
	t.Helper()
	if _, err := f.db.Exec("UPDATE events SET type = ?, codec = 0, data = ? WHERE segment_id = ? AND seq = ?", eventType, data, f.head, seq); err != nil {
		t.Fatal(err)
	}
}

// openWrite takes the Session lease and then the writable handle, releasing
// the lease when the open refuses.
func (f *relationshipsFixture) openWrite() (*SqliteSessionHandle, error) {
	snapshot, err := f.store.Stat(bg, f.id)
	if err != nil || snapshot == nil {
		return nil, err
	}
	lease, err := f.store.AcquireSessionLease(snapshot.Header)
	if err != nil {
		return nil, err
	}
	handle, err := f.store.Open(bg, f.id, sessionpersistence.AccessWrite, lease)
	if err != nil {
		_ = lease.Release()
		return nil, err
	}
	return handle, nil
}

func (f *relationshipsFixture) openRead(t *testing.T) *SqliteSessionHandle {
	t.Helper()
	reader, err := f.store.Open(bg, f.id, sessionpersistence.AccessRead, nil)
	must(t, err)
	t.Cleanup(func() { _ = reader.Close() })
	return reader
}

func TestRelationshipsRejectsAnInheritedMarkerInAnUnseededArtifact(t *testing.T) {
	fixture := newRelationshipsFixture(t)
	fixture.replace(t, 1, "session/end-seed", `{"inherited":true}`)
	reader := fixture.openRead(t)
	// A partial read serves the prefix...
	first, err := reader.Read(bg, 0, 1)
	must(t, err)
	if len(first.Events) != 1 {
		t.Fatalf("prefix %d", len(first.Events))
	}
	// ...and the complete read refuses the relationship.
	_, err = reader.Read(bg, 0, sessionpersistence.ReadAll)
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if !errors.As(err, &corruption) {
		t.Fatalf("complete read: %T %v", err, err)
	}
	// A writable restore refuses before exposing a handle.
	if _, err := fixture.openWrite(); !errors.As(err, &corruption) {
		t.Fatalf("write open: %T %v", err, err)
	}
}

func TestRelationshipsRejectsASeededHeaderWhoseCutDiffers(t *testing.T) {
	fixture := newRelationshipsFixture(t)
	fixture.replace(t, 1, "session/end-seed", `{"inherited":true}`)
	var header string
	must(t, fixture.db.QueryRow("SELECT header FROM sessions WHERE session_id = ?", string(fixture.id)).Scan(&header))
	var decoded map[string]any
	must(t, json.Unmarshal([]byte(header), &decoded))
	decoded["isSeeded"] = true
	encoded, err := json.Marshal(decoded)
	must(t, err)
	if _, err := fixture.db.Exec("UPDATE sessions SET header = ?, inherited_count = 0 WHERE session_id = ?", string(encoded), string(fixture.id)); err != nil {
		t.Fatal(err)
	}
	reader := fixture.openRead(t)
	_, err = reader.Read(bg, 0, sessionpersistence.ReadAll)
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if !errors.As(err, &corruption) {
		t.Fatalf("complete read: %T %v", err, err)
	}
}

func TestRelationshipsClassifiesAnUnknownRequiredEvent(t *testing.T) {
	fixture := newRelationshipsFixture(t)
	fixture.replace(t, 1, "future/required", `{}`)
	reader := fixture.openRead(t)
	_, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	var unsupported *sessionpersistence.SessionFormatUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("complete read: %T %v", err, err)
	}
	if unsupported.Location == nil || unsupported.Location.Kind != "sqlite" || unsupported.Location.Path != fixture.store.Path {
		t.Fatalf("location %+v", unsupported.Location)
	}
}

var _ = filepath.Join
