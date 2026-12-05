// Port of selected cases from DSH session-persistence-jsonl/tests
// (jsonl.spec.ts, zstd.spec.ts, generation.spec.ts, lease.spec.ts) plus the
// DSH-produced historical migration golden.

package sessionpersistencejsonl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

var bg = context.Background()

func TestPathEncoding(t *testing.T) {
	cases := map[string]string{".": "~002E", "..": "~002E~002E", "a~b": "a~007Eb", "é😀": "~00E9~D83D~DE00", "ok-._9": "ok-._9"}
	for raw, want := range cases {
		if got, _ := EncodeSegment(raw); got != want {
			t.Errorf("EncodeSegment(%q) = %q, want %q", raw, got, want)
		}
	}
	keys := map[string]string{"/": "--root--", "/work/proj": "--work-proj--", `C:\Users\a b`: "--C-Users-a~0020b--", "//x//y/": "--x-y---"}
	for cwd, want := range keys {
		if got, _ := ProjectKey(cwd); got != want {
			t.Errorf("ProjectKey(%q) = %q, want %q", cwd, got, want)
		}
	}
	if long, _ := ProjectKey("/" + strings.Repeat("a", 300)); len(long) != 255 {
		t.Errorf("project key length %d", len(long))
	}
	if _, err := EncodeSegment(""); err == nil {
		t.Error("empty segment accepted")
	}
	if name := GenerationLogFilename(4, CompressionZstd); name != "session.v4.jsonl.zstd" {
		t.Error(name)
	}
	if v, ok := ParseGenerationLogFilename("session.jsonl", CompressionNone); !ok || v != 0 {
		t.Error("v0 filename")
	}
}

func TestZstdFrameLayout(t *testing.T) {
	root := t.TempDir()
	backend := newTestBackend(t, root, CompressionZstd)
	defer backend.Dispose()
	empty, _ := backend.Persistence.Create(bg, persistencetest.Meta("empty", "/p"), nil)
	must(t, empty.Flush(bg))
	must(t, empty.Close())
	data := readLog(t, root, "/p", "empty", CompressionZstd)
	if scan, _ := ScanZstdFrames(data, 0); len(scan.Frames) != 1 {
		t.Fatalf("empty session frames %d", len(scan.Frames))
	}
	handle, _ := backend.Persistence.Create(bg, persistencetest.Meta("framed", "/p"), nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	first := readLog(t, root, "/p", "framed", CompressionZstd)
	must(t, handle.Append(bg, persistencetest.SecondTurn(t)))
	must(t, handle.Close())
	second := readLog(t, root, "/p", "framed", CompressionZstd)
	if !bytes.HasPrefix(second, first) {
		t.Fatal("append rewrote prior bytes")
	}
	scan, _ := ScanZstdFrames(second, 0)
	if len(scan.Frames) != 3 || scan.TornStart != -1 {
		t.Fatalf("frames %d torn %d", len(scan.Frames), scan.TornStart)
	}
	for _, frame := range scan.Frames {
		if second[frame.Start+4]&0x04 == 0 {
			t.Fatal("frame without checksum flag")
		}
	}
	if limited, _ := ScanZstdFrames(second, 1); len(limited.Frames) != 1 {
		t.Fatal("frame limit")
	}
	if _, err := ScanZstdFrames([]byte{1, 2, 3, 4, 5}, 0); err == nil || !strings.Contains(err.Error(), "invalid frame magic at byte 0") {
		t.Fatalf("magic: %v", err)
	}
}

func readLog(t *testing.T, root, cwd string, id session.SessionID, compression JsonlCompression) []byte {
	t.Helper()
	path, err := LogPath(root, cwd, id, compression)
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func appendRaw(t *testing.T, root, cwd string, id session.SessionID, compression JsonlCompression, tail []byte) {
	t.Helper()
	path, _ := LogPath(root, cwd, id, compression)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	defer file.Close()
	_, err = file.Write(tail)
	must(t, err)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func readSeqs(t *testing.T, p sessionpersistence.SessionPersistence, id session.SessionID) []int {
	t.Helper()
	handle, err := p.Open(bg, id, sessionpersistence.AccessRead)
	must(t, err)
	defer handle.Close()
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	return persistencetest.Seqs(result.Events)
}

func TestZstdTornFrameRecoveryAndRewrite(t *testing.T) {
	root := t.TempDir()
	var warnings []string
	tracker := NewJsonlBackendTracker(Name)
	p, err := NewJsonlSessionPersistence(Config{Root: root}, tracker, func(m string) { warnings = append(warnings, m) })
	must(t, err)
	defer tracker.closeAll()
	header := persistencetest.Meta("recover-torn", "/proj")
	handle, _ := p.Create(bg, header, nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	committed := readLog(t, root, "/proj", header.ID, CompressionZstd)
	noise := strings.Repeat("0123456789abcdefghijklmnopqrstuvwxyz", 10000)
	plaintext := `{"type":"turn/start","seq":6,"time":7,"data":{"turn":2}}` + "\n" +
		`{"type":"step/start","seq":7,"time":8,"data":{"turn":2,"step":1}}` + "\n" +
		`{"type":"assistant/attempt","seq":8,"time":9,"data":{"turn":2,"step":1,"stream":[{"type":"text-chunks","time0":9,"index":0,"dt":[],"texts":["` + noise + `"]}]}}` + "\n"
	frame := CompressZstdFrame([]byte(plaintext))
	// Cut inside the final block so the first records' block is complete.
	appendRaw(t, root, "/proj", header.ID, CompressionZstd, frame[:len(frame)-8])
	recovered, _ := DecompressZstdPrefix(frame[:len(frame)-8])
	expectRecovered := bytes.Count(recovered, []byte("\n"))
	got := readSeqs(t, p, header.ID)
	if len(got) != 6+expectRecovered {
		t.Fatalf("recovered seqs %v (prefix lines %d)", got, expectRecovered)
	}
	if !bytes.Equal(readLog(t, root, "/proj", header.ID, CompressionZstd)[:len(committed)], committed) {
		t.Fatal("read repaired bytes")
	}
	writer, err := p.Open(bg, header.ID, sessionpersistence.AccessWrite)
	must(t, err)
	next := len(got)
	closers := persistencetest.Events(t, `{"type":"turn/end","seq":`+itoa(next)+`,"time":11,"data":{"turn":2,"reason":{"kind":"interrupted"}}}`)
	if next == 8 {
		closers = persistencetest.Events(t,
			`{"type":"step/end","seq":8,"time":10,"data":{"turn":2,"step":1}}`,
			`{"type":"turn/end","seq":9,"time":11,"data":{"turn":2,"reason":{"kind":"interrupted"}}}`)
	}
	must(t, writer.Append(bg, closers))
	must(t, writer.Close())
	repaired := readLog(t, root, "/proj", header.ID, CompressionZstd)
	if !bytes.HasPrefix(repaired, committed) {
		t.Fatal("repair rewrote committed bytes")
	}
	if scan, _ := ScanZstdFrames(repaired, 0); scan.TornStart != -1 {
		t.Fatal("torn tail survived the repair")
	}
	if len(readSeqs(t, p, header.ID)) != next+len(closers) {
		t.Fatal("repaired log length")
	}
	if !slices.Contains(warnings, `session-persistence-jsonl: session "recover-torn" recovered from a torn tail; incomplete tail bytes were discarded`) {
		t.Fatalf("warnings %v", warnings)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestZstdChecksumTornFrameRecoversInFull(t *testing.T) {
	root := t.TempDir()
	backend := newTestBackend(t, root, CompressionZstd)
	defer backend.Dispose()
	header := persistencetest.Meta("partial-checksum", "")
	handle, _ := backend.Persistence.Create(bg, header, nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	frame := CompressZstdFrame([]byte(`{"type":"turn/start","seq":6,"time":7,"data":{"turn":2}}` + "\n" + `{"type":"turn/end","seq":7,"time":8,"data":{"turn":2,"reason":{"kind":"completed"}}}` + "\n"))
	appendRaw(t, root, "", header.ID, CompressionZstd, frame[:len(frame)-1])
	if got := readSeqs(t, backend.Persistence, header.ID); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("seqs %v", got)
	}
}

func TestZstdHeaderTornFrameDroppedAndCompleteTornRecordRejected(t *testing.T) {
	root := t.TempDir()
	backend := newTestBackend(t, root, CompressionZstd)
	defer backend.Dispose()
	header := persistencetest.Meta("partial-magic", "")
	handle, _ := backend.Persistence.Create(bg, header, nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	committed := readLog(t, root, "", header.ID, CompressionZstd)
	appendRaw(t, root, "", header.ID, CompressionZstd, []byte{0x28, 0xB5})
	if got := readSeqs(t, backend.Persistence, header.ID); len(got) != 6 {
		t.Fatalf("seqs %v", got)
	}
	if !bytes.Equal(readLog(t, root, "", header.ID, CompressionZstd), append(committed, 0x28, 0xB5)) {
		t.Fatal("reads must not repair")
	}
	other := persistencetest.Meta("complete-bad-jsonl", "")
	handle, _ = backend.Persistence.Create(bg, other, nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	appendRaw(t, root, "", other.ID, CompressionZstd, CompressZstdFrame([]byte(`{"type":"turn/start"`)))
	_, err := backend.Persistence.Open(bg, other.ID, sessionpersistence.AccessWrite)
	if err == nil || !strings.Contains(err.Error(), "complete frame contains a torn JSONL record") {
		t.Fatalf("expected torn record refusal, got %v", err)
	}
}

func TestEncodingSelectionAndFlatLayout(t *testing.T) {
	root := t.TempDir()
	zstd := newTestBackend(t, root, CompressionZstd)
	handle, _ := zstd.Persistence.Create(bg, persistencetest.Meta("enc", "/p"), nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	zstd.Dispose()
	plain := newTestBackend(t, root, CompressionNone)
	defer plain.Dispose()
	_, err := plain.Persistence.List(bg)
	if err == nil || !strings.Contains(err.Error(), `uses .jsonl.zstd, but this backend is configured for compression "none"`) {
		t.Fatalf("mismatch: %v", err)
	}
	flatRoot := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(flatRoot, "--p--"), 0o700))
	must(t, os.WriteFile(filepath.Join(flatRoot, "--p--", "x.jsonl"), []byte("{}\n"), 0o600))
	flat := newTestBackend(t, flatRoot, CompressionNone)
	defer flat.Dispose()
	_, err = flat.Persistence.List(bg)
	if err == nil || !strings.Contains(err.Error(), "unsupported flat-file layout") {
		t.Fatalf("flat: %v", err)
	}
}

func TestWriteLeaseExcludesSecondInstance(t *testing.T) {
	root := t.TempDir()
	first := newTestBackend(t, root, CompressionNone)
	defer first.Dispose()
	handle, _ := first.Persistence.Create(bg, persistencetest.Meta("leased", ""), nil)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	second := newTestBackend(t, root, CompressionNone)
	defer second.Dispose()
	_, err := second.Persistence.Open(bg, "leased", sessionpersistence.AccessWrite)
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if !errors.As(err, &owned) {
		t.Fatalf("expected lease contention, got %v", err)
	}
	// Reads never take the lease.
	if got := readSeqs(t, second.Persistence, "leased"); len(got) != 6 {
		t.Fatalf("seqs %v", got)
	}
	must(t, handle.Close())
	writer, err := second.Persistence.Open(bg, "leased", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, writer.Close())
	if _, err := os.Stat(filepath.Join(root, "_no-cwd", "leased", LeaseFilename)); err != nil {
		t.Fatal("lease file missing")
	}
}

func TestHistoricalMigrationMatchesDSHPublication(t *testing.T) {
	root := t.TempDir()
	copyTree(t, "testdata/golden/migration-input", root)
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	const id = session.SessionID("{{session:1}}")
	snapshot, err := backend.Persistence.Stat(bg, id)
	must(t, err)
	if snapshot == nil || snapshot.FormatStatus != sessionpersistence.FormatMigrationRequired {
		t.Fatalf("snapshot %+v", snapshot)
	}
	// A read serves the migrated log without publishing a successor.
	seqs := readSeqs(t, backend.Persistence, id)
	dir := filepath.Join(root, "--workspace--", "~007B~007Bsession~003A1~007D~007D")
	if _, err := os.Stat(filepath.Join(dir, "session.v4.jsonl")); !os.IsNotExist(err) {
		t.Fatal("read published a successor")
	}
	writer, err := backend.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
	must(t, err)
	must(t, writer.Close())
	got, err := os.ReadFile(filepath.Join(dir, "session.v4.jsonl"))
	must(t, err)
	want, err := os.ReadFile(filepath.Join("testdata/golden/migration-none/--workspace--/~007B~007Bsession~003A1~007D~007D/session.v4.jsonl"))
	must(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("published v4 differs from DSH:\nDSH %s\nGo  %s", want, got)
	}
	if after := readSeqs(t, backend.Persistence, id); !slices.Equal(after, seqs) {
		t.Fatal("published generation reads differently")
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("stage left behind: %s", entry.Name())
		}
	}
}

func TestLiveRoutingThroughSessionStore(t *testing.T) {
	root := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := ctx.Plugin(Plugin{}, map[string]any{"root": root, "compression": "none"})
	must(t, err)
	_ = fiber
	store, ok := ctx.Get(session.Key)
	persistence, ok2 := ctx.Get(sessionpersistence.Key)
	if !ok || !ok2 {
		t.Fatal("services missing")
	}
	header := session.BuildSessionHeader("live", nil)
	handle, err := persistence.Create(bg, header, nil)
	must(t, err)
	live, err := store.Create(ctx, "live", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{CreatedAt: &header.CreatedAt}})
	must(t, err)
	if _, err := live.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	participated, err := store.Flush(bg, live)
	must(t, err)
	if !participated {
		t.Fatal("flush did not reach the backend")
	}
	if got := readSeqs(t, persistence, "live"); len(got) != 1 {
		t.Fatalf("flushed seqs %v", got)
	}
	if _, err := live.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(readSeqs(t, persistence, "live")) != 2 {
		if time.Now().After(deadline) {
			t.Fatal("batched live write never landed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	must(t, handle.Close())
}
