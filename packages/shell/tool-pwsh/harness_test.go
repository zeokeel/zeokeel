// Go-only test harness for the `tool-pwsh` suite: the DSH tests'
// `executeToolFixture` equivalent (one call through the real ToolsService
// batch), real Sessions behind agenttest stubs instead of the agent-loop
// testkit, and the scriptable fake executors the pwsh spec drives.

package toolpwsh

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	tooljobs "github.com/zeokeel/zeokeel/packages/jobs/tool-jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	bashlocal "github.com/zeokeel/zeokeel/packages/shell/bash-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := mountErr(root, plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func mountErr(root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	if m, ok := config.(map[string]any); ok && m == nil {
		config = nil
	}
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = fmt.Errorf("%s did not activate (%v)", plugin.Name(), fiber.State())
		}
	}
	return fiber, err
}

// env is one mounted composition.
type env struct {
	t        *testing.T
	root     cordis.Context
	svc      *tools.ToolsService
	prompt   *systemprompt.SystemPrompt
	sessions *session.SessionStore
	spillDir string
	agents   *coreagent.AgentRegistry
	n        atomic.Int64
}

// base mounts session, projections, system prompt, tools and the native root.
func base(t *testing.T) *env {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	e := &env{t: t, root: root, spillDir: t.TempDir()}
	e.svc, _ = cordis.Get(root, tools.Key)
	e.prompt, _ = cordis.Get(root, systemprompt.Key)
	e.sessions, _ = cordis.Get(root, session.Key)
	return e
}

// withFs mounts the real local filesystem and the working-directory service.
func (e *env) withFs(directory string) *env {
	mount(e.t, e.root, fslocal.Plugin{}, map[string]any{"cwd": directory})
	mount(e.t, e.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": directory})
	return e
}

// withSubprocess mounts subprocess-local with a private spill directory and
// the managed-environment registry.
func (e *env) withSubprocess() *env {
	mount(e.t, e.root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(e.root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = e.spillDir
	mount(e.t, e.root, &shellenv.Plugin{}, nil)
	return e
}

// withAgents mounts the agent registry (background jobs fence by owner).
func (e *env) withAgents() *env {
	mount(e.t, e.root, &coreagent.Plugin{}, nil)
	e.agents, _ = cordis.Get(e.root, coreagent.Key)
	return e
}

// register records an agent in the composed registry.
func (e *env) register(agent coreagent.Agent) {
	e.t.Helper()
	if e.agents == nil {
		e.withAgents()
	}
	if _, err := e.agents.Register(e.root, agent); err != nil {
		e.t.Fatal(err)
	}
}

// withJobs mounts the generic job runtime and its controller.
func (e *env) withJobs() *env {
	mount(e.t, e.root, &jobslocal.Plugin{}, nil)
	mount(e.t, e.root, &tooljobs.Plugin{}, nil)
	return e
}

// withBash mounts the real local bash executor.
func (e *env) withBash(config map[string]any) *env {
	if config == nil {
		config = map[string]any{}
	}
	merged := map[string]any{"graceMs": 200}
	for key, value := range config {
		merged[key] = value
	}
	mount(e.t, e.root, &bashlocal.Plugin{}, merged)
	return e
}

// withShell provides a custom `ctx.shell`.
func (e *env) withShell(executor shell.ShellExecutor) *env {
	mount(e.t, e.root, shellProvider{executor}, nil)
	return e
}

// withPolicy mounts the sandbox policy service.
func (e *env) withPolicy(config map[string]any) *env {
	mount(e.t, e.root, &sandboxpolicy.Plugin{}, config)
	return e
}

// withApproval mounts the user-approval service.
func (e *env) withApproval() *env {
	mount(e.t, e.root, &userapproval.Plugin{}, nil)
	return e
}

// toolBash mounts this package with the given config.
func (e *env) toolPwsh(config map[string]any) *env {
	mount(e.t, e.root, &Plugin{}, config)
	return e
}

// agent creates a real Session with the given cwd behind a stub Agent.
func (e *env) agent(cwd string) *agenttest.Stub {
	e.t.Helper()
	id := fmt.Sprintf("agent-%d", e.n.Add(1))
	options := &session.CreateSessionOptions{}
	if cwd != "" {
		options.Meta = &session.SessionHeaderMeta{Cwd: cwd}
	}
	s, err := e.sessions.Create(e.root, session.SessionID(id), options)
	if err != nil {
		e.t.Fatal(err)
	}
	return agenttest.WithSession(e.root, s)
}

// agentWithMode creates an agent whose session logged one `sandbox/mode`
// event (what the presets record on a mode change).
func (e *env) agentWithMode(cwd, mode string) *agenttest.Stub {
	stub := e.agent(cwd)
	if mode != "" {
		if _, err := stub.Session().Append("sandbox/mode", map[string]any{"mode": mode}, nil); err != nil {
			e.t.Fatal(err)
		}
	}
	return stub
}

// call runs one tool call through the ToolsService (DSH executeToolFixture).
func (e *env) call(agent coreagent.Agent, name string, args any) tools.ToolExecutionResult {
	return e.callSignal(context.Background(), agent, name, args)
}

func (e *env) callSignal(signal context.Context, agent coreagent.Agent, name string, args any) tools.ToolExecutionResult {
	e.t.Helper()
	result, err := e.tryCall(signal, agent, name, args)
	if err != nil {
		e.t.Fatal(err)
	}
	return result
}

// tryCall is call without failing the test on a batch error.
func (e *env) tryCall(signal context.Context, agent coreagent.Agent, name string, args any) (tools.ToolExecutionResult, error) {
	raw, ok := args.(string)
	if !ok {
		data, err := json.Marshal(args)
		if err != nil {
			return tools.ToolExecutionResult{}, err
		}
		raw = string(data)
	}
	id := llm.ToolCallID(fmt.Sprintf("call-%d", e.n.Add(1)))
	input := tools.ToolBatchInput{Calls: []llm.ContentBlock{{Type: "tool-call", ID: id, Name: name, Arguments: raw}}, Signal: signal}
	if agent != nil {
		input.Agent = agent
	}
	batch, err := e.svc.Execute(input)
	if err != nil {
		return tools.ToolExecutionResult{}, err
	}
	if len(batch.Results) != 1 {
		return tools.ToolExecutionResult{}, fmt.Errorf("results: %+v", batch.Results)
	}
	return batch.Results[0].Result, nil
}

// definition returns one registered definition.
func (e *env) definition(name string) *tools.ToolDefinition {
	e.t.Helper()
	all, err := e.svc.GetAll(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, definition := range all {
		if definition.Name == name {
			return definition
		}
	}
	return nil
}

// toolNames lists the registered tool names in registration order.
func (e *env) toolNames() []string {
	all, err := e.svc.GetAll(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	names := []string{}
	for _, definition := range all {
		names = append(names, definition.Name)
	}
	return names
}

// text joins the model-facing text blocks of one result.
func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// info is the structured error metadata of one result (zero when absent).
func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

// toJSON encodes a value for expectations.
func toJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// sameJSON compares a JSON value with an expectation literal semantically
// (key order ignored).
func sameJSON(t *testing.T, got string, want string) {
	t.Helper()
	var left, right any
	if err := json.Unmarshal([]byte(got), &left); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &right); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	if string(leftJSON) != string(rightJSON) {
		t.Fatalf("json mismatch\n got: %s\nwant: %s", leftJSON, rightJSON)
	}
}

// jsonUnmarshal decodes raw JSON.
func jsonUnmarshal(raw []byte, value any) error { return json.Unmarshal(raw, value) }

// unmarshalResult decodes a successful result's canonical value.
func unmarshalResult(t *testing.T, result tools.ToolExecutionResult, value any) error {
	t.Helper()
	if len(result.Value) == 0 {
		t.Fatal("the result carries no canonical value")
	}
	return json.Unmarshal(result.Value, value)
}

// propertyOrder lists a tool schema's property names in declaration order.
func propertyOrder(t *testing.T, parameters json.RawMessage) []string {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(parameters, &top); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(top["properties"])))
	depth := 0
	expectKey := map[int]bool{}
	var order []string
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch value := token.(type) {
		case json.Delim:
			if value == '{' || value == '[' {
				depth++
				if value == '{' {
					expectKey[depth] = true
				}
				continue
			}
			delete(expectKey, depth)
			depth--
			expectKey[depth] = true
		case string:
			if expectKey[depth] {
				if depth == 1 {
					order = append(order, value)
				}
				expectKey[depth] = false
			}
		default:
			expectKey[depth] = false
		}
	}
	return order
}

// toolsResult is the projected result a poll keeps.
type toolsResult struct {
	IsError bool
	text    string
}

// callUntilText repeats one call until its text contains expected.
func (e *env) callUntilText(agent coreagent.Agent, name string, args map[string]any, expected string) toolsResult {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last toolsResult
	for time.Now().Before(deadline) {
		result := e.call(agent, name, args)
		last = toolsResult{IsError: result.IsError, text: text(result)}
		if strings.Contains(last.text, expected) {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("%s never contained %q; last = %q", name, expected, last.text)
	return last
}

// answer registers an approval answerer granting the request.
func answer(t *testing.T, e *env, outcome userapproval.ApprovalOutcome) {
	t.Helper()
	answerCounted(t, e, outcome, nil)
}

// answerCounted registers an approval answerer that counts its invocations.
func answerCounted(t *testing.T, e *env, outcome userapproval.ApprovalOutcome, prompted *int) {
	t.Helper()
	_, err := userapproval.OnRequest(e.root, func(context.Context, userapproval.ApprovalRequestEvent, func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		if prompted != nil {
			*prompted++
		}
		return outcome, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// shellProvider provides a custom `ctx.shell`.
type shellProvider struct{ executor shell.ShellExecutor }

func (shellProvider) Name() string { return "shell" }

func (p shellProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(shell.Key, p.executor)
	return err
}

// recordingSandboxExecutor is the DSH ConfiningFakeBash: a confining executor
// whose every executed mode is recorded and whose sandbox facts are scriptable.
type recordingSandboxExecutor struct {
	mu    sync.Mutex
	modes []string
	// execute is an optional override of the canned settled run.
	execute func(spec shell.ShellExecSpec) (shell.ShellExecution, error)
}

func (e *recordingSandboxExecutor) SandboxMode() sandbox.SandboxMode { return sandbox.ModeReadOnly }

func (e *recordingSandboxExecutor) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	spec := shell.ShellExecSpec{
		Command:        request.Command,
		TimeoutMs:      float64(1000),
		OnExpiry:       shell.ExpiryKill,
		StdoutMaxBytes: 64_000,
		Signal:         request.Signal,
		Env:            request.Env,
		DshEnv:         request.DshEnv,
		SandboxPolicy:  request.SandboxPolicy,
	}
	if request.Workdir != nil {
		spec.Workdir = *request.Workdir
	} else {
		spec.Workdir = "/"
	}
	if request.TimeoutMs != nil {
		spec.TimeoutMs = *request.TimeoutMs
	}
	if request.OnExpiry != "" {
		spec.OnExpiry = request.OnExpiry
	}
	if spec.SandboxPolicy == nil {
		spec.SandboxPolicy = &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: "/"}
	}
	return spec, nil
}

// RecordedModes returns the modes of every executed spec.
func (e *recordingSandboxExecutor) RecordedModes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{}, e.modes...)
}

func (e *recordingSandboxExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	e.mu.Lock()
	mode := ""
	if spec.SandboxPolicy != nil {
		mode = spec.SandboxPolicy.Mode
	}
	e.modes = append(e.modes, mode)
	e.mu.Unlock()
	if e.execute != nil {
		return e.execute(spec)
	}
	sandboxInfo := &shell.ShellSandboxInfo{Mode: mode}
	if spec.Command != "without optional sandbox facts" {
		sandboxInfo.Enforcement = "full"
		sandboxInfo.RunnerFailed = boolPointer(false)
	}
	return &fakeExecution{result: shell.ShellRunResult{
		ExitCode:  intPointer(0),
		TimedOut:  false,
		TimeoutMs: spec.TimeoutMs,
		Stdout:    shell.CollectedOutput{Text: "ok"},
		Sandbox:   sandboxInfo,
	}}, nil
}

// fakeExecution is a settled canned handle.
type fakeExecution struct {
	result shell.ShellRunResult
	// sandbox is the settled sandbox fact the handle reports (nil = none).
	sandbox *shell.ShellSandboxInfo
}

func (f *fakeExecution) Status() shell.ShellProcessStatus { return shell.StatusCompleted }
func (f *fakeExecution) ExitCode() *int                   { return f.result.ExitCode }
func (f *fakeExecution) Signal() string                   { return f.result.Signal }
func (f *fakeExecution) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
func (f *fakeExecution) Sandbox() *shell.ShellSandboxInfo {
	if f.sandbox != nil {
		return f.sandbox
	}
	return f.result.Sandbox
}
func (f *fakeExecution) ReadOutput() shell.ShellProcessRead { return shell.ShellProcessRead{} }
func (f *fakeExecution) Observed() shell.ShellObservedStreams {
	return shell.ShellObservedStreams{
		Stdout: offsetReader{text: f.result.Stdout.Text},
		Stderr: offsetReader{text: f.result.Stderr.Text},
	}
}

// offsetReader serves one captured stream from an absolute offset.
type offsetReader struct{ text string }

func (r offsetReader) ReadFromByte(fromByte int64) subprocess.OutputRead {
	if fromByte >= int64(len(r.text)) {
		return subprocess.OutputRead{NextOffset: int64(len(r.text))}
	}
	return subprocess.OutputRead{Text: r.text[fromByte:], NextOffset: int64(len(r.text))}
}
func (f *fakeExecution) Kill() bool                            { return false }
func (f *fakeExecution) Result() (shell.ShellRunResult, error) { return f.result, nil }

// silentReader is an offset reader that never produces output.
type silentReader struct{}

func (silentReader) ReadFromByte(fromByte int64) subprocess.OutputRead {
	return subprocess.OutputRead{NextOffset: fromByte}
}

// intPointer returns a pointer to value.
func intPointer(value int) *int { return &value }

// stringPointer returns a pointer to value.
func stringPointer(value string) *string { return &value }

// boolPointer returns a pointer to value.
func boolPointer(value bool) *bool { return &value }

// jobRegistry returns the composed registry.
func (e *env) jobRegistry() jobs.JobRegistry {
	registry, _ := cordis.Get(e.root, jobs.Key)
	return registry
}

// scriptedExecutor is the DSH `FakeBash`: `Resolve` mirrors the real defaulting,
// `Execute` returns the armed foreground script or the armed background handle,
// and every request/spec is recorded so a test can assert what was forwarded.
type scriptedExecutor struct {
	mu         sync.Mutex
	requests   []shell.ShellExecRequest
	specs      []shell.ShellExecSpec
	startCalls int
	// Handler scripts the foreground result (nil = a clean exit with no output).
	Handler func(spec shell.ShellExecSpec) shell.ShellRunResult
	// BackgroundHandler scripts the handle a job starter receives.
	BackgroundHandler func(spec shell.ShellExecSpec) shell.ShellProcess
}

func (e *scriptedExecutor) SandboxMode() sandbox.SandboxMode { return "" }

func (e *scriptedExecutor) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	spec := shell.ShellExecSpec{
		Command:        request.Command,
		TimeoutMs:      60_000,
		OnExpiry:       shell.ExpiryKill,
		StdoutMaxBytes: 64_000,
		Signal:         request.Signal,
		Stdin:          request.Stdin,
		Env:            request.Env,
		DshEnv:         request.DshEnv,
		SandboxPolicy:  request.SandboxPolicy,
	}
	if request.Workdir != nil {
		spec.Workdir = *request.Workdir
	} else {
		spec.Workdir = "/"
	}
	if request.TimeoutMs != nil {
		spec.TimeoutMs = *request.TimeoutMs
	}
	if request.OnExpiry != "" {
		spec.OnExpiry = request.OnExpiry
	}
	e.mu.Lock()
	e.requests = append(e.requests, request)
	e.mu.Unlock()
	return spec, nil
}

func (e *scriptedExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	e.mu.Lock()
	e.specs = append(e.specs, spec)
	if spec.OnExpiry == shell.ExpiryNone {
		e.startCalls++
	}
	e.mu.Unlock()
	process := shell.ShellProcess(&fakeExecution{result: shell.ShellRunResult{ExitCode: intPointer(0), TimeoutMs: spec.TimeoutMs}})
	if spec.OnExpiry == shell.ExpiryNone && e.BackgroundHandler != nil {
		process = e.BackgroundHandler(spec)
	}
	result := shell.ShellRunResult{ExitCode: intPointer(0), TimeoutMs: spec.TimeoutMs}
	if e.Handler != nil {
		result = e.Handler(spec)
	}
	return &scriptedExecution{ShellProcess: process, result: result}, nil
}

// Requests returns the recorded requests.
func (e *scriptedExecutor) Requests() []shell.ShellExecRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]shell.ShellExecRequest{}, e.requests...)
}

// Specs returns the recorded specs.
func (e *scriptedExecutor) Specs() []shell.ShellExecSpec {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]shell.ShellExecSpec{}, e.specs...)
}

// Starts returns how many job-starter (onExpiry none) executions happened.
func (e *scriptedExecutor) Starts() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startCalls
}

// scriptedExecution pairs a background handle with the foreground projection.
type scriptedExecution struct {
	shell.ShellProcess
	result shell.ShellRunResult
}

func (s *scriptedExecution) Result() (shell.ShellRunResult, error) { return s.result, nil }
