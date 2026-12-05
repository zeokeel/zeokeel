// Port of DSH packages/experimental/hooks-codex/tests/bridge.spec.ts: full-loop
// Codex bridge tests with a mock model, the real loop and bash executor, and
// shell hooks from a temporary config. Covers regex matching, block-only
// decisions, and the five-event subset.

package hookscodex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

func TestUnmatchedHooksDoNotValidateAMissingDirectory(t *testing.T) {
	// The DSH case spies on `workingDirectory.ensure`; Go's owner is a concrete
	// service, so the same claim is observed from the outside: the agent's
	// session directory is deleted (which makes Ensure fail) and a call no hook
	// matches still succeeds.
	cases := map[string]any{
		"no events":         map[string]any{},
		"unmatched matcher": map[string]any{"PreToolUse": []any{map[string]any{"matcher": "AnotherTool", "hooks": []any{map[string]any{"type": "command", "command": "exit 1"}}}}},
		"empty hook list":   map[string]any{"PreToolUse": []any{map[string]any{"hooks": []any{}}}},
	}
	for name, hooks := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeHooks(t, configDir(t), hooks)
			h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
			deleted := filepath.Join(t.TempDir(), "gone")
			if err := os.MkdirAll(deleted, 0o755); err != nil {
				t.Fatal(err)
			}
			handle := h.createHandle("recovery", deleted)
			if err := os.RemoveAll(deleted); err != nil {
				t.Fatal(err)
			}
			ran := false
			h.registerTool("working_directory", "recover a directory",
				tools.ParameterSchemaSpec{tools.Prop("cd", tools.ValueSchemaSpec{Type: "string", Required: true})},
				func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
					ran = true
					return []llm.ContentBlock{llm.TextBlock("ok")}, nil
				})
			result, err := tooltestkit.ExecuteToolFixture(h.root, tools.ToolExecutionInput{
				CallID: "recover", Name: "working_directory", Arguments: []byte(`{"cd":"x"}`),
				Agent: handle.Agent, Signal: t.Context(),
			})
			if err != nil {
				t.Fatalf("tool call: %v", err)
			}
			if result.IsError {
				t.Fatalf("the call failed, so a hook validated the directory: %+v", result)
			}
			if !ran {
				t.Fatal("the tool did not run")
			}
			if err := handle.Dispose(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAwaitsARegistryAnnouncedResumeHookWithoutACreationSignal(t *testing.T) {
	dir := configDir(t)
	hook := script(t, dir, "resume.sh", "#!/usr/bin/env bash\necho \"resumed context\"\n")
	writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
		"matcher": "resume", "hooks": []any{map[string]any{"type": "command", "command": hook}},
	}}})
	h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
	agent := h.recordingChild("registry-resume")
	if err := h.agents.Announce(t.Context(), agent, coreagent.SourceResume); err != nil {
		t.Fatal(err)
	}
	// Codex feeds a clean hook's PLAIN stdout as additionalContext.
	if texts := agent.injectedTexts(); len(texts) != 1 || texts[0] != "resumed context" {
		t.Fatalf("injected = %v", texts)
	}
}

func TestPreToolUseHookExit2DeniesAToolTheRegexMatcherMatches(t *testing.T) {
	dir := configDir(t)
	deny := script(t, dir, "deny.sh", "#!/usr/bin/env bash\necho \"codex blocked it\" >&2\nexit 2\n")
	// Codex regex matcher: "Bash" is /Bash/ — matches the tool name "Bash".
	writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": deny}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "Bash", map[string]any{"command": "ls"}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	var ran atomic.Bool
	h.registerTool("Bash", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			ran.Store(true)
			return []llm.ContentBlock{llm.TextBlock("no")}, nil
		})
	agent := h.createAgent("a1")
	h.followup(agent, "run ls")

	if ran.Load() {
		t.Fatal("the tool ran despite the deny")
	}
	result := toolResult(t, agent)
	if !messageIsError(result.Message) || !containsText(result.Message, "codex blocked it") {
		t.Fatalf("result = %+v", result.Message)
	}
	invoked, _ := hookInvoked(t, agent)
	if invoked.Dialect != "codex" || invoked.Point != "PreToolUse" {
		t.Fatalf("invoked = %+v", invoked)
	}
}

func TestStopHookExit2ForcesTheTurnToContinueWithTheReason(t *testing.T) {
	dir := configDir(t)
	// Stop ignores its malformed matcher field. Block once with a marker; until
	// the loop guard lands, an always-blocking hook would never finish.
	marker := filepath.Join(dir, "fired")
	hook := script(t, dir, "cont.sh", fmt.Sprintf(
		"#!/usr/bin/env bash\nif [ -e %q ]; then exit 0; fi\ntouch %q\necho \"keep going: address the goal\" >&2\nexit 2\n", marker, marker))
	writeHooks(t, dir, map[string]any{"Stop": []any{map[string]any{
		"matcher": "[", "hooks": []any{map[string]any{"type": "command", "command": hook}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("first answer")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("second answer after goal")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("a1")
	h.followup(agent, "go")

	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if text := h.requestText(); !strings.Contains(text, "keep going: address the goal") {
		t.Fatalf("the reason did not reach the model: %s", text)
	}
}

func TestTurnCancellationAbortsAndReapsARunningUserPromptSubmitHook(t *testing.T) {
	dir := configDir(t)
	pidFile := filepath.Join(dir, "pid")
	marker := filepath.Join(dir, "started")
	slow := script(t, dir, "slow-prompt.sh", fmt.Sprintf(
		"#!/usr/bin/env bash\necho $$ > %q\ntouch %q\nsleep 30\n", pidFile, marker))
	writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": slow}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("cancel-prompt-hook")
	if err := agent.Followup(userMessage("cancel the hook")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return exists(marker) })
	pid := readPID(t, pidFile)

	if err := agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(agent)

	if processAlive(pid) {
		t.Fatalf("hook process %d survived the turn cancellation", pid)
	}
	if requests := adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
		t.Fatalf("event types = %v", got)
	}
}

func TestOnlyTheFiveBridgeSupportedEventsAreHonored(t *testing.T) {
	dir := configDir(t)
	hook := script(t, dir, "x.sh", "#!/usr/bin/env bash\nexit 2\n")
	writeHooks(t, dir, map[string]any{"SubagentStop": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": hook}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("fine")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("a1")
	h.followup(agent, "go")
	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if len(findEvents(agent, "hook/invoked")) != 0 {
		t.Fatal("an unsupported event ran a hook")
	}
}

func TestAMissingConfigRegistersNoHooksAndDoesNotCrash(t *testing.T) {
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	h, _ := newHarness(t, configDir(t), adapter, harnessOptions{})
	agent := h.createAgent("a1")
	h.followup(agent, "go")
	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("model was called %d times", len(requests))
	}
}

func TestAnInvalidRegexMatcherIsReportedAndRegistersNoHooks(t *testing.T) {
	dir := writeHooks(t, configDir(t), map[string]any{
		"UserPromptSubmit": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "exit 2"}}}},
		"PreToolUse":       []any{map[string]any{"matcher": "[", "hooks": []any{map[string]any{"type": "command", "command": "exit 2"}}}},
	})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("invalid-codex-matcher")
	h.followup(agent, "go")

	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if len(findEvents(agent, "hook/invoked")) != 0 {
		t.Fatal("a hook was invoked")
	}
	if !h.warned(`invalid codex regex matcher "[" on event "PreToolUse"`) {
		t.Fatalf("no diagnostic: %v", h.warnings())
	}
}

func TestDisposingTheBridgeFiberRemovesItsListeners(t *testing.T) {
	dir := configDir(t)
	// A leaked listener would let this blocking hook veto the prompt and log an
	// invocation.
	deny := script(t, dir, "deny.sh", "#!/usr/bin/env bash\nexit 2\n")
	writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": deny}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	h, fiber := newHarness(t, dir, adapter, harnessOptions{})
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	agent := h.createAgent("a1")
	h.followup(agent, "go")
	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("model was called %d times; the listener is still installed", len(requests))
	}
	if len(findEvents(agent, "hook/invoked")) != 0 {
		t.Fatal("a hook ran after dispose")
	}
}

func TestDisposingTheBridgeAbortsAStillRunningSessionStartHookAndDrains(t *testing.T) {
	dir := configDir(t)
	pidFile := filepath.Join(dir, "pid")
	marker := filepath.Join(dir, "started")
	// Record the PID and marker before sleeping past the suite timeout. Disposal
	// must abort the tracked process through `runPoint`, not await its natural
	// exit.
	slow := script(t, dir, "slow.sh", fmt.Sprintf(
		"#!/usr/bin/env bash\necho $$ > %q\ntouch %q\nsleep 30\n", pidFile, marker))
	writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": slow}},
	}}})
	h, fiber := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
	h.root.LoggerService().ClearBuffer()
	// Creation awaits the SessionStart hook (the listener is serial); the hook
	// process signals when it is genuinely mid-run.
	created := make(chan coreagent.Agent, 1)
	go func() {
		agent, err := h.loop.Create("a1", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
		if err == nil {
			created <- agent
		}
		close(created)
	}()
	waitFor(t, func() bool { return exists(marker) })
	pid := readPID(t, pidFile)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	<-created
	// The aborted hook must be reaped before bridge disposal resolves.
	if processAlive(pid) {
		t.Fatalf("hook process %d is still alive after dispose", pid)
	}
	for _, message := range h.warnings() {
		if strings.Contains(message, "SessionStart hook failed") {
			t.Fatalf("the drained continuation logged a failure: %s", message)
		}
	}
}

func TestThePluginHasTheNamespaceShapeTheLoaderNeeds(t *testing.T) {
	plugin := &Plugin{}
	if plugin.Name() != "hooks-codex" {
		t.Fatalf("name = %q", plugin.Name())
	}
	if !equalStrings(plugin.Inject(), []string{"shell", "agents", "workingDirectory"}) {
		t.Fatalf("inject = %v", plugin.Inject())
	}
	if plugin.ConfigSchema() == nil {
		t.Fatal("no config schema")
	}
	if PackageName != "@deepseek-ai/dsh-hooks-codex" {
		t.Fatalf("package name = %q", PackageName)
	}
}

// --- Go-only test helpers ---

// equalStrings compares two string slices.
func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// warnings returns this composition's warn records.
func (h *harness) warnings() []string {
	var messages []string
	for _, record := range h.root.LoggerService().Records() {
		if record.Level == 1 { // cordis.LogWarn
			messages = append(messages, record.Message)
		}
	}
	return messages
}

// warned reports whether one warning contains text.
func (h *harness) warned(text string) bool {
	for _, message := range h.warnings() {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// exists reports whether path exists.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// existsAll reports whether every path exists.
func existsAll(paths ...string) bool {
	for _, path := range paths {
		if !exists(path) {
			return false
		}
	}
	return true
}

// readPID reads a PID file written by a hook script.
func readPID(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid := 0
	if _, err := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &pid); err != nil {
		t.Fatalf("bad pid file %q: %v", raw, err)
	}
	return pid
}

// readPayload decodes the JSON a capture hook wrote.
func readPayload(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return payload
}
