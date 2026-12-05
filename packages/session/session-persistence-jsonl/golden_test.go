// Go-only: DSH↔Go byte compatibility against roots written by the published
// DSH JsonlSessionPersistence (tools/dshgolden/session-persistence-jsonl.mjs
// replaying testdata/golden/scenario.json).

package sessionpersistencejsonl

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/winsafe"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

type goldenSession struct {
	Header  session.SessionHeader
	Batches [][]session.SessionEvent
}

func loadScenario(t *testing.T) []goldenSession {
	t.Helper()
	raw, err := os.ReadFile("testdata/golden/scenario.json")
	if err != nil {
		t.Fatal(err)
	}
	var scenario struct {
		Sessions []struct {
			Header  session.SessionHeader `json:"header"`
			Batches [][]json.RawMessage   `json:"batches"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &scenario); err != nil {
		t.Fatal(err)
	}
	out := make([]goldenSession, len(scenario.Sessions))
	for i, entry := range scenario.Sessions {
		out[i].Header = entry.Header
		for _, batch := range entry.Batches {
			lines := make([]string, len(batch))
			for j, line := range batch {
				lines[j] = string(line)
			}
			out[i].Batches = append(out[i].Batches, persistencetest.Events(t, lines...))
		}
	}
	return out
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		// Committed names are Windows-safe escapes of DSH's (internal/winsafe).
		target := filepath.Join(to, filepath.FromSlash(winsafe.DecodeRel(rel)))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func treeFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		data, err := os.ReadFile(path)
		out[winsafe.DecodeRel(rel)] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func zstdPlaintextFrames(t *testing.T, data []byte) [][]byte {
	t.Helper()
	scan, err := ScanZstdFrames(data, 0)
	if err != nil || scan.TornStart >= 0 {
		t.Fatalf("scan: %v torn %d", err, scan.TornStart)
	}
	var frames [][]byte
	if err := DecodeZstdFrames(data, scan.Frames, func(plaintext []byte) error {
		frames = append(frames, append([]byte(nil), plaintext...))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return frames
}

func TestGoldenReadsDSHWrittenRoots(t *testing.T) {
	scenario := loadScenario(t)
	bg := context.Background()
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			copyTree(t, filepath.Join("testdata/golden", string(compression)), root)
			backend := newTestBackend(t, root, compression)
			defer backend.Dispose()
			list, err := backend.Persistence.List(bg)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != len(scenario) {
				t.Fatalf("listed %d sessions", len(list))
			}
			for _, entry := range scenario {
				snapshot, err := backend.Persistence.Stat(bg, entry.Header.ID)
				if err != nil || snapshot == nil {
					t.Fatalf("stat %s: %v", entry.Header.ID, err)
				}
				if snapshot.FormatStatus != sessionpersistence.FormatCurrent || snapshot.Header.ID != entry.Header.ID ||
					snapshot.Header.Cwd != entry.Header.Cwd || snapshot.Header.AgentPreset != entry.Header.AgentPreset {
					t.Fatalf("snapshot %+v", snapshot)
				}
				handle, err := backend.Persistence.Open(bg, entry.Header.ID, sessionpersistence.AccessRead)
				if err != nil {
					t.Fatal(err)
				}
				got, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
				if err != nil {
					t.Fatal(err)
				}
				if want := slices.Concat(entry.Batches...); !persistencetest.EqualEvents(got.Events, want) {
					t.Fatalf("%s events differ: %v", entry.Header.ID, persistencetest.Seqs(got.Events))
				}
				_ = handle.Close()
			}
			// A Go writer continues a DSH-written log.
			writer, err := backend.Persistence.Open(bg, "golden-basic", sessionpersistence.AccessWrite)
			if err != nil {
				t.Fatal(err)
			}
			next := persistencetest.Events(t, `{"type":"turn/start","seq":9,"time":12,"data":{"turn":3}}`)
			if err := writer.Append(bg, next); err != nil {
				t.Fatal(err)
			}
			got, err := writer.Read(bg, 0, sessionpersistence.ReadAll)
			if err != nil || len(got.Events) != 10 {
				t.Fatalf("continued read: %d %v", len(got.Events), err)
			}
			_ = writer.Close()
		})
	}
}

func TestGoldenWritesDSHIdenticalRoots(t *testing.T) {
	scenario := loadScenario(t)
	bg := context.Background()
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run(string(compression), func(t *testing.T) {
			root := t.TempDir()
			backend := newTestBackend(t, root, compression)
			for _, entry := range scenario {
				handle, err := backend.Persistence.Create(bg, entry.Header, nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, batch := range entry.Batches {
					if err := handle.Append(bg, batch); err != nil {
						t.Fatal(err)
					}
				}
				if err := handle.Flush(bg); err != nil {
					t.Fatal(err)
				}
				if err := handle.Close(); err != nil {
					t.Fatal(err)
				}
			}
			backend.Dispose()
			want := treeFiles(t, filepath.Join("testdata/golden", string(compression)))
			got := treeFiles(t, root)
			wantPaths, gotPaths := mapKeys(want), mapKeys(got)
			if !slices.Equal(wantPaths, gotPaths) {
				t.Fatalf("layout differs:\nDSH %v\nGo  %v", wantPaths, gotPaths)
			}
			for path, dsh := range want {
				if compression == CompressionNone {
					if !bytes.Equal(dsh, got[path]) {
						t.Fatalf("%s differs:\nDSH %s\nGo  %s", path, dsh, got[path])
					}
					continue
				}
				if filepath.Ext(path) != ".zstd" {
					continue
				}
				dshFrames, goFrames := zstdPlaintextFrames(t, dsh), zstdPlaintextFrames(t, got[path])
				if len(dshFrames) != len(goFrames) {
					t.Fatalf("%s: %d DSH frames, %d Go frames", path, len(dshFrames), len(goFrames))
				}
				for i := range dshFrames {
					if !bytes.Equal(dshFrames[i], goFrames[i]) {
						t.Fatalf("%s frame %d differs:\nDSH %s\nGo  %s", path, i, dshFrames[i], goFrames[i])
					}
				}
			}
		})
	}
}

func mapKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

var _ = sf.Undefined

// TestGoldenExportGoRoot writes the scenario with Go into
// $ZEOKEEL_JSONL_GOLDEN_OUT/<compression> for the DSH verify mode of
// tools/dshgolden/session-persistence-jsonl.mjs (manual cross-check).
func TestGoldenExportGoRoot(t *testing.T) {
	out := os.Getenv("ZEOKEEL_JSONL_GOLDEN_OUT")
	if out == "" {
		t.Skip("ZEOKEEL_JSONL_GOLDEN_OUT not set")
	}
	scenario := loadScenario(t)
	bg := context.Background()
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		backend := newTestBackend(t, filepath.Join(out, string(compression)), compression)
		for _, entry := range scenario {
			handle, err := backend.Persistence.Create(bg, entry.Header, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, batch := range entry.Batches {
				if err := handle.Append(bg, batch); err != nil {
					t.Fatal(err)
				}
			}
			_ = handle.Flush(bg)
			_ = handle.Close()
		}
		backend.Dispose()
	}
}
