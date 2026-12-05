// Port of DSH tests/agent-instructions.spec.ts `workspace context
// instruction discovery` (host filesystem). `$DSH_HOME` / `~/.dsh` read
// `$ZEOKEEL_HOME` / `~/.zeokeel` (util/home-paths product deviation).

package agentinstructions

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func displayPaths(files []InstructionFile) []string {
	out := []string{}
	for _, file := range files {
		out = append(out, file.DisplayPath)
	}
	return out
}

func discover(t *testing.T, options DiscoverOptions) []InstructionFile {
	t.Helper()
	files, err := DiscoverBaselineInstructionFiles(options)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func load(t *testing.T, options LoadOptions) *RenderedAgentInstructions {
	t.Helper()
	rendered, err := LoadBaselineInstructions(options)
	if err != nil {
		t.Fatal(err)
	}
	return rendered
}

func loadOptions(cwd string, maxBytes float64) LoadOptions {
	return LoadOptions{DiscoverOptions: DiscoverOptions{Cwd: cwd}, MaxBytes: maxBytes}
}

func TestTreatsENOTDIRWhileProbingAsAbsence(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	homeFile := filepath.Join(root, "not-a-directory")
	write(t, homeFile, "file")
	pinHarnessHome(t, homeFile)
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root}), []InstructionFile{})
}

func TestLoadsUserGlobalThenRootToCwdCandidates(t *testing.T) {
	home := isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "packages", "app")
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(home, "AGENTS.md"), "global rules")
	write(t, filepath.Join(root, "AGENTS.md"), "root agents")
	write(t, filepath.Join(root, "CLAUDE.md"), "root claude")
	write(t, filepath.Join(root, "packages", "CLAUDE.md"), "package claude")
	write(t, filepath.Join(cwd, "AGENTS.md"), "app agents")
	files := discover(t, DiscoverOptions{Cwd: cwd})
	expectEqual(t, displayPaths(files), []string{envHome, "AGENTS.md", "CLAUDE.md", filepath.Join("packages", "CLAUDE.md"), filepath.Join("packages", "app", "AGENTS.md")})
	expectEqual(t, files[2].AbsolutePath, filepath.Join(root, "CLAUDE.md"))
}

func TestLoadsLocalOverlayByDefault(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "root base")
	write(t, filepath.Join(root, "AGENTS.local.md"), "root local")
	write(t, filepath.Join(cwd, "CLAUDE.md"), "pkg base")
	write(t, filepath.Join(cwd, "CLAUDE.local.md"), "pkg local")
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: cwd})), []string{"AGENTS.md", "AGENTS.local.md", filepath.Join("pkg", "CLAUDE.md"), filepath.Join("pkg", "CLAUDE.local.md")})
	// An empty overlay list disables the overlay.
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: root, LocalInstructionFileCandidates: []string{}})), []string{"AGENTS.md"})
}

func TestGitFileIsAProjectRootMarker(t *testing.T) {
	isolateHomes(t)
	outer := tempDir(t)
	root := filepath.Join(outer, "worktree")
	write(t, filepath.Join(outer, "AGENTS.md"), "outer must not load")
	write(t, filepath.Join(root, ".git"), "gitdir: ../.git/worktrees/worktree")
	write(t, filepath.Join(root, "AGENTS.md"), "root")
	mkdir(t, filepath.Join(root, "src"))
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: filepath.Join(root, "src")})), []string{"AGENTS.md"})
}

func TestRereadsContentAfterSameSizeRewrite(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	mkdir(t, filepath.Join(root, ".git"))
	mkdir(t, cwd)
	if load(t, loadOptions(cwd, 65536)) != nil {
		t.Fatal("expected nothing to load")
	}
	leaf := filepath.Join(cwd, "AGENTS.md")
	write(t, leaf, "first")
	if text := load(t, loadOptions(cwd, 65536)).Text; !strings.Contains(text, "first") {
		t.Fatal(text)
	}
	before, _ := os.Stat(leaf)
	write(t, leaf, "other")
	_ = os.Chtimes(leaf, time.Now(), before.ModTime())
	text := load(t, loadOptions(cwd, 65536)).Text
	if !strings.Contains(text, "other") || strings.Contains(text, "first") {
		t.Fatal(text)
	}
}

func TestSkipsFileUnreadableAfterDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0 cannot make a file unreadable to root or on Windows")
	}
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	mkdir(t, filepath.Join(root, ".git"))
	leaf := filepath.Join(cwd, "AGENTS.md")
	write(t, leaf, "secret-ish rule")
	_ = os.Chmod(leaf, 0)
	t.Cleanup(func() { _ = os.Chmod(leaf, 0o600) })
	if load(t, loadOptions(cwd, 65536)) != nil {
		t.Fatal("expected nothing to load")
	}
}

func TestFollowsSymlinkedInstructionFile(t *testing.T) {
	isolateHomes(t)
	root, outside := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(outside, "shared.md"), "shared instruction body")
	if err := os.Symlink(filepath.Join(outside, "shared.md"), filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	if !strings.Contains(strings.Join(displayPaths(discover(t, DiscoverOptions{Cwd: root})), ","), "AGENTS.md") {
		t.Fatal("symlink not discovered")
	}
	if text := load(t, loadOptions(root, 65536)).Text; !strings.Contains(text, "shared instruction body") {
		t.Fatal(text)
	}
}

func TestDisablesBaselineLoadingWithoutBudget(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	zero, inf := 0.0, math.Inf(1)
	for _, options := range []LoadOptions{
		loadOptions(root, 0),
		{DiscoverOptions: DiscoverOptions{Cwd: root}, MaxBytes: 65536, MaxSourceBytes: &zero},
		{DiscoverOptions: DiscoverOptions{Cwd: root}, MaxBytes: 65536, MaxSourceBytes: &inf},
	} {
		if load(t, options) != nil {
			t.Fatal("expected nothing to load")
		}
	}
}

func TestHonorsConfiguredInstructionCandidates(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "CLAUDE.md"), "claude only")
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root, InstructionFileCandidates: []string{"AGENTS.md"}}), []InstructionFile{})

	write(t, filepath.Join(root, "AGENTS.md"), "native rule")
	write(t, filepath.Join(root, "CLAUDE.local.md"), "local claude rule")
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: root, InstructionFileCandidates: []string{"CLAUDE.local.md", "AGENTS.md", "CLAUDE.md"}})),
		[]string{"CLAUDE.local.md", "AGENTS.md", "CLAUDE.md"})
}

func TestIgnoresCandidatesThatAreNotSameDirectoryNames(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "native rule")
	write(t, filepath.Join(root, ".claude", "CLAUDE.md"), "nested claude rule")
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: root, InstructionFileCandidates: []string{"", ".", "..", ".claude/CLAUDE.md", `nested\CLAUDE.md`, "AGENTS.md"}})), []string{"AGENTS.md"})
}

func TestUsesDefaultHomeAndCwdAsRootWithoutMarker(t *testing.T) {
	isolateHomes(t)
	root, emptyHome := tempDir(t), tempDir(t)
	t.Setenv("ZEOKEEL_HOME", "")
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)
	cwd := filepath.Join(root, "child")
	write(t, filepath.Join(root, "AGENTS.md"), "parent without marker")
	write(t, filepath.Join(cwd, "AGENTS.md"), "cwd without marker")
	// The walk must find no marker anywhere above cwd, so the fixture cannot
	// assume its temp directory lives outside a project checkout (TMPDIR may
	// point inside this repository, whose `.git` would be found above it). An
	// absent marker name keeps the "no marker exists" branch hermetic; the
	// default `.git` name is covered by the discovery cases that create one.
	files := discover(t, DiscoverOptions{Cwd: cwd, ProjectRootMarkers: []string{".zeokeel-no-project-root-marker"}})
	expectEqual(t, files, []InstructionFile{{AbsolutePath: filepath.Join(cwd, "AGENTS.md"), DisplayPath: "AGENTS.md"}})
}

func TestUsesAnAlreadyResolvedOwnerHome(t *testing.T) {
	isolateHomes(t)
	root, ownerHome, envHomeDir := tempDir(t), tempDir(t), tempDir(t)
	write(t, filepath.Join(ownerHome, "AGENTS.md"), "owner-resolved rule")
	write(t, filepath.Join(envHomeDir, "AGENTS.md"), "environment rule")
	pinHarnessHome(t, envHomeDir)
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root, DshHome: ownerHome}), []InstructionFile{{AbsolutePath: filepath.Join(ownerHome, "AGENTS.md"), DisplayPath: envHome}})
	text := load(t, LoadOptions{DiscoverOptions: DiscoverOptions{Cwd: root, DshHome: ownerHome}, MaxBytes: 65536}).Text
	if !strings.Contains(text, "owner-resolved rule") || strings.Contains(text, "environment rule") {
		t.Fatal(text)
	}
}

func TestHonorsHomeEnvironment(t *testing.T) {
	isolateHomes(t)
	root, home, agents := tempDir(t), tempDir(t), tempDir(t)
	write(t, filepath.Join(home, "AGENTS.md"), "env global rule")
	pinHarnessHome(t, home)
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root}), []InstructionFile{{AbsolutePath: filepath.Join(home, "AGENTS.md"), DisplayPath: envHome}})

	write(t, filepath.Join(agents, "AGENTS.md"), "env shared rule")
	pinHarnessHome(t, tempDir(t))
	pinAgentsHome(t, agents)
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root}), []InstructionFile{{AbsolutePath: filepath.Join(agents, "AGENTS.md"), DisplayPath: "$DSH_AGENTS_HOME/AGENTS.md"}})
}

func TestLoadsBothUserGlobalRootsWithHarnessHomeFirst(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(home, "AGENTS.md"), "harness home rule")
	write(t, filepath.Join(agents, "AGENTS.md"), "shared agents rule")
	pinAgentsHome(t, agents)
	text := load(t, loadOptions(root, 65536)).Text
	if !strings.Contains(text, "Instructions from: "+envHome+"\n\nharness home rule") ||
		!strings.Contains(text, "Instructions from: $DSH_AGENTS_HOME/AGENTS.md\n\nshared agents rule") ||
		strings.Index(text, "harness home rule") > strings.Index(text, "shared agents rule") {
		t.Fatal(text)
	}
}

func TestLabelsDefaultRootsWhenHomePointsAtThem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.UserHomeDir reads USERPROFILE")
	}
	isolateHomes(t)
	root, home := tempDir(t), tempDir(t)
	write(t, filepath.Join(home, ".agents", "AGENTS.md"), "shared default rule")
	t.Setenv("HOME", home)
	t.Setenv("ZEOKEEL_HOME", "")
	t.Setenv("DSH_AGENTS_HOME", "")
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: root})), []string{"~/.agents/AGENTS.md"})

	_ = os.Remove(filepath.Join(home, ".agents", "AGENTS.md"))
	write(t, filepath.Join(home, ".zeokeel", "AGENTS.md"), "global default rule")
	expectEqual(t, displayPaths(discover(t, DiscoverOptions{Cwd: root})), []string{ug})

	// A `~/.zeokeel` home expands to the operating-system home directory.
	t.Setenv("ZEOKEEL_HOME", "~/.zeokeel")
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root}), []InstructionFile{{AbsolutePath: filepath.Join(home, ".zeokeel", "AGENTS.md"), DisplayPath: ug}})
}

func TestDeduplicatesUserGlobalWhenHomeIsProjectRoot(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "same file")
	pinHarnessHome(t, root)
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root}), []InstructionFile{{AbsolutePath: filepath.Join(root, "AGENTS.md"), DisplayPath: envHome}})
}

func TestIgnoresCandidatesThatAreDirectories(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	mkdir(t, filepath.Join(root, "AGENTS.md"))
	expectEqual(t, discover(t, DiscoverOptions{Cwd: root}), []InstructionFile{})
}

func TestSkipsUnavailableHostCandidateButLoadsSibling(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root POSIX permission failure")
	}
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "CLAUDE.md"), "claude sibling")
	locked := filepath.Join(root, "locked")
	write(t, filepath.Join(locked, "AGENTS.md"), "unreachable")
	_ = os.Chmod(locked, 0)
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	files := discover(t, DiscoverOptions{Cwd: root})
	expectEqual(t, displayPaths(files), []string{"CLAUDE.md"})
}

func TestDescendantDirsAndAncestors(t *testing.T) {
	root := string(filepath.Separator) + "repo"
	expectEqual(t, AncestorChain(root, filepath.Join(root, "a", "b")), []string{root, filepath.Join(root, "a"), filepath.Join(root, "a", "b")})
	expectEqual(t, DescendantDirsBetween(root, filepath.Join("pkg", "deep", "file.txt")), []string{filepath.Join(root, "pkg"), filepath.Join(root, "pkg", "deep")})
	expectEqual(t, len(DescendantDirsBetween(root, filepath.Join(root, "file.txt"))), 0)
	expectEqual(t, len(DescendantDirsBetween(root, filepath.Join(string(filepath.Separator)+"elsewhere", "x", "f"))), 0)
	expectEqual(t, RelativeDisplay(root, filepath.Join(root, "agents-global", "AGENTS.md")), "."+string(filepath.Separator)+filepath.Join("agents-global", "AGENTS.md"))
}

func TestDecodeUTF8MatchesWHATWG(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"ok", "ok"},
		{"\xe2\x82A", "�A"},
		{"\xff\xfe", "��"},
		{"\xf0\x9f\x98", "�"},
		{"\xed\xa0\x80", "���"},
	} {
		if got := decodeUTF8([]byte(tc.in)); got != tc.want {
			t.Fatalf("%q: %q", tc.in, got)
		}
	}
}
