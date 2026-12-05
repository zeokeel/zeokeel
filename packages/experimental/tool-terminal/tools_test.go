// Port of DSH packages/experimental/tool-terminal/tests/tools.spec.ts.
//
// The six terminal tools over the real terminal registry with a scripted
// backend, plus the jobs-local / tool-jobs background integration.

package toolterminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	tooljobs "github.com/zeokeel/zeokeel/packages/jobs/tool-jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// stubOperation is the stub backend's send: settled by autoSettle, cancel,
// or rejection.
type stubOperation struct {
	session   *stubSession
	once      sync.Once
	done      chan struct{}
	mu        sync.Mutex
	cancelled bool
	err       error
}

func (o *stubOperation) settle(err error) {
	o.once.Do(func() {
		o.mu.Lock()
		o.err = err
		o.mu.Unlock()
		close(o.done)
	})
}

func (o *stubOperation) Done() (terminal.TerminalSendResult, error) {
	<-o.done
	o.mu.Lock()
	cancelled, err := o.cancelled, o.err
	o.mu.Unlock()
	if err != nil {
		return terminal.TerminalSendResult{}, err
	}
	s := o.session
	s.mu.Lock()
	defer s.mu.Unlock()
	viewport := s.viewport
	if cancelled {
		viewport = "^C"
	}
	return terminal.TerminalSendResult{Viewport: viewport, WaitReason: "stdin_read", SessionStatus: s.statusValue}, nil
}

func (o *stubOperation) ReadOutput() terminal.TerminalSendRead {
	s := o.session
	s.mu.Lock()
	defer s.mu.Unlock()
	delta := s.delta
	s.delta = ""
	return terminal.TerminalSendRead{Delta: delta, Truncated: s.deltaTruncated}
}

func (o *stubOperation) Cancel() bool {
	o.mu.Lock()
	if o.cancelled {
		o.mu.Unlock()
		return false
	}
	o.cancelled = true
	o.mu.Unlock()
	o.settle(nil)
	return true
}

type stubSession struct {
	mu              sync.Mutex
	statusValue     terminal.TerminalSessionStatus
	operation       *stubOperation
	autoSettle      bool
	rejectOperation bool
	closeGate       chan struct{}
	closing         chan struct{}
	viewport        string
	delta           string
	deltaTruncated  bool
}

func (*stubSession) Motd() string { return "stub prompt" }
func (*stubSession) Pid() *int    { return intp(42) }

func (s *stubSession) StartSend(terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	s.mu.Lock()
	operation := &stubOperation{session: s, done: make(chan struct{})}
	s.operation = operation
	reject, auto := s.rejectOperation, s.autoSettle
	s.mu.Unlock()
	if reject {
		go operation.settle(errors.New("operation failed"))
	} else if auto {
		go operation.settle(nil)
	}
	return operation, nil
}

func (s *stubSession) op() *stubOperation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.operation
}

func (s *stubSession) set(change func(*stubSession)) {
	s.mu.Lock()
	change(s)
	s.mu.Unlock()
}

func (*stubSession) Read(terminal.TerminalReadRequest) terminal.TerminalReadResult {
	return terminal.TerminalReadResult{Text: "history", TotalLines: 1, LineBegin: 0, LineEnd: 1}
}

func (*stubSession) Signal(signal terminal.TerminalSignal) (terminal.TerminalSignalResult, error) {
	if signal == "SIGINT" {
		return terminal.TerminalSignalResult{Delivered: true, TargetPgid: 10}, nil
	}
	return terminal.TerminalSignalResult{Delivered: true, TargetPgid: 11}, nil
}

func (s *stubSession) Status() terminal.TerminalSessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusValue
}

func (s *stubSession) Close(string) error {
	s.mu.Lock()
	gate, closing := s.closeGate, s.closing
	s.mu.Unlock()
	if closing != nil {
		close(closing)
	}
	if gate != nil {
		<-gate
	}
	s.mu.Lock()
	s.statusValue = exited(intp(0), nil)
	s.mu.Unlock()
	return nil
}

type stubBackend struct {
	mu       sync.Mutex
	sessions []*stubSession
}

func (*stubBackend) Type() string { return "stub" }
func (b *stubBackend) Spawn(terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	session := &stubSession{statusValue: terminal.Running, autoSettle: true, viewport: "command output", delta: "live output"}
	b.mu.Lock()
	b.sessions = append(b.sessions, session)
	b.mu.Unlock()
	return session, nil
}

func (b *stubBackend) session(i int) *stubSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i >= len(b.sessions) {
		return nil
	}
	return b.sessions[i]
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fmt.Errorf("state %v: %v", fiber.State(), fiber.Error())
	}
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

type registerBackend struct{ backend terminal.TerminalBackend }

func (registerBackend) Name() string     { return "stub-backend" }
func (registerBackend) Inject() []string { return []string{terminal.ServiceName} }
func (p registerBackend) Activate(ctx cordis.Context, _ cordis.Value) error {
	terminals, _ := cordis.Get(ctx, terminal.Key)
	_, err := terminals.RegisterBackend(ctx, p.backend)
	return err
}

type fixture struct {
	ctx   cordis.Context
	stub  *stubBackend
	agent coreagent.Agent
}

func setupBase(t *testing.T, withJobs bool) *fixture {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	dir := t.TempDir()
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, map[string]any{"cwd": dir})
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	mount(t, ctx, &coreagent.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir})
	mount(t, ctx, &terminal.Plugin{}, nil)
	stub := &stubBackend{}
	mount(t, ctx, registerBackend{stub}, nil)
	if withJobs {
		mount(t, ctx, &jobslocal.Plugin{}, nil)
		mount(t, ctx, &tooljobs.Plugin{}, nil)
	}
	id := "foreground"
	if withJobs {
		id = "with-tasks"
	}
	agent := agenttest.New(ctx, id, "")
	agents, _ := cordis.Get(ctx, coreagent.Key)
	if _, err := agents.Register(ctx, agent); err != nil {
		t.Fatal(err)
	}
	return &fixture{ctx: ctx, stub: stub, agent: agent}
}

func setup(t *testing.T, withJobs bool, config map[string]any) *fixture {
	t.Helper()
	f := setupBase(t, withJobs)
	if config == nil {
		config = map[string]any{}
	}
	mount(t, f.ctx, &Plugin{}, config)
	return f
}

var toolNames = []string{"terminal_open", "terminal_send", "terminal_read", "terminal_signal", "terminal_close", "terminal_list"}

var callNumber atomic.Int64

func callWithSignal(t *testing.T, ctx cordis.Context, name string, args any, agent coreagent.Agent, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	encoded, _ := json.Marshal(args)
	service, _ := cordis.Get(ctx, tools.Key)
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(fmt.Sprintf("pty-call-%d", callNumber.Add(1))), Name: name, Arguments: string(encoded)}},
		Signal: signal,
	}
	if agent != nil {
		input.Agent = agent
	}
	result, err := service.Execute(input)
	if err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return result.Results[0].Result
}

func call(t *testing.T, ctx cordis.Context, name string, args any, agent coreagent.Agent) tools.ToolExecutionResult {
	t.Helper()
	return callWithSignal(t, ctx, name, args, agent, context.Background())
}

func text(result tools.ToolExecutionResult) string {
	var parts []string
	for _, block := range result.Content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

func assertJSON(t *testing.T, raw json.RawMessage, want string) {
	t.Helper()
	var got, expected any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %s, want %s", raw, want)
	}
}

var jobIDPattern = regexp.MustCompile(`^pty-send-[0-9a-f]{16}$`)

func backgroundJobID(t *testing.T, result tools.ToolExecutionResult) string {
	t.Helper()
	var value struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(result.Value, &value); err != nil || value.JobID == "" {
		t.Fatalf("missing background job id: %s", result.Value)
	}
	if !jobIDPattern.MatchString(value.JobID) {
		t.Fatalf("job id %q", value.JobID)
	}
	return value.JobID
}

var contextUnavailable = tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"}
var invalidArgs = tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}

// tool-terminal foreground API

func TestRegistersExactlySixSchemasAndDrivesTheFullOwnerScopedLifecycle(t *testing.T) {
	f := setup(t, false, nil)
	service, _ := cordis.Get(f.ctx, tools.Key)
	for _, name := range toolNames {
		if definition, _ := service.Get(name, nil); definition == nil {
			t.Fatalf("%s missing", name)
		}
	}

	spawned := call(t, f.ctx, "terminal_open", map[string]any{"type": "stub", "name": "main"}, f.agent)
	if !strings.Contains(text(spawned), "started terminal session pty-1 (main)") || spawned.IsError {
		t.Fatalf("%+v", spawned)
	}
	assertJSON(t, spawned.Value, `{"sessionId":"pty-1","name":"main","type":"stub","pid":42,"status":{"kind":"running"},"motd":"stub prompt"}`)
	listed := call(t, f.ctx, "terminal_list", map[string]any{}, f.agent)
	if !strings.Contains(text(listed), "pty-1 (main) [stub] running pid=42") || listed.IsError {
		t.Fatalf("%+v", listed)
	}
	assertJSON(t, listed.Value, `[{"sessionId":"pty-1","name":"main","type":"stub","pid":42,"status":{"kind":"running"}}]`)
	read := call(t, f.ctx, "terminal_read", map[string]any{"sessionId": "pty-1"}, f.agent)
	if !strings.Contains(text(read), "history\n[lines: 0-1 of 1]") || read.IsError {
		t.Fatalf("%+v", read)
	}
	assertJSON(t, read.Value, `{"text":"history","totalLines":1,"lineBegin":0,"lineEnd":1,"truncated":false}`)
	signalled := call(t, f.ctx, "terminal_signal", map[string]any{"sessionId": "pty-1", "signal": "SIGINT"}, f.agent)
	if text(signalled) != "delivered SIGINT to foreground process group 10" || signalled.IsError {
		t.Fatalf("%+v", signalled)
	}
	assertJSON(t, signalled.Value, `{"delivered":true,"targetPgid":10}`)
	sent := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "echo hi"}, f.agent)
	if !strings.Contains(text(sent), "command output\n[wait: stdin_read]\n[session: running]") || sent.IsError {
		t.Fatalf("%+v", sent)
	}
	assertJSON(t, sent.Value, `{"kind":"foreground","viewport":"command output","waitReason":"stdin_read","sessionStatus":{"kind":"running"},"truncated":false}`)
	assertJSON(t, sent.Meta, `{"viewport":"command output","waitReason":"stdin_read","sessionStatus":{"kind":"running"},"truncated":false}`)
	closed := call(t, f.ctx, "terminal_close", map[string]any{"sessionId": "pty-1"}, f.agent)
	if text(closed) != "closed terminal session pty-1" || closed.IsError {
		t.Fatalf("%+v", closed)
	}
	assertJSON(t, closed.Value, `{"sessionId":"pty-1","outcome":"closed"}`)
	empty := call(t, f.ctx, "terminal_list", map[string]any{}, f.agent)
	if text(empty) != "(no terminal sessions)" || empty.IsError {
		t.Fatalf("%+v", empty)
	}
	assertJSON(t, empty.Value, `[]`)
}

func TestProjectsEveryTerminalDTOIntoTheGeneratedPTCModeOutputMap(t *testing.T) {
	f := setup(t, false, nil)
	service, _ := cordis.Get(f.ctx, tools.Key)
	var schemas []toolregistryptc.ToolSdkSchema
	for _, name := range toolNames {
		definition, _ := service.Get(name, nil)
		if definition == nil {
			t.Fatalf("missing terminal tool %s", name)
		}
		schemas = append(schemas, toolregistryptc.ToolSdkSchema{Name: definition.Name, Description: definition.Description,
			Parameters: definition.Parameters, Output: definition.Output.Schema})
	}
	sdk := toolregistryptc.RenderToolsSdk(schemas, "")
	start := strings.Index(sdk, "interface ToolOutputMap")
	end := start + strings.Index(sdk[start:], "\n\ntype ToolName")
	want := `interface ToolOutputMap {
  terminal_close: {
    sessionId: string;
    outcome: "closed" | "already-closing";
  };
  terminal_list: ({
    sessionId: string;
    name?: string;
    type: string;
    pid?: number;
    status: {
      kind: "running";
    } | {
      kind: "exited";
      exitCode: number | null;
      signal: string | null;
    };
  })[];
  terminal_open: {
    sessionId: string;
    name?: string;
    type: string;
    pid?: number;
    status: {
      kind: "running";
    } | {
      kind: "exited";
      exitCode: number | null;
      signal: string | null;
    };
    motd: string;
  };
  terminal_read: {
    text: string;
    totalLines: number;
    lineBegin: number;
    lineEnd: number;
    truncated: boolean;
  };
  terminal_send: {
    kind: "background";
    jobId: string;
  } | {
    kind: "foreground";
    viewport: string;
    waitReason: "stdin_read" | "inferred_idle" | "timeout" | "session_exit";
    sessionStatus: {
      kind: "running";
    } | {
      kind: "exited";
      exitCode: number | null;
      signal: string | null;
    };
    truncated: boolean;
  };
  terminal_signal: {
    delivered: true;
    targetPgid: number;
  };
}`
	if start < 0 || end < start || sdk[start:end] != want {
		t.Fatalf("%s", sdk)
	}
}

func TestFailsWithoutAnInitiatingAgentAndRejectsBackgroundBeforeWriting(t *testing.T) {
	f := setup(t, false, nil)
	if got := info(call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, nil)); got != contextUnavailable {
		t.Fatalf("%+v", got)
	}
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	result := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "sleep 1", "run_in_background": true}, f.agent)
	if !result.IsError || info(result) != contextUnavailable {
		t.Fatalf("%+v", result)
	}
	if f.stub.session(0).op() != nil {
		t.Fatal("background send wrote without a job registry")
	}
}

func TestValidatesRequiredValuesAndForwardsOptionalSpawnReadArguments(t *testing.T) {
	f := setup(t, false, nil)
	if got := info(call(t, f.ctx, "terminal_open", map[string]any{"type": ""}, f.agent)); got != invalidArgs {
		t.Fatalf("%+v", got)
	}
	if got := info(call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "", "text": "x"}, f.agent)); got != invalidArgs {
		t.Fatalf("%+v", got)
	}
	if !call(t, f.ctx, "terminal_send", map[string]any{"sessionId": 1, "text": "x"}, f.agent).IsError {
		t.Fatal("numeric sessionId accepted")
	}
	if !call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": 1}, f.agent).IsError {
		t.Fatal("numeric text accepted")
	}
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub", "name": "named", "cwd": "/tmp"}, f.agent)
	if got := text(call(t, f.ctx, "terminal_read", map[string]any{"sessionId": "pty-1", "offset": 2, "count": 3}, f.agent)); !strings.Contains(got, "history") {
		t.Fatalf("%q", got)
	}
}

func TestDeclaresTerminalPresentationOnlyForForegroundSends(t *testing.T) {
	f := setup(t, false, nil)
	service, _ := cordis.Get(f.ctx, tools.Key)
	get := func(name string) *tools.ToolDefinition {
		definition, _ := service.Get(name, nil)
		return definition
	}
	send := get("terminal_send")
	if view, ok := send.PresentCall(json.RawMessage(`{"sessionId":"pty-1","text":"python3"}`)).(tools.TerminalCallView); !ok || view.Title != "python3" {
		t.Fatalf("%+v", view)
	}
	if _, ok := send.PresentCall(json.RawMessage(`{"sessionId":"pty-1","text":"make","run_in_background":true}`)).(tools.GenericCallView); !ok {
		t.Fatal("background send is not generic")
	}
	if view, ok := send.PresentCall(json.RawMessage(`{"sessionId":"pty-1","text":""}`)).(tools.TerminalCallView); !ok || view.Title != "(send input)" {
		t.Fatalf("%+v", view)
	}
	for _, tc := range []struct {
		args   string
		result tools.ToolResult
	}{
		{`{"sessionId":"pty-1","text":"x","run_in_background":true}`, tools.ToolResult{}},
		{`{"sessionId":"pty-1","text":"x"}`, tools.ToolResult{IsError: true}},
		{`{"sessionId":"pty-1","text":"x"}`, tools.ToolResult{}},
		{`{"sessionId":"pty-1","text":"x"}`, tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("a"), llm.TextBlock("b")}}},
		{`{"sessionId":"pty-1","text":"x"}`, tools.ToolResult{Content: []llm.ContentBlock{{}}}},
	} {
		if view := send.PresentResult(json.RawMessage(tc.args), tc.result); view != nil {
			t.Fatalf("%s %+v: %+v", tc.args, tc.result, view)
		}
	}
	if view := send.PresentResult(json.RawMessage(`{"sessionId":"pty-1","text":"x"}`), tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("ok")}}); view != (tools.TerminalResultView{Output: "ok"}) {
		t.Fatalf("%+v", view)
	}
	for _, tc := range []struct{ name, args, title string }{
		{"terminal_open", `{"type":"stub"}`, "Open terminal stub"},
		{"terminal_open", `{"type":"stub","name":"main"}`, "Open terminal main"},
		{"terminal_read", `{"sessionId":"pty-1"}`, "Read terminal pty-1"},
		{"terminal_signal", `{"sessionId":"pty-1","signal":"SIGINT"}`, "Signal terminal pty-1"},
		{"terminal_close", `{"sessionId":"pty-1"}`, "Close terminal pty-1"},
		{"terminal_list", `{}`, "List terminal sessions"},
	} {
		if view, ok := get(tc.name).PresentCall(json.RawMessage(tc.args)).(tools.GenericCallView); !ok || view.Title != tc.title {
			t.Fatalf("%s: %+v", tc.name, view)
		}
	}
}

func TestConfigurationGatesBackgroundSendsAndValidatesTheFinalResultBound(t *testing.T) {
	disabled := setup(t, true, map[string]any{"enableRunInBackground": false})
	service, _ := cordis.Get(disabled.ctx, tools.Key)
	definition, _ := service.Get("terminal_send", nil)
	if strings.Contains(string(definition.Parameters), "run_in_background") || strings.Contains(definition.Description, "Background mode") {
		t.Fatalf("%s %s", definition.Parameters, definition.Description)
	}
	call(t, disabled.ctx, "terminal_open", map[string]any{"type": "stub"}, disabled.agent)
	if got := info(call(t, disabled.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "work", "run_in_background": true}, disabled.agent)); got != invalidArgs {
		t.Fatalf("%+v", got)
	}

	defaults := setupBase(t, false)
	if err := Apply(defaults.ctx, Config{}); err != nil {
		t.Fatal(err)
	}
	service, _ = cordis.Get(defaults.ctx, tools.Key)
	definition, _ = service.Get("terminal_send", nil)
	var parameters struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(definition.Parameters, &parameters)
	if _, ok := parameters.Properties["run_in_background"]; !ok {
		t.Fatalf("%s", definition.Parameters)
	}

	invalid := setupBase(t, false)
	zero, low := 0.0, 63.0
	if err := Apply(invalid.ctx, Config{MaxResultBytes: &zero}); err == nil || !strings.Contains(err.Error(), "maxResultBytes") {
		t.Fatal(err)
	}
	if err := Apply(invalid.ctx, Config{MaxResultBytes: &low}); err == nil || !strings.Contains(err.Error(), "at least 64") {
		t.Fatal(err)
	}
}

func TestBoundsNormalizedErrorsAndPreservesAllocatedIdsAtTheMinimumResultCap(t *testing.T) {
	f := setup(t, true, map[string]any{"maxResultBytes": 64})
	failed := call(t, f.ctx, "terminal_open", map[string]any{"type": strings.Repeat("x", 1000)}, f.agent)
	if !failed.IsError || len(text(failed)) > 64 || !strings.Contains(text(failed), "[output truncated]") {
		t.Fatalf("%+v", failed)
	}
	opened := call(t, f.ctx, "terminal_open", map[string]any{"type": "stub", "name": strings.Repeat("n", 1000)}, f.agent)
	if !strings.Contains(text(opened), "pty-1") || len(text(opened)) > 64 {
		t.Fatalf("%q", text(opened))
	}
	background := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "work", "run_in_background": true}, f.agent)
	if got := text(background); got != "started background job "+backgroundJobID(t, background) || len(got) > 64 {
		t.Fatalf("%q", got)
	}
}

func TestBoundsTerminalResultsAfterPolicyDecisionsAndPipelineFailures(t *testing.T) {
	f := setup(t, false, map[string]any{"maxResultBytes": 64})
	if _, err := tools.OnPreExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		switch exec.Name {
		case "terminal_list":
			return tools.DenyDecision(strings.Repeat("d", 1000), nil), nil
		case "terminal_signal":
			return tools.PreToolDecision{}, errors.New("pre failed: " + strings.Repeat("p", 1000))
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Name == "terminal_close" {
			return tools.ToolExecutionResult{}, errors.New("around failed: " + strings.Repeat("e", 1000))
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnPostExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		switch exec.Name {
		case "terminal_open":
			return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock(strings.Repeat("a", 1000))}}, nil
		case "terminal_read":
			return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock(strings.Repeat("b", 1000))}}, nil
		case "terminal_send":
			return tools.PostToolDecision{}, errors.New("post failed: " + strings.Repeat("o", 1000))
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	bounded := func(result tools.ToolExecutionResult, isError bool) {
		t.Helper()
		if result.IsError != isError || len(text(result)) > 64 || !strings.Contains(text(result), "[output truncated]") {
			t.Fatalf("%+v %q", result, text(result))
		}
	}
	bounded(call(t, f.ctx, "terminal_list", map[string]any{}, f.agent), true)
	bounded(call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent), false)
	bounded(call(t, f.ctx, "terminal_read", map[string]any{"sessionId": "pty-1"}, f.agent), true)
	bounded(call(t, f.ctx, "terminal_signal", map[string]any{"sessionId": "pty-1", "signal": "SIGINT"}, f.agent), true)
	bounded(call(t, f.ctx, "terminal_close", map[string]any{"sessionId": "pty-1"}, f.agent), true)
	bounded(call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "work"}, f.agent), true)
}

func TestLeavesAStructuredAroundDispatchFailureUnchanged(t *testing.T) {
	f := setup(t, false, map[string]any{"maxResultBytes": 64})
	if _, err := tools.OnExecute(f.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if exec.Name == "terminal_list" {
			return tools.ToolExecutionResult{Content: []llm.ContentBlock{}, IsError: true, Error: &tools.ToolFailure{Message: "structured failure"}}, nil
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	result := call(t, f.ctx, "terminal_list", map[string]any{}, f.agent)
	if !result.IsError || len(result.Content) != 0 {
		t.Fatalf("%+v", result)
	}
}

// sendSource

type scriptedOperation struct{ reads []terminal.TerminalSendRead }

func (o *scriptedOperation) Done() (terminal.TerminalSendResult, error) { select {} }
func (o *scriptedOperation) Cancel() bool                               { return false }
func (o *scriptedOperation) ReadOutput() terminal.TerminalSendRead {
	read := o.reads[0]
	o.reads = o.reads[1:]
	return read
}

func TestSendSourceReadsNothingBeforeTheSendStartsAndCountsDeliveredBytesAfterwards(t *testing.T) {
	var operation terminal.TerminalSendOperation
	source := SendSource(func() terminal.TerminalSendOperation { return operation })
	if got := source.Read(0); got != (jobs.JobSourceRead{Text: "", NextOffset: 0}) {
		t.Fatalf("%+v", got)
	}
	operation = &scriptedOperation{reads: []terminal.TerminalSendRead{{Delta: "界"}, {Delta: "", Truncated: true}}}
	if got := source.Read(0); got != (jobs.JobSourceRead{Text: "界", NextOffset: 3}) {
		t.Fatalf("%+v", got)
	}
	// A truncated delta carries the same marker the foreground read shows.
	if got := source.Read(3); got != (jobs.JobSourceRead{Text: "[output truncated]", NextOffset: 21}) {
		t.Fatalf("%+v", got)
	}
}

// tool-terminal task integration

func TestRegistersAGenericTaskAndExposesIncrementalOutput(t *testing.T) {
	f := setup(t, true, nil)
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	started := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "build", "run_in_background": true}, f.agent)
	jobID := backgroundJobID(t, started)
	if text(started) != "started background job "+jobID || started.IsError {
		t.Fatalf("%+v", started)
	}
	assertJSON(t, started.Value, `{"kind":"background","jobId":"`+jobID+`"}`)
	output := text(call(t, f.ctx, "job_output", map[string]any{"job_id": jobID, "wait": true}, f.agent))
	if !strings.Contains(output, "live output") || !strings.Contains(output, "[status: completed, wait: stdin_read]") {
		t.Fatalf("%q", output)
	}
}

func TestBoundsForegroundAndBackgroundResultsAfterTerminalAndTaskMetadata(t *testing.T) {
	f := setup(t, true, map[string]any{"maxResultBytes": 64})
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	stub := f.stub.session(0)
	stub.set(func(s *stubSession) { s.viewport = strings.Repeat("界", 100) })
	if got := text(call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "foreground"}, f.agent)); len(got) > 64 {
		t.Fatalf("%q", got)
	}
	stub.set(func(s *stubSession) { s.delta = strings.Repeat("界", 100); s.deltaTruncated = true })
	started := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "background", "run_in_background": true}, f.agent)
	background := text(call(t, f.ctx, "job_output", map[string]any{"job_id": backgroundJobID(t, started), "wait": true}, f.agent))
	if len(background) > 64 || !strings.Contains(background, "[status: completed") || strings.Count(background, "[output truncated]") != 1 ||
		!strings.Contains(background, "[output truncated]\n[status: completed") {
		t.Fatalf("%q", background)
	}
}

// eventually polls job_output until it contains want.
func eventually(t *testing.T, f *fixture, jobID, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := text(call(t, f.ctx, "job_output", map[string]any{"job_id": jobID}, f.agent))
		if strings.Contains(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q does not contain %q", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRejectsPreAbortedBackgroundCallsMapsJobCancellationAndContainsOperationFailure(t *testing.T) {
	f := setup(t, true, nil)
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	if !callWithSignal(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "x", "run_in_background": true}, f.agent, aborted).IsError {
		t.Fatal("pre-aborted background call succeeded")
	}

	stub := f.stub.session(0)
	stub.set(func(s *stubSession) { s.autoSettle = false })
	started := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "", "run_in_background": true}, f.agent)
	jobID := backgroundJobID(t, started)
	if !strings.Contains(text(started), jobID) {
		t.Fatalf("%q", text(started))
	}
	if got := text(call(t, f.ctx, "job_kill", map[string]any{"job_id": jobID}, f.agent)); !strings.Contains(got, "requested cancellation") {
		t.Fatalf("%q", got)
	}
	eventually(t, f, jobID, "[status: killed")

	stub.set(func(s *stubSession) { s.rejectOperation = true; s.autoSettle = false })
	failed := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "bad", "run_in_background": true}, f.agent)
	failedJobID := backgroundJobID(t, failed)
	if failedJobID == jobID || !strings.Contains(text(failed), failedJobID) {
		t.Fatalf("%q", text(failed))
	}
	eventually(t, f, failedJobID, "[status: failed")
}

func TestReportsForegroundCancellationAfterTheTerminalOperationSettles(t *testing.T) {
	f := setup(t, false, nil)
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	stub := f.stub.session(0)
	stub.set(func(s *stubSession) { s.autoSettle = false })
	signal, abort := context.WithCancel(context.Background())
	defer abort()
	pending := make(chan tools.ToolExecutionResult, 1)
	go func() {
		pending <- callWithSignal(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "sleep"}, f.agent, signal)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for stub.op() == nil {
		if time.Now().After(deadline) {
			t.Fatal("send never started")
		}
		time.Sleep(time.Millisecond)
	}
	abort()
	stub.op().Cancel()
	cancelled := <-pending
	if !cancelled.IsError || info(cancelled) != (tools.ToolErrorInfo{Name: "AbortError", Code: "ABORTED"}) {
		t.Fatalf("%+v", cancelled)
	}
}

func TestRendersTheAlreadyClosingKillResult(t *testing.T) {
	// The bubble lets the test release the close only once the second close
	// is waiting on the first (DSH's microtask ordering).
	synctest.Test(t, renderAlreadyClosing)
}

func renderAlreadyClosing(t *testing.T) {
	f := setup(t, false, nil)
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	stub := f.stub.session(0)
	gate, closing := make(chan struct{}), make(chan struct{})
	stub.set(func(s *stubSession) { s.closeGate = gate; s.closing = closing })
	terminals, _ := cordis.Get(f.ctx, terminal.Key)
	first := make(chan error, 1)
	go func() {
		_, err := terminals.Kill(f.agent, "pty-1", "")
		first <- err
	}()
	<-closing
	second := make(chan tools.ToolExecutionResult, 1)
	go func() { second <- call(t, f.ctx, "terminal_close", map[string]any{"sessionId": "pty-1"}, f.agent) }()
	synctest.Wait()
	close(gate)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	result := <-second
	if text(result) != "terminal session pty-1 was already closing" || result.IsError {
		t.Fatalf("%+v", result)
	}
	assertJSON(t, result.Value, `{"sessionId":"pty-1","outcome":"already-closing"}`)
}

func TestRendersAnExitedSessionDetailForBackgroundCompletion(t *testing.T) {
	f := setup(t, true, nil)
	call(t, f.ctx, "terminal_open", map[string]any{"type": "stub"}, f.agent)
	f.stub.session(0).set(func(s *stubSession) { s.statusValue = exited(nil, nil) })
	started := call(t, f.ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "exit", "run_in_background": true}, f.agent)
	output := text(call(t, f.ctx, "job_output", map[string]any{"job_id": backgroundJobID(t, started), "wait": true}, f.agent))
	if !strings.Contains(output, "session exited: unknown") {
		t.Fatalf("%q", output)
	}
}

// tool-terminal plugin shape

func TestPluginShape(t *testing.T) {
	plugin := &Plugin{}
	if plugin.Name() != "tool-terminal" {
		t.Fatal(plugin.Name())
	}
	if got := plugin.Inject(); !reflect.DeepEqual(got, []string{"terminals", "tools", "systemPrompt", "workingDirectory"}) {
		t.Fatal(got)
	}
}
