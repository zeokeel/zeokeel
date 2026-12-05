// Port of DSH session-persistence-jsonl/tests/segment-fork-source.spec.ts's
// cross-backend case "shares an imported JSONL parent through its SQLite root
// segment": a fork whose parent only exists as a historical JSONL log first
// imports that parent, then shares its persisted prefix instead of copying the
// events into the child's own Segment.

package sessionpersistencesqlite

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func TestForkSharesAnImportedJSONLParentRoot(t *testing.T) {
	root := t.TempDir()
	const parentID = session.SessionID("legacy")
	const childID = session.SessionID("legacy-child")
	dir, err := jsonl.SessionDir(root, "", parentID)
	must(t, err)
	must(t, os.MkdirAll(dir, 0o700))
	header := `{"type":"session","version":4,"id":"legacy","createdAt":0,"isSeeded":false,"delegationDepth":0}`
	first := `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`
	must(t, os.WriteFile(filepath.Join(dir, jsonl.GenerationLogFilename(session.SessionFormatVersion, jsonl.CompressionNone)),
		[]byte(header+"\n"+first+"\n"), 0o600))

	m := mount(t, root, map[string]any{"compression": "none"})
	parent, err := m.persistence.Open(bg, parentID, sessionpersistence.AccessRead)
	must(t, err)
	must(t, parent.Close())

	marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":1,"time":0,"data":{"inherited":true}}`)[0]
	history := persistencetest.Events(t, first)
	cut := session.SessionLogOffset(1)
	childHeader := session.SessionHeader{Version: session.SessionFormatVersion, ID: childID, CreatedAt: 0, IsSeeded: true}
	child, err := m.persistence.Create(bg, childHeader, &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &cut,
		ParentSource: &sessionpersistence.ParentSource{
			SessionID: parentID,
			EndSeq:    cut,
			Events:    append(history, marker),
		},
	})
	must(t, err)
	must(t, child.Close())

	snapshot, err := m.persistence.Stat(bg, childID)
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 2 {
		t.Fatalf("child snapshot %+v", snapshot)
	}

	// The child's head Segment begins at the fork point: the parent prefix is
	// shared, not copied.
	db := schemaDatabase(t, filepath.Join(root, ".segments", "sessions.sqlite"))
	var base int64
	must(t, db.QueryRow(`SELECT base_seq FROM segments WHERE segment_id = (SELECT head_segment_id FROM sessions WHERE session_id = ?)`,
		string(childID)).Scan(&base))
	if base != 1 {
		t.Fatalf("child head segment base_seq %d", base)
	}
	reader, err := m.persistence.Open(bg, childID, sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if len(read.Events) != 2 {
		t.Fatalf("child events %d", len(read.Events))
	}
	if got := sf.Stringify(read.Events[1].ToObject()); got != `{"type":"session/end-seed","seq":1,"time":0,"data":{"inherited":true}}` {
		t.Fatalf("child tail %s", got)
	}
}
