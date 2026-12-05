// Port of DSH packages/fs/tool-fs-search/tests/integration.spec.ts and
// tests/load-path.spec.ts: the REAL local subprocess service plus a real
// ripgrep binary. DSH ships `@vscode/ripgrep`; zeokeel resolves a `-rg`
// sidecar or `rg` on PATH, so these cases skip when no real rg is found.

package toolfssearch

import (
	"github.com/zeokeel/zeokeel/internal/testenv"

	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"

	"github.com/zeokeel/zeokeel/internal/agenttest"
)

func requireRipgrep(t *testing.T) {
	t.Helper()
	if !realRipgrep {
		testenv.SkipDependency(t, "a real ripgrep (DSH runs these against the packaged @vscode/ripgrep; zeokeel needs `rg` on PATH or a `-rg` sidecar)", nil)
	}
}

// recordingRuntime is the real local subprocess runtime with spawn argv
// recorded (DSH `vi.spyOn(ctx.subprocess, 'spawn')`).
type recordingRuntime struct {
	subprocess.Runtime
	mu    sync.Mutex
	argvs [][]string
}

func (r *recordingRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	r.mu.Lock()
	r.argvs = append(r.argvs, append([]string{}, spec.Argv...))
	r.mu.Unlock()
	return r.Runtime.Spawn(spec)
}

func (r *recordingRuntime) take() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.argvs
	r.argvs = nil
	return out
}

type localRuntimePlugin struct{ runtime *recordingRuntime }

func (*localRuntimePlugin) Name() string { return "recording-local-subprocess" }

func (p *localRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local := subprocesslocal.NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = local.DisposeManagedProcesses() })}
	}); err != nil {
		return err
	}
	p.runtime = &recordingRuntime{Runtime: local}
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(p.runtime))
	return err
}

// countingWorkingDirectory is the fixture with Ensure calls counted.
type countingWorkingDirectory struct {
	fixtureWorkingDirectory
	calls atomic.Int64
}

func (c *countingWorkingDirectory) Ensure(signal context.Context, agent coreagent.Agent) (string, error) {
	c.calls.Add(1)
	return c.fixtureWorkingDirectory.Ensure(signal, agent)
}

type countingPlugin struct{ wd *countingWorkingDirectory }

func (*countingPlugin) Name() string { return Name }
func (*countingPlugin) Inject() []string {
	return []string{tools.ServiceName, "systemPrompt", subprocess.ServiceName}
}
func (p *countingPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	return activate(ctx, value, p.wd)
}

type integration struct {
	dir     string
	ctx     cordis.Context
	runtime *recordingRuntime
	wd      *countingWorkingDirectory
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setTime(t *testing.T, path string, year int) {
	t.Helper()
	stamp := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func newIntegration(t *testing.T) *integration {
	t.Helper()
	requireRipgrep(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "src", "alpha.ts"), "export const alpha = 1\n// TODO: refit alpha\n")
	writeFile(t, filepath.Join(dir, "src", "beta.ts"), "export const beta = 2\n")
	writeFile(t, filepath.Join(dir, "notes.md"), "alpha appears here too\n")
	writeFile(t, filepath.Join(dir, ".hidden.ts"), "export const hidden = 3\n")
	writeFile(t, filepath.Join(dir, ".git", "config.ts"), "never listed\n")
	writeFile(t, filepath.Join(dir, "spaced dir", "wei'rd name.ts"), "const inside = true\n")
	setTime(t, filepath.Join(dir, "src", "alpha.ts"), 2000)
	setTime(t, filepath.Join(dir, "src", "beta.ts"), 2020)
	ctx := baseContext(t)
	runtimePlugin := &localRuntimePlugin{}
	mustMount(t, ctx, runtimePlugin, nil)
	wd := &countingWorkingDirectory{}
	mustMount(t, ctx, &countingPlugin{wd: wd}, map[string]any{"sampleOverCapGlobResults": true})
	return &integration{dir: dir, ctx: ctx, runtime: runtimePlugin.runtime, wd: wd}
}

func (it *integration) agent(t *testing.T) coreagent.Agent { return agent(t, it.ctx, it.dir) }

func (it *integration) call(t *testing.T, name string, args any, owner coreagent.Agent) tools.ToolExecutionResult {
	t.Helper()
	return call(t, it.ctx, name, args, callOptions{agent: owner})
}

func TestIntegrationGlobPrunesUnrelatedDirectories(t *testing.T) {
	it := newIntegration(t)
	writeFile(t, filepath.Join(it.dir, "packages", "core", "src", "old.ts"), "")
	writeFile(t, filepath.Join(it.dir, "packages", "core", "src", ".hidden.ts"), "")
	writeFile(t, filepath.Join(it.dir, "packages", "core", "src", "nested", "other.ts"), "")
	writeFile(t, filepath.Join(it.dir, "packages", "src", "core", "other.ts"), "")
	writeFile(t, filepath.Join(it.dir, ".gitignore"), "packages/\n")
	setTime(t, filepath.Join(it.dir, "packages", "core", "src", "old.ts"), 2000)
	result := it.call(t, "glob", obj{"pattern": "packages/core/src/*.ts"}, it.agent(t))
	if it.wd.calls.Load() != 1 || result.IsError {
		t.Fatal(it.wd.calls.Load(), text(result))
	}
	expectJSON(t, result.Value, jsonOf(t, GlobValue{Root: ".", Paths: []string{
		filepath.Join("packages", "core", "src", "old.ts"),
		filepath.Join("packages", "core", "src", ".hidden.ts"),
	}}))
	argv := it.runtime.take()[0]
	if !reflect.DeepEqual(argv[3:6], []string{"--glob=!**", "--glob={packages,core,src}/", "--glob=packages/core/src/*.ts"}) || slices.Contains(argv, "--") {
		t.Fatal(argv)
	}
}

func TestIntegrationGlobKeepsTheOriginalTraversal(t *testing.T) {
	it := newIntegration(t)
	for _, pattern := range []string{"*.ts", "**/*.ts", "src/**/*.ts", "!src/*.ts", "./src/*.ts", "src/../src/*.ts", ".git/*.ts"} {
		result := it.call(t, "glob", obj{"pattern": pattern}, it.agent(t))
		if result.IsError || slices.Contains(it.runtime.take()[0], "--glob=!**") {
			t.Fatal(pattern, text(result))
		}
	}
	for _, pattern := range []string{"missing/*.ts", "notes.md/*.ts", "src/alpha.ts/*.ts"} {
		if result := it.call(t, "glob", obj{"pattern": pattern}, it.agent(t)); result.IsError || text(result) != "No files found" {
			t.Fatal(pattern, text(result))
		}
	}
}

func TestIntegrationGlobPruningArgvBudget(t *testing.T) {
	it := newIntegration(t)
	for _, c := range []struct{ depth, length, pruningBytes int }{{1, 8170, 8192}, {1, 8171, 0}, {1500, 1, 23}, {16, 240, 262}} {
		parts := make([]string, c.depth)
		for index := range parts {
			parts[index] = strings.Repeat("a", c.length)
		}
		pattern := strings.Join(parts, "/") + "/*.ts"
		result := it.call(t, "glob", obj{"pattern": pattern}, it.agent(t))
		if result.IsError || text(result) != "No files found" {
			t.Fatal(c, text(result))
		}
		argv := it.runtime.take()[0]
		bytes := 0
		for _, arg := range argv[3:slices.Index(argv, "--glob="+pattern)] {
			bytes += len(arg) + 1
		}
		if bytes != c.pruningBytes {
			t.Fatal(c, bytes)
		}
	}
}

func TestIntegrationGlobCaseSensitivityLinksAndDash(t *testing.T) {
	it := newIntegration(t)
	if got := text(it.call(t, "glob", obj{"pattern": "SRC/*.ts"}, it.agent(t))); got != "No files found" {
		t.Fatal(got)
	}
	if !slices.Contains(it.runtime.take()[0], "--glob={SRC}/") {
		t.Fatal("no pruning glob")
	}
	writeFile(t, filepath.Join(it.dir, "src", "nested", "file.ts"), "")
	if err := os.Symlink(filepath.Join(it.dir, "src"), filepath.Join(it.dir, "linked")); err == nil {
		if got := text(it.call(t, "glob", obj{"pattern": "linked/nested/*.ts"}, it.agent(t))); got != "No files found" {
			t.Fatal(got)
		}
		if slices.Contains(it.runtime.take()[0], "--") {
			t.Fatal("added a search root")
		}
	}
	writeFile(t, filepath.Join(it.dir, "-", "file.ts"), "")
	result := it.call(t, "glob", obj{"pattern": "-/*.ts"}, it.agent(t))
	if result.IsError || text(result) != filepath.Join("-", "file.ts") || slices.Contains(it.runtime.take()[0], "--") {
		t.Fatal(text(result))
	}
}

func TestIntegrationGlobDiscovery(t *testing.T) {
	it := newIntegration(t)
	result := it.call(t, "glob", obj{"pattern": "**/*.ts"}, it.agent(t))
	paths := strings.Split(text(result), "\n")
	alpha, beta := slices.Index(paths, filepath.Join("src", "alpha.ts")), slices.Index(paths, filepath.Join("src", "beta.ts"))
	if result.IsError || alpha < 0 || beta < 0 || alpha > beta || !slices.Contains(paths, ".hidden.ts") ||
		!slices.Contains(paths, filepath.Join("spaced dir", "wei'rd name.ts")) || slices.Contains(paths, filepath.Join(".git", "config.ts")) || slices.Contains(paths, "notes.md") {
		t.Fatal(paths)
	}
	scoped := strings.Split(text(it.call(t, "glob", obj{"pattern": "*.ts", "path": "src"}, it.agent(t))), "\n")
	slices.Sort(scoped)
	if !reflect.DeepEqual(scoped, []string{filepath.Join("src", "alpha.ts"), filepath.Join("src", "beta.ts")}) {
		t.Fatal(scoped)
	}
	it.runtime.take()
	explicit := it.call(t, "glob", obj{"pattern": "src/*.ts", "path": "."}, it.agent(t))
	want := []string{"." + sep + filepath.Join("src", "alpha.ts"), "." + sep + filepath.Join("src", "beta.ts")}
	argv := it.runtime.take()[0]
	if explicit.IsError || !reflect.DeepEqual(strings.Split(text(explicit), "\n"), want) {
		t.Fatal(text(explicit))
	}
	if count := len(slices.DeleteFunc(append([]string{}, argv...), func(part string) bool { return part != "--" })); count != 1 ||
		!reflect.DeepEqual(argv[len(argv)-2:], []string{"--", "."}) || slices.Contains(argv, "--glob=!**") {
		t.Fatal(argv)
	}
	if got := text(it.call(t, "glob", obj{"pattern": "*.nomatch"}, it.agent(t))); got != "No files found" {
		t.Fatal(got)
	}
	if got := text(it.call(t, "glob", obj{"pattern": "*", "path": ".git"}, it.agent(t))); got != "No files found" {
		t.Fatal(got)
	}
	invalid := it.call(t, "glob", obj{"pattern": "["}, it.agent(t))
	if !invalid.IsError || info(invalid) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_INVALID_PATTERN}) {
		t.Fatal(text(invalid))
	}
}

func TestIntegrationGrep(t *testing.T) {
	it := newIntegration(t)
	for _, args := range []obj{{"pattern": "alpha"}, {"pattern": "alpha", "include": ""}} {
		result := it.call(t, "grep", args, it.agent(t))
		output := text(result)
		if result.IsError || !strings.Contains(output, "Found 3 matches") ||
			!strings.Contains(output, filepath.Join("src", "alpha.ts")+"\nLine 1: export const alpha = 1\nLine 2: // TODO: refit alpha") ||
			!strings.Contains(output, "notes.md\nLine 1: alpha appears here too") {
			t.Fatal(output)
		}
	}
	if got := text(it.call(t, "grep", obj{"pattern": "alpha", "path": "notes.md"}, it.agent(t))); got != "Found 1 match\n\nnotes.md\nLine 1: alpha appears here too" {
		t.Fatalf("%q", got)
	}
	if got := text(it.call(t, "grep", obj{"pattern": "alpha", "path": ".", "include": "*.ts"}, it.agent(t))); !strings.Contains(got, "alpha.ts") || strings.Contains(got, "notes.md") {
		t.Fatal(got)
	}
	hostile := it.call(t, "grep", obj{"pattern": "$(touch pwned)"}, it.agent(t))
	if hostile.IsError || text(hostile) != "No matches found" {
		t.Fatal(text(hostile))
	}
	if _, err := os.Stat(filepath.Join(it.dir, "pwned")); err == nil {
		t.Fatal("canary created")
	}
	writeFile(t, filepath.Join(it.dir, "dashes.txt"), "value --flag value\n")
	if got := text(it.call(t, "grep", obj{"pattern": "--flag", "path": "dashes.txt"}, it.agent(t))); got != "Found 1 match\n\ndashes.txt\nLine 1: value --flag value" {
		t.Fatalf("%q", got)
	}
	if result := it.call(t, "grep", obj{"pattern": "(unclosed"}, nil); !result.IsError || info(result).Code != SEARCH_INVALID_PATTERN {
		t.Fatal(text(result))
	}
	if result := it.call(t, "grep", obj{"pattern": "x", "path": "no-such-dir"}, nil); !result.IsError || info(result).Code != SEARCH_FAILED {
		t.Fatal(text(result))
	}
}

func TestIntegrationResolvesTheSearchInTheSessionWorkspace(t *testing.T) {
	it := newIntegration(t)
	sessionDir := t.TempDir()
	writeFile(t, filepath.Join(sessionDir, "only-here.ts"), "const sessionFile = true\n")
	owner := agent(t, it.ctx, sessionDir)
	if got := text(it.call(t, "glob", obj{"pattern": "*.ts"}, owner)); got != "only-here.ts" {
		t.Fatal(got)
	}
	if got := text(it.call(t, "grep", obj{"pattern": "sessionFile"}, owner)); !strings.Contains(got, "only-here.ts\nLine 1: const sessionFile = true") {
		t.Fatal(got)
	}
}

func TestIntegrationPreDispatchCancellationAndSpawnFailures(t *testing.T) {
	it := newIntegration(t)
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	result := call(t, it.ctx, "grep", obj{"pattern": "x"}, callOptions{signal: signal})
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "AbortError", Code: tools.ToolAbortedBeforeDispatch}) {
		t.Fatal(info(result))
	}
	gone := agent(t, it.ctx, filepath.Join(it.dir, "deleted-session-dir"))
	for _, pattern := range []string{"*", "src/*.ts"} {
		result := it.call(t, "glob", obj{"pattern": pattern}, gone)
		if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_FAILED}) ||
			!strings.Contains(text(result), "subprocess failed before reporting an outcome") || strings.Contains(text(result), "could not start") {
			t.Fatal(pattern, info(result), text(result))
		}
	}
}

// load-path.spec.ts: the Loader row boots over the real subprocess and
// working-directory services with its declared inject.
func TestLoadPathBootsOverRealServices(t *testing.T) {
	if got := (&Plugin{}).Inject(); !reflect.DeepEqual(got, []string{"tools", "systemPrompt", "subprocess", "workingDirectory"}) {
		t.Fatal(got)
	}
	if (&Plugin{}).Name() != "tool-fs-search" {
		t.Fatal((&Plugin{}).Name())
	}
	dir := t.TempDir()
	ctx := baseContext(t)
	mustMount(t, ctx, fslocal.Plugin{}, map[string]any{"cwd": dir})
	mustMount(t, ctx, subprocesslocal.Plugin{}, nil)
	mustMount(t, ctx, &workingdirectory.Plugin{}, nil)
	fiber := mustMount(t, ctx, &Plugin{}, map[string]any{"sampleOverCapGlobResults": true})
	svc, _ := cordis.Get(ctx, tools.Key)
	all, _ := svc.GetAll(nil)
	if got := names(all); !reflect.DeepEqual(got, []string{"glob", "grep"}) {
		t.Fatal(got)
	}
	if realRipgrep {
		// The production working directory resolves the session's directory.
		writeFile(t, filepath.Join(dir, "found.ts"), "")
		sessions, _ := cordis.Get(ctx, session.Key)
		s, err := sessions.Create(ctx, "load-path", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: dir}})
		if err != nil {
			t.Fatal(err)
		}
		if got := text(call(t, ctx, "glob", obj{"pattern": "*.ts"}, callOptions{agent: agenttest.WithSession(ctx, s)})); got != "found.ts" {
			t.Fatal(got)
		}
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}
