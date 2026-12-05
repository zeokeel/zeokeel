// Golden comparison for the normalize.ts port: every case is rendered by DSH
// v0.2.3-alpha.3 (@deepseek-ai/dsh-session-snapshot) and must match the Go
// output byte for byte.

package sessionsnapshot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const goldenPath = "../../../testdata/dsh/session-snapshot-normalize.golden.json"

// goldenCase is one rendered expectation: a string, or a list for the
// multi-log comparison entry point.
type goldenCase struct {
	Text  string
	Lines []string
}

func (c *goldenCase) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		c.Text = text
		return nil
	}
	return json.Unmarshal(data, &c.Lines)
}

type goldenContext struct {
	SessionIDs []string `json:"sessionIds"`
	Cwd        string   `json:"cwd"`
	CwdAliases []string `json:"cwdAliases"`
}

func (g goldenContext) normalize() NormalizeContext {
	return NormalizeContext{SessionIDs: g.SessionIDs, Cwd: g.Cwd, CwdAliases: g.CwdAliases}
}

type goldenInputs struct {
	SessionLog string   `json:"sessionLog"`
	AliasLog   string   `json:"aliasLog"`
	Stdout     string   `json:"stdout"`
	Snapshots  []string `json:"snapshots"`
}

type goldenFile struct {
	GeneratedBy struct {
		Package string `json:"package"`
		Version string `json:"version"`
		Source  string `json:"source"`
	} `json:"generatedBy"`
	Context         goldenContext         `json:"context"`
	SnapshotContext goldenContext         `json:"snapshotContext"`
	AliasContext    goldenContext         `json:"aliasContext"`
	Inputs          goldenInputs          `json:"inputs"`
	Cases           map[string]goldenCase `json:"cases"`
	SpillPaths      map[string]string     `json:"spillPaths"`
}

// goldenFixtures holds the golden plus the files it was rendered from.
type goldenFixtures struct {
	golden     goldenFile
	sessionLog string
	aliasLog   string
	stdout     string
	snapshots  []string
}

func loadGolden(t *testing.T) goldenFixtures {
	t.Helper()
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var golden goldenFile
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if len(golden.Cases) == 0 {
		t.Fatal("golden has no cases")
	}
	read := func(relative, label string) string {
		content, err := os.ReadFile(filepath.Join("../../..", relative))
		if err != nil {
			t.Fatalf("read %s: %v", label, err)
		}
		return string(content)
	}
	fixtures := goldenFixtures{
		golden:     golden,
		sessionLog: read(golden.Inputs.SessionLog, "session log fixture"),
		aliasLog:   read(golden.Inputs.AliasLog, "alias fixture"),
		stdout:     read(golden.Inputs.Stdout, "stdout fixture"),
	}
	if len(golden.Inputs.Snapshots) < 2 {
		t.Fatalf("golden needs two complete snapshot inputs, has %d", len(golden.Inputs.Snapshots))
	}
	for _, relative := range golden.Inputs.Snapshots {
		fixtures.snapshots = append(fixtures.snapshots, read(relative, "snapshot input"))
	}
	return fixtures
}

// renderCase runs one named DSH case through the Go implementation.
func renderCase(name string, fixtures goldenFixtures) (goldenCase, error) {
	log := fixtures.sessionLog
	ctx := fixtures.golden.Context.normalize()
	snapshotCtx := fixtures.golden.SnapshotContext.normalize()
	primary := fixtures.snapshots[0]
	sdk := fixtures.snapshots[1]
	result := goldenCase{}
	var text string
	var err error
	switch name {
	case "normalizeSessionLog.default":
		text, err = NormalizeSessionLog(log, ctx, NormalizeOptions{})
	case "normalizeSessionLog.native":
		text, err = NormalizeSessionLog(log, ctx, NormalizeOptions{CwdPathMode: CwdPathModeNative})
	case "normalizeSessionLog.preserve":
		text, err = NormalizeSessionLog(log, ctx, NormalizeOptions{IdentityMode: IdentityModePreserve})
	case "normalizeSessionLog.noSessionIds":
		text, err = NormalizeSessionLog(log, NormalizeContext{Cwd: ctx.Cwd, CwdAliases: ctx.CwdAliases}, NormalizeOptions{})
	case "normalizeSessionSnapshot.default":
		text, err = NormalizeSessionSnapshot(log, ctx, NormalizeOptions{})
	case "normalizeSessionSnapshot.native":
		text, err = NormalizeSessionSnapshot(log, ctx, NormalizeOptions{CwdPathMode: CwdPathModeNative})
	case "scrubSessionSnapshot":
		text, err = ScrubSessionSnapshot(log)
	case "scrubModelRequestBulk":
		text, err = ScrubModelRequestBulk(log)
	case "scrubSystemPrompts":
		text, err = ScrubSystemPrompts(log)
	case "scrubToolSchemas":
		text, err = ScrubToolSchemas(log)
	case "tokenizeSessionFixtureCwd.header":
		text, err = TokenizeSessionFixtureCwd(log, nil)
	case "tokenizeSessionFixtureCwd.explicit":
		cwd := ctx.Cwd
		text, err = TokenizeSessionFixtureCwd(log, &cwd)
	case "normalizeStdout.default":
		text, err = NormalizeStdout(fixtures.stdout, ctx, NormalizeOptions{})
	case "normalizeStdout.native":
		text, err = NormalizeStdout(fixtures.stdout, ctx, NormalizeOptions{CwdPathMode: CwdPathModeNative})
	case "normalizeSessionFormatMetadata.bare":
		text, err = NormalizeSessionFormatMetadata(log, nil)
	case "normalizeSessionFormatMetadata.source4":
		version := 4
		text, err = NormalizeSessionFormatMetadata(log, &version)
	case "normalizeSessionLog.aliasBoundaries":
		text, err = NormalizeSessionLog(fixtures.aliasLog, fixtures.golden.AliasContext.normalize(), NormalizeOptions{})
	case "normalizeSessionLog.twice":
		once, err := NormalizeSessionLog(log, ctx, NormalizeOptions{})
		if err != nil {
			return result, err
		}
		text, err = NormalizeSessionLog(once, ctx, NormalizeOptions{})
	case "normalizeSessionSnapshot.twice":
		once, err := NormalizeSessionSnapshot(log, ctx, NormalizeOptions{})
		if err != nil {
			return result, err
		}
		text, err = NormalizeSessionSnapshot(once, ctx, NormalizeOptions{})
	case "normalizeSessionLog.catalogTextTurn":
		text, err = NormalizeSessionLog(primary, snapshotCtx, NormalizeOptions{})
	case "normalizeSessionSnapshot.catalogSdk":
		text, err = NormalizeSessionSnapshot(sdk, snapshotCtx, NormalizeOptions{})
	case "normalizeSessionSnapshots.default":
		result.Lines, err = NormalizeSessionSnapshots(fixtures.snapshots, snapshotCtx, SessionSnapshotComparisonOptions{})
		return result, err
	case "normalizeSessionSnapshots.nativeWriter":
		result.Lines, err = NormalizeSessionSnapshots(fixtures.snapshots, snapshotCtx, SessionSnapshotComparisonOptions{NativeWriterOutput: true})
		return result, err
	case "normalizeSessionLog.empty":
		text, err = NormalizeSessionLog("", ctx, NormalizeOptions{})
	case "normalizeStdout.empty":
		text, err = NormalizeStdout("", ctx, NormalizeOptions{})
	default:
		return result, fmt.Errorf("golden case %q has no Go renderer", name)
	}
	result.Text = text
	return result, err
}

func TestNormalizeMatchesDSHGolden(t *testing.T) {
	fixtures := loadGolden(t)
	if fixtures.golden.GeneratedBy.Package != "@deepseek-ai/dsh-session-snapshot" {
		t.Fatalf("golden was not generated from DSH: %q", fixtures.golden.GeneratedBy.Package)
	}
	if len(fixtures.golden.Cases) < 20 {
		t.Fatalf("golden covers only %d cases", len(fixtures.golden.Cases))
	}
	for name, expected := range fixtures.golden.Cases {
		name, expected := name, expected
		t.Run(name, func(t *testing.T) {
			actual, err := renderCase(name, fixtures)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if expected.Lines != nil {
				if !reflect.DeepEqual(expected.Lines, actual.Lines) {
					for i := 0; i < len(expected.Lines) || i < len(actual.Lines); i++ {
						if lineAt(expected.Lines, i) != lineAt(actual.Lines, i) {
							t.Fatalf("log %d differs\nDSH: %s\nGo:  %s", i, lineAt(expected.Lines, i), lineAt(actual.Lines, i))
						}
					}
				}
				return
			}
			if expected.Text != actual.Text {
				t.Fatalf("bytes differ from DSH\n%s", firstDifference(expected.Text, actual.Text))
			}
		})
	}
}

func lineAt(values []string, index int) string {
	if index < len(values) {
		return values[index]
	}
	return "<missing>"
}

// firstDifference renders the first differing line pair for a readable failure.
func firstDifference(expected, actual string) string {
	expectedLines := strings.Split(expected, "\n")
	actualLines := strings.Split(actual, "\n")
	for i := 0; i < len(expectedLines) || i < len(actualLines); i++ {
		left := lineAt(expectedLines, i)
		right := lineAt(actualLines, i)
		if left != right {
			return fmt.Sprintf("line %d\nDSH: %s\nGo:  %s", i, left, right)
		}
	}
	return "no line difference (lengths differ)"
}

func TestExtractSnapshotSpillPathsMatchesDSH(t *testing.T) {
	fixtures := loadGolden(t)
	spillPaths := ExtractSnapshotSpillPaths(fixtures.sessionLog)
	if !reflect.DeepEqual(fixtures.golden.SpillPaths, spillPaths) {
		t.Fatalf("spill paths differ\nDSH: %v\nGo:  %v", fixtures.golden.SpillPaths, spillPaths)
	}
}

func TestNormalizeRejectsInvalidFixtures(t *testing.T) {
	if _, err := NormalizeSessionLog("{\n", NormalizeContext{}, NormalizeOptions{}); err == nil {
		t.Fatal("invalid JSON line was accepted")
	}
	if _, err := NormalizeSessionLog("[1]\n", NormalizeContext{}, NormalizeOptions{}); err == nil {
		t.Fatal("non-object line was accepted")
	}
	if _, err := ScrubSessionSnapshot(`{"type":"session","version":4}` + "\n" + `{"type":"event"}`); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	if _, err := ScrubSessionSnapshot(`{"type":"event"}` + "\n"); err == nil {
		t.Fatal("snapshot without a session header was accepted")
	}
	if _, err := TokenizeSessionFixtureCwd(`{"type":"session","cwd":""}`, nil); err == nil {
		t.Fatal("cwd without a basename was accepted")
	}
}

func TestNormalizeSessionLogTokenizesCwdAliasesAndBoundaries(t *testing.T) {
	ctx := NormalizeContext{Cwd: "/tmp/work/session-1", CwdAliases: []string{"/tmp/work"}}
	log := `{"type":"session","version":4,"id":"x","createdAt":5,"cwd":"/tmp/work/session-1","isSeeded":false,"delegationDepth":0}` + "\n" +
		`{"type":"event","seq":1,"time":9,"data":{"private":"/private/tmp/work/session-1/x","sibling":"/tmp/work/session-2/x","outside":"/tmp/workspace/a","child":"see /tmp/work/y"}}` + "\n"
	out, err := NormalizeSessionLog(log, ctx, NormalizeOptions{})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	want := `{"type":"session","version":4,"id":"x","createdAt":0,"cwd":"{{cwd}}","isSeeded":false,"delegationDepth":0}` + "\n" +
		`{"type":"event","seq":1,"time":0,"data":{"private":"{{cwd}}/x","sibling":"{{cwd}}/session-2/x","outside":"/tmp/workspace/a","child":"see {{cwd}}/y"}}` + "\n"
	if out != want {
		t.Fatalf("aliases/boundaries differ\nwant: %s\ngot:  %s", want, out)
	}
}

func TestNormalizeSessionLogSkipsReservedJobTokens(t *testing.T) {
	log := `{"type":"session","version":4,"id":"x","createdAt":1,"cwd":"/w","isSeeded":false,"delegationDepth":0}` + "\n" +
		`{"type":"plugin:test","seq":1,"time":2,"data":{"text":"already {{id:1}} here"}}` + "\n" +
		`{"type":"job/registered","seq":2,"time":3,"data":{"jobId":"job-0123456789abcdef","startedAt":3}}` + "\n"
	out, err := NormalizeSessionLog(log, NormalizeContext{Cwd: "/w"}, NormalizeOptions{})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if !strings.Contains(out, `"jobId":"{{id:2}}"`) {
		t.Fatalf("job token did not skip the reserved {{id:1}} token: %s", out)
	}
}

func TestNormalizeSessionLogKeepsMemberPositions(t *testing.T) {
	log := `{"type":"session","version":4,"id":"x","createdAt":1,"cwd":"/w","isSeeded":false,"delegationDepth":0}` + "\n"
	out, err := NormalizeSessionLog(log, NormalizeContext{Cwd: "/w"}, NormalizeOptions{})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	want := `{"type":"session","version":4,"id":"x","createdAt":0,"cwd":"{{cwd}}","isSeeded":false,"delegationDepth":0}` + "\n"
	if out != want {
		t.Fatalf("member positions changed\nwant: %s\ngot:  %s", want, out)
	}
}
