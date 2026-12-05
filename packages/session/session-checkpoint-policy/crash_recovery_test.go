// Port of DSH packages/session/session-checkpoint-policy/tests/crash-recovery.e2e.ts
// and its `tests/fixtures/crash-child.ts` (Linux/darwin only; DSH skips win32).
//
// The choreography is the DSH one: a child process boots the real AgentLoop +
// JSONL persistence + this policy, reaches a failpoint (the model request being
// dispatched, or the tool body's external side effect), publishes the failpoint
// by writing a marker file, and is then SIGKILLed mid-write. The parent reads
// the crashed durable log back and balances it the way a resuming reader does:
// `session.InterruptedTurnClosers` supplies the in-memory closers without
// touching the stored events.
//
// Go has no `tsx` loader, so the child is this test binary re-executed with
// `-test.run=TestCrashChildHelper` and the failpoint parameters in the
// environment.

package sessioncheckpointpolicy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionjsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// crashSessionID is the shared Agent and Session identity.
const crashSessionID = session.SessionID("semantic-checkpoint-crash")

// Child failpoint parameters (DSH passes them as argv).
const (
	crashModeEnv   = "ZEOKEEL_CRASH_CHILD_MODE"
	crashRootEnv   = "ZEOKEEL_CRASH_CHILD_ROOT"
	crashMarkerEnv = "ZEOKEEL_CRASH_CHILD_MARKER"
)

// failpoint markers.
const (
	markerRequestDispatched = "request-dispatched"
	markerToolSideEffect    = "tool-side-effect"
)

// TestCrashChildHelper is the child process body: it runs only when the
// failpoint environment is present, and never returns (the parent SIGKILLs it).
func TestCrashChildHelper(t *testing.T) {
	mode := os.Getenv(crashModeEnv)
	if mode == "" {
		t.Skip("crash child helper: not the child process")
	}
	root := os.Getenv(crashRootEnv)
	marker := os.Getenv(crashMarkerEnv)
	if root == "" || marker == "" {
		t.Fatalf("crash child: %s/%s/%s required", crashModeEnv, crashRootEnv, crashMarkerEnv)
	}
	runCrashChild(mode, root, marker)
	// Unreachable: the child blocks until it is killed.
	select {}
}

// blockForever parks the goroutine the way DSH's `waitForCrash` does.
func blockForever() {
	for {
		time.Sleep(time.Hour)
	}
}

// runCrashChild boots the crashing composition (DSH's crash-child.ts).
func runCrashChild(mode, root, marker string) {
	ctx := cordis.Root()
	for _, entry := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{llm.Plugin{}, nil},
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{&coreagent.Plugin{}, nil},
	} {
		if _, err := ctx.Plugin(entry.plugin, entry.config); err != nil {
			panic(err)
		}
	}
	if _, err := ctx.Plugin(&agentloop.Plugin{}, map[string]any{"agents": []any{}}); err != nil {
		panic(err)
	}
	if _, err := ctx.Plugin(sessionjsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}); err != nil {
		panic(err)
	}
	if _, err := ctx.Plugin(&Plugin{}, nil); err != nil {
		panic(err)
	}
	loop, _ := cordis.Get(ctx, agentloop.Key)
	if loop == nil {
		panic("crash child: agentLoop service missing")
	}
	runtime, _ := cordis.Get(ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"crash"}, &crashAdapter{mode: mode, marker: marker}); err != nil {
		panic(err)
	}
	toolsService, _ := cordis.Get(ctx, tools.Key)
	crashTool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, any]{
		Name: "crash_tool", Description: "records an external effect and never returns",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, any]{
			Schema: tools.ValueSchemaSpec{Type: "null"},
			Render: func(map[string]any, any) []llm.ContentBlock { return nil },
		},
		Execute: func(map[string]any, *tools.ToolExecution) (any, error) {
			if err := os.WriteFile(marker, []byte(markerToolSideEffect), 0o644); err != nil {
				return nil, err
			}
			blockForever()
			return nil, nil
		},
	})
	if err != nil {
		panic(err)
	}
	if _, err := toolsService.Register(ctx, crashTool); err != nil {
		panic(err)
	}
	agent, err := loop.Create(crashSessionID, &coreagent.AgentOptions{Provider: "crash", Model: "crash"}, nil)
	if err != nil {
		panic(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("exercise the crash boundary")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		panic(err)
	}
	blockForever()
}

// crashAdapter is DSH's `CrashAdapter`: it publishes the request failpoint and
// hangs, or answers with one tool call for `crash_tool`.
type crashAdapter struct {
	mode   string
	marker string
}

// Stream implements llm.LlmAdapter.
func (a *crashAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		if a.mode == "request" {
			if err := os.WriteFile(a.marker, []byte(markerRequestDispatched), 0o644); err != nil {
				yield(llm.StreamChunk{}, err)
				return
			}
			blockForever()
			return
		}
		for _, chunk := range []llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockToolCall),
			llm.BlockEndChunk(0, llm.ToolCallBlock("crash-call", "crash_tool", "{}")),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
		} {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *crashAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

// crashAt runs the child, waits for its failpoint marker, SIGKILLs it mid-write
// and returns the persistence root.
func crashAt(t *testing.T, mode string) string {
	t.Helper()
	root := t.TempDir()
	marker := root + "/failpoint"
	// Keep the open-before-write window deterministic: readiness is marker
	// content, not path existence.
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	expected := markerRequestDispatched
	if mode == "tool" {
		expected = markerToolSideEffect
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChildHelper$", "-test.timeout=120s")
	cmd.Env = append(os.Environ(),
		crashModeEnv+"="+mode,
		crashRootEnv+"="+root,
		crashMarkerEnv+"="+marker,
	)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	defer func() {
		if !killed {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		content, err := os.ReadFile(marker)
		if err == nil && string(content) == expected {
			break
		}
		if err == nil && !strings.HasPrefix(expected, string(content)) {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("crash child wrote unexpected failpoint %q", content)
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("crash child did not publish failpoint %q", expected)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	killed = true
	state, err := cmd.Process.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if !state.Sys().(interface{ Signaled() bool }).Signaled() {
		t.Fatalf("crash child was not killed by a signal: %+v", state)
	}
	return root
}

// loadCrashLog reads the crashed durable log and balances it the way a resuming
// reader does.
func loadCrashLog(t *testing.T, root string) []session.SessionEvent {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(sessionjsonl.Plugin{}, map[string]any{"root": root, "compression": "none"}); err != nil {
		t.Fatal(err)
	}
	persistence, _ := cordis.Get(ctx, sessionpersistence.Key)
	handle, err := persistence.Open(context.Background(), crashSessionID, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	read, err := handle.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	return append(read.Events, session.InterruptedTurnClosers(read.Events)...)
}

// TestPersistsTheCompleteRequestBeforeModelDispatch is DSH's `persists the
// complete request before model dispatch`.
func TestPersistsTheCompleteRequestBeforeModelDispatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("crash recovery: SIGKILL choreography is POSIX-only (DSH skips win32)")
	}
	root := crashAt(t, "request")
	events := loadCrashLog(t, root)
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	want := []string{
		"agent/inbox/spliced", "turn/start", "agent/inbox/spliced",
		"step/start", "system/message", "user/message", "request/header", "request/context", "step/end", "turn/end",
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("durable event types = %v, want %v", types, want)
	}
	end, err := session.DecodeData[session.TurnEndData](events[len(events)-1])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "interrupted" {
		t.Fatalf("turn/end reason = %+v", end.Reason)
	}
}

// TestPersistsToolIntentAndRepairsTheMissingResult is DSH's `persists tool
// intent before a side effect and repairs its missing result as unknown`.
func TestPersistsToolIntentAndRepairsTheMissingResult(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("crash recovery: SIGKILL choreography is POSIX-only (DSH skips win32)")
	}
	root := crashAt(t, "tool")
	events := loadCrashLog(t, root)
	hasAssistant, hasCall := false, false
	var result *session.SessionEvent
	for index := range events {
		switch events[index].Type {
		case session.EventAssistantMessage:
			hasAssistant = true
		case session.EventToolCall:
			hasCall = true
		case session.EventToolResult:
			result = &events[index]
		}
	}
	if !hasAssistant || !hasCall {
		t.Fatalf("durable log lacks the assistant message or the tool call: %v", events)
	}
	if result == nil {
		t.Fatal("the repaired log has no tool/result")
	}
	data, err := session.DecodeData[session.ToolResultData](*result)
	if err != nil {
		t.Fatal(err)
	}
	if data.Error == nil || data.Error.Name != "ToolOutcomeUnknownError" || data.Error.Code != session.ToolOutcomeUnknown {
		t.Fatalf("tool result error = %+v", data.Error)
	}
	if len(data.Message.Content) == 0 || data.Message.Content[0].Type != llm.BlockText {
		t.Fatalf("tool result content = %+v", data.Message.Content)
	}
	if !strings.Contains(data.Message.Content[0].Text, "Do not retry blindly.") {
		t.Fatalf("tool result text = %q", data.Message.Content[0].Text)
	}
}

var _ = errors.New
