// Cross-checks the whole released-v0 → v4 catalog chain against the published
// DSH libs, on the frozen released-v0 session fixtures.
//
// migration_e2e_test.go already pins the Go bytes against DSH-produced goldens
// (testdata/golden/*.current.v4.jsonl from tools/dshgolden/session-migrate.mjs)
// and against the Go-produced regression golden. This test adds the live
// direction pair, so neither side can drift silently:
//
//   - Go cleans each fixture to a physical v0 log ({{cwd}} restored, {{tools}}
//     expanded, projected seq/time filled in), then node
//     tools/dshgolden/session-format-edges.mjs v0-to-v4-write migrates that same
//     log through the published catalog and encodes the current-version rows;
//     the bytes must be identical to this port's.
//   - Go writes its rows to a temp file and DSH reads them back through the
//     catalog with validateSessionLog (v0-to-v4-read).
//
// A missing node or published package fails under ZEOKEEL_REQUIRE_INTEROP and
// skips otherwise.

package sessionformatcatalog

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

func runDSHEdgeReport(t *testing.T, command string, args ...string) map[string]sf.Value {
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

// cleanedV0Log renders a fixture as a physical released-v0 log: the same
// substitutions readFixture applies, plus the seq/time the projected snapshot
// layout leaves out.
func cleanedV0Log(t *testing.T, header sf.Value, rows []sf.Value) []byte {
	t.Helper()
	var out bytes.Buffer
	out.WriteString(sf.Stringify(header) + "\n")
	for _, row := range rows {
		out.WriteString(sf.Stringify(row) + "\n")
	}
	return out.Bytes()
}

func TestReleasedV0ChainMatchesDSH(t *testing.T) {
	paths, err := filepath.Glob("testdata/v0/*.jsonl")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		t.Run(name, func(t *testing.T) {
			header, rows := readFixture(t, path)
			artifact, err := restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent, rows...)
			if err != nil {
				t.Fatalf("Go migration: %v", err)
			}
			goLines := physicalLines(t, artifact)

			// DSH migrates the same physical v0 log.
			dir := t.TempDir()
			cleaned := filepath.Join(dir, "v0.jsonl")
			if err := os.WriteFile(cleaned, cleanedV0Log(t, header, rows), 0o600); err != nil {
				t.Fatal(err)
			}
			report := runDSHEdgeReport(t, "v0-to-v4-write", cleaned)
			lines, ok := sf.AsArray(report["lines"])
			if !ok {
				t.Fatalf("node report has no lines")
			}
			var dshLines bytes.Buffer
			for _, line := range lines {
				text, _ := line.(string)
				dshLines.WriteString(text + "\n")
			}
			if !bytes.Equal(goLines, dshLines.Bytes()) {
				t.Fatalf("Go and DSH disagree on the v4 rows:\n%s", firstLineDiff(goLines, dshLines.Bytes()))
			}

			// Go writes, DSH reads.
			written := filepath.Join(dir, "go-v4.jsonl")
			if err := os.WriteFile(written, goLines, 0o600); err != nil {
				t.Fatal(err)
			}
			read := runDSHEdgeReport(t, "v0-to-v4-read", written)
			if got, _ := read["events"].(float64); int(got) != len(artifact.Events) {
				t.Fatalf("DSH read %v events, Go wrote %d", read["events"], len(artifact.Events))
			}
		})
	}
}
