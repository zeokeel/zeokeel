// Test harness for the DSH packages/fs/tool-fs-search specs: a scriptable
// fake subprocess service, a recording fake spill backend, the
// working-directory fixture, and a single-call executor over the real tool
// pipeline (DSH `executeToolFixture`).

package toolfssearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// realRipgrep reports whether a real `rg` was on PATH when the tests
// started. Without one, a placeholder `rg` is put on PATH so the fake
// subprocess suite can still pin the argv; the integration suite skips.
var (
	realRipgrep bool
	rgPath      string
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	if _, err := exec.LookPath("rg"); err == nil {
		realRipgrep = true
	} else {
		dir, err := os.MkdirTemp("", "zeokeel-fake-rg-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		name := "rg"
		if runtime.GOOS == "windows" {
			name = "rg.exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	path, err := ResolveRgPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	rgPath = path
	return m.Run()
}

// w normalizes a POSIX-style test path to the platform separator.
func w(path string) string { return strings.ReplaceAll(path, "/", sep) }

func wAll(paths ...string) []string {
	out := make([]string, len(paths))
	for index, path := range paths {
		out[index] = w(path)
	}
	return out
}

type scriptedStream struct {
	text      string
	lossy     bool
	spillPath string
}

type scriptedRun struct {
	outcome subprocess.Outcome
	stdout  scriptedStream
	stderr  scriptedStream
}

// script is one scripted spawn: a run, a `done` rejection, or a synchronous
// spawn-creation failure.
type script struct {
	run    *scriptedRun
	reject error
	throw  error
}

func intp(value int) *int { return &value }

func runResult(stdout string, opts ...func(*scriptedRun)) script {
	run := &scriptedRun{outcome: subprocess.Outcome{ExitCode: intp(0)}, stdout: scriptedStream{text: stdout}}
	for _, opt := range opts {
		opt(run)
	}
	return script{run: run}
}

func exitCode(code *int) func(*scriptedRun) {
	return func(run *scriptedRun) { run.outcome.ExitCode = code }
}

func killed(signal string) func(*scriptedRun) {
	return func(run *scriptedRun) { run.outcome = subprocess.Outcome{Signal: signal} }
}

func withStderr(stream scriptedStream) func(*scriptedRun) {
	return func(run *scriptedRun) { run.stderr = stream }
}

func withStdout(stream scriptedStream) func(*scriptedRun) {
	return func(run *scriptedRun) { run.stdout = stream }
}

type fakeReader struct{ read scriptedStream }

func (r fakeReader) ReadFromByte(int64) subprocess.OutputRead {
	return subprocess.OutputRead{Text: r.read.text, Lossy: r.read.lossy, SpillPath: r.read.spillPath}
}

type fakeHandle struct {
	spec      subprocess.SpawnSpec
	collected subprocess.CollectedOutputs
	outcome   subprocess.Outcome
	reject    error
	settled   atomic.Bool
	terminate atomic.Bool
	done      chan struct{}
}

func (h *fakeHandle) Stdin() io.WriteCloser                  { return nil }
func (h *fakeHandle) Stdout() io.ReadCloser                  { return nil }
func (h *fakeHandle) Stderr() io.ReadCloser                  { return nil }
func (h *fakeHandle) Control() io.ReadWriteCloser            { return nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs { return h.collected }
func (h *fakeHandle) Settled() <-chan struct{}               { return h.done }
func (h *fakeHandle) Terminate()                             { h.terminate.Store(true) }
func (h *fakeHandle) WaitForExit(context.Context) (bool, error) {
	return true, nil
}

func (h *fakeHandle) Done() (subprocess.Outcome, error) {
	h.settled.Store(true)
	return h.outcome, h.reject
}

// terminated is true when the handle's termination path ran (abort signal
// or explicit terminate) — the seam's abort→terminate escalation.
func (h *fakeHandle) terminated() bool {
	return h.terminate.Load() || (h.spec.Signal != nil && h.spec.Signal.Err() != nil)
}

type fakeSubprocess struct {
	mu          sync.Mutex
	spawns      []subprocess.SpawnSpec
	handles     []*fakeHandle
	handler     func(spec subprocess.SpawnSpec) script
	dropReaders bool
}

func (f *fakeSubprocess) ResolveExecutable(_ context.Context, command string, _ map[string]string) (string, error) {
	return command, nil
}

func (f *fakeSubprocess) TerminalEnvironment(context.Context) (subprocess.TerminalEnvironment, error) {
	return subprocess.TerminalEnvironment{}, nil
}

func (f *fakeSubprocess) SpawnTerminal(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	return nil, errors.New("search tools spawn pipes, never terminals")
}

func (f *fakeSubprocess) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	f.mu.Lock()
	f.spawns = append(f.spawns, spec)
	handler := f.handler
	f.mu.Unlock()
	if handler == nil {
		handler = func(subprocess.SpawnSpec) script { return runResult("") }
	}
	scripted := handler(spec)
	if scripted.throw != nil {
		return nil, scripted.throw
	}
	handle := &fakeHandle{spec: spec, done: make(chan struct{})}
	close(handle.done)
	if scripted.reject != nil {
		handle.reject = scripted.reject
	} else {
		handle.outcome = scripted.run.outcome
		if !f.dropReaders {
			handle.collected = subprocess.CollectedOutputs{Stdout: fakeReader{scripted.run.stdout}, Stderr: fakeReader{scripted.run.stderr}}
		}
	}
	f.mu.Lock()
	f.handles = append(f.handles, handle)
	f.mu.Unlock()
	return handle, nil
}

func (f *fakeSubprocess) spawnList() []subprocess.SpawnSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]subprocess.SpawnSpec{}, f.spawns...)
}

type fakeSpill struct {
	mu       sync.Mutex
	saves    []spill.SaveTextSpill
	failWith error
}

func (f *fakeSpill) SaveText(_ context.Context, input spill.SaveTextSpill) (spill.SpillRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return spill.SpillRef{}, f.failWith
	}
	f.saves = append(f.saves, input)
	return spill.SpillRef{Locator: spill.SpillLocator("/spill/" + input.SuggestedName), Bytes: len(input.Content), RetrievalHint: "Use the fake retrieval hint."}, nil
}

type providePlugin[T any] struct {
	name  string
	key   cordis.ServiceKey[T]
	value T
}

func (p *providePlugin[T]) Name() string { return p.name }

func (p *providePlugin[T]) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(p.key, p.value)
	return err
}

// fixtureWorkingDirectory is DSH `provideWorkingDirectoryFixture`: the
// session header cwd, else the process cwd, without validation.
type fixtureWorkingDirectory struct{}

func (fixtureWorkingDirectory) Ensure(_ context.Context, agent coreagent.Agent) (string, error) {
	if cwd := agent.Session().Header().Cwd; cwd != "" {
		return cwd, nil
	}
	return os.Getwd()
}

// testPlugin mounts the suite over the working-directory fixture.
type testPlugin struct{}

func (*testPlugin) Name() string { return Name }

func (*testPlugin) Inject() []string {
	return []string{tools.ServiceName, systemprompt.ServiceName, subprocess.ServiceName}
}

func (*testPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	return activate(ctx, value, fixtureWorkingDirectory{})
}

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

func mustMount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mount(t, ctx, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func baseContext(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mustMount(t, ctx, session.Plugin{}, nil)
	mustMount(t, ctx, sp.Plugin{}, nil)
	mustMount(t, ctx, &systemprompt.Plugin{}, nil)
	mustMount(t, ctx, &tools.Plugin{}, nil)
	mustMount(t, ctx, toolregistrynative.Plugin{}, nil)
	return ctx
}

type fixture struct {
	ctx        cordis.Context
	subprocess *fakeSubprocess
	spill      *fakeSpill
	fiber      *cordis.Fiber
	svc        *tools.ToolsService
	prompt     *systemprompt.SystemPrompt
}

type setupOptions struct {
	config map[string]any
	spill  bool
}

func setup(t *testing.T, options setupOptions) *fixture {
	t.Helper()
	ctx := baseContext(t)
	f := &fixture{ctx: ctx, subprocess: &fakeSubprocess{}}
	mustMount(t, ctx, &providePlugin[subprocess.Runtime]{name: "fake-subprocess", key: subprocess.Key, value: f.subprocess}, nil)
	if options.spill {
		f.spill = &fakeSpill{}
		mustMount(t, ctx, &providePlugin[spill.SpillStore]{name: "fake-spill", key: spill.Key, value: f.spill}, nil)
	}
	config := map[string]any{"sampleOverCapGlobResults": true}
	for key, value := range options.config {
		config[key] = value
	}
	f.fiber = mustMount(t, ctx, &testPlugin{}, config)
	f.svc, _ = cordis.Get(ctx, tools.Key)
	f.prompt, _ = cordis.Get(ctx, systemprompt.Key)
	return f
}

// agent is a stand-in agent whose session header carries the given cwd and
// a stable id.
func agent(t *testing.T, ctx cordis.Context, cwd string) coreagent.Agent {
	t.Helper()
	s, err := session.NewSession("session-1", nil, &session.SessionHeader{Version: session.SessionFormatVersion, ID: "session-1", Cwd: cwd}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return agenttest.WithSession(ctx, s)
}

var callCounter atomic.Int64

type callOptions struct {
	agent  coreagent.Agent
	signal context.Context
	parent tools.ToolExecutionToken
}

// call runs one tool call through the real execution pipeline (DSH
// `executeToolFixture`).
func call(t *testing.T, ctx cordis.Context, name string, args any, options callOptions) tools.ToolExecutionResult {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(ctx, tools.Key)
	pipeline, err := tools.NewToolExecutionPipeline(ctx, tools.ToolExecutionSource{
		Get: func(name string, viewing scope.ScopeKey, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return service.Get(name, viewing)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	signal := options.signal
	if signal == nil {
		signal = context.Background()
	}
	input := tools.ToolExecutionInput{
		CallID:    llm.ToolCallID(fmt.Sprintf("call-%d", callCounter.Add(1))),
		Name:      name,
		Arguments: encoded,
		Agent:     options.agent,
		Parent:    options.parent,
		Signal:    signal,
	}
	prepared := pipeline.Prepare(input)
	switch prepared.Kind {
	case tools.StageDispatch:
		return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
	default:
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
}

// parentToken captures a real execution token to stand in for an enclosing
// program execution (DSH `Symbol('run_code')`).
func parentToken(t *testing.T, ctx cordis.Context) tools.ToolExecutionToken {
	t.Helper()
	var token tools.ToolExecutionToken
	definition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name:        "capture_parent",
		Description: "captures its token",
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(struct{}, string) []llm.ContentBlock { return nil },
		},
		Execute: func(_ struct{}, exec *tools.ToolExecution) (string, error) {
			token = exec.Token
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(ctx, tools.Key)
	if _, err := service.Register(ctx, definition); err != nil {
		t.Fatal(err)
	}
	call(t, ctx, "capture_parent", map[string]any{}, callOptions{})
	if token == nil {
		t.Fatal("no token captured")
	}
	return token
}

func text(result tools.ToolExecutionResult) string {
	var out strings.Builder
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			out.WriteString(block.Text)
		}
	}
	return out.String()
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

// matchLine is one rg --json match record line.
func matchLine(path string, lineNumber int, lineText string) string {
	encoded, _ := json.Marshal(map[string]any{
		"type": "match",
		"data": map[string]any{"path": map[string]any{"text": path}, "lines": map[string]any{"text": lineText}, "line_number": lineNumber, "absolute_offset": 0, "submatches": []any{}},
	})
	return string(encoded)
}

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	encoded, err := marshalNoEscape(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func expectJSON(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var left, right any
	if err := json.Unmarshal(got, &left); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &right); err != nil {
		t.Fatal(err)
	}
	if jsonOf(t, left) != jsonOf(t, right) {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
