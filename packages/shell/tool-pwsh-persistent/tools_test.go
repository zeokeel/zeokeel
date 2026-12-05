// Port of DSH packages/shell/tool-pwsh-persistent/tests/tools.spec.ts over a
// scripted PTY backend registered with the real `terminals` service, the real
// tools runtime, the native tool root, and the real working-directory
// service.

package toolpwshpersistent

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
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

type stubMode string

var (
	startPattern = regexp.MustCompile(`__DSH_PERSISTENT_PWSH_START_[^_]+(?:-[^_]+)*__`)
	endPattern   = regexp.MustCompile(`__DSH_PERSISTENT_PWSH_END_[^:]+:`)
)

// stubPtySession is DSH StubPtySession.
type stubPtySession struct {
	mu               sync.Mutex
	statusValue      terminal.TerminalSessionStatus
	scrollback       string
	closed           []string
	mode             stubMode
	sends            int
	pendingText      string
	historyTruncated bool
	throwOnSend      bool
	largeOutput      string
	statusChunks     []string
	requests         []terminal.TerminalSendRequest
	closeHook        func(reason string)
}

const stubMotd = "stub> "

func newStubPtySession(mode stubMode) *stubPtySession {
	return &stubPtySession{statusValue: terminal.Running, scrollback: stubMotd, mode: mode, largeOutput: strings.Repeat("x", 100)}
}

func intp(v int) *int { return &v }

func exited(code *int, signal *string) terminal.TerminalSessionStatus {
	return terminal.TerminalSessionStatus{Kind: "exited", ExitCode: code, Signal: signal}
}

func (s *stubPtySession) set(apply func(s *stubPtySession)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	apply(s)
}

func (s *stubPtySession) Sends() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sends
}

func (s *stubPtySession) Closed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.closed...)
}

func (s *stubPtySession) Motd() string { return stubMotd }
func (s *stubPtySession) Pid() *int    { return intp(123) }

type stubOperation struct {
	done  func() terminal.TerminalSendResult
	delta string
}

func (o *stubOperation) Done() (terminal.TerminalSendResult, error) { return o.done(), nil }
func (o *stubOperation) ReadOutput() terminal.TerminalSendRead {
	return terminal.TerminalSendRead{Delta: o.delta}
}
func (o *stubOperation) Cancel() bool { return false }

func (s *stubPtySession) resultLocked(viewport string, reason terminal.TerminalWaitReason) terminal.TerminalSendResult {
	return terminal.TerminalSendResult{Viewport: viewport, WaitReason: reason, SessionStatus: s.statusValue}
}

func settled(result terminal.TerminalSendResult) func() terminal.TerminalSendResult {
	return func() terminal.TerminalSendResult { return result }
}

func (s *stubPtySession) StartSend(request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sends++
	s.requests = append(s.requests, request)
	op := func(done func() terminal.TerminalSendResult) (terminal.TerminalSendOperation, error) {
		return &stubOperation{done: done}, nil
	}
	if s.mode == "send-error" {
		return nil, errors.New("stub send failed")
	}
	if s.throwOnSend {
		return nil, errors.New("PTY session has exited")
	}
	if s.mode == "wait-for-abort" || s.mode == "end-on-abort" {
		mode := s.mode
		return op(func() terminal.TerminalSendResult {
			<-request.Signal.Done()
			output := "partial output"
			if mode == "end-on-abort" {
				output = startPattern.FindString(request.Text) + "\ninterrupted\n" + endPattern.FindString(request.Text) + "130\n" + stubMotd
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.scrollback += output
			return s.resultLocked(output, terminal.WaitStdinRead)
		})
	}
	if s.mode == "idle-then-normal" {
		s.mode = "normal"
		s.pendingText = request.Text
		return op(settled(s.resultLocked("", terminal.WaitInferredIdle)))
	}
	if s.mode == "prompt-after-idle" {
		if request.Text != "" {
			output := startPattern.FindString(request.Text) + "\npartial syntax output\n"
			s.scrollback += output
			return op(settled(s.resultLocked(output, terminal.WaitInferredIdle)))
		}
		output := "pwsh: syntax error\n" + stubMotd
		s.scrollback += output
		return op(settled(s.resultLocked(output, terminal.WaitStdinRead)))
	}
	if s.mode == "prompt-only" || s.mode == "prompt-crlf" {
		newline := "\n"
		if s.mode == "prompt-crlf" {
			newline = "\r\n"
		}
		output := "pwsh: syntax error" + newline + stubMotd + newline
		s.scrollback += output
		return op(settled(s.resultLocked(output, terminal.WaitStdinRead)))
	}
	sent := request.Text
	if sent == "" {
		sent = s.pendingText
	}
	s.pendingText = ""
	start := startPattern.FindString(sent)
	end := endPattern.FindString(sent)
	switch s.mode {
	case "with-echo":
		// The PSReadLine echo renders the submitted wrapper before the real
		// markers; the tool must strip it from the captured result.
		output := sent + "\n" + start + "\nhello from stub\n" + end + "0\n" + stubMotd
		s.scrollback += output
		return op(settled(s.resultLocked(output, terminal.WaitStdinRead)))
	case "incremental-fallback":
		return &stubOperation{done: settled(s.resultLocked(stubMotd, terminal.WaitStdinRead)), delta: start + "\nincrement\n" + stubMotd}, nil
	case "status-tail", "continue-status-tail":
		prefix := ""
		if s.mode == "status-tail" {
			prefix = start + "\nkept  \ndsh> \n" + end
		}
		if len(s.statusChunks) == 0 {
			return nil, errors.New("missing scripted completion fragment")
		}
		fragment := s.statusChunks[0]
		s.statusChunks = s.statusChunks[1:]
		output := prefix + fragment
		if len(s.statusChunks) > 0 {
			s.mode = "continue-status-tail"
		} else {
			s.mode = "send-error"
		}
		s.scrollback += output
		return op(settled(s.resultLocked(output, terminal.WaitInferredIdle)))
	case "exit-after-send":
		// A fast `exit` settles the send with an echoed wrapper (marker end,
		// no status digits) while the exit event is still in flight; the
		// shell flips to exited before the tool's next poll.
		output := sent + "\n" + start + "\n"
		s.scrollback += output
		result := s.resultLocked(output, terminal.WaitInferredIdle)
		s.statusValue = exited(intp(9), nil)
		s.throwOnSend = true
		return op(settled(result))
	case "torn-status":
		output := start + "\nhello from stub\n" + end
		s.scrollback += output
		s.mode = "finish-torn-status"
		return op(settled(s.resultLocked(output, terminal.WaitInferredIdle)))
	case "finish-torn-status":
		output := "7\n" + stubMotd
		s.scrollback += output
		return op(settled(s.resultLocked(output, terminal.WaitStdinRead)))
	case "end-only":
		output := "recovered output\n" + end + "0\n" + stubMotd
		s.scrollback += output
		return op(settled(s.resultLocked(output, terminal.WaitStdinRead)))
	}
	commandOutput := "hello from stub"
	exitCode := 0
	switch s.mode {
	case "large":
		commandOutput = s.largeOutput
	case "nonzero":
		commandOutput, exitCode = "", 7
	case "prompt-collision":
		commandOutput = stubMotd
	}
	output := fmt.Sprintf("%s\n%s\n%s%d\n%s", start, commandOutput, end, exitCode, stubMotd)
	s.scrollback += output
	if s.mode == "exit" || s.mode == "signal-exit" || s.mode == "unknown-exit" {
		exitedOutput := start + "\nhello from stub\n"
		s.scrollback = s.scrollback[:len(s.scrollback)-len(output)] + exitedOutput
		switch s.mode {
		case "signal-exit":
			sig := "SIGTERM"
			s.statusValue = exited(nil, &sig)
		case "exit":
			s.statusValue = exited(intp(9), nil)
		default:
			s.statusValue = exited(nil, nil)
		}
		return op(settled(s.resultLocked(exitedOutput, terminal.WaitSessionExit)))
	}
	return op(settled(s.resultLocked(output, terminal.WaitStdinRead)))
}

func (s *stubPtySession) Read(request terminal.TerminalReadRequest) terminal.TerminalReadResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	offset := 0
	if request.Offset != nil {
		offset = *request.Offset
	}
	switch {
	case s.mode == "empty-read":
		return terminal.TerminalReadResult{}
	case s.mode == "stalled-read":
		return terminal.TerminalReadResult{Text: "stalled", TotalLines: 1}
	case s.mode == "empty-page-after-latest" && offset > 0:
		return terminal.TerminalReadResult{TotalLines: 2, LineBegin: 1, LineEnd: 1}
	}
	lines := strings.Split(s.scrollback, "\n")
	if s.mode == "paged-scrollback" {
		end := len(lines) - offset
		start := max(0, end-3)
		return terminal.TerminalReadResult{
			Text: strings.Join(lines[start:end], "\n"), TotalLines: len(lines),
			LineBegin: offset, LineEnd: offset + end - start, Truncated: s.historyTruncated,
		}
	}
	total, lineEnd := len(lines), len(lines)
	if s.mode == "empty-page-after-latest" {
		total, lineEnd = len(lines)+1, 1
	}
	return terminal.TerminalReadResult{Text: s.scrollback, TotalLines: total, LineEnd: lineEnd, Truncated: s.historyTruncated}
}

func (s *stubPtySession) Signal(terminal.TerminalSignal) (terminal.TerminalSignalResult, error) {
	return terminal.TerminalSignalResult{Delivered: true, TargetPgid: 123}, nil
}

func (s *stubPtySession) Status() terminal.TerminalSessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusValue
}

func (s *stubPtySession) Close(reason string) error {
	s.mu.Lock()
	hook := s.closeHook
	s.mu.Unlock()
	if hook != nil {
		hook(reason)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = append(s.closed, reason)
	s.statusValue = exited(intp(0), nil)
	return nil
}

// stubBackend is DSH stubBackend; spawnOnce replaces the next spawn.
type stubBackend struct {
	typ         string
	initialMode stubMode
	mu          sync.Mutex
	sessions    []*stubPtySession
	spawnOnce   func(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error)
}

func (b *stubBackend) Type() string { return b.typ }

func (b *stubBackend) Spawn(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	b.mu.Lock()
	hook := b.spawnOnce
	b.spawnOnce = nil
	b.mu.Unlock()
	if hook != nil {
		return hook(spec)
	}
	return b.spawn(spec)
}

func (b *stubBackend) spawn(terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	if b.initialMode == "spawn-error" {
		return nil, errors.New("stub spawn failed")
	}
	session := newStubPtySession(b.initialMode)
	b.mu.Lock()
	b.sessions = append(b.sessions, session)
	b.mu.Unlock()
	return session, nil
}

func (b *stubBackend) Sessions() []*stubPtySession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*stubPtySession{}, b.sessions...)
}

// spyTerminals intercepts `ctx.terminals` calls (DSH vi.spyOn).
type spyTerminals struct {
	terminalsAPI
	mu        sync.Mutex
	startSend func(owner coreagent.Agent, id terminal.TerminalSessionID, request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error)
	kill      func(owner coreagent.Agent, id terminal.TerminalSessionID, reason string) (bool, error)
}

func (s *spyTerminals) StartSend(owner coreagent.Agent, id terminal.TerminalSessionID, request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	s.mu.Lock()
	hook := s.startSend
	s.startSend = nil
	s.mu.Unlock()
	if hook != nil {
		return hook(owner, id, request)
	}
	return s.terminalsAPI.StartSend(owner, id, request)
}

func (s *spyTerminals) Kill(owner coreagent.Agent, id terminal.TerminalSessionID, reason string) (bool, error) {
	s.mu.Lock()
	hook := s.kill
	s.kill = nil
	s.mu.Unlock()
	if hook != nil {
		return hook(owner, id, reason)
	}
	return s.terminalsAPI.Kill(owner, id, reason)
}

type scopePlugin struct{}

func (scopePlugin) Name() string                                { return "agent-scope" }
func (scopePlugin) Activate(cordis.Context, cordis.Value) error { return nil }

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("mount %s: %v", plugin.Name(), err)
	}
	return fiber
}

type world struct {
	root      cordis.Context
	dir       string
	tools     *tools.ToolsService
	terminals *terminal.TerminalSessionService
	stub      *stubBackend
	spy       *spyTerminals
	fiber     *cordis.Fiber
	agents    int
}

// base mounts the DSH setup() services up to TerminalSessionService.
func base(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sessionprojection.Plugin{}, nil)
	mount(t, root, &systemprompt.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, map[string]any{"cwd": dir})
	mount(t, root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": dir})
	mount(t, root, &tools.Plugin{}, nil)
	mount(t, root, toolregistrynative.Plugin{}, nil)
	mount(t, root, &coreagent.Plugin{}, nil)
	mount(t, root, &terminal.Plugin{}, nil)
	svc, _ := cordis.Get(root, tools.Key)
	terminals, _ := cordis.Get(root, terminal.Key)
	return &world{root: root, dir: dir, tools: svc, terminals: terminals}
}

func (w *world) load(t *testing.T, config map[string]any) {
	t.Helper()
	plugin := &Plugin{wrapTerminals: func(inner terminalsAPI) terminalsAPI {
		w.spy = &spyTerminals{terminalsAPI: inner}
		return w.spy
	}}
	w.fiber = mount(t, w.root, plugin, config)
}

func setup(t *testing.T, config map[string]any, initialMode stubMode) (*world, coreagent.Agent) {
	t.Helper()
	if config == nil {
		config = map[string]any{"backendType": "stub"}
	}
	if initialMode == "" {
		initialMode = "normal"
	}
	w := base(t)
	w.stub = &stubBackend{typ: "stub", initialMode: initialMode}
	if _, err := w.terminals.RegisterBackend(w.root, w.stub); err != nil {
		t.Fatal(err)
	}
	w.load(t, config)
	return w, w.agent(t, true)
}

func (w *world) agent(t *testing.T, withCwd bool) coreagent.Agent {
	t.Helper()
	w.agents++
	sessions, _ := cordis.Get(w.root, session.Key)
	var options *session.CreateSessionOptions
	if withCwd {
		options = &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: w.dir}}
	}
	s, err := sessions.Create(w.root, session.SessionID(fmt.Sprintf("persistent-pwsh-owner-%d", w.agents)), options)
	if err != nil {
		t.Fatal(err)
	}
	scope := mount(t, w.root, scopePlugin{}, nil)
	scopeCtx, _ := scope.Context()
	stub := agenttest.WithSession(scopeCtx, s)
	agents, _ := cordis.Get(w.root, coreagent.Key)
	if _, err := agents.Register(w.root, stub); err != nil {
		t.Fatal(err)
	}
	return stub
}

var callNumber atomic.Int64

func (w *world) call(t *testing.T, owner coreagent.Agent, command string, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	args := fmt.Sprintf(`{"command":%q}`, command)
	input := tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{{Type: "tool-call", ID: llm.ToolCallID(fmt.Sprintf("persistent-pwsh-%d", callNumber.Add(1))), Name: "pwsh", Arguments: args}},
		Signal: signal,
	}
	if owner != nil {
		input.Agent = owner
	}
	result, err := w.tools.Execute(input)
	if err != nil {
		t.Errorf("execute: %v", err)
		return tools.ToolExecutionResult{}
	}
	return result.Results[0].Result
}

// async runs one call in the background.
func (w *world) async(t *testing.T, owner coreagent.Agent, command string, signal context.Context) <-chan tools.ToolExecutionResult {
	out := make(chan tools.ToolExecutionResult, 1)
	go func() { out <- w.call(t, owner, command, signal) }()
	return out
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

func poll(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

const helloDone = "hello from stub"

func expectText(t *testing.T, result tools.ToolExecutionResult, want string) {
	t.Helper()
	if got := text(result); got != want {
		t.Fatalf("text %q, want %q (error %+v)", got, want, result.Error)
	}
}

func expectContains(t *testing.T, result tools.ToolExecutionResult, parts ...string) {
	t.Helper()
	got := text(result)
	for _, part := range parts {
		if !strings.Contains(got, part) {
			t.Fatalf("text %q lacks %q", got, part)
		}
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func userAbort() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	return ctx, func() { cancel(errors.New("user")) }
}

func TestRegistersAConfigurableSchemaAndReusesOneOwnerShell(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "description": "deployment-specific persistent shell"}, "")
	all, err := w.tools.GetAll(nil)
	if err != nil || len(all) != 1 || all[0].Name != "pwsh" {
		t.Fatalf("%v %v", all, err)
	}
	if all[0].Description != "deployment-specific persistent shell" {
		t.Fatal(all[0].Description)
	}
	var params struct {
		Required   []string                  `json:"required"`
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(all[0].Parameters, &params); err != nil || !reflect.DeepEqual(params.Required, []string{"command"}) || params.Properties["command"]["type"] != "string" {
		t.Fatalf("%s", all[0].Parameters)
	}
	if view := all[0].PresentCall([]byte(`{"command":"pwd"}`)); !reflect.DeepEqual(view, tools.TerminalCallView{Title: "pwd"}) {
		t.Fatalf("%#v", view)
	}

	expectText(t, w.call(t, owner, "Write-Output one", nil), helloDone)
	expectText(t, w.call(t, owner, "Write-Output two", nil), helloDone)
	if len(w.stub.Sessions()) != 1 || w.stub.Sessions()[0].Sends() != 2 {
		t.Fatalf("sessions %d sends %d", len(w.stub.Sessions()), w.stub.Sessions()[0].Sends())
	}

	ownerWithoutCwd := w.agent(t, false)
	expectText(t, w.call(t, ownerWithoutCwd, "pwd", nil), helloDone)
	if len(w.stub.Sessions()) != 2 {
		t.Fatal(len(w.stub.Sessions()))
	}

	w.fiber.Dispose()
	if all, _ := w.tools.GetAll(nil); len(all) != 0 {
		t.Fatalf("%v", all)
	}
	if got, _ := w.tools.Get("pwsh", nil); got != nil {
		t.Fatal("pwsh still registered")
	}
}

func TestStripsTheEchoedWrapperFromCapturedOutput(t *testing.T) {
	w, owner := setup(t, nil, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode = "with-echo" })
	result := text(w.call(t, owner, "Write-Output hi", nil))
	if result != "hello from stub" || strings.Contains(result, "__DSH_PERSISTENT_PWSH_START_") ||
		strings.Contains(result, "__DSH_PERSISTENT_PWSH_END_") || strings.Contains(result, "Invoke-Expression") {
		t.Fatalf("%q", result)
	}
}

func TestPreservesCommandOutputThatEqualsTheBackendsPromptText(t *testing.T) {
	w, owner := setup(t, nil, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode = "prompt-collision" })
	expectText(t, w.call(t, owner, "complete prompt collision", nil), stubMotd)
}

func TestAcceptsASCIIPaddedCompletionStatusWithoutChangingOutput(t *testing.T) {
	for _, tc := range []struct {
		tail     string
		exitCode int
	}{{"0  \r\n", 0}, {"7  \r\n", 7}, {"0 \n", 0}, {"7    \n", 7}} {
		t.Run(fmt.Sprintf("%q", tc.tail), func(t *testing.T) {
			w, owner := setup(t, nil, "")
			w.call(t, owner, "warm up", nil)
			session := w.stub.Sessions()[0]
			session.set(func(s *stubPtySession) { s.mode, s.statusChunks = "status-tail", []string{tc.tail} })
			result := w.call(t, owner, "padded completion", nil)
			want := "kept  \ndsh> "
			if tc.exitCode != 0 {
				want += fmt.Sprintf("\n[exit code: %d]", tc.exitCode)
			}
			if result.IsError || text(result) != want || session.Sends() != 2 {
				t.Fatalf("%q %+v sends=%d", text(result), result.Error, session.Sends())
			}
		})
	}
}

func TestWaitsForTheCompletePaddedStatusNewline(t *testing.T) {
	for split := 0; split <= 4; split++ {
		t.Run(fmt.Sprint(split), func(t *testing.T) {
			w, owner := setup(t, nil, "")
			w.call(t, owner, "warm up", nil)
			session := w.stub.Sessions()[0]
			tail := "7  \r\n"
			session.set(func(s *stubPtySession) {
				s.mode, s.statusChunks, s.requests = "status-tail", []string{tail[:split], tail[split:]}, nil
			})
			expectText(t, w.call(t, owner, "split completion", nil), "kept  \ndsh> \n[exit code: 7]")
			session.mu.Lock()
			requests := append([]terminal.TerminalSendRequest{}, session.requests...)
			session.mu.Unlock()
			if len(requests) != 2 || requests[1].Text != "" || requests[1].Submit {
				t.Fatalf("%+v", requests)
			}
		})
	}
}

func TestDoesNotAcceptUnsupportedCompletionStatus(t *testing.T) {
	for _, tail := range []string{"0\t\n", "0\u00a0\n", "0\v\n", "0  ", "0  \r", "0junk\n", " 0\n", "-1\n", "+1\n", "' + $__s)\n"} {
		t.Run(fmt.Sprintf("%q", tail), func(t *testing.T) {
			w, owner := setup(t, nil, "")
			w.call(t, owner, "warm up", nil)
			session := w.stub.Sessions()[0]
			session.set(func(s *stubPtySession) { s.mode, s.statusChunks = "status-tail", []string{tail} })
			result := w.call(t, owner, "invalid completion", nil)
			if !result.IsError || !strings.Contains(text(result), "stub send failed") || session.Sends() != 3 {
				t.Fatalf("%q sends=%d", text(result), session.Sends())
			}
		})
	}
}

func TestHandlesInferredIdleStdinReadFallbackShellExitClippingAndCleanup(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 10}, "")
	w.call(t, owner, "warm up", nil)
	session := w.stub.Sessions()[0]
	mode := func(s *stubPtySession, m stubMode, clear bool) {
		s.set(func(s *stubPtySession) {
			s.mode = m
			if clear {
				s.scrollback = ""
			}
		})
	}

	mode(session, "idle-then-normal", false)
	expectContains(t, w.call(t, owner, "silent then complete", nil), "hello from")

	mode(session, "incremental-fallback", true)
	expectContains(t, w.call(t, owner, "incremental fallback", nil), "increment")

	mode(session, "prompt-only", false)
	expectContains(t, w.call(t, owner, "bad {", nil), "pwsh: synt")

	mode(session, "prompt-crlf", true)
	expectContains(t, w.call(t, owner, "bad {", nil), "pwsh: synt")

	// The stdin_read fallback returns captured output without resetting the
	// shell, so later calls keep the same session.
	if len(session.Closed()) != 0 || len(w.stub.Sessions()) != 1 {
		t.Fatal(session.Closed(), len(w.stub.Sessions()))
	}

	mode(session, "end-only", true)
	expectContains(t, w.call(t, owner, "recover marker", nil), "recovered", "beginning of this command output was dropped", "<response clipped>")

	mode(session, "large", false)
	expectContains(t, w.call(t, owner, "large", nil), "<response clipped>")

	mode(session, "nonzero", false)
	expectText(t, w.call(t, owner, "false", nil), "[exit code: 7]")

	mode(session, "exit", false)
	exited := w.call(t, owner, "exit", nil)
	expectContains(t, exited, "hello from", "[shell exited: code 9]", "next pwsh call starts from the workspace")
	if strings.Contains(text(exited), "[exit code: 9]") {
		t.Fatal(text(exited))
	}
	if !contains(session.Closed(), "persistent pwsh shell exited") {
		t.Fatal(session.Closed())
	}

	w.call(t, owner, "new shell", nil)
	if len(w.stub.Sessions()) != 2 {
		t.Fatal(len(w.stub.Sessions()))
	}
	mode(w.stub.Sessions()[1], "signal-exit", false)
	expectContains(t, w.call(t, owner, "kill shell", nil), "[shell killed by signal: SIGTERM]")

	w.call(t, owner, "another shell", nil)
	if len(w.stub.Sessions()) != 3 {
		t.Fatal(len(w.stub.Sessions()))
	}
	listed := w.terminals.List(owner)
	if len(listed) == 0 {
		t.Fatal("no live session")
	}
	if _, err := w.terminals.Kill(owner, listed[0].SessionID, "external cleanup"); err != nil {
		t.Fatal(err)
	}
	w.fiber.Dispose()
	if got := w.stub.Sessions()[2].Closed(); !reflect.DeepEqual(got, []string{"external cleanup"}) {
		t.Fatal(got)
	}
}

func TestClipsASplitSurrogatePairInsteadOfLeavingALoneHalf(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 10}, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) {
		s.mode = "large"
		// The tenth code unit is the emoji's high surrogate.
		s.largeOutput = strings.Repeat("x", 9) + "😀tail"
	})
	rendered := text(w.call(t, owner, "emoji", nil))
	if !strings.HasPrefix(rendered, strings.Repeat("x", 9)+"<response clipped>") || strings.Contains(rendered, "😀") {
		t.Fatal(rendered)
	}
}

func TestWaitsForStatusDigitsAfterATornCompletionMarker(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 1000}, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode, s.scrollback = "torn-status", "" })
	expectText(t, w.call(t, owner, "torn status", nil), "hello from stub\n[exit code: 7]")
}

func TestReportsTheExitPathWhenTheShellExitsBetweenSendSettlementAndTheNextPoll(t *testing.T) {
	w, owner := setup(t, nil, "")
	w.call(t, owner, "warm up", nil)
	session := w.stub.Sessions()[0]
	session.set(func(s *stubPtySession) { s.mode = "exit-after-send" })
	expectContains(t, w.call(t, owner, "exit", nil), "[shell exited: code 9]", "next pwsh call starts from the workspace")
	if !contains(session.Closed(), "persistent pwsh shell exited") {
		t.Fatal(session.Closed())
	}
	expectText(t, w.call(t, owner, `Write-Output "$PWD"`, nil), helloDone)
	if len(w.stub.Sessions()) != 2 {
		t.Fatal(len(w.stub.Sessions()))
	}
}

func TestReportsAShellExitWhenTheBackendHasNoCodeOrSignal(t *testing.T) {
	w, owner := setup(t, nil, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode = "unknown-exit" })
	expectContains(t, w.call(t, owner, "exit without status", nil), "[shell exited]")
}

func TestMarksAShortMissingPrefixResultAndToleratesExhaustedScrollbackPages(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 1000}, "")
	w.call(t, owner, "warm up", nil)
	session := w.stub.Sessions()[0]
	session.set(func(s *stubPtySession) { s.mode, s.scrollback = "end-only", "" })
	expectContains(t, w.call(t, owner, "missing start", nil), "beginning of this command output was dropped")
	for _, m := range []stubMode{"empty-read", "stalled-read", "empty-page-after-latest"} {
		session.set(func(s *stubPtySession) { s.mode = m })
		expectContains(t, w.call(t, owner, string(m), nil), "hello from stub")
	}
}

func TestAssemblesRetainedOutputAcrossBackwardScrollbackPages(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 1000}, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) {
		s.mode, s.scrollback = "paged-scrollback", "older one\nolder two\nolder three\nolder four\n"
	})
	expectText(t, w.call(t, owner, "paged output", nil), helloDone)
}

func TestReturnsAStdinReadFallbackReachedAfterMultiplePollingRounds(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 1000}, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode, s.scrollback = "prompt-after-idle", "" })
	result := text(w.call(t, owner, "bad {", nil))
	if !strings.Contains(result, "partial syntax output") || !strings.Contains(result, "pwsh: syntax error") {
		t.Fatal(result)
	}
	// The backend owns the prompt text, so the fallback retains it verbatim.
	if !strings.HasSuffix(result, "stub> ") || strings.Contains(result, "DSH_PERSISTENT_BASH_START") {
		t.Fatalf("%q", result)
	}
}

func TestDoesNotAttributeOldScrollbackTruncationToACompleteCurrentCommand(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "maxOutputChars": 1000}, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.historyTruncated = true })
	expectText(t, w.call(t, owner, "short command", nil), helloDone)
}

func TestClosesATimedOutShellAndReportsBoundedPartialOutput(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "timeoutMs": 10}, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode = "wait-for-abort" })
	result := w.call(t, owner, "hang", nil)
	expectContains(t, result, "timed out after 0 seconds or experienced an OOM error", "partial output", "next pwsh call starts from the workspace")
	if !contains(w.stub.Sessions()[0].Closed(), "persistent pwsh command timed out") {
		t.Fatal(w.stub.Sessions()[0].Closed())
	}
}

func expectAborted(t *testing.T, result tools.ToolExecutionResult) {
	t.Helper()
	if !result.IsError || text(result) != "Error: tool call aborted" || result.Error.Message != "tool call aborted" ||
		info(result) != (tools.ToolErrorInfo{Name: "AbortError", Code: "ABORTED"}) {
		t.Fatalf("%+v %+v", result, result.Error)
	}
}

func TestCancelsWorkResetsTheShellAndReleasesAQueuedCall(t *testing.T) {
	for _, m := range []stubMode{"wait-for-abort", "end-on-abort"} {
		t.Run(string(m), func(t *testing.T) {
			w, owner := setup(t, map[string]any{"backendType": "stub", "timeoutMs": 5000}, "")
			w.call(t, owner, "warm up", nil)
			w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode = m })
			signal, abort := userAbort()
			defer abort()
			cancelled := w.async(t, owner, "hang", signal)
			poll(t, "first send", func() bool { return w.stub.Sessions()[0].Sends() == 2 })
			queued := w.async(t, owner, "after cancellation", nil)
			abort()
			expectAborted(t, <-cancelled)
			expectText(t, <-queued, helloDone)
			if !contains(w.stub.Sessions()[0].Closed(), "persistent pwsh command aborted") || len(w.stub.Sessions()) != 2 {
				t.Fatal(w.stub.Sessions()[0].Closed(), len(w.stub.Sessions()))
			}
		})
	}
}

func TestSettlesAnAbortedQueuedCallWithoutSendingItToAReplacementShell(t *testing.T) {
	w, owner := setup(t, nil, "")
	w.call(t, owner, "warm up", nil)
	session := w.stub.Sessions()[0]
	session.set(func(s *stubPtySession) { s.mode = "wait-for-abort" })
	// Dispatch observation distinguishes the tool's queue from cancellation before tool entry.
	var executed atomic.Int64
	if _, err := tools.OnExecute(w.root, func(_ context.Context, _ *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		executed.Add(1)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	runningSignal, abortRunning := userAbort()
	queuedSignal, abortQueued := userAbort()
	defer abortRunning()
	defer abortQueued()
	running := w.async(t, owner, "hang", runningSignal)
	poll(t, "running send", func() bool { return session.Sends() == 2 })
	queued := w.async(t, owner, "never sent", queuedSignal)
	poll(t, "both dispatched", func() bool { return executed.Load() == 2 })
	abortQueued()
	abortRunning()
	result := <-queued
	expectAborted(t, result)
	<-running
	if session.Sends() != 2 || len(w.stub.Sessions()) != 1 || !contains(session.Closed(), "persistent pwsh command aborted") {
		t.Fatal(session.Sends(), len(w.stub.Sessions()), session.Closed())
	}
}

func TestSettlesCancellationDuringTheFirstSpawnAndReleasesQueuedWork(t *testing.T) {
	w, owner := setup(t, nil, "")
	started := make(chan struct{})
	finish := make(chan struct{})
	w.stub.spawnOnce = func(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
		close(started)
		<-finish
		// Go cancellation crosses the deadline's AfterFunc asynchronously;
		// wait for it to reach this spawn (DSH propagates synchronously).
		<-spec.Signal.Done()
		if err := context.Cause(spec.Signal); err != nil {
			return nil, err
		}
		return w.stub.spawn(spec)
	}
	signal, abort := userAbort()
	defer abort()
	cancelled := w.async(t, owner, "never started", signal)
	<-started
	queued := w.async(t, owner, "after cancellation", nil)
	abort()
	close(finish)
	expectAborted(t, <-cancelled)
	expectText(t, <-queued, helloDone)
	if len(w.stub.Sessions()) != 1 {
		t.Fatal(len(w.stub.Sessions()))
	}
}

func TestWaitsForRollbackWhenACancelledSpawnReturnsAShell(t *testing.T) {
	w, owner := setup(t, nil, "")
	started := make(chan struct{})
	finishSpawn := make(chan struct{})
	closing := make(chan struct{})
	finishClose := make(chan struct{})
	session := newStubPtySession("normal")
	var closeOnce sync.Once
	session.closeHook = func(string) {
		closeOnce.Do(func() { close(closing) })
		<-finishClose
	}
	w.stub.spawnOnce = func(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
		close(started)
		<-finishSpawn
		<-spec.Signal.Done() // see TestSettlesCancellationDuringTheFirstSpawnAndReleasesQueuedWork
		return session, nil
	}
	signal, abort := userAbort()
	defer abort()
	var settled atomic.Bool
	cancelled := make(chan tools.ToolExecutionResult, 1)
	go func() {
		result := w.call(t, owner, "never initialized", signal)
		settled.Store(true)
		cancelled <- result
	}()
	<-started
	abort()
	close(finishSpawn)
	<-closing
	time.Sleep(20 * time.Millisecond)
	if settled.Load() || session.Sends() != 0 {
		t.Fatal("settled before rollback", session.Sends())
	}
	close(finishClose)
	result := <-cancelled
	expectAborted(t, result)
	if !contains(session.Closed(), "PTY spawn rolled back") || len(w.terminals.List(owner)) != 0 {
		t.Fatal(session.Closed(), w.terminals.List(owner))
	}
}

func TestPreservesADistinctFailureDuringCancellation(t *testing.T) {
	for _, phase := range []string{"command", "cleanup"} {
		t.Run(phase, func(t *testing.T) {
			w, owner := setup(t, nil, "")
			w.call(t, owner, "warm up", nil)
			signal, abort := userAbort()
			defer abort()
			failure := errors.New(phase + " failed")
			w.spy.startSend = func(coreagent.Agent, terminal.TerminalSessionID, terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
				abort()
				if phase == "cleanup" {
					return nil, errors.New("send failed")
				}
				return nil, failure
			}
			if phase == "cleanup" {
				w.spy.kill = func(coreagent.Agent, terminal.TerminalSessionID, string) (bool, error) { return false, failure }
			}
			result := w.call(t, owner, "fails", signal)
			if !result.IsError || text(result) != "Error: "+phase+" failed" || info(result).Code == "ABORTED" {
				t.Fatalf("%q %+v", text(result), result.Error)
			}
		})
	}
}

func TestKeepsASpawnDeadlineFailureDistinctFromCallerCancellation(t *testing.T) {
	w, owner := setup(t, map[string]any{"backendType": "stub", "timeoutMs": 10}, "")
	w.stub.spawnOnce = func(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
		<-spec.Signal.Done()
		return nil, context.Cause(spec.Signal)
	}
	signal, abort := userAbort()
	defer abort()
	result := w.call(t, owner, "never started", signal)
	if signal.Err() != nil || !result.IsError || !strings.Contains(text(result), "PERSISTENT_PWSH_TIMEOUT") || info(result).Code == "ABORTED" {
		t.Fatalf("%q %+v", text(result), result.Error)
	}
	if len(w.stub.Sessions()) != 0 {
		t.Fatal(len(w.stub.Sessions()))
	}
}

func TestClearsAFailedSpawnWithoutTryingToCloseAnUnpublishedShell(t *testing.T) {
	w, owner := setup(t, nil, "spawn-error")
	if !w.call(t, owner, "pwd", nil).IsError || len(w.stub.Sessions()) != 0 {
		t.Fatal("expected a failed spawn")
	}
}

func TestResetsACachedShellAfterStartSendFails(t *testing.T) {
	w, owner := setup(t, nil, "")
	w.call(t, owner, "warm up", nil)
	w.stub.Sessions()[0].set(func(s *stubPtySession) { s.mode = "send-error" })
	if !w.call(t, owner, "fails", nil).IsError {
		t.Fatal("expected failure")
	}
	if !contains(w.stub.Sessions()[0].Closed(), "persistent pwsh send failed") {
		t.Fatal(w.stub.Sessions()[0].Closed())
	}
	expectText(t, w.call(t, owner, "recovers", nil), helloDone)
	if len(w.stub.Sessions()) != 2 {
		t.Fatal(len(w.stub.Sessions()))
	}
}

type slowBackend struct {
	started chan struct{}
	aborted chan struct{}
}

func (*slowBackend) Type() string { return "slow" }
func (b *slowBackend) Spawn(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	close(b.started)
	<-spec.Signal.Done()
	close(b.aborted)
	return nil, fmt.Errorf("slow PTY spawn aborted: %w", context.Cause(spec.Signal))
}

func TestCancelsAndAwaitsAPendingShellSpawnWhenThePluginIsDisposed(t *testing.T) {
	w := base(t)
	slow := &slowBackend{started: make(chan struct{}), aborted: make(chan struct{})}
	if _, err := w.terminals.RegisterBackend(w.root, slow); err != nil {
		t.Fatal(err)
	}
	w.load(t, map[string]any{"backendType": "slow"})
	owner := w.agent(t, true)
	running := w.async(t, owner, "pwd", nil)
	<-slow.started
	w.fiber.Dispose()
	<-slow.aborted
	if !(<-running).IsError || len(w.terminals.List(owner)) != 0 {
		t.Fatal("expected failure and no sessions")
	}
}

func TestRejectsInvalidConfigAndInvalidCalls(t *testing.T) {
	w, owner := setup(t, map[string]any{}, "")
	_ = w
	// setup() with an empty config uses the `shell` default backend, which is
	// not registered here: the calls below never reach a backend.
	result := w.call(t, nil, "pwd", nil)
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"}) {
		t.Fatalf("%+v", result.Error)
	}
	blank := w.call(t, owner, " ", nil)
	if !strings.Contains(text(blank), "command must be a non-empty string") || !blank.IsError ||
		info(blank) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatalf("%q %+v", text(blank), blank.Error)
	}
	signal, abort := userAbort()
	abort()
	if !w.call(t, owner, "pwd", signal).IsError || len(w.stub.Sessions()) != 0 {
		t.Fatal("pre-aborted call")
	}

	for _, tc := range []struct {
		config  map[string]any
		message string
	}{
		{map[string]any{"backendType": ""}, "backendType must be non-empty"},
		{map[string]any{"timeoutMs": 0}, "timeoutMs must be a positive safe integer"},
		{map[string]any{"maxOutputChars": 0}, "maxOutputChars must be a positive safe integer"},
		{map[string]any{"description": " "}, "description must be non-empty"},
	} {
		fiber, err := w.root.Plugin(&Plugin{}, tc.config)
		if err == nil {
			err = fiber.Error()
		}
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatalf("%v: %v", tc.config, err)
		}
	}
}
