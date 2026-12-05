// Port of DSH session-persistence-jsonl/tests/v3-restart-migration.spec.ts:
// an interrupted V3 turn is repaired read-only into a verified V4 successor at
// the first write open, the V3 generation keeps its exact bytes, and the
// repair is not repeated on a later open. Also ports the corresponding refusal
// from the same suite: an unsettled restart refuses both accesses without
// publishing anything or touching V3.

package sessionpersistencejsonl

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// v3RestartFixture lays out DSH's interrupted-turn V3 generation.
type v3RestartFixture struct {
	id   session.SessionID
	path string
	dir  string
	rows int
}

func writeV3RestartFixture(t *testing.T, root string, compression JsonlCompression, omitStepEnd bool) v3RestartFixture {
	t.Helper()
	const id = session.SessionID("restart")
	path, err := GenerationLogPath(root, "", id, 3, compression)
	must(t, err)
	message := `{"id":"next","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"continue"}]}`
	rows := []string{
		`{"type":"turn/start","data":{"turn":1}}`,
		`{"type":"step/start","data":{"turn":1,"step":1}}`,
	}
	if !omitStepEnd {
		rows = append(rows, `{"type":"step/end","data":{"turn":1,"step":1}}`)
	}
	rows = append(rows,
		`{"type":"agent/inbox/spliced","data":{"target":"next-turn","inserted":[`+message+`]}}`,
		`{"type":"turn/start","data":{"turn":2}}`,
		`{"type":"user/message","data":`+message+`,"surfaceOp":"append"}`,
		`{"type":"session/title","data":{"title":"continue","source":{"kind":"fallback"},"messageSeqs":[5]}}`,
		`{"type":"turn/end","data":{"turn":2,"reason":{"kind":"completed"}}}`,
	)
	var body strings.Builder
	for seq, row := range rows {
		fmt.Fprintf(&body, "%s\n", injectV3SeqTime(row, seq, seq+10))
	}
	header := `{"type":"session","version":3,"id":"restart","createdAt":1,"isSeeded":false,"delegationDepth":0}` + "\n"
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	if compression == CompressionNone {
		must(t, os.WriteFile(path, []byte(header+body.String()), 0o600))
	} else {
		data := append(CompressZstdFrame([]byte(header)), CompressZstdFrame([]byte(body.String()))...)
		must(t, os.WriteFile(path, data, 0o600))
	}
	return v3RestartFixture{id: id, path: path, dir: filepath.Dir(path), rows: len(rows)}
}

// injectV3SeqTime adds the fixture's seq/time after the leading `{`.
func injectV3SeqTime(row string, seq, at int) string {
	return fmt.Sprintf(`{"seq":%d,"time":%d,%s`, seq, at, row[1:])
}

type fileIdentity struct {
	bytes  []byte
	size   int64
	modUTC int64
}

func identityOf(t *testing.T, path string) fileIdentity {
	t.Helper()
	info, err := os.Stat(path)
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	return fileIdentity{bytes: data, size: info.Size(), modUTC: info.ModTime().UnixNano()}
}

func generationFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == LeaseFilename {
			continue
		}
		out = append(out, entry.Name())
	}
	slices.Sort(out)
	return out
}

func logName(version int, compression JsonlCompression) string {
	return GenerationLogFilename(version, compression)
}

func TestV3RestartPreparesReadOnlyAndPublishesVerifiedV4(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			fixture := writeV3RestartFixture(t, root, compression, false)
			original := identityOf(t, fixture.path)
			before := generationFiles(t, fixture.dir)

			backend := newTestBackend(t, root, compression)
			defer backend.Dispose()
			reader, err := backend.Persistence.Open(bg, fixture.id, sessionpersistence.AccessRead)
			must(t, err)
			handle := reader.(*JsonlSessionHandle)
			if handle.header.Version != 4 {
				t.Fatalf("prepared header version %d", handle.header.Version)
			}
			read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if len(read.Events) != fixture.rows+1 {
				t.Fatalf("prepared %d events, want %d", len(read.Events), fixture.rows+1)
			}
			inserted := read.Events[4].ToObject()
			if inserted.At("type") != "turn/end" || inserted.At("seq") != float64(4) {
				t.Fatalf("inserted event %s", sf.Stringify(inserted))
			}
			data, _ := sf.AsObject(inserted.At("data"))
			if data == nil {
				t.Fatalf("inserted data %s", sf.Stringify(inserted))
			}
			reason, _ := sf.AsObject(data.At("reason"))
			if reason == nil || reason.At("kind") != "interrupted" {
				t.Fatalf("inserted reason %s", sf.Stringify(inserted))
			}
			title := read.Events[7].ToObject()
			titleData, _ := sf.AsObject(title.At("data"))
			seqs, _ := sf.AsArray(titleData.At("messageSeqs"))
			if len(seqs) != 1 || seqs[0] != float64(6) {
				t.Fatalf("title messageSeqs %s", sf.Stringify(title))
			}
			must(t, reader.Close())
			// A read prepares without publishing: V3 and the directory are untouched.
			if after := identityOf(t, fixture.path); !bytes.Equal(after.bytes, original.bytes) || after.size != original.size || after.modUTC != original.modUTC {
				t.Fatal("read changed the V3 generation")
			}
			if after := generationFiles(t, fixture.dir); !slices.Equal(after, before) {
				t.Fatalf("read published: %v -> %v", before, after)
			}

			writer, err := backend.Persistence.Open(bg, fixture.id, sessionpersistence.AccessWrite)
			must(t, err)
			rewritten, err := writer.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(rewritten.Events, read.Events) {
				t.Fatal("the write open reads differently than the prepared read")
			}
			must(t, writer.Close())
			if after := identityOf(t, fixture.path); !bytes.Equal(after.bytes, original.bytes) || after.size != original.size || after.modUTC != original.modUTC {
				t.Fatal("write open changed the V3 generation")
			}
			want := []string{logName(3, compression), logName(4, compression)}
			slices.Sort(want)
			if after := generationFiles(t, fixture.dir); !slices.Equal(after, want) {
				t.Fatalf("published files %v, want %v", after, want)
			}

			// An independent instance reads the published V4 and does not repeat
			// the repair.
			independent := newTestBackend(t, root, compression)
			defer independent.Dispose()
			reopened, err := independent.Persistence.Open(bg, fixture.id, sessionpersistence.AccessRead)
			must(t, err)
			again, err := reopened.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(again.Events, read.Events) {
				t.Fatal("the published generation reads differently")
			}
			must(t, reopened.Close())
			if after := identityOf(t, fixture.path); !bytes.Equal(after.bytes, original.bytes) {
				t.Fatal("reopen changed the V3 generation")
			}
		})
	}
}

func TestV3RestartRefusesUnsettledRestartWithoutPublishing(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			fixture := writeV3RestartFixture(t, root, compression, true)
			original := identityOf(t, fixture.path)
			backend := newTestBackend(t, root, compression)
			defer backend.Dispose()
			for _, access := range []sessionpersistence.SessionAccess{sessionpersistence.AccessRead, sessionpersistence.AccessWrite} {
				_, err := backend.Persistence.Open(bg, fixture.id, access)
				if err == nil || !strings.Contains(err.Error(), "turn/start does not open the expected turn") {
					t.Fatalf("%s open: %v", access, err)
				}
			}
			if after := identityOf(t, fixture.path); !bytes.Equal(after.bytes, original.bytes) || after.modUTC != original.modUTC {
				t.Fatal("refusal changed the V3 generation")
			}
			if after := generationFiles(t, fixture.dir); !slices.Equal(after, []string{logName(3, compression)}) {
				t.Fatalf("refusal published: %v", after)
			}
		})
	}
}
