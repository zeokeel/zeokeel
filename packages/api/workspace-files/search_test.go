// Port of DSH packages/api/workspace-files/tests/search.spec.ts,
// search-rg.spec.ts (selected cases) and search-harness.ts.

package workspacefiles

import (
	"github.com/zeokeel/zeokeel/internal/testenv"

	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/util/ripgrep"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// homeRuntime is the search harness's spawn override: a private HOME for
// rg's native global ignore rules, without mutating the process environment.
type homeRuntime struct {
	subprocess.Runtime
	home string
}

func (r homeRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	env := map[string]*string{"HOME": &r.home, "USERPROFILE": &r.home, "XDG_CONFIG_HOME": &r.home}
	for key, value := range spec.Env {
		env[key] = value
	}
	spec.Env = env
	return r.Runtime.Spawn(spec)
}

func requireRipgrep(t *testing.T) {
	t.Helper()
	if _, err := ripgrep.ResolveRgPath(); err != nil {
		testenv.SkipDependency(t, "ripgrep", err)
	}
}

// searchProvider is the local process provider with a private HOME, so rg's
// native global ignore rules read a per-test Git configuration; the home path
// is returned for the cases that write one.
func searchProvider(t *testing.T, h *harness) (string, subprocess.Runtime) {
	t.Helper()
	home := filepath.Join(h.outside, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, subprocess.Runtime(homeRuntime{subprocesslocal.NewLocalSubprocessRuntime(h.ctx), home})
}

func mountSearchSubprocess(t *testing.T, h *harness) (string, subprocess.Runtime) {
	t.Helper()
	requireRipgrep(t)
	home, runtime := searchProvider(t, h)
	if _, err := h.ctx.Provide(subprocess.Key, runtime); err != nil {
		t.Fatal(err)
	}
	return home, runtime
}

type searchOptions struct {
	excluded         []string
	includeHidden    bool
	respectGitignore bool
}

func (h *harness) search(t *testing.T, service *WorkspaceFiles, query string, options searchOptions) []string {
	t.Helper()
	result, err := h.searchResult(service, query, options)
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{}
	for _, match := range result.Matches {
		paths = append(paths, match.Path)
	}
	return paths
}

func (h *harness) searchResult(service *WorkspaceFiles, query string, options searchOptions) (WorkspaceFileSearchResult, error) {
	excluded := options.excluded
	if excluded == nil {
		excluded = []string{}
	}
	return service.Search(bg(), h.scope, WorkspaceFileSearchRequest{Query: query, ExcludedPaths: excluded, IncludeHidden: options.includeHidden, RespectGitignore: options.respectGitignore})
}

func (h *harness) files(paths ...string) {
	for _, path := range paths {
		h.write(path, "")
	}
}

func expectPaths(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths %q, want %q", got, want)
	}
}

func TestSearchMatching(t *testing.T) {
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("src/deep/Button.tsx", "BUTTON.md", "notes.txt", "src/button-group/a", "src/button-group/b")
	_ = os.Mkdir(filepath.Join(h.workspace, "empty-button"), 0o755)
	result, err := h.searchResult(service, "  button ", searchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspaceFileSearchResult{Matches: []WorkspaceFileSearchMatch{
		{"BUTTON.md", "file"}, {"src/button-group", "directory"}, {"src/deep/Button.tsx", "file"},
	}}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("%+v", result)
	}
	h.files("src/app/main.ts", "lib/src/app.ts", "other/main.ts")
	expectPaths(t, h.search(t, service, "SRC/APP", searchOptions{}), "src/app", "lib/src/app.ts", "src/app/main.ts")
	_, err = h.searchResult(service, "  \t ", searchOptions{})
	if code, _ := failureOf(t, err); code != "gateway/bad-request" {
		t.Fatal(code)
	}
	h.files("root-file")
	request := WorkspaceFileSearchRequest{Query: "a", ExcludedPaths: []string{}}
	_, err = service.Search(bg(), &WorkspaceFileScope{SessionID: "s", WorkspaceRoot: filepath.Join(h.workspace, "gone")}, request)
	if code, _ := failureOf(t, err); code != CodeNotFound {
		t.Fatal(code)
	}
	_, err = service.Search(bg(), &WorkspaceFileScope{SessionID: "s", WorkspaceRoot: filepath.Join(h.workspace, "root-file")}, request)
	if code, details := failureOf(t, err); code != CodeNotDirectory || details["kind"] != "file" {
		t.Fatal(code, details)
	}
}

func TestSearchExclusionsAndHidden(t *testing.T) {
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.files("node_modules/pkg/index.ts", "app/node_modules/dep/index.ts", "app/index.ts")
	expectPaths(t, h.search(t, service, "index", searchOptions{excluded: []string{"node_modules"}}), "app/index.ts")
	h.files("a/b/target.txt", "c/a/b/target.txt", "a/target.txt")
	expectPaths(t, h.search(t, service, "target", searchOptions{excluded: []string{"a/b"}}), "a/target.txt", "c/a/b/target.txt")
	expectPaths(t, h.search(t, service, "b", searchOptions{excluded: []string{"a/b", "node_modules", "app"}}), "c/a/b")
	h.files(".env", ".config/env.ts", "env.md")
	expectPaths(t, h.search(t, service, "env", searchOptions{}), "env.md")
	expectPaths(t, h.search(t, service, "env", searchOptions{includeHidden: true}), ".env", "env.md", ".config/env.ts")
}

func TestSearchIgnoreFiles(t *testing.T) {
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	service := h.endpoint(defaultConfig())
	h.write(".gitignore", "*.log\n!keep.log\nbuild/\n")
	h.write("sub/.gitignore", "secret.txt\n!sub-keep.log\n")
	h.write(".git/info/exclude", "excluded.txt\n")
	h.files("debug.log", "keep.log", "secret.txt", "excluded.txt",
		"sub/secret.txt", "sub/sub-keep.log", "sub/other.log",
		"other/secret.txt", "out/build/target.txt", "tools/build")
	result, err := h.searchResult(service, ".", searchOptions{respectGitignore: true})
	if err != nil || result.Incomplete {
		t.Fatal(result, err)
	}
	paths := []string{}
	for _, match := range result.Matches {
		paths = append(paths, match.Path)
	}
	expectPaths(t, paths, "keep.log", "secret.txt", "other/secret.txt", "sub/sub-keep.log")
	expectPaths(t, h.search(t, service, "build", searchOptions{respectGitignore: true}), "tools/build")
	expectPaths(t, h.search(t, service, "target", searchOptions{respectGitignore: true}))
	expectPaths(t, h.search(t, service, "excluded", searchOptions{respectGitignore: true}))
	expectPaths(t, h.search(t, service, ".", searchOptions{}),
		"debug.log", "excluded.txt", "keep.log", "secret.txt",
		"other/secret.txt", "sub/other.log", "sub/secret.txt", "sub/sub-keep.log", "out/build/target.txt")
}

func TestSearchCaps(t *testing.T) {
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	h.files("a1", "a2", "a3")
	config := defaultConfig()
	config.Search.MaxResults = 3
	exact, err := h.searchResult(&WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}, "a", searchOptions{})
	if err != nil || len(exact.Matches) != 3 || exact.Truncated || exact.Incomplete {
		t.Fatal(exact, err)
	}
	config.Search.MaxResults = 2
	truncated, _ := h.searchResult(&WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}, "a", searchOptions{})
	if len(truncated.Matches) != 2 || !truncated.Truncated {
		t.Fatal(truncated)
	}
	config.Search.MaxEntries = 1
	incomplete, _ := h.searchResult(&WorkspaceFiles{ctx: h.ctx, fs: h.fs, config: config}, "a", searchOptions{})
	if !incomplete.Incomplete || len(incomplete.Matches) != 1 {
		t.Fatal(incomplete)
	}
}

// failingSpawner fails every spawn.
type failingSpawner struct{ err error }

func (f failingSpawner) Spawn(subprocess.SpawnSpec) (subprocess.Handle, error) { return nil, f.err }

func TestSearchWithoutSubprocess(t *testing.T) {
	// Without a subprocess provider only search fails.
	h := openWorkspace(t)
	service := h.endpoint(defaultConfig())
	_, err := h.searchResult(service, "a", searchOptions{})
	if code, _ := failureOf(t, err); code != CodeSearchFailed || err.Error() != "Workspace file search requires a subprocess provider" {
		t.Fatal(err)
	}
	h.write("a.txt", "a")
	if _, err := service.Read(bg(), h.scope, "a.txt", WorkspaceFileRange{}); err != nil {
		t.Fatal(err)
	}
}

func TestSearchFailures(t *testing.T) {
	requireRipgrep(t)
	spec := SearchSpec{SearchLimits: defaultConfig().Search, Cwd: t.TempDir(), Query: "a", ExcludedPaths: []string{}}
	_, err := SearchWorkspace(failingSpawner{errors.New("spawn ENOENT")}, spec, bg())
	if code, _ := failureOf(t, err); code != CodeSearchFailed {
		t.Fatal(code)
	}
	if want := "Could not launch or read workspace file search: Error: spawn ENOENT; the subprocess provider must be able to execute the packaged ripgrep binary"; err.Error() != want {
		t.Fatal(err)
	}
	cause := errors.New("caller stopped")
	cancelled, cancel := context.WithCancelCause(bg())
	cancel(cause)
	if _, err := SearchWorkspace(failingSpawner{errors.New("unused")}, spec, cancelled); err != cause {
		t.Fatal(err)
	}
	// The deadline rejects with search-failed rather than partial results.
	h := openWorkspace(t)
	mountSearchSubprocess(t, h)
	runtime, _ := h.ctx.Get(subprocess.Key)
	slow := spec
	slow.Cwd, slow.TimeoutMs = h.workspace, 1
	_, err = SearchWorkspace(slowSpawner{runtime}, slow, bg())
	if code, _ := failureOf(t, err); code != CodeSearchFailed || err.Error() != "Workspace file search timed out; narrow the workspace or increase search.timeoutMs" {
		t.Fatal(err)
	}
}

// slowSpawner waits past the deadline before spawning.
type slowSpawner struct{ subprocess.Runtime }

func (s slowSpawner) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	<-spec.Signal.Done()
	return s.Runtime.Spawn(spec)
}

func TestConfigDefaults(t *testing.T) {
	for _, input := range []map[string]any{{}, {"search": map[string]any{}}, {"search": map[string]any{"maxResults": 7}}} {
		validated, err := ConfigSchema.Validate(input)
		if err != nil {
			t.Fatal(err)
		}
		var config Config
		if err := schemastery.Decode(validated, &config); err != nil {
			t.Fatal(err)
		}
		want := Config{MaxBytes: 2 * 1024 * 1024, MaxFileBytes: 32 * 1024 * 1024, MaxLines: 5000, MaxEntries: 2000,
			Search: SearchLimits{MaxResults: 512, MaxEntries: 100000, GraceMs: 3000, TimeoutMs: 30000, StderrMaxBytes: 65536}}
		if input["search"] != nil && input["search"].(map[string]any)["maxResults"] != nil {
			want.Search.MaxResults = 7
		}
		if config != want {
			t.Fatalf("%v: %+v", input, config)
		}
	}
	for _, input := range []map[string]any{{"search": map[string]any{"graceMs": 0}}, {"search": map[string]any{"timeoutMs": 2147483648}}, {"search": map[string]any{"stderrMaxBytes": 1.5}}} {
		if _, err := ConfigSchema.Validate(input); err == nil {
			t.Fatalf("%v accepted", input)
		}
	}
}
