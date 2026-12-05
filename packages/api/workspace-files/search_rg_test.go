// Port of DSH packages/api/workspace-files/tests/search-rg.spec.ts: process
// failures, budgets and lossless literal path filters over ripgrep.
//
// The failure, classification and sorting cases need control over rg's exit
// facts, stderr text and visitation order, so `fakeRGRuntime` runs a generated
// script in place of the resolved executable while keeping the real local
// process provider: real pipes, real collected stderr, real exit facts. The
// link, ignore and quoting cases check rg's own filesystem behaviour and
// therefore run real ripgrep, exactly as the DSH spec does.

package workspacefiles

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// fakeRGRuntime substitutes the resolved executable with a generated script.
// The spawn spec is recorded before substitution, so tests can assert the argv
// the service would have handed to ripgrep.
type fakeRGRuntime struct {
	subprocess.Runtime
	script string
	// wrap optionally decorates the spawned handle (canned exit facts,
	// termination accounting, cancellation hooks).
	wrap   func(subprocess.Handle) subprocess.Handle
	mu     sync.Mutex
	spawns []subprocess.SpawnSpec
}

func (f *fakeRGRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	f.mu.Lock()
	f.spawns = append(f.spawns, spec)
	wrap := f.wrap
	f.mu.Unlock()
	spec.Argv = append([]string{f.script}, spec.Argv[1:]...)
	handle, err := f.Runtime.Spawn(spec)
	if err != nil || wrap == nil {
		return handle, err
	}
	return wrap(handle), nil
}

// spawned returns the recorded spawn specs.
func (f *fakeRGRuntime) spawned() []subprocess.SpawnSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]subprocess.SpawnSpec{}, f.spawns...)
}

// rgScript writes an executable script that replaces ripgrep.
func rgScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-rg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// rgListing is a fake ripgrep that lists exactly these NUL-terminated paths, in
// this visitation order, and exits 0.
func rgListing(t *testing.T, paths ...string) string {
	t.Helper()
	quoted := make([]string, len(paths))
	for i, path := range paths {
		quoted[i] = "'" + path + "'"
	}
	return rgScript(t, "printf '%s\\000' "+strings.Join(quoted, " ")+"\n")
}

// rgDefaults is this spec's search request: hidden entries eligible, no ignore
// rules and no exclusions.
func rgDefaults() searchOptions { return searchOptions{includeHidden: true} }

// mountFakeSearch provides a local subprocess runtime whose ripgrep is script,
// with the private HOME of mountSearchSubprocess and an optional handle wrapper.
func mountFakeSearch(t *testing.T, h *harness, script string, wrap func(subprocess.Handle) subprocess.Handle) *fakeRGRuntime {
	t.Helper()
	requireRipgrep(t)
	_, provider := searchProvider(t, h)
	fake := &fakeRGRuntime{Runtime: provider, script: script, wrap: wrap}
	if _, err := h.ctx.Provide(subprocess.Key, subprocess.Runtime(fake)); err != nil {
		t.Fatal(err)
	}
	return fake
}

// abortReason is a comparable cancellation reason.
type abortReason string

func (a abortReason) Error() string { return string(a) }

var errCancelledSearch = abortReason("cancel search")

// outcomeOverride reports canned exit facts once the real process is gone
// (DSH `{ ...handle, done: handle.done.then(() => outcome) }`).
type outcomeOverride struct {
	subprocess.Handle
	outcome subprocess.Outcome
}

func (o outcomeOverride) Done() (subprocess.Outcome, error) {
	if _, err := o.Handle.Done(); err != nil {
		return subprocess.Outcome{}, err
	}
	return o.outcome, nil
}

// doneFailure fails the exit wait, the "read" half of a launch-or-read failure.
type doneFailure struct {
	subprocess.Handle
	err error
}

func (d doneFailure) Done() (subprocess.Outcome, error) {
	_, _ = d.Handle.Done()
	return subprocess.Outcome{}, d.err
}

// exitCounter observes the termination and exit-wait calls on one handle.
type exitCounter struct {
	subprocess.Handle
	mu        sync.Mutex
	terminate int
	waits     int
}

func (c *exitCounter) Terminate() {
	c.mu.Lock()
	c.terminate++
	c.mu.Unlock()
	c.Handle.Terminate()
}

func (c *exitCounter) WaitForExit(ctx context.Context) (bool, error) {
	c.mu.Lock()
	c.waits++
	c.mu.Unlock()
	return c.Handle.WaitForExit(ctx)
}

func (c *exitCounter) counts() (terminate, waits int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.terminate, c.waits
}

// readHook cancels the search once real stdout arrives (DSH aborts on the first
// stdout `data` event).
type readHook struct {
	io.ReadCloser
	once sync.Once
	fn   func()
}

func (r *readHook) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.once.Do(r.fn)
	}
	return n, err
}

// cancelOnStdoutHandle cancels on the first stdout read.
type cancelOnStdoutHandle struct {
	subprocess.Handle
	once   sync.Once
	cancel context.CancelCauseFunc
}

func (c *cancelOnStdoutHandle) Stdout() io.ReadCloser {
	stdout := c.Handle.Stdout()
	if stdout == nil {
		return nil
	}
	return &readHook{ReadCloser: stdout, fn: func() { c.once.Do(func() { c.cancel(errCancelledSearch) }) }}
}

func TestSearchRGStderrExcerpt(t *testing.T) {
	// includes the configured bounded stderr excerpt in execution failures
	h := openWorkspace(t)
	marker := "boom: unrecognized flag --unknown-search-flag"
	mountFakeSearch(t, h, rgScript(t, "printf '"+marker+"\\n' >&2\nexit 3\n"), nil)
	h.files("a.txt")
	_, err := h.searchResult(h.endpoint(defaultConfig()), "a", rgDefaults())
	if code, _ := failureOf(t, err); code != CodeSearchFailed {
		t.Fatal(code)
	}
	if want := "Workspace file search exited with code 3 and signal null; check the subprocess provider: " + marker; err.Error() != want {
		t.Fatalf("%q", err.Error())
	}

	// search.stderrMaxBytes bounds the retained excerpt: only the tail survives
	// and the failure text carries no text from before it.
	const maxStderr = 16
	config := defaultConfig()
	config.Search.StderrMaxBytes = maxStderr
	raw := marker + "\n"
	tail := strings.TrimSpace(raw[len(raw)-maxStderr:])
	_, err = h.searchResult(&WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}, "a", rgDefaults())
	if code, _ := failureOf(t, err); code != CodeSearchFailed {
		t.Fatal(code)
	}
	if !strings.HasSuffix(err.Error(), ": "+tail) {
		t.Fatalf("%q does not end with the bounded excerpt %q", err.Error(), tail)
	}
	if strings.Contains(strings.TrimSuffix(err.Error(), tail), "boom") {
		t.Fatalf("%q retains text from before the excerpt", err.Error())
	}
}

func TestSearchRGVisitationOrder(t *testing.T) {
	// sorts shallow matches before path-sorted deep files and truncates only
	// matching results
	h := openWorkspace(t)
	mountFakeSearch(t, h, rgListing(t, "a-match/deep-match/file-match", "b-match", "z-match"), nil)
	h.files("a-match/deep-match/file-match", "z-match", "b-match")
	config := defaultConfig()
	config.Search.MaxResults = 3
	result, err := h.searchResult(&WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}, "match", rgDefaults())
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{
		{"a-match", "directory"}, {"b-match", "file"}, {"z-match", "file"},
	}, Truncated: true}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("%+v", result)
	}
}

func TestSearchRGSortsPathsIndependently(t *testing.T) {
	// sorts full paths independently of rg directory visitation order
	h := openWorkspace(t)
	mountFakeSearch(t, h, rgListing(t, "a/file", "a-file/file"), nil)
	h.files("a/file", "a-file/file")
	expectPaths(t, h.search(t, h.endpoint(defaultConfig()), "file", rgDefaults()), "a-file", "a-file/file", "a/file")
}

func TestSearchRGExitFacts(t *testing.T) {
	// classifies exit facts independently from retained paths
	exitTwo, exitThree := 2, 3
	cases := []struct {
		outcome subprocess.Outcome
		partial bool
	}{
		{subprocess.Outcome{ExitCode: &exitTwo}, true},
		{subprocess.Outcome{ExitCode: &exitThree}, false},
		{subprocess.Outcome{Signal: "SIGTERM"}, false},
		{subprocess.Outcome{}, false},
	}
	for _, testCase := range cases {
		h := openWorkspace(t)
		mountFakeSearch(t, h, rgListing(t, "a.txt"), func(handle subprocess.Handle) subprocess.Handle {
			return outcomeOverride{Handle: handle, outcome: testCase.outcome}
		})
		result, err := h.searchResult(h.endpoint(defaultConfig()), "a", rgDefaults())
		if testCase.partial {
			want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{{"a.txt", "file"}}, Incomplete: true}
			if err != nil || !reflect.DeepEqual(result, want) {
				t.Fatalf("%+v %v", result, err)
			}
			continue
		}
		code, _ := failureOf(t, err)
		if code != CodeSearchFailed || !strings.Contains(err.Error(), "exited with code ") {
			t.Fatalf("%+v: %s %v", testCase.outcome, code, err)
		}
	}
}

func TestSearchRGEntryCap(t *testing.T) {
	// reports incompleteness only when the file count exceeds the cap, and
	// terminates the process exactly when an extra file arrives
	for _, total := range []int{2, 3} {
		h := openWorkspace(t)
		listing := []string{"a0", "a1"}
		if total > 2 {
			listing = append(listing, "z-a/a2")
		}
		counted := &exitCounter{}
		mountFakeSearch(t, h, rgListing(t, listing...), func(handle subprocess.Handle) subprocess.Handle {
			counted.Handle = handle
			return counted
		})
		for _, path := range listing {
			h.files(path)
		}
		config := defaultConfig()
		config.Search.MaxEntries = 2
		result, err := h.searchResult(&WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}, "a", rgDefaults())
		capped := total > 2
		want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{{"a0", "file"}, {"a1", "file"}}, Incomplete: capped}
		if err != nil || !reflect.DeepEqual(result, want) {
			t.Fatalf("%d files: %+v %v", total, result, err)
		}
		terminate, waits := counted.counts()
		if terminate != boolInt(capped) || waits != 1 {
			t.Fatalf("%d files: terminate %d, waits %d", total, terminate, waits)
		}
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func TestSearchRGNativeSwitches(t *testing.T) {
	// uses native hidden/ignore switches, path sorting, lossless separators and
	// no ambient configuration
	h := openWorkspace(t)
	fake := mountFakeSearch(t, h, rgScript(t, "exit 0\n"), nil)
	options := rgDefaults()
	options.excluded = []string{"a/b"}
	if _, err := h.searchResult(h.endpoint(defaultConfig()), "absent", options); err != nil {
		t.Fatal(err)
	}
	spawns := fake.spawned()
	if len(spawns) != 1 {
		t.Fatalf("spawns %d", len(spawns))
	}
	spec := spawns[0]
	if spec.Cwd != h.workspace {
		t.Fatalf("cwd %q, want %q", spec.Cwd, h.workspace)
	}
	if spec.GraceMs != 3000 {
		t.Fatalf("graceMs %v", spec.GraceMs)
	}
	if len(spec.Argv) < 2 || spec.Argv[1] != "--no-config" {
		t.Fatalf("argv %q", spec.Argv)
	}
	for _, want := range []string{"--files", "--sort=path", "--null", "--path-separator=/", "--hidden", "--no-ignore"} {
		if !contains(spec.Argv, want) {
			t.Fatalf("argv %q lacks %q", spec.Argv, want)
		}
	}
	for _, want := range []string{"--glob=!.git", "--glob=!.svn", "--glob=!.hg", "--glob=!.bzr", "--glob=!.jj", "--glob=!.sl", "--glob=!/a/b"} {
		if !contains(spec.Argv, want) {
			t.Fatalf("argv %q lacks %q", spec.Argv, want)
		}
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestSearchRGExcludesVCSInternals(t *testing.T) {
	// excludes VCS internals even with hidden and ignored files enabled
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	for _, vcs := range []string{".git", ".svn", ".hg", ".bzr", ".jj", ".sl"} {
		h.files(vcs+"/a.txt", "sub/"+vcs+"/a.txt", "a.txt")
		expectPaths(t, h.search(t, service, "a.txt", rgDefaults()), "a.txt")
		expectPaths(t, h.search(t, service, vcs, rgDefaults()))
		for _, path := range []string{vcs, "sub", "a.txt"} {
			if err := os.RemoveAll(filepath.Join(h.workspace, path)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestSearchRGQuotesGlobMetacharacters(t *testing.T) {
	// quotes the portable glob metacharacters literally
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	for _, name := range []string{"[x]", "{x,y}", "!x"} {
		h.files(name+"/target", "sub/"+name+"/target", "x/target", "y/target")
		expectPaths(t, h.search(t, service, "target", searchOptions{includeHidden: true, excluded: []string{name}}), "x/target", "y/target")
		want := []string{name + "/target", "x/target", "y/target"}
		sort.Strings(want)
		expectPaths(t, h.search(t, service, "target", searchOptions{includeHidden: true, excluded: []string{"sub/" + name}}), want...)
		for _, path := range []string{name, "sub", "x", "y"} {
			if err := os.RemoveAll(filepath.Join(h.workspace, path)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestSearchRGQuotesShellMetacharacters(t *testing.T) {
	// quotes star, question mark and backslash names and preserves embedded newlines
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not permit these literal filename characters")
	}
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("a*/target", "a?/target", "a\\b/target", "ax/target", "new\nline/target")
	expectPaths(t, h.search(t, service, "target", searchOptions{includeHidden: true, excluded: []string{"a*", "a?", "a\\b"}}),
		"ax/target", "new\nline/target")
}

func TestSearchRGEmptyDirectoriesAndDirectoryLinks(t *testing.T) {
	// does not return empty directories or directory links inside/outside the root
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("real/target")
	if err := os.Mkdir(filepath.Join(h.workspace, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.write(filepath.Join(h.outside, "outside-target"), "")
	h.symlink(filepath.Join(h.workspace, "real"), filepath.Join(h.workspace, "linked"))
	h.symlink(h.outside, filepath.Join(h.workspace, "outside-link"))
	expectPaths(t, h.search(t, service, "link", rgDefaults()))
	expectPaths(t, h.search(t, service, "empty", rgDefaults()))
	result, err := h.searchResult(service, "target", rgDefaults())
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{{"real/target", "file"}}}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("%+v", result)
	}
}

func TestSearchRGOmitsFileSymlinks(t *testing.T) {
	// omits regular and broken file symlinks
	if runtime.GOOS == "windows" {
		t.Skip("Windows file symlinks require privileges absent from some test hosts")
	}
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("target")
	h.symlink(filepath.Join(h.workspace, "target"), filepath.Join(h.workspace, "file-link"))
	h.symlink(filepath.Join(h.workspace, "missing"), filepath.Join(h.workspace, "broken-link"))
	expectPaths(t, h.search(t, service, "link", rgDefaults()))
}

func TestSearchRGCyclicDirectoryLinks(t *testing.T) {
	// finishes over directory links that form cycles, and returns nothing below a link
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("needle.txt", "src/needle.ts")
	h.write(filepath.Join(h.outside, "needle-outside.txt"), "")
	h.symlink(h.workspace, filepath.Join(h.workspace, "src", "loop"))
	h.symlink(h.outside, filepath.Join(h.workspace, "escape"))
	h.symlink(h.outside, filepath.Join(h.outside, "again"))
	result, err := h.searchResult(service, "needle", rgDefaults())
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{{"needle.txt", "file"}, {"src/needle.ts", "file"}}}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("%+v", result)
	}
}

func TestSearchRGRepositoryDetection(t *testing.T) {
	// keeps git ignore repository detection and does not interpret core.ignorecase
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("SECRET.txt")
	h.write(".gitignore", "SECRET.txt\n")
	ignored := searchOptions{includeHidden: true, respectGitignore: true}
	if paths := h.search(t, service, "secret", ignored); len(paths) != 1 {
		t.Fatalf("%q", paths)
	}
	if err := os.Mkdir(filepath.Join(h.workspace, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	expectPaths(t, h.search(t, service, "secret", ignored))
	h.write(".gitignore", "secret.txt\n")
	h.write(".git/config", "[core]\nignorecase = true\n")
	if paths := h.search(t, service, "secret", ignored); len(paths) != 1 {
		t.Fatalf("%q", paths)
	}
}

func TestSearchRGPrivateHomeGlobalExclude(t *testing.T) {
	// honors the private home global Git exclude file
	h := openWorkspace(t)
	home, _ := mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	if err := os.Mkdir(filepath.Join(h.workspace, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.write(filepath.Join(home, ".gitconfig"), "[core]\nexcludesFile = ~/.global-ignore\n")
	h.write(filepath.Join(home, ".global-ignore"), "global.txt\n")
	h.files("global.txt", "keep.txt")
	expectPaths(t, h.search(t, service, ".txt", searchOptions{includeHidden: true, respectGitignore: true}), "keep.txt")
	expectPaths(t, h.search(t, service, "global.txt", rgDefaults()), "global.txt")
}

func TestSearchRGParentIgnores(t *testing.T) {
	// honors parent .gitignore and .ignore without disabling native defaults
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	root := filepath.Dir(h.workspace)
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.write(filepath.Join(root, ".gitignore"), "parent.txt\n")
	h.write(".ignore", "dot.txt\n")
	h.files("parent.txt", "dot.txt", "keep.txt")
	expectPaths(t, h.search(t, service, ".txt", searchOptions{includeHidden: true, respectGitignore: true}), "keep.txt")
}

func TestSearchRGUnreadableDirectory(t *testing.T) {
	// returns actual rg exit-2 partial results for an unreadable directory
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("POSIX permissions cannot deny reads to root and have no Windows equivalent")
	}
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("a.txt", "blocked/a.txt")
	blocked := filepath.Join(h.workspace, "blocked")
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(blocked, 0o700) }()
	result, err := h.searchResult(service, "a.txt", rgDefaults())
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{{"a.txt", "file"}}, Incomplete: true}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("%+v", result)
	}
}

func TestSearchRGLaunchFailures(t *testing.T) {
	// reports synchronous and asynchronous launch failures with a stable Remote code
	h := openWorkspace(t)
	h.files("a.txt")
	spec := SearchSpec{SearchLimits: defaultConfig().Search, Cwd: h.workspace, Query: "a", ExcludedPaths: []string{}}
	// Synchronous: the provider cannot start the process at all.
	_, err := SearchWorkspace(failingSpawner{err: errors.New("remote executable missing")}, spec, bg())
	code, _ := failureOf(t, err)
	if code != CodeSearchFailed {
		t.Fatal(code)
	}
	if want := "Could not launch or read workspace file search: Error: remote executable missing; the subprocess provider must be able to execute the packaged ripgrep binary"; err.Error() != want {
		t.Fatalf("%q", err.Error())
	}
	// Asynchronous: the process exists but its exit facts fail to arrive.
	mountFakeSearch(t, h, rgListing(t, "a.txt"), func(handle subprocess.Handle) subprocess.Handle {
		return doneFailure{Handle: handle, err: errors.New("exit facts unavailable")}
	})
	_, err = h.searchResult(h.endpoint(defaultConfig()), "a", rgDefaults())
	if code, _ := failureOf(t, err); code != CodeSearchFailed || !strings.Contains(err.Error(), "exit facts unavailable") {
		t.Fatal(code, err)
	}
}

func TestSearchRGCancellation(t *testing.T) {
	// preserves cancellation before start and after real stdout arrives
	h := openWorkspace(t)
	h.files("a.txt")
	service := h.endpoint(defaultConfig())
	before, cancelBefore := context.WithCancelCause(bg())
	cancelBefore(errCancelledSearch)
	if _, err := service.Search(before, h.scope, WorkspaceFileSearchRequest{Query: "a", ExcludedPaths: []string{}}); err != errCancelledSearch {
		t.Fatalf("%v", err)
	}

	active, cancelActive := context.WithCancelCause(bg())
	mountFakeSearch(t, h, rgScript(t, "printf '%s\\000' 'a.txt'\nsleep 2\n"), func(handle subprocess.Handle) subprocess.Handle {
		return &cancelOnStdoutHandle{Handle: handle, cancel: cancelActive}
	})
	if _, err := service.Search(active, h.scope, WorkspaceFileSearchRequest{Query: "a", ExcludedPaths: []string{}}); err != errCancelledSearch {
		t.Fatalf("%v", err)
	}
}
