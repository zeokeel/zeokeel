// Port of DSH session-persistence-sqlite/tests/rows.spec.ts: the row codec picks
// a codec per value, the physical layout is one row per Session sequence, reads
// slice across shared parent rows and the child suffix, and damaged rows are
// refused without hiding the intact prefix.

package sessionpersistencesqlite

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func rowEvent(t *testing.T, seq int) session.SessionEvent {
	t.Helper()
	text := fmt.Sprintf("event %d ", seq) + strings.Repeat("payload ", 16)
	return persistencetest.Events(t, `{"type":"user/message","surfaceOp":"append","seq":`+itoa(seq)+
		`,"time":0,"data":{"id":"row-`+itoa(seq)+`","role":"user","content":[{"type":"text","text":`+sf.Stringify(text)+
		`}],"source":{"kind":"user"}}}`)[0]
}

func rowLarge(t *testing.T, seq int) session.SessionEvent {
	t.Helper()
	text := fmt.Sprintf("event %d ", seq) + strings.Repeat("payload ", 400)
	return persistencetest.Events(t, `{"type":"user/message","surfaceOp":"append","seq":`+itoa(seq)+
		`,"time":0,"data":{"id":"row-`+itoa(seq)+`","role":"user","content":[{"type":"text","text":`+sf.Stringify(text)+
		`}],"source":{"kind":"user"}}}`)[0]
}

func rowEvents(t *testing.T, count, from int) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, count)
	for index := range out {
		out[index] = rowEvent(t, from+index)
	}
	return out
}

// rowSized builds a title event whose data JSON is exactly length characters.
func rowSized(t *testing.T, length int) session.SessionEvent {
	t.Helper()
	prefix := `{"title":"","messageSeqs":[],"source":{"kind":"user"}}`
	filler := length - len(prefix)
	return persistencetest.Events(t, `{"type":"session/title","seq":0,"time":0,"data":{"title":"`+
		strings.Repeat("t", filler)+`","messageSeqs":[],"source":{"kind":"user"}}}`)[0]
}

func storedEventRows(t *testing.T, db *sql.DB, segment int64) []int64 {
	t.Helper()
	rows, err := db.Query(`SELECT seq FROM events WHERE segment_id = ? ORDER BY seq`, segment)
	must(t, err)
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var seq int64
		must(t, rows.Scan(&seq))
		out = append(out, seq)
	}
	must(t, rows.Err())
	return out
}

func headSegmentOf(t *testing.T, db *sql.DB, id session.SessionID) int64 {
	t.Helper()
	var head int64
	must(t, db.QueryRow(`SELECT head_segment_id FROM sessions WHERE session_id = ?`, string(id)).Scan(&head))
	return head
}

func TestRowCodecShortValueIsJSONText(t *testing.T) {
	event := rowEvent(t, 3).ToObject()
	row := encodeRow(event, CompressionZstd)
	if row.Seq != 3 || row.Type != "user/message" || row.Time != 0 || row.SurfaceOp != "append" ||
		row.SourceSeqs != nil || row.Ignorable != nil || row.Codec != EventCodecJSON {
		t.Fatalf("row %+v", row)
	}
	decoded, err := decodeRow(row)
	must(t, err)
	if !sf.DeepEqual(decoded, event) {
		t.Fatalf("decoded %s", sf.Stringify(decoded))
	}
}

func TestRowCodecCompressionThreshold(t *testing.T) {
	short := rowSized(t, 1023).ToObject()
	if length := len([]rune(sf.Stringify(rowSized(t, 1023).ToObject().At("data")))); length != 1023 {
		t.Fatalf("sized data length %d", length)
	}
	if row := encodeRow(short, CompressionZstd); row.Codec != EventCodecJSON {
		t.Fatalf("short codec %d", row.Codec)
	}
	large := rowSized(t, 1024).ToObject()
	row := encodeRow(large, CompressionZstd)
	if row.Codec != EventCodecZstd {
		t.Fatalf("large codec %d", row.Codec)
	}
	if data, ok := row.Data.([]byte); !ok || len(data) >= 1024 {
		t.Fatalf("large data %T len %d", row.Data, len(data))
	}
	decoded, err := decodeRow(row)
	must(t, err)
	if !sf.DeepEqual(decoded, large) {
		t.Fatal("the large value did not round-trip")
	}
}

func TestRowCodecKeepsTextWhenCompressionDoesNotShrink(t *testing.T) {
	event := rowEvent(t, 0).ToObject()
	row := encodeRow(event, CompressionNone)
	if row.Codec != EventCodecJSON || row.Data != sf.Stringify(event.At("data")) {
		t.Fatalf("row %+v", row)
	}
	decoded, err := decodeRow(row)
	must(t, err)
	if !sf.DeepEqual(decoded, event) {
		t.Fatal("the plain value did not round-trip")
	}
}

func TestRowCodecEnvelopeColumns(t *testing.T) {
	event := persistencetest.Events(t, `{"type":"user/message","surfaceOp":{"op":"replace","startSeq":1,"endSeq":3},`+
		`"sourceEventSeqs":[1,2],"ignorable":true,"seq":4,"time":0,"data":{"id":"row-4","role":"user","content":[],"source":{"kind":"user"}}}`)[0]
	row := encodeRow(event.ToObject(), CompressionZstd)
	if row.SurfaceOp != `{"op":"replace","startSeq":1,"endSeq":3}` || row.SourceSeqs != `[1,2]` || row.Ignorable != int64(1) {
		t.Fatalf("row %+v", row)
	}
	decoded, err := decodeRow(row)
	must(t, err)
	if !sf.DeepEqual(decoded, event.ToObject()) {
		t.Fatalf("decoded %s", sf.Stringify(decoded))
	}
	bare := persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":5,"data":{"turn":1}}`)[0]
	plain := encodeRow(bare.ToObject(), CompressionZstd)
	if plain.SurfaceOp != nil || plain.SourceSeqs != nil || plain.Ignorable != nil {
		t.Fatalf("bare row %+v", plain)
	}
	restored, err := decodeRow(plain)
	must(t, err)
	object := restored.(*sf.Object)
	if keys := object.Keys(); len(keys) != 4 || keys[0] != "type" || keys[1] != "seq" || keys[2] != "time" || keys[3] != "data" {
		t.Fatalf("decoded keys %v", keys)
	}
}

func TestRowCodecRefusesContradictions(t *testing.T) {
	plain := encodeRow(rowEvent(t, 0).ToObject(), CompressionNone)
	compressed := encodeRow(rowLarge(t, 0).ToObject(), CompressionZstd)
	unknown := compressed
	unknown.Codec = 2
	if _, err := decodeRow(unknown); err == nil || !strings.Contains(err.Error(), "does not match its stored bytes") {
		t.Fatalf("unknown codec: %v", err)
	}
	textAsCompressed := plain
	textAsCompressed.Codec = EventCodecZstd
	if _, err := decodeRow(textAsCompressed); err == nil || !strings.Contains(err.Error(), "does not match its stored text") {
		t.Fatalf("text as compressed: %v", err)
	}
	bytesAsText := compressed
	bytesAsText.Codec = EventCodecJSON
	if _, err := decodeRow(bytesAsText); err == nil {
		t.Fatal("compressed bytes as text decoded")
	}
}

func TestRowCodecRefusesDamagedValues(t *testing.T) {
	plain := encodeRow(rowEvent(t, 0).ToObject(), CompressionNone)
	damaged := plain
	damaged.Codec = EventCodecZstd
	damaged.Data = []byte("not a zstd frame")
	if _, err := decodeRow(damaged); err == nil {
		t.Fatal("damaged compressed bytes decoded")
	}
	broken := plain
	broken.Data = "{"
	if _, err := decodeRow(broken); err == nil {
		t.Fatal("broken JSON data decoded")
	}
	brokenOp := plain
	brokenOp.SurfaceOp = "{"
	if _, err := decodeRow(brokenOp); err == nil {
		t.Fatal("broken surfaceOp decoded")
	}
	brokenSeqs := plain
	brokenSeqs.SourceSeqs = "["
	if _, err := decodeRow(brokenSeqs); err == nil {
		t.Fatal("broken source_seqs decoded")
	}
}

func TestRowColumnsAreValidatedBeforeDecoding(t *testing.T) {
	row := encodeRow(rowEvent(t, 0).ToObject(), CompressionNone)
	valid := map[string]any{
		"seq": row.Seq, "type": row.Type, "time": row.Time, "surface_op": row.SurfaceOp,
		"source_seqs": row.SourceSeqs, "ignorable": row.Ignorable, "codec": row.Codec, "data": row.Data,
	}
	if _, err := parseEventRow(valid); err != nil {
		t.Fatalf("valid row: %v", err)
	}
	for key, bad := range map[string]any{"seq": int64(-1), "ignorable": int64(0), "data": int64(7), "type": nil} {
		mutated := map[string]any{}
		for k, v := range valid {
			mutated[k] = v
		}
		mutated[key] = bad
		if _, err := parseEventRow(mutated); err == nil {
			t.Fatalf("accepted %s=%v", key, bad)
		}
	}
}

func TestRowLayoutOneRowPerSequence(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, rowEvents(t, 2, 0)))
	must(t, writer.Append(bg, rowEvents(t, 10, 2)))
	must(t, writer.Append(bg, rowEvents(t, 1, 12)))
	must(t, writer.Close())
	db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
	if rows := storedEventRows(t, db, headSegmentOf(t, db, "rows")); len(rows) != 13 || rows[12] != 12 {
		t.Fatalf("stored rows %v", rows)
	}
	snapshot, err := store.Stat(bg, "rows")
	must(t, err)
	if snapshot.EventCount == nil || *snapshot.EventCount != 13 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	reader, err := store.Open(bg, "rows", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != 13 || !persistencetest.EqualEvents(read.Events, rowEvents(t, 13, 0)) {
		t.Fatalf("read %d events", len(read.Events))
	}
}

func TestRowLayoutCodecPerValue(t *testing.T) {
	for _, compression := range []EventCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			store := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Compression = compression })
			writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
			must(t, err)
			mixed := []session.SessionEvent{rowEvent(t, 0), rowLarge(t, 1), rowEvent(t, 2)}
			must(t, writer.Append(bg, mixed))
			must(t, writer.Close())
			db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
			rows, err := db.Query(`SELECT seq, codec, typeof(data) FROM events ORDER BY seq`)
			must(t, err)
			defer rows.Close()
			var codecs []int64
			var kinds []string
			for rows.Next() {
				var seq, codec int64
				var kind string
				must(t, rows.Scan(&seq, &codec, &kind))
				codecs = append(codecs, codec)
				kinds = append(kinds, kind)
			}
			want := []int64{EventCodecJSON, EventCodecZstd, EventCodecJSON}
			if compression == CompressionNone {
				want = []int64{EventCodecJSON, EventCodecJSON, EventCodecJSON}
			}
			if len(codecs) != 3 || codecs[0] != want[0] || codecs[1] != want[1] || codecs[2] != want[2] {
				t.Fatalf("codecs %v", codecs)
			}
			if compression == CompressionZstd && (kinds[1] != "blob" || kinds[0] != "text" || kinds[2] != "text") {
				t.Fatalf("storage classes %v", kinds)
			}
			reader, err := store.Open(bg, "rows", sessionpersistence.AccessRead, nil)
			must(t, err)
			defer reader.Close()
			read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(read.Events, mixed) {
				t.Fatal("the mixed batch read differently")
			}
		})
	}
}

func TestRowLayoutExposesEnvelopeColumns(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	batch := persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":7,"data":{"turn":1}}`,
		`{"type":"user/message","surfaceOp":"append","sourceEventSeqs":[0],"ignorable":true,"seq":1,"time":0,"data":{"id":"row-1","role":"user","content":[],"source":{"kind":"user"}}}`,
	)
	must(t, writer.Append(bg, batch))
	must(t, writer.Close())
	db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
	var typ string
	var at, turn int64
	var op, seqs, ignorable any
	must(t, db.QueryRow(`SELECT type, time, surface_op, source_seqs, ignorable, data ->> '$.turn' FROM events WHERE seq = 0`).
		Scan(&typ, &at, &op, &seqs, &ignorable, &turn))
	if typ != "turn/start" || at != 7 || op != nil || seqs != nil || ignorable != nil || turn != 1 {
		t.Fatalf("row 0 %s %d %v %v %v %d", typ, at, op, seqs, ignorable, turn)
	}
	must(t, db.QueryRow(`SELECT surface_op, source_seqs, ignorable FROM events WHERE seq = 1`).Scan(&op, &seqs, &ignorable))
	if op != "append" || seqs != "[0]" || ignorable != int64(1) {
		t.Fatalf("row 1 %v %v %v", op, seqs, ignorable)
	}
}

func TestRowLayoutForkSuffixAndImportBase(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	parent, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, parent.Append(bg, rowEvents(t, 2, 0)))
	must(t, parent.Close())
	marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":1,"time":0,"data":{"inherited":true}}`)[0]
	seeded := persistencetest.Meta("child", "/work")
	seeded.IsSeeded = true
	cut := session.SessionLogOffset(1)
	history := []session.SessionEvent{rowEvent(t, 0), marker, rowEvent(t, 2), rowEvent(t, 3)}
	child, err := store.Create(bg, seeded, &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &cut,
		ParentSource:        &sessionpersistence.ParentSource{SessionID: "rows", EndSeq: cut, Events: history},
	})
	must(t, err)
	must(t, child.Close())
	imported := persistencetest.Meta("imported", "/work")
	must(t, store.ImportLegacy(bg, imported, 0, rowEvents(t, 5, 0)))
	db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
	if rows := storedEventRows(t, db, headSegmentOf(t, db, "child")); len(rows) != 3 || rows[0] != 1 || rows[2] != 3 {
		t.Fatalf("child rows %v", rows)
	}
	if rows := storedEventRows(t, db, headSegmentOf(t, db, "imported")); len(rows) != 5 || rows[0] != 0 {
		t.Fatalf("imported rows %v", rows)
	}
	reader, err := store.Open(bg, "child", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(read.Events, history) {
		t.Fatalf("child read %d events", len(read.Events))
	}
}

func TestRowSlicedReads(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, rowEvents(t, 11, 0)))
	must(t, writer.Close())
	reader, err := store.Open(bg, "rows", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer reader.Close()
	cases := []struct {
		offset, length int
		want           []session.SessionEvent
	}{
		{0, 1, rowEvents(t, 1, 0)},
		{3, 2, rowEvents(t, 2, 3)},
		{1, 8, rowEvents(t, 8, 1)},
		{10, sessionpersistence.ReadAll, rowEvents(t, 1, 10)},
		{11, sessionpersistence.ReadAll, nil},
		{5, 0, nil},
	}
	for _, c := range cases {
		read, err := reader.Read(bg, c.offset, c.length)
		must(t, err)
		if !persistencetest.EqualEvents(read.Events, c.want) && !(len(read.Events) == 0 && len(c.want) == 0) {
			t.Fatalf("read(%d,%d) returned %d events", c.offset, c.length, len(read.Events))
		}
	}
}

func TestRowSlicedReadAcrossForkBoundary(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	parent, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, parent.Append(bg, rowEvents(t, 6, 0)))
	must(t, parent.Close())
	marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":5,"time":0,"data":{"inherited":true}}`)[0]
	seeded := persistencetest.Meta("child", "/work")
	seeded.IsSeeded = true
	cut := session.SessionLogOffset(5)
	history := append(rowEvents(t, 5, 0), marker, rowEvent(t, 6))
	child, err := store.Create(bg, seeded, &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &cut,
		ParentSource:        &sessionpersistence.ParentSource{SessionID: "rows", EndSeq: cut, Events: history},
	})
	must(t, err)
	defer child.Close()
	for _, c := range []struct {
		offset, length int
		want           []session.SessionEvent
	}{
		{3, 3, append(rowEvents(t, 2, 3), marker)},
		{4, sessionpersistence.ReadAll, append(rowEvents(t, 1, 4), marker, rowEvent(t, 6))},
		{6, sessionpersistence.ReadAll, rowEvents(t, 1, 6)},
	} {
		read, err := child.Read(bg, c.offset, c.length)
		must(t, err)
		if !persistencetest.EqualEvents(read.Events, c.want) {
			t.Fatalf("read(%d,%d) returned %d events", c.offset, c.length, len(read.Events))
		}
	}
}

func TestRowEmptyBatchStoresNothing(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, nil))
	must(t, writer.Append(bg, rowEvents(t, 1, 0)))
	must(t, writer.Append(bg, nil))
	must(t, writer.Close())
	db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
	if rows := storedEventRows(t, db, headSegmentOf(t, db, "rows")); len(rows) != 1 || rows[0] != 0 {
		t.Fatalf("stored rows %v", rows)
	}
}

func TestRowAppendOnlyTriggers(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, rowEvents(t, 1, 0)))
	must(t, writer.Close())
	db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
	if _, err := db.Exec(`UPDATE events SET time = 1`); err == nil || !strings.Contains(err.Error(), "events are append-only") {
		t.Fatalf("update: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM events`); err == nil || !strings.Contains(err.Error(), "events are append-only") {
		t.Fatalf("delete: %v", err)
	}
}

// corruptRows opens a reader over a five-event Session after mutate damaged the
// stored rows.
func corruptRows(t *testing.T, mutate func(db *sql.DB, segment int64)) *SqliteSessionHandle {
	t.Helper()
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, rowEvents(t, 5, 0)))
	must(t, writer.Close())
	db := schemaDatabase(t, filepath.Join(root, "sessions.sqlite"))
	if _, err := db.Exec(`PRAGMA ignore_check_constraints = ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER events_no_update`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER events_no_delete`); err != nil {
		t.Fatal(err)
	}
	mutate(db, headSegmentOf(t, db, "rows"))
	reader, err := store.Open(bg, "rows", sessionpersistence.AccessRead, nil)
	must(t, err)
	t.Cleanup(func() { _ = reader.Close() })
	return reader
}

func TestRowCorruptionMissingRow(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `DELETE FROM events WHERE segment_id = ? AND seq = 2`, segment))
	})
	_, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if err == nil || !strings.Contains(err.Error(), "SQLite segment is incomplete") {
		t.Fatalf("full read: %v", err)
	}
	_, err = reader.Read(bg, 1, 3)
	if err == nil || !strings.Contains(err.Error(), "SQLite segment is incomplete") {
		t.Fatalf("windowed read: %v", err)
	}
	prefix, err := reader.Read(bg, 0, 2)
	must(t, err)
	if len(prefix.Events) != 2 {
		t.Fatalf("prefix events %d", len(prefix.Events))
	}
	suffix, err := reader.Read(bg, 3, sessionpersistence.ReadAll)
	must(t, err)
	if len(suffix.Events) != 2 {
		t.Fatalf("suffix events %d", len(suffix.Events))
	}
	_ = corruption
}

func TestRowCorruptionUnknownCodec(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `UPDATE events SET codec = 7 WHERE segment_id = ? AND seq = 2`, segment))
	})
	_, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	if err == nil || !strings.Contains(err.Error(), "stored event at index 2 is invalid") {
		t.Fatalf("read: %v", err)
	}
	prefix, err := reader.Read(bg, 0, 2)
	must(t, err)
	if len(prefix.Events) != 2 {
		t.Fatalf("prefix events %d", len(prefix.Events))
	}
}

func TestRowCorruptionTextAsCompressed(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `UPDATE events SET codec = 1 WHERE segment_id = ? AND seq = 2`, segment))
	})
	if _, err := reader.Read(bg, 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 2 is invalid") {
		t.Fatalf("read: %v", err)
	}
}

func TestRowCorruptionDamagedCompressedBytes(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `UPDATE events SET codec = ?, data = ? WHERE segment_id = ? AND seq = 2`,
			EventCodecZstd, []byte("damaged"), segment))
	})
	if _, err := reader.Read(bg, 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 2 is invalid") {
		t.Fatalf("read: %v", err)
	}
}

func TestRowCorruptionCompressedNotJSON(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `UPDATE events SET codec = ?, data = ? WHERE segment_id = ? AND seq = 2`,
			EventCodecZstd, zstdRowEncoder().EncodeAll([]byte("not json"), nil), segment))
	})
	if _, err := reader.Read(bg, 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 2 is invalid") {
		t.Fatalf("read: %v", err)
	}
}

func TestRowCorruptionMalformedEnvelope(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `UPDATE events SET surface_op = ? WHERE segment_id = ? AND seq = 2`, `{"op":"rewrite"}`, segment))
	})
	if _, err := reader.Read(bg, 0, sessionpersistence.ReadAll); err == nil ||
		!strings.Contains(err.Error(), "stored event at index 2 is invalid") {
		t.Fatalf("read: %v", err)
	}
}

func TestRowCorruptionInvalidStoredColumns(t *testing.T) {
	reader := corruptRows(t, func(db *sql.DB, segment int64) {
		must(t, errExec(db, `UPDATE events SET ignorable = 2 WHERE segment_id = ? AND seq = 0`, segment))
	})
	if _, err := reader.Read(bg, 0, 1); err == nil || !strings.Contains(err.Error(), "stored SQLite event row is invalid") {
		t.Fatalf("read: %v", err)
	}
}

func errExec(db *sql.DB, query string, args ...any) error {
	_, err := db.Exec(query, args...)
	return err
}

func TestRowPluginConfigDefaults(t *testing.T) {
	parse := func(value map[string]any) (Config, error) {
		return schemastery.Parse[Config](ConfigSchema, value)
	}
	config, err := parse(map[string]any{"root": "r"})
	must(t, err)
	if config.Root != "r" || config.Compression != "zstd" || config.ListConcurrency != 3 || config.Recovery != "replace" ||
		config.ColdAfterDays == nil || *config.ColdAfterDays != 30 {
		t.Fatalf("defaults %+v", config)
	}
	config, err = parse(map[string]any{"root": "r", "compression": "none", "listConcurrency": 1, "recovery": "report"})
	must(t, err)
	if config.Compression != "none" || config.ListConcurrency != 1 || config.Recovery != "report" || *config.ColdAfterDays != 30 {
		t.Fatalf("overrides %+v", config)
	}
	for _, invalid := range []map[string]any{
		{"compression": "none"},
		{"root": "r", "compression": "gzip"},
		{"root": "r", "listConcurrency": 0},
		{"root": "r", "recovery": "ignore"},
	} {
		if _, err := parse(invalid); err == nil {
			t.Fatalf("accepted %v", invalid)
		}
	}
}

func TestRowDefaultCompressionAndDerivations(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	writer, err := m.persistence.Create(bg, persistencetest.Meta("rows", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, []session.SessionEvent{rowEvent(t, 0), rowLarge(t, 1)}))
	must(t, writer.Close())
	must(t, m.root.DisposeAll())
	db := schemaDatabase(t, filepath.Join(root, ".segments", "sessions.sqlite"))
	var codecs []int64
	rows, err := db.Query(`SELECT codec FROM events ORDER BY seq`)
	must(t, err)
	for rows.Next() {
		var codec int64
		must(t, rows.Scan(&codec))
		codecs = append(codecs, codec)
	}
	must(t, rows.Err())
	rows.Close()
	if len(codecs) != 2 || codecs[0] != EventCodecJSON || codecs[1] != EventCodecZstd {
		t.Fatalf("codecs %v", codecs)
	}
	var names []string
	derivations, err := db.Query(`SELECT name FROM derivations ORDER BY name`)
	must(t, err)
	for derivations.Next() {
		var name string
		must(t, derivations.Scan(&name))
		names = append(names, name)
	}
	must(t, derivations.Err())
	derivations.Close()
	want := []string{"compactions", "llm_calls", "tool_calls", "tool_results"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("derivations %v", names)
	}
}
