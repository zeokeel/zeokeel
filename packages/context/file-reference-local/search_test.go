// Port of DSH packages/context/file-reference-local/tests/search.spec.ts.

package filereferencelocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	filereference "github.com/zeokeel/zeokeel/packages/context/file-reference"
)

type cand = filereference.FileReferenceCandidate

func file(path string) cand { return cand{Path: path, Kind: filereference.KindFile} }
func dir(path string) cand  { return cand{Path: path, Kind: filereference.KindDirectory} }

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func workspace(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "dsh-file-autocomplete-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	for _, d := range []string{"src", "docs", ".hidden", filepath.Join("node_modules", "ignored-package")} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "README.md"), "readme")
	write(t, filepath.Join(root, "src", "tui.spec.ts"), "test")
	write(t, filepath.Join(root, "src", "terminal-view.ts"), "view")
	write(t, filepath.Join(root, "docs", "design notes.md"), "design")
	write(t, filepath.Join(root, ".hidden", "secret.txt"), "hidden")
	write(t, filepath.Join(root, "node_modules", "ignored-package", "index.js"), "ignored")
	// Windows may deny symlink creation; non-file/non-directory entries are skipped either way.
	_ = os.Symlink(filepath.Join(root, "src", "tui.spec.ts"), filepath.Join(root, "linked-test.ts"))
	return root
}

type searchOpts struct {
	maxResults, maxEntries int
	excluded               []string
	readDir                ReadDirFunc
}

func newSearch(t *testing.T, root string, o searchOpts) (*WorkspaceFileSearch, error) {
	t.Helper()
	if o.maxResults == 0 {
		o.maxResults = 20
	}
	if o.maxEntries == 0 {
		o.maxEntries = 10_000
	}
	if o.excluded == nil {
		o.excluded = []string{".git", "node_modules"}
	}
	s, err := newWorkspaceFileSearch(root, FileSearchConfig{MaxResults: o.maxResults, MaxEntries: o.maxEntries, ExcludedDirectories: o.excluded}, o.readDir)
	if err == nil {
		t.Cleanup(s.Dispose)
	}
	return s, err
}

func search(t *testing.T, root string, o searchOpts) *WorkspaceFileSearch {
	t.Helper()
	s, err := newSearch(t, root, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func list(t *testing.T, s *WorkspaceFileSearch, query string) []cand {
	t.Helper()
	got, err := s.List(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func expect(t *testing.T, got []cand, want ...cand) {
	t.Helper()
	if want == nil {
		want = []cand{}
	}
	if got == nil {
		got = []cand{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGrammarRecognizesBoundaryAndQuotedMentions(t *testing.T) {
	if token := ActiveAtToken("@src/tu", 7); token == nil || *token != (filereference.ActiveAtToken{Prefix: "@src/tu", Query: "src/tu"}) {
		t.Fatal(token)
	}
	if token := ActiveAtToken(`read @"docs/design n`, 20); token == nil || *token != (filereference.ActiveAtToken{Prefix: `@"docs/design n`, Query: "docs/design n", Quoted: true}) {
		t.Fatal(token)
	}
	if token := ActiveAtToken("mail a@b.test", 13); token != nil {
		t.Fatal("email")
	}
	if token := ActiveAtToken(`done @src/x" next`, 17); token != nil {
		t.Fatal("closed quote")
	}
}

func TestGrammarFormatsMentions(t *testing.T) {
	for _, c := range []struct {
		candidate cand
		quoted    bool
		want      string
		ok        bool
	}{
		{file("src/index.ts"), false, "@src/index.ts", true},
		{dir("src"), false, "@src/", true},
		{file("docs/design notes.md"), false, `@"docs/design notes.md"`, true},
		{dir("docs/design notes"), false, `@"docs/design notes/`, true},
		{file("README.md"), true, `@"README.md"`, true},
		{file("bad\nname"), false, "", false},
		{file(`bad "name".md`), false, "", false},
		{file(`bad"name.md`), false, "", false},
	} {
		got, ok := FormatFileMention(c.candidate, c.quoted)
		if got != c.want || ok != c.ok {
			t.Fatalf("%v: %q %v", c.candidate, got, ok)
		}
	}
}

func TestListsLiveDirectoryLevels(t *testing.T) {
	root := workspace(t)
	files := search(t, root, searchOpts{})
	expect(t, list(t, files, ""), dir("docs"), dir("src"), file("README.md"))
	expect(t, list(t, files, "src/"), file("src/terminal-view.ts"), file("src/tui.spec.ts"))
	expect(t, list(t, files, "src/ts"), file("src/tui.spec.ts"), file("src/terminal-view.ts"))
	expect(t, list(t, files, "docs/design n"), file("docs/design notes.md"))
	expect(t, list(t, files, "node_modules/"))
	expect(t, list(t, files, ".hidden/"), file(".hidden/secret.txt"))
	absoluteSrc := strings.ReplaceAll(filepath.Join(root, "src"), `\`, "/") + "/"
	expect(t, list(t, files, absoluteSrc+"tui"), file(absoluteSrc+"tui.spec.ts"), file(absoluteSrc+"terminal-view.ts"))
	expect(t, list(t, files, "~/.dsh-file-autocomplete-missing/"))
	expect(t, list(t, files, "../"))
	expect(t, list(t, files, "README.md/"))
}

func TestDoesNotTraverseDirectorySymlinks(t *testing.T) {
	root := workspace(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "outside-secret.txt"), "secret")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	files := search(t, root, searchOpts{})
	expect(t, list(t, files, "escape/"))
	expect(t, list(t, files, "escape/outside"))
}

func TestRanksFuzzyMatches(t *testing.T) {
	root := workspace(t)
	write(t, filepath.Join(root, "src", "tspc-helper.ts"), "helper")
	files := search(t, root, searchOpts{maxResults: 2})
	expect(t, list(t, files, "tspc"), file("src/tspc-helper.ts"), file("src/tui.spec.ts"))
	expect(t, list(t, files, "README.md"), file("README.md"))
	expect(t, list(t, files, "terminal"), file("src/terminal-view.ts"))
	expect(t, list(t, files, "secret"))
	expect(t, list(t, files, ".hidden"), dir(".hidden"), file(".hidden/secret.txt"))
}

func TestServesInvalidatedIndexWhileReplacementBuilds(t *testing.T) {
	root := workspace(t)
	files := search(t, root, searchOpts{})
	expect(t, list(t, files, "fresh-file"))
	write(t, filepath.Join(root, "fresh-file.ts"), "fresh")
	expect(t, list(t, files, "fresh-file"))
	files.Invalidate()
	// The stale entries answer this query (the rebuild may already have won on a fast host).
	_ = list(t, files, "fresh-file")
	waitFor(t, func() bool { return reflect.DeepEqual(list(t, files, "fresh-file"), []cand{file("fresh-file.ts")}) })
	files.Dispose()
	expect(t, list(t, files, "fresh-file"))
	files.Dispose()
}

type countingReadDir struct {
	mu    sync.Mutex
	calls map[string]int
	deny  string
}

func (c *countingReadDir) read(path string) ([]os.DirEntry, error) {
	c.mu.Lock()
	c.calls[path]++
	deny := c.deny
	c.mu.Unlock()
	if deny != "" && path == deny {
		return nil, errors.New("EACCES: injected unreadable directory")
	}
	return os.ReadDir(path)
}

func (c *countingReadDir) count(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[path]
}

func TestKeepsStaleEntriesWhenRootUnreadable(t *testing.T) {
	root := workspace(t)
	reader := &countingReadDir{calls: map[string]int{}}
	files := search(t, root, searchOpts{readDir: reader.read})
	expect(t, list(t, files, "README"), file("README.md"))
	initial := reader.count(root)

	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	files.Invalidate()
	expect(t, list(t, files, "README"), file("README.md"))
	waitFor(t, func() bool {
		expect(t, list(t, files, "README"), file("README.md"))
		return reader.count(root) > initial+1
	})

	replacement := root + "-replacement"
	write(t, filepath.Join(replacement, "restored.ts"), "restored")
	if err := os.Rename(replacement, root); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return reflect.DeepEqual(list(t, files, "restored"), []cand{file("restored.ts")}) })
}

func TestUnreadableSubtreeCostsOnlyItsOwnCandidates(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("chmod 0 cannot deny directory reads on Windows or as root (the injected variant covers it)")
	}
	root := workspace(t)
	locked := filepath.Join(root, "locked")
	write(t, filepath.Join(locked, "sealed.ts"), "sealed")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	files := search(t, root, searchOpts{})
	expect(t, list(t, files, "sealed"))
	expect(t, list(t, files, "README"), file("README.md"))
	expect(t, list(t, files, "locked"), dir("locked"))
}

func TestInjectedReaddirFailureCostsOnlyItsOwnCandidates(t *testing.T) {
	root := workspace(t)
	locked := filepath.Join(root, "locked")
	write(t, filepath.Join(locked, "sealed.ts"), "sealed")
	reader := &countingReadDir{calls: map[string]int{}, deny: locked}
	files := search(t, root, searchOpts{readDir: reader.read})
	expect(t, list(t, files, "sealed"))
	expect(t, list(t, files, "README"), file("README.md"))
	expect(t, list(t, files, "locked"), dir("locked"))
}

func TestEnforcesTheEntryCap(t *testing.T) {
	root := workspace(t)
	capped := search(t, root, searchOpts{maxEntries: 2})
	expect(t, list(t, capped, "README"), file("README.md"))
}

func TestNeverTraversesExcludedBuildOutput(t *testing.T) {
	root := workspace(t)
	write(t, filepath.Join(root, "dist", "terminal-view.js"), "built")
	files := search(t, root, searchOpts{excluded: DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES})
	expect(t, list(t, files, "terminal-view"), file("src/terminal-view.ts"))
	expect(t, list(t, files, "dist/"))
}

func TestStillOffersALibTree(t *testing.T) {
	root := workspace(t)
	write(t, filepath.Join(root, "lib", "gem-entry.rb"), "source")
	files := search(t, root, searchOpts{excluded: DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES})
	expect(t, list(t, files, "gem-entry"), file("lib/gem-entry.rb"))
}

func TestCancelsCallersSkipsMissingAndValidatesLimits(t *testing.T) {
	root := workspace(t)
	for _, c := range []struct {
		o    searchOpts
		want string
	}{
		{searchOpts{maxResults: -1}, "maxResults"},
		{searchOpts{maxEntries: -1}, "maxEntries"},
		{searchOpts{excluded: []string{"nested/name"}}, "basenames"},
	} {
		if _, err := newSearch(t, root, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatal(err)
		}
	}

	files := search(t, root, searchOpts{})
	expect(t, list(t, files, "missing/"))

	preAborted, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("pre-aborted"))
	if _, err := files.List(preAborted, "tui"); err == nil || err.Error() != "pre-aborted" {
		t.Fatal(err)
	}

	// A blocking reader holds the shared traversal so the caller's abort wins.
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	blocking := search(t, root, searchOpts{readDir: func(path string) ([]os.DirEntry, error) {
		<-release
		return os.ReadDir(path)
	}})
	running, abort := context.WithCancelCause(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); abort(errors.New("superseded")) }()
	if _, err := blocking.List(running, "tui"); err == nil || err.Error() != "superseded" {
		t.Fatal(err)
	}

	plain, plainCancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); plainCancel() }()
	if _, err := blocking.List(plain, "tui"); err == nil || err.Error() != "file search aborted" {
		t.Fatal(err)
	}
}

func TestCompareTextIsUTF16Order(t *testing.T) {
	// U+FF21 sorts after U+1F600 in UTF-8 bytes but before it in UTF-16 units.
	if compareText("\U0001F600", "Ａ") >= 0 {
		t.Fatal("expected UTF-16 code-unit order")
	}
}
