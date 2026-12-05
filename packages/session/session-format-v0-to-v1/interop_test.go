// Cross-checks the v0→v1 field rewrites against the published DSH libs.
//
// The Go-only golden half ("DSH writes, Go reads" / "Go writes, DSH reads") for
// this edge lives here rather than in a stored testdata/golden directory: the
// published released-v1 codec is a frozen reader with no encoder, so DSH cannot
// emit physical v1 rows. Instead both directions are compared live:
//
//   - node tools/dshgolden/session-format-edges.mjs v0-to-v1-write <fixture>
//     runs DSH's own production decoder + v0→v1 stage over the same released-v0
//     rows (the field-rewrite fixture) and prints the logical v1 artifact.
//   - the Go migration of those rows must equal it value for value, including
//     member order (sf.Stringify).
//   - the physical rows Go writes with the released-v1 codec are then read back
//     by DSH (v0-to-v1-read), which must reproduce the same logical artifact.
//
// Node and the published @deepseek-ai/* packages are required; a missing one
// fails under ZEOKEEL_REQUIRE_INTEROP and skips otherwise.

package sessionformatv0tov1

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

// fieldRewriteFixture is the released-v0 log covering every legacy field
// rewrite this edge performs (see testdata/field-rewrites/ORIGIN.md).
const fieldRewriteFixture = "testdata/field-rewrites/legacy-coherent.jsonl"

func dshNode(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		testenv.SkipDependency(t, "node", err)
	}
	script, err := filepath.Abs("../../../tools/dshgolden/session-format-edges.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		testenv.SkipDependency(t, "tools/dshgolden/session-format-edges.mjs", err)
	}
	if _, err := os.Stat("../../../frontend/node_modules/@deepseek-ai/dsh-session-format"); err != nil {
		testenv.SkipDependency(t, "the published DSH packages", err)
	}
	return node + "\x00" + script
}

// runDSHEdge runs one script command and decodes its JSON report.
func runDSHEdge(t *testing.T, command string, args ...string) map[string]sf.Value {
	t.Helper()
	parts := strings.Split(dshNode(t), "\x00")
	full := append([]string{parts[1], command}, args...)
	cmd := exec.Command(parts[0], full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node %s %v: %v\n%s", command, args, err, stderr.String())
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

// readV0Fixture parses the fixture into its physical header and rows.
func readV0Fixture(t *testing.T, path string) (sf.Value, []sf.Value) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var header sf.Value
	var rows []sf.Value
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		value := js(line)
		if header == nil {
			header = value
			continue
		}
		rows = append(rows, value)
	}
	return header, rows
}

// TestFieldRewritesMatchDSHPipeline is the bidirectional field-rewrite check.
// physicalV1Header renders a logical v1 header as the shared-layout physical
// header (`type` first, then the released member order).
func physicalV1Header(header sf.Header) *sf.Object {
	out := sf.NewObject("type", "session", "version", 1.0, "id", header.At("id"), "createdAt", header.At("createdAt"))
	for _, key := range []string{"cwd", "parentSession", "seedLength", "origin", "agentPreset"} {
		if value := header.At(key); !sf.IsUndefined(value) {
			out.Set(key, value)
		}
	}
	if value := header.At("delegationDepth"); !sf.IsUndefined(value) {
		out.Set("delegationDepth", value)
	}
	return out
}

func TestFieldRewritesMatchDSHPipeline(t *testing.T) {
	header, rows := readV0Fixture(t, fieldRewriteFixture)
	migrated := ok(RestoreV0ToV1(header, rows, ""))
	artifactJSON := sf.Stringify(artifactValue(migrated))

	// Direction 1: DSH writes, Go reads. DSH's own decoder + v0→v1 stage over
	// the same rows must produce exactly this artifact.
	dsh := runDSHEdge(t, "v0-to-v1-write", fieldRewriteFixture)
	for _, key := range []string{"header", "events", "inheritedEventCount"} {
		if _, found := dsh[key]; !found {
			t.Fatalf("node report missing %s", key)
		}
	}
	dshArtifact := sf.NewObject("header", dsh["header"], "inheritedEventCount", dsh["inheritedEventCount"], "events", dsh["events"])
	if got := sf.Stringify(dshArtifact); got != artifactJSON {
		t.Fatalf("DSH and Go disagree on the v0→v1 artifact:\n got %s\nwant %s", artifactJSON, got)
	}

	// Direction 2: Go writes, DSH reads. The released-v1 physical layout is the
	// shared v0/v1 framing: the header plus one row per event with the event
	// envelope as the row (this edge promotes the header version only).
	var physical bytes.Buffer
	physical.WriteString(sf.Stringify(physicalV1Header(migrated.Header)) + "\n")
	for _, event := range migrated.Events {
		physical.WriteString(sf.Stringify(event) + "\n")
	}
	path := filepath.Join(t.TempDir(), "go-v1.jsonl")
	if err := os.WriteFile(path, physical.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	read := runDSHEdge(t, "v0-to-v1-read", path)
	readArtifact := sf.NewObject("header", read["header"], "inheritedEventCount", read["inheritedEventCount"], "events", read["events"])
	if got := sf.Stringify(readArtifact); got != artifactJSON {
		t.Fatalf("DSH re-read of the Go-written v1 rows differs:\n got %s\nwant %s", got, artifactJSON)
	}
}

// stageTransform runs the production v0 decoder and the v0→v1 stage without the
// released-v1 artifact validation (DSH's migration.spec createMigrationStage).
func stageTransform(t *testing.T, header sf.Value, rows []sf.Value) *sf.Artifact {
	t.Helper()
	decoder, err := ReleasedV0SessionFormatCodec.CreateDecoder(header, sf.RecoveryStrict)
	if err != nil {
		t.Fatal(err)
	}
	decoded := &sf.EventCollector{}
	for _, row := range rows {
		if err := decoder.DecodeRow(row, decoded); err != nil {
			t.Fatal(err)
		}
	}
	inherited, err := decoder.Finish(decoded)
	if err != nil {
		t.Fatal(err)
	}
	sourceHeader := decoder.Header()
	targetHeader, err := SessionFormatV0ToV1.MigrateHeader(sourceHeader)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := SessionFormatV0ToV1.CreateStage(sf.MigrationStageInput{
		SourceHeader: sourceHeader, TargetHeader: targetHeader,
		SourceInheritedEventCount: sf.Count(inherited), SourceKind: "decoded",
	})
	if err != nil {
		t.Fatal(err)
	}
	output := &sf.EventCollector{}
	for _, event := range decoded.Values {
		if err := stage.TransformEvent(event, output); err != nil {
			t.Fatal(err)
		}
	}
	cut, err := stage.Finish(output)
	if err != nil {
		t.Fatal(err)
	}
	return &sf.Artifact{Header: targetHeader, InheritedEventCount: cut, Events: output.Values}
}

// stageOnlyFixture exercises the rewrites that cannot appear in a valid
// artifact: the compact/*→compaction/* renames outside a compaction group, the
// session/end-seed compaction reset and unknown-event pass-through.
const stageOnlyFixture = "testdata/field-rewrites/stage-only-v0.jsonl"

// TestStageRewritesMatchDSH compares the stage-level rewrites with DSH's own
// decoder + v0→v1 stage (no released-v1 artifact validation on either side).
func TestStageRewritesMatchDSH(t *testing.T) {
	header, rows := readV0Fixture(t, stageOnlyFixture)
	migrated := stageTransform(t, header, rows)
	dsh := runDSHEdge(t, "v0-to-v1-stage", stageOnlyFixture)
	dshArtifact := sf.NewObject("header", dsh["header"], "inheritedEventCount", dsh["inheritedEventCount"], "events", dsh["events"])
	if got, want := sf.Stringify(dshArtifact), sf.Stringify(artifactValue(migrated)); got != want {
		t.Fatalf("DSH and Go disagree on the stage rewrites:\n got %s\nwant %s", want, got)
	}
}
