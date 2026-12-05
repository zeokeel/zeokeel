// Go-only: DSH↔Go compatibility against SQLite roots written by the
// published DSH session-persistence-sqlite plugin
// (tools/dshgolden/session-persistence-sqlite.mjs replaying
// testdata/golden/scenario.json, plus a legacy JSONL import).
//
//   - DSH → Go: the DSH databases open and read back the scenario.
//   - Schema/rows: Go replays the same scenario; sqlite_master SQL, pragmas
//     and every table row match DSH's dump, except segment UUIDs and the
//     zstd payload bytes (compared decompressed).
//   - Go → DSH: the published DSH plugin reads a Go-written root (skipped
//     without node).

package sessionpersistencesqlite

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/testenv"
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

func loadScenario(t *testing.T, path string) []goldenSession {
	t.Helper()
	raw, err := os.ReadFile(path)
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

func (g goldenSession) events() []session.SessionEvent {
	var out []session.SessionEvent
	for _, batch := range g.Batches {
		out = append(out, batch...)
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
		if rel == "dump.json" {
			return nil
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

// repoPlaceholder stands in for the checkout root inside the committed DSH
// routing records. The published plugin writes the database's absolute path,
// so the fixtures would otherwise only pass in the directory they were
// generated in; the test expands the placeholder to this checkout instead
// (same convention as the {{cwd}}/{{tools}} tokens in session-format-catalog).
const repoPlaceholder = "{{repo}}"

// repoRoot is the checkout root: the nearest ancestor of the test's working
// directory holding go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	must(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", dir)
		}
		dir = parent
	}
}

// relocate checks each DSH routing record byte-for-byte against the Go
// encoding for the original database path ({{repo}} expanded to this
// checkout), then points it at the copy (the documented "restore the
// original configuration" step).
func relocate(t *testing.T, golden, root string) {
	t.Helper()
	original, err := filepath.Abs(filepath.Join(golden, ".segments", "sessions.sqlite"))
	must(t, err)
	repo := repoRoot(t)
	moved := filepath.Join(root, ".segments", "sessions.sqlite")
	entries, err := os.ReadDir(filepath.Join(root, ".segments"))
	must(t, err)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(root, ".segments", entry.Name())
		data, err := os.ReadFile(path)
		must(t, err)
		expanded := strings.ReplaceAll(string(data), repoPlaceholder, repo)
		var record struct{ ID string }
		must(t, json.Unmarshal([]byte(expanded), &record))
		want := sf.Stringify(sf.NewObject("id", record.ID, "database", original)) + "\n"
		if expanded != want {
			t.Fatalf("routing record %s:\n got %q\nwant %q", entry.Name(), expanded, want)
		}
		if entry.Name() != markerName(session.SessionID(record.ID)) {
			t.Fatalf("routing record name %s for %q", entry.Name(), record.ID)
		}
		must(t, os.WriteFile(path, []byte(sf.Stringify(sf.NewObject("id", record.ID, "database", moved))+"\n"), 0o600))
	}
}

func readSession(t *testing.T, p sessionpersistence.SessionPersistence, id session.SessionID) (session.SessionHeader, []session.SessionEvent) {
	t.Helper()
	handle, err := p.Open(bg, id, sessionpersistence.AccessRead)
	must(t, err)
	defer func() { must(t, handle.Close()) }()
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	return handle.Header(), result.Events
}

// storedHeader is the header as the SQLite backend decodes it: zod's
// `delegationDepth` default of 0 is always present.
func storedHeader(t *testing.T, header session.SessionHeader) session.SessionHeader {
	t.Helper()
	out, err := sessionpersistence.MaterializeCreateHeader(header)
	must(t, err)
	if out.DelegationDepth == nil {
		zero := 0
		out.DelegationDepth = &zero
	}
	return out
}

// sameHeader compares headers as JSON values (key order is not part of the
// in-memory header).
func sameHeader(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

func mustJSON(v sf.Value) []byte { return []byte(sf.Stringify(v)) }

func TestGoldenDshDatabasesRead(t *testing.T) {
	scenario := loadScenario(t, "testdata/golden/scenario.json")
	for _, compression := range []string{"none", "zstd"} {
		t.Run(compression, func(t *testing.T) {
			golden := filepath.Join("testdata/golden", compression)
			root := t.TempDir()
			copyTree(t, golden, root)
			relocate(t, golden, root)
			m := mount(t, root, map[string]any{"compression": compression, "coldAfterDays": 0})
			t.Cleanup(func() { _ = m.root.DisposeAll() })
			list, err := m.persistence.List(bg)
			must(t, err)
			if len(list) != len(scenario) {
				t.Fatalf("listed %d sessions", len(list))
			}
			for _, entry := range scenario {
				header, events := readSession(t, m.persistence, entry.Header.ID)
				want := storedHeader(t, entry.Header)
				if !sameHeader(mustJSON(header.ToObject()), mustJSON(want.ToObject())) {
					t.Fatalf("%s header %s", entry.Header.ID, mustJSON(header.ToObject()))
				}
				if !persistencetest.EqualEvents(events, entry.events()) {
					t.Fatalf("%s events differ", entry.Header.ID)
				}
			}
		})
	}
}

func TestGoldenDshImportRead(t *testing.T) {
	scenario := loadScenario(t, "../session-persistence-jsonl/testdata/golden/scenario.json")
	golden := "testdata/golden/import"
	root := t.TempDir()
	copyTree(t, golden, root)
	relocate(t, golden, root)
	m := mount(t, root, map[string]any{"compression": "none", "coldAfterDays": 0})
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	for _, entry := range scenario {
		_, events := readSession(t, m.persistence, entry.Header.ID)
		if !persistencetest.EqualEvents(events, entry.events()) {
			t.Fatalf("%s events differ", entry.Header.ID)
		}
	}
}

// writeScenario replays scenario through the Go plugin into a fresh root.
func writeScenario(t *testing.T, scenario []goldenSession, compression string) string {
	t.Helper()
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": compression, "coldAfterDays": 0})
	for _, entry := range scenario {
		handle, err := m.persistence.Create(bg, entry.Header, nil)
		must(t, err)
		for _, batch := range entry.Batches {
			must(t, handle.Append(bg, batch))
		}
		must(t, handle.Flush(bg))
		must(t, handle.Close())
	}
	must(t, m.root.DisposeAll())
	return root
}

// dumpDatabase mirrors the node:sqlite dump of the golden script.
func dumpDatabase(t *testing.T, path string) map[string]any {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	must(t, err)
	defer db.Close()
	scalar := func(query string) any {
		var v any
		must(t, db.QueryRow(query).Scan(&v))
		return v
	}
	query := func(q string) ([]map[string]any, error) {
		rows, err := db.Query(q)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		columns, _ := rows.Columns()
		var out []map[string]any
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				return nil, err
			}
			record := map[string]any{}
			for i, column := range columns {
				if b, ok := values[i].([]byte); ok {
					record[column] = map[string]any{"hex": hex.EncodeToString(b)}
				} else {
					record[column] = values[i]
				}
			}
			out = append(out, record)
		}
		return out, rows.Err()
	}
	schema, err := query("SELECT type, name, tbl_name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name")
	must(t, err)
	tables := map[string]any{}
	names, err := query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	must(t, err)
	for _, name := range names {
		rows, err := query(`SELECT * FROM "` + name["name"].(string) + `" ORDER BY rowid`)
		if err != nil {
			rows, err = query(`SELECT * FROM "` + name["name"].(string) + `"`)
			must(t, err)
		}
		if rows == nil {
			rows = []map[string]any{}
		}
		tables[name["name"].(string)] = rows
	}
	out := map[string]any{
		"user_version":   scalar("PRAGMA user_version"),
		"application_id": scalar("PRAGMA application_id"),
		"journal_mode":   scalar("PRAGMA journal_mode"),
		"schema":         schema,
		"tables":         tables,
	}
	return normalizeDump(t, out)
}

// normalizeDump round-trips through JSON and masks what legitimately
// differs: segment UUIDs and zstd payload bytes (decompressed instead).
func normalizeDump(t *testing.T, dump any) map[string]any {
	t.Helper()
	data, err := json.Marshal(dump)
	must(t, err)
	var out map[string]any
	must(t, json.Unmarshal(data, &out))
	tables := out["tables"].(map[string]any)
	for _, row := range tables["segments"].([]any) {
		row.(map[string]any)["segment_uuid"] = "<uuid>"
	}
	for _, row := range tables["events"].([]any) {
		record := row.(map[string]any)
		if blob, ok := record["data"].(map[string]any); ok && record["codec"] == float64(EventCodecZstd) {
			raw, err := hex.DecodeString(blob["hex"].(string))
			must(t, err)
			plain, err := zstdDecompress(raw)
			must(t, err)
			record["data"] = map[string]any{"zstd": string(plain)}
		}
	}
	return out
}

func loadDump(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	var out any
	must(t, json.Unmarshal(data, &out))
	return normalizeDump(t, out)
}

func diffDump(t *testing.T, got, want map[string]any) {
	t.Helper()
	for _, key := range []string{"user_version", "application_id", "journal_mode", "schema"} {
		if !reflect.DeepEqual(got[key], want[key]) {
			g, _ := json.MarshalIndent(got[key], "", " ")
			w, _ := json.MarshalIndent(want[key], "", " ")
			t.Errorf("%s differs:\n got %s\nwant %s", key, g, w)
		}
	}
	gt, wt := got["tables"].(map[string]any), want["tables"].(map[string]any)
	for name, rows := range wt {
		if !reflect.DeepEqual(gt[name], rows) {
			g, _ := json.Marshal(gt[name])
			w, _ := json.Marshal(rows)
			t.Errorf("table %s differs:\n got %s\nwant %s", name, g, w)
		}
	}
	if len(gt) != len(wt) {
		t.Errorf("table count %d, want %d", len(gt), len(wt))
	}
}

func TestGoldenRowsMatchDsh(t *testing.T) {
	scenario := loadScenario(t, "testdata/golden/scenario.json")
	for _, compression := range []string{"none", "zstd"} {
		t.Run(compression, func(t *testing.T) {
			root := writeScenario(t, scenario, compression)
			got := dumpDatabase(t, filepath.Join(root, ".segments", "sessions.sqlite"))
			want := loadDump(t, filepath.Join("testdata/golden", compression, "dump.json"))
			diffDump(t, got, want)
		})
	}
}

func TestGoldenImportMatchesDsh(t *testing.T) {
	root := t.TempDir()
	copyTree(t, "../session-persistence-jsonl/testdata/golden/none", root)
	m := mount(t, root, map[string]any{"compression": "none", "coldAfterDays": 0})
	handle, err := m.persistence.Open(bg, "golden-basic", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, handle.Close())
	must(t, m.root.DisposeAll())
	got := dumpDatabase(t, filepath.Join(root, ".segments", "sessions.sqlite"))
	diffDump(t, got, loadDump(t, "testdata/golden/import/dump.json"))
}

func TestGoldenDshReadsGoDatabase(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "node", err)
	}
	script, _ := filepath.Abs("../../../tools/dshgolden/session-persistence-sqlite.mjs")
	if _, err := os.Stat("../../../frontend/node_modules/@deepseek-ai/dsh-session-persistence-sqlite"); err != nil {
		t.Skip("published DSH packages not installed")
	}
	scenario := loadScenario(t, "testdata/golden/scenario.json")
	for _, compression := range []string{"none", "zstd"} {
		t.Run(compression, func(t *testing.T) {
			root := writeScenario(t, scenario, compression)
			out, err := exec.Command(node, script, "verify", root, compression).Output()
			if err != nil {
				t.Fatalf("DSH verify: %v\n%s", err, out)
			}
			var read map[string]struct {
				Header     json.RawMessage
				EventCount int
				Events     []json.RawMessage
			}
			must(t, json.Unmarshal(out, &read))
			if len(read) != len(scenario) {
				t.Fatalf("DSH listed %d sessions", len(read))
			}
			for _, entry := range scenario {
				got, ok := read[string(entry.Header.ID)]
				if !ok {
					t.Fatalf("DSH missed %s", entry.Header.ID)
				}
				want := storedHeader(t, entry.Header)
				if !sameHeader(got.Header, mustJSON(want.ToObject())) {
					t.Fatalf("DSH header %s, want %s", got.Header, sf.Stringify(want.ToObject()))
				}
				lines := make([]string, len(got.Events))
				for i, event := range got.Events {
					lines[i] = string(event)
				}
				if !persistencetest.EqualEvents(persistencetest.Events(t, lines...), entry.events()) || got.EventCount != len(lines) {
					t.Fatalf("DSH read %s differently", entry.Header.ID)
				}
			}
		})
	}
}
