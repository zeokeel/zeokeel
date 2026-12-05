// Port of DSH packages/test-support/session-snapshot/tests/{identity,storage-policy}.spec.ts
// plus Go coverage of the manifest, workspace, fixture-name, and comparison
// helpers.

package sessionsnapshot_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sessionsnapshot "github.com/zeokeel/zeokeel/packages/test-support/session-snapshot"
)

func TestParsesAMinimalManifest(t *testing.T) {
	manifest, err := sessionsnapshot.ParseSnapshotManifest("version: 1\nprofile: headless\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != 1 || manifest.Profile != sessionsnapshot.ProfileHeadless {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.WritesCurrentSessionFixtures(sessionsnapshot.WriteModeRecord) != true {
		t.Fatal("a plain scenario should write current fixtures in record mode")
	}
}

func TestParsesAFullManifest(t *testing.T) {
	source := strings.Join([]string{
		"version: 1",
		"scenario: advanced-toolchain",
		"profile: sdk",
		"composition: sdk-app",
		"recording: authored",
		"header:",
		"  class: with-tools",
		"  pin: true",
		"  systemPromptSource: advanced-toolchain",
		"  toolSchemasSource: advanced-toolchain",
		"  childSystemPrompts: [1, 2]",
		"  childToolSchemas: [1]",
		"  changes: 2",
		"  promptChanges: 1",
		"replay:",
		"  override: true",
		"platform: posix",
		"permission: workspace-write",
		"environment:",
		"  DSH_SNAPSHOT_MODE: replay",
		"workspace:",
		"  setup: git-init",
		"  final: true",
		"  parent: outside-temp",
		"input:",
		"  task: do the thing",
		"  attachments:",
		"    - id: 'sha256:abc'",
		"      mediaType: image/png",
		"      data: aGVsbG8=",
		"sessionFormat:",
		"  version: 3",
		"  coverage: [multi-hop, packed-row]",
	}, "\n")
	manifest, err := sessionsnapshot.ParseSnapshotManifest(source, "snapshot.yml")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Scenario != "advanced-toolchain" || manifest.Profile != sessionsnapshot.ProfileSDK {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Header == nil || manifest.Header.Class != "with-tools" || !manifest.Header.Pin ||
		len(manifest.Header.ChildSystemPrompts) != 2 || *manifest.Header.Changes != 2 {
		t.Fatalf("header = %+v", manifest.Header)
	}
	if manifest.Replay == nil || !manifest.Replay.Override {
		t.Fatalf("replay = %+v", manifest.Replay)
	}
	if manifest.Workspace == nil || manifest.Workspace.Setup != "git-init" || !manifest.Workspace.Final {
		t.Fatalf("workspace = %+v", manifest.Workspace)
	}
	if manifest.Input == nil || manifest.Input.Task != "do the thing" || len(manifest.Input.Attachments) != 1 {
		t.Fatalf("input = %+v", manifest.Input)
	}
	if manifest.SessionFormat == nil || manifest.SessionFormat.Version != 3 {
		t.Fatalf("sessionFormat = %+v", manifest.SessionFormat)
	}
	// A retained historical generation is immutable in record mode.
	if manifest.WritesCurrentSessionFixtures(sessionsnapshot.WriteModeRecord) {
		t.Fatal("a retained generation must not write current fixtures")
	}
}

func TestRejectsInvalidManifests(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"not a mapping", "- 1\n", "must be a mapping"},
		{"unknown field", "version: 1\nprofile: headless\nextra: 1\n", "unknown field(s): extra"},
		{"version", "version: 2\nprofile: headless\n", "manifest.version must equal 1"},
		{"profile", "version: 1\nprofile: desktop\n", "manifest.profile"},
		{"scenario name", "version: 1\nprofile: headless\nscenario: Bad_Name\n", "lower-kebab-case"},
		{"recording", "version: 1\nprofile: headless\nrecording: guessed\n", "manifest.recording"},
		{"header pin", "version: 1\nprofile: headless\nheader:\n  class: a\n  pin: false\n", "pin must equal true"},
		{"header changes", "version: 1\nprofile: headless\nheader:\n  class: a\n  changes: -1\n", "non-negative integer"},
		{"replay override", "version: 1\nprofile: headless\nreplay:\n  override: false\n", "override must equal true"},
		{"platform", "version: 1\nprofile: headless\nplatform: windows\n", "posix or pwsh"},
		{"permission", "version: 1\nprofile: headless\npermission: ask\n", "read-only"},
		{"environment", "version: 1\nprofile: headless\nenvironment:\n  lowercase: x\n", "uppercase environment"},
		{"empty workspace", "version: 1\nprofile: headless\nworkspace: {}\n", "must not be empty"},
		{"input empty", "version: 1\nprofile: headless\ninput: {}\n", "must declare task or attachments"},
		{"attachment id", "version: 1\nprofile: headless\ninput:\n  attachments:\n    - id: abc\n      mediaType: image/png\n      data: eA==\n", "must start with sha256:"},
		{"session absolute", "version: 1\nprofile: headless\nsession:\n  source: /abs/path\n", "relative POSIX path"},
		{"session format with session", "version: 1\nprofile: headless\nsession:\n  source: other\nsessionFormat:\n  version: 3\n  coverage: [multi-hop]\n", "only valid when the scenario owns its Session fixtures"},
		{"coverage", "version: 1\nprofile: headless\nsessionFormat:\n  version: 3\n  coverage: [guessed]\n", "unique supported coverage names"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := sessionsnapshot.ParseSnapshotManifest(testCase.source, "snapshot.yml")
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestRedactsIdentitiesInRelationshipPreservingOrder(t *testing.T) {
	parent := strings.Join([]string{
		`{"type":"session","version":4,"id":"3f2504e0-4f89-11d3-9a0c-0305e82c3301","createdAt":1,"cwd":"/w"}`,
		`{"type":"user/message","data":{"id":"11111111-2222-4333-8444-555555555555","role":"user","content":[],"source":{"kind":"user"}}}`,
		`{"type":"assistant/message","data":{"text":"see message 11111111-2222-4333-8444-555555555555"}}`,
	}, "\n") + "\n"
	child := strings.Join([]string{
		`{"type":"session","version":4,"id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","createdAt":2,"cwd":"/w"}`,
		`{"type":"approval/asked","data":{"id":"99999999-8888-4777-8666-555555555555","toolName":"bash"}}`,
		`{"type":"user/message","data":{"id":"11111111-2222-4333-8444-555555555555","role":"user","content":[],"source":{"kind":"user"}}}`,
	}, "\n") + "\n"
	redacted := sessionsnapshot.RedactSessionSnapshotIDs([]string{parent, child})
	if len(redacted) != 2 {
		t.Fatalf("redacted = %d logs", len(redacted))
	}
	if !strings.Contains(redacted[0], `{{session:1}}`) || !strings.Contains(redacted[0], `{{message:1}}`) {
		t.Fatalf("parent = %s", redacted[0])
	}
	if !strings.Contains(redacted[1], `{{session:2}}`) {
		t.Fatalf("child = %s", redacted[1])
	}
	// The same message id keeps one token across both logs.
	if !strings.Contains(redacted[1], `{{message:1}}`) {
		t.Fatalf("child did not reuse the parent's message token: %s", redacted[1])
	}
	// Approval ids are always claimed even when they look opaque.
	if !strings.Contains(redacted[1], `{{approval:1}}`) {
		t.Fatalf("approval id not tokenized: %s", redacted[1])
	}
	if !strings.HasSuffix(redacted[0], "\n") {
		t.Fatal("trailing newline lost")
	}
}

func TestCapturesAndDiffsWorkspaceState(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "binary.bin"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/main.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "x"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := sessionsnapshot.CaptureWorkspaceSnapshot(root, sessionsnapshot.CaptureWorkspaceOptions{
		IgnoredRootEntries: []string{"node_modules"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Path != "binary.bin" || entries[0].Kind != sessionsnapshot.WorkspaceKindBinary {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if entries[1].Path != "empty" || entries[1].Kind != sessionsnapshot.WorkspaceKindEmptyDirectory {
		t.Fatalf("empty dir = %+v", entries[1])
	}
	if entries[2].Path != "link" || entries[2].Kind != sessionsnapshot.WorkspaceKindSymlink || entries[2].Target != "src/main.txt" {
		t.Fatalf("link = %+v", entries[2])
	}
	if differences := sessionsnapshot.DiffWorkspaceSnapshots(entries, entries); differences != nil {
		t.Fatalf("self diff = %+v", differences)
	}
	modified := append([]sessionsnapshot.WorkspaceSnapshotEntry{}, entries...)
	modified[3].Content = "changed"
	modified = append(modified, sessionsnapshot.WorkspaceSnapshotEntry{Path: "added.txt", Kind: sessionsnapshot.WorkspaceKindText, Content: "new"})
	differences := sessionsnapshot.DiffWorkspaceSnapshots(entries, modified)
	if len(differences) != 2 {
		t.Fatalf("differences = %+v", differences)
	}
	if differences[0].Path != "added.txt" || differences[0].Expected != nil {
		t.Fatalf("first difference = %+v", differences[0])
	}
	if differences[1].Path != "src/main.txt" {
		t.Fatalf("second difference = %+v", differences[1])
	}
}

func TestCapturesExpectedWorkspaceWithEmptyMarker(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "out", sessionsnapshot.EmptyWorkspaceMarker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, sessionsnapshot.EmptyWorkspaceMarker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := sessionsnapshot.CaptureExpectedWorkspaceSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "out" || entries[0].Kind != sessionsnapshot.WorkspaceKindEmptyDirectory {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestSelectsTheHighestSessionFixtureGeneration(t *testing.T) {
	names := []string{"session.jsonl", "session.v3.jsonl", "notes.md", "session.1.jsonl", "session.1.v2.jsonl"}
	selected, err := sessionsnapshot.SessionFixtureNames(names)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(selected, ",") != "session.v3.jsonl,session.1.v2.jsonl" {
		t.Fatalf("selected = %v", selected)
	}
	if name, err := sessionsnapshot.SessionFixtureName(2, 4); err != nil || name != "session.2.v4.jsonl" {
		t.Fatalf("name = %q %v", name, err)
	}
	if name, err := sessionsnapshot.WriterSnapshotName(0); err != nil || name != "writer.expected.jsonl" {
		t.Fatalf("writer name = %q %v", name, err)
	}
}

func TestRejectsInvalidFixtureSets(t *testing.T) {
	if _, err := sessionsnapshot.SessionFixtureNames([]string{"session.1.jsonl"}); err == nil ||
		!strings.Contains(err.Error(), "missing parent session fixture") {
		t.Fatalf("err = %v", err)
	}
	if _, err := sessionsnapshot.SessionFixtureNames([]string{"session.jsonl", "session.2.jsonl"}); err == nil ||
		!strings.Contains(err.Error(), "must be contiguous") {
		t.Fatalf("err = %v", err)
	}
	if _, err := sessionsnapshot.SessionFixtureNames([]string{"session.jsonl", "session.jsonl"}); err == nil ||
		!strings.Contains(err.Error(), "duplicate session fixture generation") {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := sessionsnapshot.ParseSessionFixtureName("session.v0.jsonl"); err == nil {
		t.Fatal("non-canonical name accepted")
	}
}

func TestAssertsFixtureHeaderVersions(t *testing.T) {
	header := `{"type":"session","version":3,"id":"x","createdAt":1,"cwd":"/w"}`
	version, err := sessionsnapshot.AssertSessionFixtureVersion("session.v3.jsonl", header+"\n")
	if err != nil || version != 3 {
		t.Fatalf("version = %d %v", version, err)
	}
	if _, err := sessionsnapshot.AssertSessionFixtureVersion("session.v4.jsonl", header+"\n"); err == nil ||
		!strings.Contains(err.Error(), "filename declares Session format v4, header declares v3") {
		t.Fatalf("err = %v", err)
	}
	projected := `{"type":"session","id":"x","createdAt":1,"cwd":"/w"}`
	if version, err := sessionsnapshot.AssertSessionFixtureVersion("session.jsonl", projected+"\n"); err != nil || version != 0 {
		t.Fatalf("projected version = %d %v", version, err)
	}
	if _, err := sessionsnapshot.AssertSessionFixtureVersion("session.v2.jsonl", projected+"\n"); err == nil ||
		!strings.Contains(err.Error(), "versionless projected Session header is format v0") {
		t.Fatalf("err = %v", err)
	}
}

func TestSelectsLatestPersistedSessionPaths(t *testing.T) {
	paths := []string{
		"a/session.jsonl", "a/session.v2.jsonl", "b/session.v1.jsonl", "b/session.v1.jsonl.zstd", "c/noise.txt",
	}
	selected := sessionsnapshot.LatestPersistedSessionPaths(paths, "raw")
	if strings.Join(selected, ",") != "a/session.v2.jsonl,b/session.v1.jsonl" {
		t.Fatalf("selected = %v", selected)
	}
	selected = sessionsnapshot.LatestPersistedSessionPaths(paths, "zstd")
	if strings.Join(selected, ",") != "b/session.v1.jsonl.zstd" {
		t.Fatalf("zstd selected = %v", selected)
	}
}

// fixture builds one minimal projected v4 log.
func fixture(sessionID, turn string) string {
	return strings.Join([]string{
		`{"type":"session","version":4,"id":"` + sessionID + `","createdAt":1,"cwd":"/w","isSeeded":false,"delegationDepth":0}`,
		`{"type":"agent/inbox/spliced","data":{"target":"next-turn","start":0,"inserted":[{"id":"m-1","role":"user","content":[{"type":"text","text":"` + turn + `"}],"source":{"kind":"user"}}]}}`,
	}, "\n") + "\n"
}

func TestComparesSessionLogsStructurally(t *testing.T) {
	first := fixture("session-a", "1")
	second := fixture("session-b", "1")
	differences, err := sessionsnapshot.CompareSessionLogs(first, second, sessionsnapshot.CompareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(differences) != 0 {
		t.Fatalf("differences = %+v", differences)
	}
	changed := fixture("session-a", "2")
	differences, err = sessionsnapshot.CompareSessionLogs(first, changed, sessionsnapshot.CompareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(differences) != 1 || differences[0].Where != "events[0]" ||
		!strings.Contains(differences[0].Detail, "payload of") {
		t.Fatalf("differences = %+v", differences)
	}
	extra := fixture("session-a", "1") +
		`{"type":"agent/inbox/spliced","data":{"target":"next-turn","start":1,"inserted":[{"id":"m-2","role":"user","content":[{"type":"text","text":"later"}],"source":{"kind":"user"}}]}}` + "\n"
	differences, err = sessionsnapshot.CompareSessionLogs(first, extra, sessionsnapshot.CompareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(differences) != 1 || differences[0].Where != "events[1]" ||
		!strings.Contains(differences[0].Detail, "extra event") {
		t.Fatalf("differences = %+v", differences)
	}
}
