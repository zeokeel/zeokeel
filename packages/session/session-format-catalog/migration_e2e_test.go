// Go-only end-to-end test: DSH's frozen released-v0 session fixtures run
// through every adjacent edge (v0→v1→v2→v3→v4) of the first-party catalog.
//
// DSH ships no v0→v4 migration golden (its writer.expected.jsonl files are
// native-writer replay oracles, not migration output), so the goldens under
// testdata/golden are produced by this Go port and pin it against regressions;
// regenerate with ZK_UPDATE_GOLDEN=1. Independently of the goldens, every
// migrated event must decode into the v4 typed model generated from DSH's
// persistence-schema.json and re-encode to the same JSON value.

package sessionformatcatalog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/session/session-format/v4events"
)

// readFixture parses a DSH snapshot fixture the way DSH's
// scripts/session-fixture-layout.ts parseFixtureRows does: the projected
// envelope omits seq/time, so a missing seq (seq0 for packed chunk rows) is the
// running event count and a missing time (time0) is 0. The `{{cwd}}` scrub
// token is restored to an absolute path because released headers require one,
// and the `{{tools}}` token is restored from text-turn's tool-schema sidecar
// (DSH session-snapshot suite.ts restorePinnedToolSchemas; text-turn owns the
// readable sidecars of the retained historical inputs).
func readFixture(t *testing.T, path string) (sf.Value, []sf.Value) {
	t.Helper()
	sidecar, err := os.ReadFile("testdata/text-turn--tool-schemas.expected.json")
	if err != nil {
		t.Fatal(err)
	}
	initialTools := o(t, string(sidecar)).At("initial")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte("{{cwd}}"), []byte("/workspace"))
	var header sf.Value
	var rows []sf.Value
	next := 0
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 1<<20), 1<<26)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		value := j(t, line)
		if header == nil {
			header = value
			continue
		}
		record := value.(*sf.Object)
		typ, _ := record.At("type").(string)
		packed := typ == "text-chunks" || typ == "reasoning-chunks" || typ == "tool-call-chunks"
		seqKey, timeKey := "seq", "time"
		if packed {
			seqKey, timeKey = "seq0", "time0"
		}
		if !record.Has(seqKey) {
			record.Set(seqKey, next)
		}
		if !record.Has(timeKey) {
			record.Set(timeKey, 0)
		}
		if typ == "request/header" {
			if data, ok := sf.AsObject(record.At("data")); ok {
				if h, ok := sf.AsObject(data.At("header")); ok && h.At("tools") == "{{tools}}" {
					tools, _ := sf.CloneJSON(initialTools)
					h.Set("tools", tools)
				}
			}
		}
		rows = append(rows, record)
		next += rowCardinality(record)
	}
	return header, rows
}

// rowCardinality mirrors projectedRowCardinality in session-fixture-layout.ts.
func rowCardinality(record *sf.Object) int {
	data, ok := sf.AsObject(record.At("data"))
	if !ok {
		return 1
	}
	key := "texts"
	if record.At("type") == "tool-call-chunks" {
		key = "args"
	}
	if values, ok := sf.AsArray(data.At(key)); ok && len(values) > 0 {
		return len(values)
	}
	return 1
}

// physicalLines encodes an artifact with the current writer: header line, then one line per event.
func physicalLines(t *testing.T, artifact *sf.Artifact) []byte {
	t.Helper()
	var out bytes.Buffer
	header, err := SessionFormatCatalog.EncodeCurrentHeader(artifact.Header, artifact.InheritedEventCount)
	if err != nil {
		t.Fatal(err)
	}
	out.WriteString(sf.Stringify(header) + "\n")
	for _, event := range artifact.Events {
		row, err := SessionFormatCatalog.EncodeCurrentEvent(event)
		if err != nil {
			t.Fatal(err)
		}
		out.WriteString(sf.Stringify(row) + "\n")
	}
	return out.Bytes()
}

func assertTypedV4(t *testing.T, events []sf.Event) {
	t.Helper()
	for _, event := range events {
		typ := sf.EventType(event)
		target, ok := v4events.NewEvent(typ)
		if !ok {
			if event.At("ignorable") != true {
				t.Errorf("migrated event %d has non-v4 type %s", sf.EventSeq(event), typ)
			}
			continue
		}
		raw, err := sf.MarshalJS(event)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, target); err != nil {
			t.Errorf("migrated event %d %s does not fit the v4 schema: %v", sf.EventSeq(event), typ, err)
			continue
		}
		again, err := json.Marshal(target)
		if err != nil {
			t.Fatal(err)
		}
		back, err := sf.ParseJSON(again)
		if err != nil {
			t.Fatal(err)
		}
		if !sf.DeepEqual(back, event) {
			t.Errorf("migrated event %d %s does not round-trip the v4 typed model:\n got %s\nwant %s", sf.EventSeq(event), typ, again, raw)
		}
	}
}

func TestReleasedV0FixturesMigrateToV4(t *testing.T) {
	paths, err := filepath.Glob("testdata/v0/*.jsonl")
	if err != nil || len(paths) == 0 {
		t.Fatal("no fixtures", err)
	}
	update := os.Getenv("ZK_UPDATE_GOLDEN") == "1"
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		t.Run(name, func(t *testing.T) {
			header, rows := readFixture(t, path)
			if !sf.StrictEqual(header.(*sf.Object).At("version"), 0) {
				t.Fatal("fixture is not released v0")
			}
			if result := SessionFormatCatalog.ReadHeader(header); result.Status != "migration-required" || result.StoredVersion != 0 {
				t.Fatalf("%+v", result)
			}
			before := sf.Stringify(sf.NewObject("header", header, "rows", rows))
			var outputs [][]byte
			for _, options := range []sf.RestoreOptions{strictTransformed, strictCurrent} {
				artifact, err := restoreAll(t, mustCatalogWithChildren(t), header, options, rows...)
				if err != nil {
					t.Fatalf("%s: %v", options.Validation, err)
				}
				if !sf.StrictEqual(artifact.Header.At("version"), 4) {
					t.Fatal(sf.Stringify(artifact.Header))
				}
				assertTypedV4(t, artifact.Events)
				out := physicalLines(t, artifact)
				outputs = append(outputs, out)

				// The written v4 log reopens natively to the same artifact.
				var physical []sf.Value
				for _, line := range bytes.Split(bytes.TrimSuffix(out, []byte("\n")), []byte("\n")) {
					physical = append(physical, j(t, string(line)))
				}
				reopened, err := restoreAll(t, SessionFormatCatalog, physical[0], strictCurrent, physical[1:]...)
				if err != nil {
					t.Fatal(err)
				}
				expectEqual(t, artifactValue(reopened), artifactValue(artifact))
			}
			if !bytes.Equal(outputs[0], outputs[1]) {
				t.Fatal("transformed and current validation produced different artifacts")
			}
			if sf.Stringify(sf.NewObject("header", header, "rows", rows)) != before {
				t.Fatal("source rows mutated")
			}
			// DSH-produced goldens (tools/dshgolden/session-migrate.mjs over the
			// published DSH libs) take precedence when present; otherwise the
			// Go-produced regression golden pins the output.
			dshFound := false
			for i, validation := range []string{"transformed", "current"} {
				dshGolden := filepath.Join("testdata", "golden", name+"."+validation+".v4.jsonl")
				want, err := os.ReadFile(dshGolden)
				if err != nil {
					continue
				}
				dshFound = true
				if !bytes.Equal(outputs[i], want) {
					t.Errorf("Go migration differs from DSH golden %s:\n%s", dshGolden, firstLineDiff(outputs[i], want))
				}
			}
			if dshFound {
				return
			}
			golden := filepath.Join("testdata", "golden", name+".v4.jsonl")
			if update {
				if err := os.WriteFile(golden, outputs[0], 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("missing golden (run with ZK_UPDATE_GOLDEN=1): %v", err)
			}
			if !bytes.Equal(outputs[0], want) {
				t.Fatalf("migrated output differs from %s:\n%s", golden, firstLineDiff(outputs[0], want))
			}
		})
	}
}

// DSH session-persistence-jsonl tests/jsonl.spec.ts: "refuses the frozen
// pre-step V0 fixture on read/write open" — the catalog refusal it relies on.
func TestReleasedV0RealShapesFixtureIsRefused(t *testing.T) {
	data, err := os.ReadFile("testdata/released-v0-real-shapes.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	header := j(t, string(lines[0]))
	var rows []sf.Value
	for _, line := range lines[1:] {
		rows = append(rows, j(t, string(line)))
	}
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		_, err := restoreAll(t, mustCatalogWithChildren(t), header, options, rows...)
		expectErrorMatching(t, err, `surface before first step`)
		if !sf.IsUnsupportedMigration(err) {
			t.Fatalf("%s: want SessionFormatUnsupportedMigrationError, got %T %v", options.Validation, err, err)
		}
	}
}

// firstLineDiff reports the first differing physical line.
func firstLineDiff(got, want []byte) string {
	g := bytes.Split(got, []byte("\n"))
	w := bytes.Split(want, []byte("\n"))
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl []byte
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if !bytes.Equal(gl, wl) {
			return fmt.Sprintf("line %d\n got %s\nwant %s", i+1, gl, wl)
		}
	}
	return "identical"
}
