// Port of DSH packages/experimental/hooks-claude-code/tests/bridge.spec.ts: a
// scripted mock MODEL drives the REAL agent loop + REAL bash executor, and the
// REAL `hooks-claude-code` bridge runs REAL shell hook scripts written to a
// temp dir — only the model is mocked.

package hooksclaudecode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

func TestUnmatchedHooksDoNotValidateAMissingDirectory(t *testing.T) {
	// The DSH case spies on `workingDirectory.ensure` and asserts it is never
	// called. Go's owner is a concrete service, so the same claim is observed
	// from the outside: the agent's session directory is deleted, which makes
	// Ensure fail, and a call that no hook matches still succeeds.
	cases := map[string]any{
		"no events": map[string]any{},
		"unmatched matcher": map[string]any{"PreToolUse": []any{map[string]any{
			"matcher": "AnotherTool", "hooks": []any{map[string]any{"type": "command", "command": "exit 1"}},
		}}},
		"empty hook list": map[string]any{"PreToolUse": []any{map[string]any{"hooks": []any{}}}},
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
				func(args json.RawMessage, _ *tools.ToolExecution) ([]llm.ContentBlock, error) {
					ran = true
					return []llm.ContentBlock{llm.TextBlock(string(args))}, nil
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

func TestMatchingHookSurfacesAMissingDirectory(t *testing.T) {
	// The positive control for the case above: when a hook DOES match, the
	// directory failure reaches the call instead of being silently ignored.
	dir := writeHooks(t, configDir(t), map[string]any{"PreToolUse": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": "exit 0"}},
	}}})
	h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
	deleted := filepath.Join(t.TempDir(), "gone")
	if err := os.MkdirAll(deleted, 0o755); err != nil {
		t.Fatal(err)
	}
	handle := h.createHandle("recovery-hooked", deleted)
	if err := os.RemoveAll(deleted); err != nil {
		t.Fatal(err)
	}
	h.registerTool("working_directory", "recover a directory", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ran")}, nil
		})
	result, err := tooltestkit.ExecuteToolFixture(h.root, tools.ToolExecutionInput{
		CallID: "recover", Name: "working_directory", Arguments: []byte(`{}`),
		Agent: handle.Agent, Signal: t.Context(),
	})
	if err != nil {
		t.Fatalf("tool call: %v", err)
	}
	if !result.IsError {
		t.Fatal("the missing directory was not surfaced")
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestUserPromptSubmitHookExit2ClosesABlockedTurnWithoutAStep(t *testing.T) {
	// UserPromptSubmit ignores its malformed matcher field, then exit 2 blocks
	// with the reason on stderr.
	dir := configDir(t)
	block := script(t, dir, "block.sh", "#!/usr/bin/env bash\necho \"prompt denied by policy\" >&2\nexit 2\n")
	writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
		"matcher": "[", "hooks": []any{map[string]any{"type": "command", "command": block}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("should not run")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("a1")
	h.followup(agent, "do something")

	// The prompt was blocked inside its turn before any model step.
	if requests := adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
		t.Fatalf("event types = %v", got)
	}
	invoked, invokedData := hookInvoked(t, agent)
	if invoked.Point != "UserPromptSubmit" || invoked.Dialect != "claude-code" {
		t.Fatalf("invoked = %+v", invoked)
	}
	if invokedData.Has("matcher") {
		t.Fatal("the discarded matcher was recorded")
	}
	if _, ok := invokedData.Get("handlerId"); !ok {
		t.Fatal("hook/invoked has no handlerId")
	}
	result, _ := hookResult(t, agent)
	if result.Decision != "block" || result.Point != "UserPromptSubmit" || result.HandlerID != invoked.HandlerID {
		t.Fatalf("result = %+v", result)
	}
}

func TestUserPromptSubmitHookPrintingAdditionalContextInjectsItForTheModel(t *testing.T) {
	dir := configDir(t)
	contextScript := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"remember: be brief\"}}'\n")
	writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": contextScript}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("a1")
	h.followup(agent, "go")

	// The injected context reached the model and is recorded with the plugin
	// source.
	if text := h.requestText(); !strings.Contains(text, "remember: be brief") {
		t.Fatalf("request does not carry the context: %s", text)
	}
	contexts := bridgeContexts(t, agent)
	if len(contexts) != 1 {
		t.Fatalf("contexts = %+v", contexts)
	}
	if !containsText(contexts[0], "remember: be brief") {
		t.Fatalf("context content = %+v", contexts[0].Content)
	}
}

func TestPreToolUseHookExit2DeniesTheTool(t *testing.T) {
	dir := configDir(t)
	deny := script(t, dir, "deny.sh", "#!/usr/bin/env bash\necho \"danger tool blocked\" >&2\nexit 2\n")
	// Matcher "danger" (literal) selects only the danger tool.
	writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "danger", "hooks": []any{map[string]any{"type": "command", "command": deny}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "danger", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	ran := false
	h.registerTool("danger", "d", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			ran = true
			return []llm.ContentBlock{llm.TextBlock("should not run")}, nil
		})
	agent := h.createAgent("a1")
	h.followup(agent, "use danger")

	if ran {
		t.Fatal("the tool ran despite the deny")
	}
	result := toolResult(t, agent)
	if !messageIsError(result.Message) {
		t.Fatalf("result is not an error: %+v", result.Message)
	}
	if !containsText(result.Message, "danger tool blocked") {
		t.Fatalf("result content = %+v", result.Message.Content)
	}
	if result.Error == nil || result.Error.Name != "HookError" || result.Error.Code != "HOOK_DENIED" {
		t.Fatalf("result error = %+v", result.Error)
	}
	invoked, _ := hookInvoked(t, agent)
	if invoked.Matcher == nil || *invoked.Matcher != "danger" {
		t.Fatalf("invoked matcher = %v", invoked.Matcher)
	}
}

func TestPreToolUseMatcherMissLeavesTheToolAlone(t *testing.T) {
	dir := configDir(t)
	deny := script(t, dir, "deny.sh", "#!/usr/bin/env bash\nexit 2\n")
	// Matcher only targets "danger" — the "safe" tool is untouched.
	writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "danger", "hooks": []any{map[string]any{"type": "command", "command": deny}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "safe", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	ran := false
	h.registerTool("safe", "s", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			ran = true
			return []llm.ContentBlock{llm.TextBlock("ran ok")}, nil
		})
	agent := h.createAgent("a1")
	h.followup(agent, "use safe")

	if !ran {
		t.Fatal("the tool did not run")
	}
	if result := toolResult(t, agent); messageIsError(result.Message) {
		t.Fatalf("result is an error: %+v", result.Message)
	}
}

func TestPostToolUseHookBlockTurnsTheResultIntoAnErrorWithFeedback(t *testing.T) {
	dir := configDir(t)
	block := script(t, dir, "block.sh", "#!/usr/bin/env bash\necho \"output rejected, retry\" >&2\nexit 2\n")
	writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": block}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "echo", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	h.registerTool("echo", "e", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("raw output")}, nil
		})
	agent := h.createAgent("a1")
	h.followup(agent, "go")

	result := toolResult(t, agent)
	// PostToolUse blocks AFTER the tool ran: the result is rewritten to an
	// error with feedback.
	if !messageIsError(result.Message) || !containsText(result.Message, "output rejected, retry") {
		t.Fatalf("result = %+v", result.Message)
	}
	if result.Error == nil || result.Error.Code != "HOOK_BLOCKED" {
		t.Fatalf("result error = %+v", result.Error)
	}
}

func TestPostToolUseHookPrintingAdditionalContextAttachesItAfterTheResult(t *testing.T) {
	dir := configDir(t)
	contextScript := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"note: tool was slow\"}}'\n")
	writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": contextScript}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "echo", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	h.registerTool("echo", "e", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ok")}, nil
		})
	agent := h.createAgent("a1")
	h.followup(agent, "go")

	log := events(agent)
	resultIndex, contextIndex := -1, -1
	for index, event := range log {
		if event.Type == "tool/result" {
			resultIndex = index
		}
		if event.Type == "user/message" {
			message, err := session.DecodeData[llm.Message](event)
			if err == nil && message.Source.Kind == SourceKind {
				contextIndex = index
			}
		}
	}
	if resultIndex < 0 || contextIndex < resultIndex {
		t.Fatalf("context is not after the tool result (result %d, context %d)", resultIndex, contextIndex)
	}
	if !anyContextContains(t, agent, "tool was slow") {
		t.Fatal("the context did not land")
	}
}

func TestPreToolUsePermissionDecisionAskFailsClosedWithoutAnApprovalService(t *testing.T) {
	dir := configDir(t)
	ask := script(t, dir, "ask.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PreToolUse\",\"permissionDecision\":\"ask\",\"permissionDecisionReason\":\"needs approval\"}}'\n")
	writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": ask}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "echo", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	ran := false
	h.registerTool("echo", "e", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			ran = true
			return []llm.ContentBlock{llm.TextBlock("x")}, nil
		})
	agent := h.createAgent("a1")
	h.followup(agent, "go")

	// No approval service is mounted, so `ask` fails closed: the tool does not
	// run and the result is an error.
	if ran {
		t.Fatal("the tool ran despite the ask")
	}
	result := toolResult(t, agent)
	if !messageIsError(result.Message) || !containsText(result.Message, "needs approval") {
		t.Fatalf("result = %+v", result.Message)
	}
}

func TestSessionStartHookInjectsAdditionalContextTheFirstRequestSees(t *testing.T) {
	dir := configDir(t)
	start := script(t, dir, "start.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"additionalContext\":\"project uses tabs\"}}'\n")
	// matcher 'startup' selects the startup source.
	writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
		"matcher": "startup", "hooks": []any{map[string]any{"type": "command", "command": start}},
	}}})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("ok")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("a1")
	// SessionStart fires detached; injection enters the next-step inbox
	// directly and becomes a user/message only after step entry, so
	// synchronize on the pending inbox item before sending.
	waitFor(t, func() bool {
		for _, message := range agent.Inbox().NextStep() {
			if containsText(message, "project uses tabs") {
				return true
			}
		}
		return false
	})
	h.followup(agent, "go")

	if text := h.requestText(); !strings.Contains(text, "project uses tabs") {
		t.Fatalf("request does not carry the context: %s", text)
	}
}

func TestSubagentLifecycleHooksRunOnTheObserveOnlyEdges(t *testing.T) {
	dir := configDir(t)
	// Each hook touches a marker file so we can assert it ran (these events are
	// observe-only — there is no decision to assert, only the side effect).
	startMarker := filepath.Join(dir, "start-ran")
	stopMarker := filepath.Join(dir, "stop-ran")
	startHook := script(t, dir, "start.sh", fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\n", startMarker))
	stopHook := script(t, dir, "stop.sh", fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\n", stopMarker))
	writeHooks(t, dir, map[string]any{
		"SubagentStart": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": startHook}}}},
		"SubagentStop":  []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": stopHook}}}},
	})
	h, fiber := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
	// SubagentStart must run the hook even when no registered child resolves
	// from the notification.
	h.subagentStart(runInfo("run-1", "child-1"))
	h.subagentEnd(runEndInfo("run-1", "child-1"))

	// Both hooks run detached; poll for their marker files rather than a fixed
	// sleep that flakes under load.
	waitFor(t, func() bool { return existsAll(startMarker, stopMarker) })
	// Disposing drains the continuations, so the no-context arm of the
	// SubagentStart continuation executes before the test ends.
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestDisposingTheBridgeAbortsAStillRunningHookAndDrainsToQuiescence(t *testing.T) {
	dir := configDir(t)
	pidFile := filepath.Join(dir, "pid")
	marker := filepath.Join(dir, "started")
	slowHook := script(t, dir, "slow.sh", fmt.Sprintf("#!/usr/bin/env bash\necho $$ > %q\ntouch %q\nsleep 30\n", pidFile, marker))
	writeHooks(t, dir, map[string]any{"SubagentStart": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": slowHook}},
	}}})
	h, fiber := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
	h.root.LoggerService().ClearBuffer()
	h.subagentStart(runInfo("run-1", "child-1"))
	waitFor(t, func() bool { return exists(marker) })
	pid := readPID(t, pidFile)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	// Quiescence, not just promptness: the drain resolves only after the run
	// settled, and the run settles only after the killed process was reaped —
	// so by the time dispose returns, the PID must be GONE. An untracked
	// fire-and-forget regression would leave the process alive and fail this
	// deterministically.
	if processAlive(pid) {
		t.Fatalf("hook process %d is still alive after dispose", pid)
	}
	// The aborted run resolves as a non-blocking error (RunHook never fails),
	// so the drained continuation must NOT have logged a failure.
	for _, message := range h.warnings() {
		if strings.Contains(message, "SubagentStart hook failed") {
			t.Fatalf("the drained continuation logged a failure: %s", message)
		}
	}
}

func TestAMissingConfigFileRegistersNoHooksAndDoesNotCrashTheLoop(t *testing.T) {
	dir := configDir(t) // no hooks.json
	_ = dir
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("fine")))
	h, _ := newHarness(t, t.TempDir(), adapter, harnessOptions{})
	agent := h.createAgent("a1")
	h.followup(agent, "go")
	// The turn ran normally — no hooks, no crash.
	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("model was called %d times", len(requests))
	}
	for _, message := range h.warnings() {
		if strings.Contains(message, "could not load hook config") && !strings.Contains(message, "— no hooks registered") {
			t.Fatalf("unexpected load warning: %s", message)
		}
	}
}

func TestAnInvalidRegexMatcherIsReportedAndRegistersNoHooks(t *testing.T) {
	dir := writeHooks(t, configDir(t), map[string]any{
		"UserPromptSubmit": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "exit 2"}}}},
		"PreToolUse":       []any{map[string]any{"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "exit 2"}}}},
	})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("fine")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("invalid-claude-matcher")
	h.followup(agent, "go")

	if requests := adapter.Requests(); len(requests) != 1 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if len(findEvents(agent, "hook/invoked")) != 0 {
		t.Fatal("a hook was invoked")
	}
	if !h.warned("invalid claude-code regex matcher \"(\" on event \"PreToolUse\"") {
		t.Fatalf("no diagnostic: %v", h.warnings())
	}
}

func TestAnInvalidMatcherOnAnUnsupportedEventDoesNotDisableSupportedHooks(t *testing.T) {
	dir := writeHooks(t, configDir(t), map[string]any{
		"Setup":            []any{map[string]any{"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "exit 0"}}}},
		"UserPromptSubmit": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "exit 2"}}}},
	})
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("should not run")))
	h, _ := newHarness(t, dir, adapter, harnessOptions{})
	agent := h.createAgent("unsupported-claude-matcher")
	h.followup(agent, "go")

	if requests := adapter.Requests(); len(requests) != 0 {
		t.Fatalf("model was called %d times", len(requests))
	}
	if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
		t.Fatalf("event types = %v", got)
	}
	if h.warned("invalid claude-code regex matcher") {
		t.Fatalf("an unsupported event disabled the config: %v", h.warnings())
	}
}

func TestDisposingTheBridgeFiberRemovesItsListeners(t *testing.T) {
	// A BLOCKING UserPromptSubmit hook: if the listener leaked past dispose it
	// would veto the prompt (0 model requests) and log a hook/invoked.
	dir := writeHooks(t, configDir(t), map[string]any{
		"UserPromptSubmit": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "exit 2"}}}},
	})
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

func TestThePluginHasTheNamespaceShapeTheLoaderNeeds(t *testing.T) {
	// Node's postmortem-0001 guard: a plugin WITH `inject` must not collapse to
	// a stray default export. Go's registry row is the port's equivalent: the
	// plugin reports its DSH name, inject list, and config schema, and the row
	// is registered under the DSH package name.
	plugin := &Plugin{}
	if plugin.Name() != "hooks-claude-code" {
		t.Fatalf("name = %q", plugin.Name())
	}
	if !equalStrings(plugin.Inject(), []string{"shell", "agents", "workingDirectory"}) {
		t.Fatalf("inject = %v", plugin.Inject())
	}
	if plugin.ConfigSchema() == nil {
		t.Fatal("no config schema")
	}
	if PackageName != "@deepseek-ai/dsh-hooks-claude-code" {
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
