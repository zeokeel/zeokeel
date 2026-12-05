// Cross-checks the v3→v4 edge against the published DSH libs, for every
// released-v3 corpus parent.
//
// DSH ships no v3→v4 migration golden (its snapshots are native-writer replay
// oracles), so the byte parity is compared live instead of against a stored
// file:
//
//   - node tools/dshgolden/session-format-edges.mjs v3-to-v4-write <file>
//     restores a snapshot parent through the published
//     historicalSessionFormatCatalog and migrates it with
//     createSessionFormatCatalogWithChildren([]) — exactly DSH's corpus.spec
//     paths — then encodes the current-version physical rows.
//   - this port must produce byte-identical rows for the same input.
//   - Go then writes its rows to a temp file and DSH reads them back
//     (v3-to-v4-read: catalog restore + validateSessionLog), which is the
//     "Go writes, DSH reads" half.
//
// A missing node or published package fails under ZEOKEEL_REQUIRE_INTEROP and
// skips otherwise.

package sessionformatv3tov4_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/testenv"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func dshEdgeCommand(t *testing.T) (bin, script string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "node", err)
	}
	script, err = filepath.Abs("../../../tools/dshgolden/session-format-edges.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		testenv.SkipDependency(t, "tools/dshgolden/session-format-edges.mjs", err)
	}
	if _, err := os.Stat("../../../frontend/node_modules/@deepseek-ai/dsh-session-format-catalog"); err != nil {
		testenv.SkipDependency(t, "the published DSH packages", err)
	}
	return node, script
}

// runDSHEdgeJSON runs one script command and returns its decoded JSON report.
func runDSHEdgeJSON(t *testing.T, command string, args ...string) map[string]sf.Value {
	t.Helper()
	bin, script := dshEdgeCommand(t)
	full := append([]string{script, command}, args...)
	cmd := exec.Command(bin, full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node %s: %v\n%s", command, err, stderr.String())
	}
	var report map[string]json.RawMessage
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("parse node report: %v\n%s", err, out)
	}
	decoded := make(map[string]sf.Value, len(report))
	for key, raw := range report {
		value, err := sf.ParseJSON(raw)
		if err != nil {
			t.Fatalf("parse report member %s: %v", key, err)
		}
		decoded[key] = value
	}
	return decoded
}

// TestCorpusDSHByteParity compares the Go and DSH v3→v4 migration bytes for
// every corpus parent, then has DSH read the Go output.
func TestCorpusDSHByteParity(t *testing.T) {
	paths, err := filepath.Glob("testdata/snapshots/*/*/session.v3.jsonl")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no corpus parents: %v", err)
	}
	cwd, err := filepath.Abs("snapshot-cwd")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.ToSlash(path), "testdata/"), "/session.v3.jsonl")
		t.Run(strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
			parent := restoreFixture(t, strings.TrimPrefix(filepath.ToSlash(path), "testdata/"))
			migrated, err := corpusMigrate(parent, nil)
			if err != nil {
				t.Fatalf("Go migration: %v", err)
			}
			// Go writes the current-version physical rows.
			var goLines bytes.Buffer
			header, err := sessionFormatCatalog.EncodeCurrentHeader(migrated.Header, migrated.InheritedEventCount)
			if err != nil {
				t.Fatal(err)
			}
			goLines.WriteString(sf.Stringify(header) + "\n")
			for _, event := range migrated.Events {
				row, err := sessionFormatCatalog.EncodeCurrentEvent(event)
				if err != nil {
					t.Fatal(err)
				}
				goLines.WriteString(sf.Stringify(row) + "\n")
			}

			// DSH writes the same rows for the same file.
			report := runDSHEdgeJSON(t, "v3-to-v4-write", path, cwd)
			lines, ok := sf.AsArray(report["lines"])
			if !ok {
				t.Fatalf("node report has no lines")
			}
			var dshLines bytes.Buffer
			for _, line := range lines {
				text, _ := line.(string)
				dshLines.WriteString(text + "\n")
			}
			if !bytes.Equal(goLines.Bytes(), dshLines.Bytes()) {
				goSplit := bytes.Split(goLines.Bytes(), []byte("\n"))
				dshSplit := bytes.Split(dshLines.Bytes(), []byte("\n"))
				for i := 0; i < len(goSplit) || i < len(dshSplit); i++ {
					var line, want []byte
					if i < len(goSplit) {
						line = goSplit[i]
					}
					if i < len(dshSplit) {
						want = dshSplit[i]
					}
					if !bytes.Equal(line, want) {
						t.Fatalf("Go and DSH disagree on v4 row %d:\n go %s\ndsh %s", i+1, line, want)
					}
				}
				t.Fatal("Go and DSH disagree on the v4 rows")
			}

			// Go writes, DSH reads: DSH restores the Go bytes and validates the
			// installed Session log over them.
			out := filepath.Join(t.TempDir(), "go-v4.jsonl")
			if err := os.WriteFile(out, goLines.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			read := runDSHEdgeJSON(t, "v3-to-v4-read", out)
			if got, _ := read["events"].(float64); int(got) != len(migrated.Events) {
				t.Fatalf("DSH read %v events, Go wrote %d", read["events"], len(migrated.Events))
			}
		})
	}
}
