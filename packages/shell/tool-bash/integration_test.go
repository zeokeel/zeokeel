// Port of DSH packages/shell/tool-bash/tests/integration.spec.ts.
//
// Full-loop integration: a scripted mock model drives the REAL bash tool
// through the agent loop, exercising the same execution paths a live model
// would (tool/call + tool/result session events, the generic `ctx.jobs`
// runtime, agent.inject completion notices, and the nested PTC launch
// directory).

package toolbash

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	tooljobs "github.com/zeokeel/zeokeel/packages/jobs/tool-jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	bashlocal "github.com/zeokeel/zeokeel/packages/shell/bash-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// bashLoop is DSH's `harness(adapter, sessionRoot?, dshHome?)`: the standard
// test dependencies, the real loop, the job runtime, the real bash executor
// and this package.
type bashLoop struct {
	t       *testing.T
	root    cordis.Context
	adapter *agentlooptestkit.MockAdapter
	harness *agentlooptestkit.Harness
	dir     string
}

func newBashLoop(t *testing.T, adapter *agentlooptestkit.MockAdapter, dshHome string) *bashLoop {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	mount(t, root, &jobslocal.Plugin{}, nil)
	mount(t, root, &tooljobs.Plugin{}, nil)
	mount(t, root, subprocesslocal.Plugin{}, nil)
	var envConfig cordis.Value
	if dshHome != "" {
		envConfig = map[string]any{"dshHome": dshHome}
	}
	mount(t, root, &shellenv.Plugin{}, envConfig)
	mount(t, root, &bashlocal.Plugin{}, map[string]any{"timeoutMs": 10_000.0, "graceMs": 200})
	mount(t, root, &Plugin{}, nil)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "dsh-bash-loop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return &bashLoop{t: t, root: root, adapter: adapter, harness: harness, dir: dir}
}

// create is DSH's `ctx.agentLoop.create(id, options, { cwd })`.
func (b *bashLoop) create(id, cwd string) coreagent.Agent {
	b.t.Helper()
	agent, err := b.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: cwd})
	if err != nil {
		b.t.Fatal(err)
	}
	return agent
}

// followup sends one user message and waits for the agent to finish.
func (b *bashLoop) followup(agent coreagent.Agent, text string) {
	b.t.Helper()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		b.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		b.t.Fatalf("agent did not become idle: %v", err)
	}
}

// events is DSH's `agent.session.snapshotEvents()`.
func events(agent coreagent.Agent) []session.SessionEvent {
	return agent.Session().SnapshotEvents(0, -1)
}

// findEvent is DSH's `findEvent(log, type, position)`.
func findEvent(t *testing.T, log []session.SessionEvent, eventType string, last bool) session.SessionEvent {
	t.Helper()
	var found *session.SessionEvent
	for index := range log {
		if log[index].Type != eventType {
			continue
		}
		if !last {
			return log[index]
		}
		found = &log[index]
	}
	if found == nil {
		t.Fatalf("no %s event in the session log", eventType)
	}
	return *found
}

// resultText is DSH's `resultText(event)`: the text blocks of a tool result.
func resultText(t *testing.T, event session.SessionEvent) string {
	t.Helper()
	if event.Type != session.EventToolResult {
		return ""
	}
	data, err := session.DecodeData[session.ToolResultData](event)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{}
	for _, block := range data.Message.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// TestFirstTurnBashReceivesSessionIdentityInAScrubbedNamespace is DSH's
// `first-turn bash receives session identity in a scrubbed DSH_* namespace`.
func TestFirstTurnBashReceivesSessionIdentityInAScrubbedNamespace(t *testing.T) {
	root := t.TempDir()
	dshHome := filepath.Join(root, "dsh-home")
	t.Setenv("DSH_STALE_PARENT", "stale")
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "bash", map[string]any{
			"command":     `printf '%s\n%s\n%s\n%s\n' "$DSH_HOME" "$DSH_SHELL" "$DSH_SESSION_ID" "${DSH_STALE_PARENT-unset}"`,
			"description": "inspect session environment",
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Session environment inspected.")),
	)
	loop := newBashLoop(t, adapter, dshHome)
	agent := loop.create("session-env-id", root)
	loop.followup(agent, "inspect the current session")

	result := findEvent(t, events(agent), session.EventToolResult, false)
	if got, want := resultText(t, result), dshHome+"\n1\nsession-env-id\nunset\n"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

// TestForegroundModelCallsBashSeesTheResultAndReplies is DSH's `foreground:
// model calls bash, sees the result, replies`.
func TestForegroundModelCallsBashSeesTheResultAndReplies(t *testing.T) {
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "bash",
			map[string]any{"command": "echo integration-ok", "description": "test command"}, "Running it.")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("The command printed integration-ok.")),
	)
	loop := newBashLoop(t, adapter, "")
	agent := loop.create("it-fg", t.TempDir())
	loop.followup(agent, "run echo integration-ok")

	log := events(agent)
	call, err := session.DecodeData[session.ToolCallData](findEvent(t, log, session.EventToolCall, false))
	if err != nil {
		t.Fatal(err)
	}
	if call.Name != "bash" {
		t.Fatalf("tool call name = %q", call.Name)
	}
	toolResult, err := session.DecodeData[session.ToolResultData](findEvent(t, log, session.EventToolResult, false))
	if err != nil {
		t.Fatal(err)
	}
	if toolResult.Message.IsError != nil && *toolResult.Message.IsError {
		t.Fatalf("tool result = %+v", toolResult)
	}
	if got := resultText(t, findEvent(t, log, session.EventToolResult, false)); got != "integration-ok\n" {
		t.Fatalf("%q", got)
	}
	// The second model call saw the tool result in its derived history.
	requests := adapter.Requests()
	if len(requests) < 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	toolBlocks := 0
	for _, message := range requests[len(requests)-1].Messages {
		if message.Role != "tool" {
			continue
		}
		toolBlocks++
	}
	if toolBlocks != 1 {
		t.Fatalf("tool messages = %d", toolBlocks)
	}
	final, err := session.DecodeData[session.AssistantMessageData](findEvent(t, log, session.EventAssistantMessage, true))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, block := range final.Message.Content {
		if block.Type == llm.BlockText && strings.Contains(block.Text, "integration-ok") {
			found = true
		}
	}
	if !found {
		t.Fatalf("final assistant message = %+v", final.Message.Content)
	}
}

// TestForegroundNonZeroExitIsReportedInTheResultText is DSH's `foreground:
// non-zero exit is reported in the result text, not as isError`.
func TestForegroundNonZeroExitIsReportedInTheResultText(t *testing.T) {
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "bash",
			map[string]any{"command": "exit 9", "description": "test command"}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("It failed with code 9.")),
	)
	loop := newBashLoop(t, adapter, "")
	agent := loop.create("it-exit", t.TempDir())
	loop.followup(agent, "run exit 9")

	toolResult, err := session.DecodeData[session.ToolResultData](findEvent(t, events(agent), session.EventToolResult, false))
	if err != nil {
		t.Fatal(err)
	}
	if toolResult.Message.IsError != nil && *toolResult.Message.IsError {
		t.Fatalf("tool result = %+v", toolResult)
	}
	if got := resultText(t, findEvent(t, events(agent), session.EventToolResult, false)); !strings.Contains(got, "[exit code: 9]") {
		t.Fatalf("%q", got)
	}
}

// TestBackgroundStartAckThenCompletionWakesTheIdleAgent is DSH's `background:
// start ack → completion wakes the idle agent with the output inline`.
func TestBackgroundStartAckThenCompletionWakesTheIdleAgent(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "release")
	jobIDPattern := regexp.MustCompile(`started background job (bash-[0-9a-f]{16})`)
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("call-1", "bash", map[string]any{
			"command":           fmt.Sprintf(`while [ ! -f %s ]; do sleep 0.02; done; echo bg-ok`, sentinel),
			"description":       "test command",
			"run_in_background": true,
		}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Started it in the background.")),
		agentlooptestkit.ComputeEntry(func(options *llm.GenerateOptions) []llm.StreamChunk {
			// The next model call reads the id from the prior tool result.
			encoded := historyText(options)
			match := jobIDPattern.FindStringSubmatch(encoded)
			if match == nil {
				t.Fatal("model history lacks the started job id")
			}
			return agentlooptestkit.ToolCallResponse("call-2", "job_output", map[string]any{"job_id": match[1]}, "")
		}),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("Background job finished.")),
	)
	loop := newBashLoop(t, adapter, "")
	agent := loop.create("it-bg", dir)
	loop.followup(agent, "run echo bg-ok in the background")

	firstResult := findEvent(t, events(agent), session.EventToolResult, false)
	if data, err := session.DecodeData[session.ToolResultData](firstResult); err != nil {
		t.Fatal(err)
	} else if data.Message.IsError != nil && *data.Message.IsError {
		t.Fatalf("first result = %+v", data)
	}
	match := jobIDPattern.FindStringSubmatch(resultText(t, firstResult))
	if match == nil {
		t.Fatalf("first tool result lacks a job id: %q", resultText(t, firstResult))
	}
	jobID := match[1]
	isNotice := func(event session.SessionEvent) bool {
		if event.Type != session.EventUserMessage {
			return false
		}
		message, err := session.DecodeData[llm.Message](event)
		return err == nil && message.Source.Kind == "tool-jobs"
	}
	for _, event := range events(agent) {
		if isNotice(event) {
			t.Fatal("the completion notice exists before the job settled")
		}
	}
	// Releasing the command now settles it against a provably idle owner. No
	// second user message: the wake alone opens the turn that collects it.
	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	lastResultText := func() string {
		log := events(agent)
		for index := len(log) - 1; index >= 0; index-- {
			if log[index].Type == session.EventToolResult {
				return resultText(t, log[index])
			}
		}
		return ""
	}
	hasNotice := func() bool {
		for _, event := range events(agent) {
			if isNotice(event) {
				return true
			}
		}
		return false
	}
	for !(hasNotice() && strings.Contains(lastResultText(), "[status: completed")) {
		if time.Now().After(deadline) {
			t.Fatalf("condition not met: notice=%v last=%q", hasNotice(), lastResultText())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Give the loop the moment it needs to close the collecting turn.
	idleCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(idleCtx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	// Two turns: the user's, then the one the completion opened by itself.
	turns := 0
	for _, event := range events(agent) {
		if event.Type == "turn/start" {
			turns++
		}
	}
	if turns != 2 {
		t.Fatalf("turn/start events = %d", turns)
	}
	var notice session.SessionEvent
	for _, event := range events(agent) {
		if isNotice(event) {
			notice = event
			break
		}
	}
	message, err := session.DecodeData[llm.Message](notice)
	if err != nil {
		t.Fatal(err)
	}
	noticeText := ""
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			noticeText += block.Text
		}
	}
	if !strings.Contains(noticeText, "background job "+jobID+" (bash: ") {
		t.Fatalf("notice = %q", noticeText)
	}
	if !strings.Contains(noticeText, "finished [status: completed, exit code: 0]. Output:\nbg-ok") {
		t.Fatalf("notice = %q", noticeText)
	}
	if message.Source.Kind != "tool-jobs" || !strings.Contains(string(message.Source.Raw), `"form":"notice"`) {
		t.Fatalf("source = %s", message.Source.Raw)
	}
	readResult, err := session.DecodeData[session.ToolResultData](findEvent(t, events(agent), session.EventToolResult, true))
	if err != nil {
		t.Fatal(err)
	}
	if readResult.Message.IsError != nil && *readResult.Message.IsError {
		t.Fatalf("read result = %+v", readResult)
	}
	// The notice already delivered the output, so the read has nothing new.
	if got, want := resultText(t, findEvent(t, events(agent), session.EventToolResult, true)), "(no new output)\n[status: completed, exit code: 0]"; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

// historyText encodes the request history for the id scrape the DSH spec does
// with `JSON.stringify(options.messages)`.
func historyText(options *llm.GenerateOptions) string {
	encoded, err := json.Marshal(options.Messages)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// --- nested PTC launch directory -----------------------------------------

// bashBindingRuntime is DSH's `BashBindingRuntime`: a runtime whose program
// calls the `tools.bash` binding once and returns its value.
type bashBindingRuntime struct {
	ptcruntime.BasePtcRuntime
	selected string
}

func (*bashBindingRuntime) Language() string  { return "typescript" }
func (*bashBindingRuntime) Isolation() string { return "fixture" }

func (r *bashBindingRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	request.Cwd = r.selected
	timeout := 120_000.0
	request.TimeoutMs = &timeout
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (r *bashBindingRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	for _, namespace := range spec.Bindings {
		if namespace.Global != "tools" {
			continue
		}
		bash, ok := namespace.Functions["bash"]
		if !ok {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("missing bash binding")
		}
		value, err := bash(context.Background(), map[string]any{"command": "pwd", "description": "Print launch directory"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if inspectable, ok := value.(*ptcruntime.PtcInspectableValue); ok {
			value = inspectable.Value
		}
		return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}, Value: value, HasValue: true}, nil
	}
	return ptcruntime.PtcRunResult{}, fmt.Errorf("missing tools namespace")
}

// bashBindingRuntimePlugin provides bashBindingRuntime as `ctx.ptcRuntime`.
type bashBindingRuntimePlugin struct{ runtime *bashBindingRuntime }

func (*bashBindingRuntimePlugin) Name() string { return "BashBindingRuntime" }

func (p *bashBindingRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, ptcruntime.PtcRuntime(p.runtime))
	return err
}

// TestLogsTheRealNestedShellLaunchDirectory is DSH's `logs the real nested
// shell launch directory after the Session changes directories again`.
func TestLogsTheRealNestedShellLaunchDirectory(t *testing.T) {
	root := t.TempDir()
	ws, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(ws, "selected")
	if err := os.Mkdir(selected, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	runtime := &bashBindingRuntime{selected: selected}
	mount(t, ctx, &bashBindingRuntimePlugin{runtime: runtime}, nil)
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &shellenv.Plugin{}, nil)
	mount(t, ctx, &bashlocal.Plugin{}, map[string]any{"timeoutMs": 10_000.0, "graceMs": 200})
	mount(t, ctx, &Plugin{}, nil)
	adapter := agentlooptestkit.NewMockAdapter()
	llmRuntime, _ := cordis.Get(ctx, llm.Key)
	if _, err := llmRuntime.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("nested-shell-current-directory"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: ws})
	if err != nil {
		t.Fatal(err)
	}
	directories, _ := cordis.Get(ctx, workingdirectory.Key)
	if _, err := directories.Set(context.Background(), agent, selected); err != nil {
		t.Fatal(err)
	}
	// DSH mounts `PtcToolRegistry` on the Agent's scoped context, so the
	// program entry is that Agent's own root registry.
	mount(t, agent.Ctx(), &toolregistryptc.Plugin{}, nil)
	result, err := tooltestkit.ExecuteModelToolFixture(ctx, tooltestkit.ModelToolFixtureInput{
		CallID:    "nested-shell-root",
		Agent:     agent,
		Signal:    context.Background(),
		Name:      tools.RunCodeName,
		Arguments: []byte(`{"code":"return await tools.bash({ command: \"pwd\", description: \"Print launch directory\" })","description":"Inspect current directory"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("run_code failed: %+v %s", result.Error, text(result))
	}
	if _, err := directories.Set(context.Background(), agent, ws); err != nil {
		t.Fatal(err)
	}
	dispatch := findEvent(t, events(agent), "tool/ptc-dispatch", false)
	data, err := session.DecodeData[map[string]any](dispatch)
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := data["meta"].(map[string]any)
	if got, _ := meta["cwd"].(string); got != selected {
		t.Fatalf("dispatch meta = %+v", data["meta"])
	}
	content := contentText(t, data["content"])
	if want := selected + "\n"; content != want {
		t.Fatalf("dispatch content = %q want %q", content, want)
	}
	if got := string(agent.Session().Header().Cwd); got != ws {
		t.Fatalf("session cwd = %q", got)
	}
}

// contentText joins the text blocks of a decoded JSON content array.
func contentText(t *testing.T, raw any) string {
	t.Helper()
	blocks, ok := raw.([]any)
	if !ok {
		t.Fatalf("content = %#v", raw)
	}
	out := ""
	for _, block := range blocks {
		member, ok := block.(map[string]any)
		if !ok {
			continue
		}
		if member["type"] == "text" {
			text, _ := member["text"].(string)
			out += text
		}
	}
	return out
}

// unused keeps the projection import live for future cases.
var _ = sessionprojection.Plugin{}

// --- remaining job-path cases ---------------------------------------------

// TestNoJobControllerNeverSpawnsTheProcess is DSH's `never spawns the process
// when tasks.start preflight throws (no orphan, by construction)`: the generic
// registry is composed but no controller serves the agent, so the admission
// fails before the executor runs.
func TestNoJobControllerNeverSpawnsTheProcess(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "spawned")
	e := base(t).withFs(root).withSubprocess().withBash(nil)
	// `jobs-local` without `tool-jobs`: the registry exists, the controller
	// does not.
	mount(t, e.root, &jobslocal.Plugin{}, nil)
	e.toolBash(nil)
	result := e.call(nil, "bash", map[string]any{
		"command":           fmt.Sprintf("touch %s; sleep 60", marker),
		"description":       "test command",
		"run_in_background": true,
	})
	if !result.IsError || !strings.Contains(text(result), "no job controller serves this agent") {
		t.Fatalf("%s %+v", text(result), result.Error)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the process ran even though admission failed")
	}
}

// TestACodedPreparationFailureKeepsItsNameAndCode is DSH's `a coded
// preparation failure keeps its name and code through the job path`.
func TestACodedPreparationFailureKeepsItsNameAndCode(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withJobs().withAgents().withPolicy(nil)
	executor := &recordingSandboxExecutor{execute: func(shell.ShellExecSpec) (shell.ShellExecution, error) {
		return nil, sandbox.NewSandboxUnavailableError(sandbox.ModeWorkspaceWrite, "bwrap: setting up uid map: Permission denied")
	}}
	mount(t, e.root, &shellenv.Plugin{}, nil)
	e.withShell(executor)
	e.toolBash(nil)
	result := e.call(nil, "bash", map[string]any{"command": "true", "description": "test command"})
	if !result.IsError || result.Error == nil || result.Error.Info == nil {
		t.Fatalf("%q %+v", text(result), result.Error)
	}
	if result.Error.Info.Name != "SandboxUnavailableError" || result.Error.Info.Code != "SANDBOX_UNAVAILABLE" {
		t.Fatalf("%+v", result.Error.Info)
	}
	if !strings.Contains(text(result), "Runner failure: bwrap: setting up uid map: Permission denied") {
		t.Fatalf("%q", text(result))
	}
	if listed := e.jobRegistry().List(nil); len(listed) != 0 {
		t.Fatalf("jobs = %+v", listed)
	}
}

// stubbornExecution acknowledges a kill immediately but settles only when the
// test releases it (DSH's `stubborn` handle in `leaves the job listed when its
// process outlives the abort wait`).
type stubbornExecution struct {
	mu     sync.Mutex
	status shell.ShellProcessStatus
	signal string
	done   chan struct{}
	once   sync.Once
}

func newStubbornExecution() *stubbornExecution {
	return &stubbornExecution{status: shell.StatusRunning, done: make(chan struct{})}
}

func (s *stubbornExecution) finish() {
	s.mu.Lock()
	s.status = shell.StatusKilled
	s.signal = "SIGKILL"
	s.mu.Unlock()
	s.once.Do(func() { close(s.done) })
}

func (s *stubbornExecution) Status() shell.ShellProcessStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *stubbornExecution) ExitCode() *int { return nil }

func (s *stubbornExecution) Signal() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signal
}

func (s *stubbornExecution) Done() <-chan struct{} { return s.done }

func (s *stubbornExecution) Sandbox() *shell.ShellSandboxInfo { return nil }

func (s *stubbornExecution) ReadOutput() shell.ShellProcessRead {
	return shell.ShellProcessRead{}
}

func (s *stubbornExecution) Observed() shell.ShellObservedStreams {
	return shell.ShellObservedStreams{Stdout: silentReader{}, Stderr: silentReader{}}
}

// Kill acknowledges the request but takes its time.
func (s *stubbornExecution) Kill() bool { return true }

func (s *stubbornExecution) Result() (shell.ShellRunResult, error) {
	return shell.ShellRunResult{}, fmt.Errorf("foreground projection unused")
}

// TestLeavesTheJobListedWhenItsProcessOutlivesTheAbortWait is DSH's `leaves
// the job listed when its process outlives the abort wait, so a later
// settlement still notifies`.
func TestLeavesTheJobListedWhenItsProcessOutlivesTheAbortWait(t *testing.T) {
	e := base(t).withFs(t.TempDir()).withJobs().withAgents().withPolicy(nil)
	stubborn := newStubbornExecution()
	mount(t, e.root, &shellenv.Plugin{}, nil)
	e.withShell(&recordingSandboxExecutor{execute: func(shell.ShellExecSpec) (shell.ShellExecution, error) {
		return stubborn, nil
	}})
	e.toolBash(nil)
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan tools.ToolExecutionResult, 1)
	var callID string
	go func() {
		done <- e.callSignal(signal, nil, "bash", map[string]any{"command": "sleep 30", "description": "test command", "timeoutMs": 100.0})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if listed := e.jobRegistry().List(nil); len(listed) > 0 {
			callID = string(listed[0].ID)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no job was registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	result := <-done
	if !result.IsError {
		t.Fatalf("result = %+v", result)
	}
	// The kill acknowledged, the process has not settled: the job stays
	// listed and keeps its stopping status.
	job, err := e.jobRegistry().Get(jobs.JobID(callID), nil)
	if err != nil {
		t.Fatalf("the job left the registry although its process is still running: %v", err)
	}
	if job.Status != jobs.StatusStopping {
		t.Fatalf("status = %q", job.Status)
	}
	stubborn.finish()
	deadline = time.Now().Add(10 * time.Second)
	for {
		job, err = e.jobRegistry().Get(jobs.JobID(callID), nil)
		if err == nil && job.Status == jobs.StatusKilled {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the job never settled as killed: %+v", job)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
