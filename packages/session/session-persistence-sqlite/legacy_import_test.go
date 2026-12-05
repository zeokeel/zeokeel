// Port of DSH session-persistence-sqlite/tests/legacy-import.spec.ts: the
// SQLite provider imports a historical JSONL Session once — through the
// released format migration first, preserving a torn tail's readable prefix,
// keeping logical inheritance and source bytes, allowing another provider to
// read while a writer owns it, and cancelling a waiting reader cleanly.

package sessionpersistencesqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// legacyEvents is one complete turn as a JSONL history.
func legacyEvents(t *testing.T) []session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`,
		`{"type":"user/message","surfaceOp":"append","seq":2,"time":2,"data":{"id":"user","role":"user","content":[{"type":"text","text":"hello"}],"source":{"kind":"user"}}}`,
		`{"type":"step/end","seq":3,"time":3,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":4,"time":4,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
}

func writeLegacyFixture(t *testing.T, root string, header session.SessionHeader, version int, compression jsonl.JsonlCompression, events []session.SessionEvent) (string, []byte) {
	t.Helper()
	dir, err := jsonl.SessionDir(root, header.Cwd, header.ID)
	must(t, err)
	must(t, os.MkdirAll(dir, 0o700))
	lines := []string{sfStringify(physicalHeader(header, version))}
	for _, event := range events {
		lines = append(lines, sfStringify(event.ToObject()))
	}
	var data bytes.Buffer
	for _, line := range lines {
		frame := []byte(line + "\n")
		if compression == jsonl.CompressionZstd {
			frame = jsonl.CompressZstdFrame(frame)
		}
		data.Write(frame)
	}
	path := filepath.Join(dir, jsonl.GenerationLogFilename(version, compression))
	must(t, os.WriteFile(path, data.Bytes(), 0o600))
	return path, data.Bytes()
}

func sfStringify(value sf.Value) string { return sf.Stringify(value) }

// physicalHeader is the JSONL header line for one stored version.
func physicalHeader(header session.SessionHeader, version int) sf.Value {
	depth := 0
	if header.DelegationDepth != nil {
		depth = *header.DelegationDepth
	}
	value := sf.NewObject("type", "session", "version", float64(version), "id", string(header.ID),
		"createdAt", float64(header.CreatedAt), "isSeeded", header.IsSeeded, "delegationDepth", float64(depth))
	if header.Cwd != "" {
		value.Set("cwd", header.Cwd)
	}
	if header.ParentSession != "" {
		value.Set("parentSession", string(header.ParentSession))
	}
	if header.Origin != "" {
		value.Set("origin", string(header.Origin))
	}
	if header.AgentPreset != "" {
		value.Set("agentPreset", header.AgentPreset)
	}
	return value
}

func TestLegacyImportRunsTheReleasedMigrationFirst(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("released-v3", "/workspace")
	events := legacyEvents(t)
	path, source := writeLegacyFixture(t, root, header, 3, jsonl.CompressionNone, events)
	m := mount(t, root, map[string]any{"compression": "none"})
	reader, err := m.persistence.Open(bg, "released-v3", sessionpersistence.AccessRead)
	must(t, err)
	if reader.Header().Version != session.SessionFormatVersion {
		t.Fatalf("imported header version %d", reader.Header().Version)
	}
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatalf("imported %d events", len(read.Events))
	}
	if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
		t.Fatal("the legacy source changed")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	must(t, err)
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") || strings.HasSuffix(entry.Name(), ".zstd") {
			names = append(names, entry.Name())
		}
	}
	if len(names) != 1 || names[0] != "session.v3.jsonl" {
		t.Fatalf("legacy generations %v", names)
	}
	// The provider converts into SQLite; the JSONL source keeps its v3 log and
	// gains no v4 successor.
	if _, err := os.Stat(filepath.Join(root, ".segments", "sessions.sqlite")); err != nil {
		t.Fatalf("the import did not create the database: %v", err)
	}
}

func TestLegacyImportKeepsTheReadablePrefixOfATornTail(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("torn-tail", "")
	events := legacyEvents(t)[:3]
	path, _ := writeLegacyFixture(t, root, header, 4, jsonl.CompressionNone, events)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	_, err = file.WriteString(`{"type":"assistant/message"` + "\n")
	must(t, err)
	must(t, file.Close())
	torn, _ := os.ReadFile(path)
	m := mount(t, root, map[string]any{"compression": "none"})
	reader, err := m.persistence.Open(bg, "torn-tail", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatalf("imported %d events", len(read.Events))
	}
	if current, _ := os.ReadFile(path); !bytes.Equal(current, torn) {
		t.Fatal("the torn source changed")
	}
}

func TestLegacyImportPreservesSeededInheritance(t *testing.T) {
	for _, compression := range []jsonl.JsonlCompression{jsonl.CompressionNone, jsonl.CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			header := persistencetest.Meta("seeded-legacy", "/workspace")
			header.IsSeeded = true
			header.ParentSession = "parent"
			original := legacyEvents(t)
			marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":2,"time":2,"data":{"inherited":true}}`)[0]
			events := append([]session.SessionEvent{}, original[:2]...)
			events = append(events, marker)
			for index, event := range original[2:] {
				events = append(events, shiftEvent(t, event, 3+index))
			}
			path, source := writeLegacyFixture(t, root, header, session.SessionFormatVersion, compression, events)
			m := mount(t, root, map[string]any{"compression": string(compression)})
			snapshot, err := m.persistence.Stat(bg, "seeded-legacy")
			must(t, err)
			if snapshot == nil || snapshot.Header.ParentSession != "parent" || !snapshot.Header.IsSeeded {
				t.Fatalf("snapshot %+v", snapshot)
			}
			_ = path
			reader, err := m.persistence.Open(bg, "seeded-legacy", sessionpersistence.AccessRead)
			must(t, err)
			if reader.InheritedEventCount() != 2 {
				t.Fatalf("inherited count %d", reader.InheritedEventCount())
			}
			read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			must(t, reader.Close())
			if !persistencetest.EqualEvents(read.Events, events) {
				t.Fatalf("imported %d events", len(read.Events))
			}
			if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
				t.Fatal("the legacy source changed")
			}
			db := schemaDatabase(t, filepath.Join(root, ".segments", "sessions.sqlite"))
			var sessions int
			must(t, db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions))
			if sessions != 1 {
				t.Fatalf("sessions rows %d", sessions)
			}
			var parent sql.NullString
			var base int64
			must(t, db.QueryRow(`SELECT parent_id, base_seq FROM segments`).Scan(&parent, &base))
			if parent.Valid || base != 0 {
				t.Fatalf("segment parent %v base %d", parent, base)
			}
			if rows := storedEventRows(t, db, headSegmentOf(t, db, "seeded-legacy")); len(rows) != len(events) {
				t.Fatalf("stored rows %v", rows)
			}
		})
	}
}

func shiftEvent(t *testing.T, event session.SessionEvent, seq int) session.SessionEvent {
	t.Helper()
	value := event.ToObject()
	value.Set("seq", float64(seq))
	shifted, err := session.EventFromValue(value)
	must(t, err)
	return shifted
}

func TestLegacyImportContinuesInSQLite(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("continued", "")
	events := legacyEvents(t)
	path, source := writeLegacyFixture(t, root, header, session.SessionFormatVersion, jsonl.CompressionNone, events)
	m := mount(t, root, map[string]any{"compression": "none"})
	writer, err := m.persistence.Open(bg, "continued", sessionpersistence.AccessWrite)
	must(t, err)
	continuation := persistencetest.Events(t,
		`{"type":"turn/start","seq":5,"time":10,"data":{"turn":2}}`,
		`{"type":"turn/end","seq":6,"time":11,"data":{"turn":2,"reason":{"kind":"completed"}}}`,
	)
	must(t, writer.Append(bg, continuation))
	must(t, writer.Close())
	must(t, m.root.DisposeAll())

	reopened := mount(t, root, map[string]any{"compression": "none"})
	reader, err := reopened.persistence.Open(bg, "continued", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if !persistencetest.EqualEvents(read.Events, append(append([]session.SessionEvent{}, events...), continuation...)) {
		t.Fatalf("continued history %d events", len(read.Events))
	}
	if current, _ := os.ReadFile(path); !bytes.Equal(current, source) {
		t.Fatal("the legacy source changed")
	}
}

func TestLegacyImportHappensOnceForConcurrentReaders(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("shared", "")
	events := legacyEvents(t)
	writeLegacyFixture(t, root, header, session.SessionFormatVersion, jsonl.CompressionNone, events)
	m := mount(t, root, map[string]any{"compression": "none"})
	var prepares atomic.Int64
	legacyImportSeams.beforePrepare = func(session.SessionID) error {
		prepares.Add(1)
		return nil
	}
	defer func() { legacyImportSeams.beforePrepare = nil }()
	type result struct {
		handle sessionpersistence.SessionHandle
		err    error
	}
	results := make(chan result, 2)
	for index := 0; index < 2; index++ {
		go func() {
			handle, err := m.persistence.Open(bg, "shared", sessionpersistence.AccessRead)
			results <- result{handle, err}
		}()
	}
	for index := 0; index < 2; index++ {
		got := <-results
		must(t, got.err)
		read, err := got.handle.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		if !persistencetest.EqualEvents(read.Events, events) {
			t.Fatalf("reader %d saw %d events", index, len(read.Events))
		}
		must(t, got.handle.Close())
	}
	if prepares.Load() != 1 {
		t.Fatalf("the legacy source was prepared %d times", prepares.Load())
	}
}

func TestLegacyImportAllowsReadsWhileAWriterOwns(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("owned", "")
	events := legacyEvents(t)
	writeLegacyFixture(t, root, header, session.SessionFormatVersion, jsonl.CompressionNone, events)
	first := mount(t, root, map[string]any{"compression": "none"})
	second := mount(t, root, map[string]any{"compression": "none"})
	writer, err := first.persistence.Open(bg, "owned", sessionpersistence.AccessWrite)
	must(t, err)
	reader, err := second.persistence.Open(bg, "owned", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatalf("the reader saw %d events", len(read.Events))
	}
	if _, err := second.persistence.Open(bg, "owned", sessionpersistence.AccessWrite); err == nil {
		t.Fatal("a second writer opened an owned Session")
	}
	must(t, reader.Close())
	must(t, writer.Close())
	next, err := second.persistence.Open(bg, "owned", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, next.Close())
}

// jsonlWriter mounts a bare JSONL provider on root and opens a writer for id,
// which is the artifact ownership a SQLite import has to wait for.
func jsonlWriter(t *testing.T, root string, header session.SessionHeader) (*jsonl.JsonlSessionPersistence, sessionpersistence.SessionHandle) {
	t.Helper()
	tracker := jsonl.NewJsonlBackendTracker(jsonl.Name)
	persistence, err := jsonl.NewJsonlSessionPersistence(jsonl.Config{Root: root, Compression: jsonl.CompressionNone}, tracker, func(string) {})
	must(t, err)
	_ = tracker
	writer, err := persistence.Create(bg, header, nil)
	must(t, err)
	return persistence, writer
}

func TestLegacyImportWaitsForTheActiveJSONLWriter(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("active-legacy", "/workspace")
	events := legacyEvents(t)
	_, writer := jsonlWriter(t, root, header)
	must(t, writer.Append(bg, events[:2]))

	m := mount(t, root, map[string]any{"compression": "none"})
	done := make(chan sessionpersistence.SessionHandle, 1)
	failed := make(chan error, 1)
	go func() {
		reader, err := m.persistence.Open(bg, "active-legacy", sessionpersistence.AccessRead)
		if err != nil {
			failed <- err
			return
		}
		done <- reader
	}()
	select {
	case reader := <-done:
		_ = reader.Close()
		t.Fatal("the import did not wait for the active JSONL writer")
	case err := <-failed:
		t.Fatalf("the import failed: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	must(t, writer.Append(bg, events[2:]))
	must(t, writer.Close())
	select {
	case reader := <-done:
		read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		must(t, reader.Close())
		if !persistencetest.EqualEvents(read.Events, events) {
			t.Fatalf("the import saw %d events", len(read.Events))
		}
	case err := <-failed:
		t.Fatalf("the import failed after the writer closed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the import never completed")
	}
}

func TestLegacyImportCancelsAWaitingReader(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("cancel-import", "/workspace")
	events := legacyEvents(t)
	_, writer := jsonlWriter(t, root, header)
	must(t, writer.Append(bg, events))
	m := mount(t, root, map[string]any{"compression": "none"})
	cancelled, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := m.persistence.Open(cancelled, "cancel-import", sessionpersistence.AccessRead)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled open: %v", err)
	}
	must(t, writer.Close())
	reader, err := m.persistence.Open(bg, "cancel-import", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatalf("the later import saw %d events", len(read.Events))
	}
}
