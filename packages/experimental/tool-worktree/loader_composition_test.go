// Port of DSH packages/experimental/tool-worktree/tests/loader-composition.spec.ts:
// the worktree tools through a real Loader composition whose last rows are the
// bundle's `cordis.patch.yml` rows, verbatim, executed against real Git.

package toolworktree

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/internal/testenv"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/worktree"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

// TestMain lets the test binary act as the Landlock launcher and the scope
// bootstrap the way the zeokeel binary does.
func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	if code, handled := subprocesslocal.ScopeBootstrapHiddenCommand(os.Args[1:], os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// bundlePatch is the published `cordis.patch.yml` of
// `@deepseek-ai/dsh-experimental-tool-worktree`, verbatim.
const bundlePatch = `- insert:
    - id: worktree
      name: '@deepseek-ai/dsh-experimental-worktree'
    - id: tool-worktree
      name: '@deepseek-ai/dsh-experimental-tool-worktree'
`

// patchRows are the rows the bundle patch inserts.
func patchRows(t *testing.T) []cordisloader.EntryOptions {
	t.Helper()
	var patch []struct {
		Insert []map[string]any `yaml:"insert"`
	}
	if err := yaml.Unmarshal([]byte(bundlePatch), &patch); err != nil {
		t.Fatal(err)
	}
	var rows []cordisloader.EntryOptions
	for _, operation := range patch {
		for _, row := range operation.Insert {
			rows = append(rows, cordisloader.EntryOptions(row))
		}
	}
	return rows
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func gitEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT":
			continue
		}
		env = append(env, entry)
	}
	return append(env, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_PARAMETERS=", "GIT_CONFIG_COUNT=0")
}

func runGit(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Dir = cwd
	command.Env = gitEnv()
	out, err := command.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// spyRuntime is DSH's `vi.spyOn(ctx.worktrees, 'create' | 'enter')`.
type spyRuntime struct {
	Runtime
	mu        sync.Mutex
	creates   int
	failEnter error
}

func (s *spyRuntime) Create(agent coreagent.Agent, request worktree.CreateWorktreeRequest, signal context.Context, onPhase func(worktree.CreateWorktreePhase)) (worktree.CreatedWorktree, error) {
	s.mu.Lock()
	s.creates++
	s.mu.Unlock()
	return s.Runtime.Create(agent, request, signal, onPhase)
}

func (s *spyRuntime) Enter(agent coreagent.Agent, request worktree.EnterWorktreeRequest, signal context.Context) (worktree.EnteredWorktree, error) {
	s.mu.Lock()
	failure := s.failEnter
	s.failEnter = nil
	s.mu.Unlock()
	if failure != nil {
		return worktree.EnteredWorktree{}, failure
	}
	return s.Runtime.Enter(agent, request, signal)
}

type spyPlugin struct{ runtime *spyRuntime }

func (spyPlugin) Name() string     { return Name }
func (spyPlugin) Inject() []string { return Inject }
func (p spyPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return Apply(ctx, p.runtime)
}

func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if !result.IsError || result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

func asJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	must(t, json.Unmarshal(raw, &out))
	return out
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func contains(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if !reflect.DeepEqual(got[key], value) {
			t.Fatalf("%s: got %#v, want %#v (in %#v)", key, got[key], value, got)
		}
	}
}

func TestWorktreeToolThroughRealLoaderComposition(t *testing.T) {
	for _, tool := range []string{"git", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			testenv.SkipDependency(t, tool, err)
		}
	}
	dir, err := os.MkdirTemp("", "dsh-worktree-loader-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	base, err := filepath.EvalSymlinks(dir)
	must(t, err)
	repository := filepath.Join(base, "repo")
	must(t, os.Mkdir(repository, 0o755))
	runGit(t, repository, "init", "-b", "main")
	runGit(t, repository, "config", "core.autocrlf", "false")
	must(t, os.WriteFile(filepath.Join(repository, "file.txt"), []byte("committed\n"), 0o644))
	runGit(t, repository, "add", "file.txt")
	runGit(t, repository, "-c", "user.name=Worktree fixture", "-c", "user.email=worktree@example.invalid", "-c", "commit.gpgSign=false", "commit", "-m", "initial")
	baseCommit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := cordisloader.Start(root, cordisloader.Options{})
	must(t, err)
	entries := []cordisloader.EntryOptions{
		{"id": "agent", "name": coreagent.PackageName},
		{"id": "session", "name": session.PackageName},
		{"id": "projections", "name": sessionprojection.PackageName},
		{"id": "system-prompt", "name": systemprompt.PackageName},
		{"id": "llm", "name": llm.PackageName},
		{"id": "tools", "name": tools.PackageName},
		{"id": "native", "name": toolregistrynative.PackageName},
		{"id": "fs", "name": fslocal.PackageName},
		{"id": "subprocess", "name": subprocesslocal.PackageName},
		{"id": "sandbox", "name": sandboxlocal.PackageName},
		{"id": "policy", "name": sandboxpolicy.PackageName, "config": map[string]any{"mode": "danger-full-access"}},
		{"id": "working-directory", "name": workingdirectory.PackageName},
		{"id": "agent-loop", "name": agentloop.PackageName, "config": map[string]any{"agents": []any{}}},
	}
	must(t, l.Mount(append(entries, patchRows(t)...)))
	root.WhenIdle()
	var row *cordisloader.Entry
	for _, entry := range l.Entries() {
		if entry.LocalID() == "worktree" || entry.LocalID() == "tool-worktree" {
			if !entry.Active() {
				t.Fatalf("bundle row %s did not start: %v", entry.LocalID(), entry.ActivationError())
			}
		}
		if entry.LocalID() == "tool-worktree" {
			row = entry
		}
	}
	if row == nil {
		t.Fatal("the bundle patch rows are missing")
	}

	loop, _ := cordis.Get(root, agentloop.Key)
	directories, _ := cordis.Get(root, workingdirectory.Key)
	registry, _ := cordis.Get(root, tools.Key)
	agent, err := loop.Create("worktree-loader", nil, &session.SessionHeaderMeta{Cwd: repository})
	must(t, err)
	call := 0
	execute := func(name, arguments string, caller coreagent.Agent) tools.ToolExecutionResult {
		t.Helper()
		call++
		result, err := tooltestkit.ExecuteToolFixture(root, tools.ToolExecutionInput{
			Name: name, CallID: llm.ToolCallID("call-" + string(rune('a'+call))), Arguments: json.RawMessage(arguments),
			Agent: caller, Signal: context.Background(),
		})
		must(t, err)
		return result
	}
	enter := func(arguments string, caller coreagent.Agent) tools.ToolExecutionResult {
		return execute(EnterToolName, arguments, caller)
	}
	exit := func(caller coreagent.Agent) tools.ToolExecutionResult { return execute(ExitToolName, `{}`, caller) }
	path := filepath.Join(repository, ".agents/worktrees/new-checkout")
	creation := map[string]any{"path": path, "branch": "new-checkout", "baseCommit": baseCommit, "repositoryRoot": repository}
	with := func(fields map[string]any, extra map[string]any) map[string]any {
		out := map[string]any{}
		for key, value := range fields {
			out[key] = value
		}
		for key, value := range extra {
			out[key] = value
		}
		return out
	}
	contentIsValue := func(result tools.ToolExecutionResult) {
		t.Helper()
		if len(result.Content) != 1 || result.Content[0].Type != "text" || result.Content[0].Text != string(result.Value) {
			t.Fatalf("content %#v for value %s", result.Content, result.Value)
		}
	}

	// No worktree has the name, so the call creates one.
	result := enter(`{"name":"new-checkout"}`, agent)
	if result.IsError {
		t.Fatal(text(result))
	}
	eq(t, asJSON(t, result.Value), with(creation, map[string]any{"created": true}))
	contentIsValue(result)
	eq(t, directories.Get(agent.Session()), path)
	data, err := os.ReadFile(filepath.Join(path, "file.txt"))
	must(t, err)
	eq(t, string(data), "committed\n")

	failure := enter(`{}`, nil)
	if !failure.IsError || !strings.Contains(text(failure), "requires a calling agent") {
		t.Fatal(text(failure))
	}
	eq(t, info(failure), tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"})
	// Inside the new worktree the name selects its own empty pool, and the branch of a nested worktree already exists.
	eq(t, info(enter(`{"name":"new-checkout"}`, agent)), tools.ToolErrorInfo{Name: "WorktreeError", Code: "WORKTREE_ALREADY_EXISTS"})
	// A forwarded `fetch` would make the runtime refuse `main`, which is not a remote-tracking branch.
	undeclared := enter(`{"from":"main","fetch":true}`, agent)
	if undeclared.IsError {
		t.Fatal(text(undeclared))
	}
	contains(t, asJSON(t, undeclared.Value), map[string]any{"baseCommit": baseCommit, "repositoryRoot": path, "created": true})
	// Leaving the generated worktree returns the Session to `new-checkout`.
	contains(t, asJSON(t, exit(agent).Value), map[string]any{"baseCommit": baseCommit, "repositoryRoot": path})
	eq(t, directories.Get(agent.Session()), path)
	definition, err := registry.Get(EnterToolName, nil)
	must(t, err)
	view, err := json.Marshal(definition.PresentCall(json.RawMessage(`{"name":"named"}`)))
	must(t, err)
	eq(t, string(view), `{"card":"generic","title":"enter_worktree","rawInput":{"name":"named"}}`)

	left := exit(agent)
	if left.IsError {
		t.Fatal(text(left))
	}
	eq(t, asJSON(t, left.Value), creation)
	contentIsValue(left)
	eq(t, directories.Get(agent.Session()), repository)
	outside := exit(agent)
	eq(t, info(outside), tools.ToolErrorInfo{Name: "WorktreeError", Code: "WORKTREE_NOT_ENTERED"})
	if !strings.Contains(text(outside), "no recorded worktree contains the working directory") {
		t.Fatal(text(outside))
	}
	eq(t, info(exit(nil)), tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"})
	definition, err = registry.Get(ExitToolName, nil)
	must(t, err)
	view, err = json.Marshal(definition.PresentCall(json.RawMessage(`{}`)))
	must(t, err)
	eq(t, string(view), `{"card":"generic","title":"exit_worktree","rawInput":{}}`)

	// The worktree now exists, so the same name enters it and creates nothing.
	branches := runGit(t, repository, "branch", "--list")
	entered := enter(`{"name":"new-checkout"}`, agent)
	if entered.IsError {
		t.Fatal(text(entered))
	}
	eq(t, asJSON(t, entered.Value), map[string]any{"path": path, "branch": "new-checkout", "repositoryRoot": repository, "created": false})
	contentIsValue(entered)
	eq(t, directories.Get(agent.Session()), path)
	eq(t, runGit(t, repository, "branch", "--list"), branches)
	eq(t, asJSON(t, exit(agent).Value), creation)

	// A start revision asks for a new worktree, which an existing name refuses.
	eq(t, info(enter(`{"name":"new-checkout","from":"HEAD"}`, agent)), tools.ToolErrorInfo{Name: "WorktreeError", Code: "WORKTREE_ALREADY_EXISTS"})

	// Disposing the row unregisters both tools.
	must(t, row.Fiber().Dispose())
	root.WhenIdle()
	all, err := registry.GetAll(nil)
	must(t, err)
	for _, definition := range all {
		if strings.HasSuffix(definition.Name, "_worktree") {
			t.Fatalf("%s survived the row's disposal", definition.Name)
		}
	}

	// Only a missing worktree leads to creation: other lookup failures are
	// reported as they are (DSH spies on the runtime; here the tools are
	// mounted again over a recording wrapper of the same service).
	service, _ := cordis.Get(root, worktree.Key)
	spy := &spyRuntime{Runtime: service}
	fiber, err := root.Plugin(spyPlugin{runtime: spy}, nil)
	must(t, err)
	t.Cleanup(func() { _ = fiber.Dispose() })
	eq(t, info(enter(`{"name":"../outside"}`, agent)), tools.ToolErrorInfo{Name: "WorktreeError", Code: "WORKTREE_INVALID_ARGUMENT"})
	spy.mu.Lock()
	spy.failEnter = errors.New("lookup failed")
	spy.mu.Unlock()
	if lookup := enter(`{"name":"new-checkout"}`, agent); !strings.Contains(text(lookup), "lookup failed") {
		t.Fatal(text(lookup))
	}
	eq(t, spy.creates, 0)
	eq(t, directories.Get(agent.Session()), repository)

	// Without a name the call creates a worktree with a generated name.
	generated := enter(`{}`, agent)
	if generated.IsError {
		t.Fatal(text(generated))
	}
	contains(t, asJSON(t, generated.Value), map[string]any{"baseCommit": baseCommit, "repositoryRoot": repository, "created": true})
	eq(t, spy.creates, 1)
}
