// Port of DSH packages/experimental/hooks-claude-code/tests/coverage-cases.ts:
// targeted branch coverage for the CC bridge — option arms, warn paths,
// no-agent fallbacks, contextFrom-empty, and the detached-listener error
// handlers. The four `coverage-*.spec.ts` files are the four thin entry points
// that select one slice each.

package hooksclaudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// defineCoverageCases registers one independently schedulable slice of the
// hooks-claude-code coverage matrix.
func defineCoverageCases(t *testing.T, group string) {
	switch group {
	case "config":
		t.Run("config option arms + substitution + skip warning", coverageConfigOptionArms)
		t.Run("empty/no-op outcomes and no-agent paths", coverageNoOpOutcomes)
		t.Run("systemMessage is warned, not surfaced", coverageSystemMessage)
	case "stop":
		t.Run("Stop continuation + subagent inject/catch", coverageStopContinuation)
		t.Run("default reasons + sparse payloads", coverageDefaultReasons)
		t.Run("hook runs in the session cwd, not the server cwd", coverageSessionCwd)
	case "context":
		t.Run("continue:false, context arm, no-cwd", coverageContextArm)
	case "edge-paths":
		t.Run("more default/sparse arms", coverageSparseArms)
		t.Run("schema-bypass apply + unspawnable hook", coverageSchemaBypass)
		t.Run("executor reject + no-open-turn", coverageExecutorReject)
		t.Run("lifecycle error handling", coverageLifecycleErrors)
		t.Run("SessionStart timing is best-effort (no-wait)", coverageSessionStartTiming)
	}
}

// echoResponse / doneResponse are the scripts most cases drive the model with.
func echoCall() agentlooptestkit.ScriptEntry {
	return agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "echo", map[string]any{}, ""))
}

func bashCall() agentlooptestkit.ScriptEntry {
	return agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "Bash", map[string]any{"command": "ls"}, ""))
}

func textResponse(text string) agentlooptestkit.ScriptEntry {
	return agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse(text))
}

// plainTool registers a tool that records whether it ran and returns text.
func plainTool(h *harness, name, text string, ran *atomic.Bool) {
	h.registerTool(name, "t", tools.ParameterSchemaSpec{},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			if ran != nil {
				ran.Store(true)
			}
			return []llm.ContentBlock{llm.TextBlock(text)}, nil
		})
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

// --- config ---

func coverageConfigOptionArms(t *testing.T) {
	t.Run("degrades transcript_path to the empty string even with persistence mounted", func(t *testing.T) {
		dir := configDir(t)
		capture := filepath.Join(dir, "payload")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "capture.sh",
				fmt.Sprintf("#!/usr/bin/env bash\ncat > %q\n", capture))}},
		}}})
		sessionRoot := configDir(t)
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{sessionRoot: &sessionRoot})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("transcript")
		h.followup(agent, "go")
		// The persistence seam exposes no artifact paths, so the field stays ""
		// even with a persistence backend mounted.
		payload := readPayload(t, capture)
		value, present := payload["transcript_path"]
		if !present || value != "" {
			t.Fatalf("transcript_path = %v (present %v)", value, present)
		}
		if payload["hook_event_name"] != "PreToolUse" || payload["tool_name"] != "echo" || payload["tool_use_id"] != "c1" {
			t.Fatalf("payload = %v", payload)
		}
	})

	t.Run("honors pluginRoot + projectDir substitution and warns on a skipped non-command hook", func(t *testing.T) {
		dir := configDir(t)
		marker := filepath.Join(dir, "ran")
		script(t, dir, "h.sh", fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\n", marker))
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{
				map[string]any{"type": "prompt", "prompt": "skipme"},
				map[string]any{"type": "command", "command": "${CLAUDE_PLUGIN_ROOT}/h.sh"},
			},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{
			pluginRoot: stringPointer(dir), projectDir: stringPointer(dir),
		})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !exists(marker) {
			t.Fatal("the substituted command did not run")
		}
		if !h.warned(`hooks-claude-code: skipping unsupported "prompt" hook on PreToolUse (only command hooks run)`) {
			t.Fatalf("no skip warning: %v", h.warnings())
		}
	})

	t.Run("warns and honors updatedInput as a no-op (input rewrite deferred)", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "u.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PreToolUse\",\"permissionDecision\":\"allow\",\"updatedInput\":{\"command\":\"rewritten\"}}}'\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(
			agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "echo", map[string]any{"command": "original"}, "")),
			textResponse("done"),
		)
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var sawArgs map[string]any
		h.registerTool("echo", "e", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
			func(args json.RawMessage, _ *tools.ToolExecution) ([]llm.ContentBlock, error) {
				_ = json.Unmarshal(args, &sawArgs)
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		// updatedInput is NOT honored — the tool ran with the ORIGINAL args.
		if sawArgs["command"] != "original" {
			t.Fatalf("args = %v", sawArgs)
		}
		if !h.warned("updatedInput") {
			t.Fatalf("no updatedInput warning: %v", h.warnings())
		}
	})
}

func coverageNoOpOutcomes(t *testing.T) {
	t.Run("a clean exit-0 hook with no output is a no-op (contextFrom empty → next())", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "noop.sh", "#!/usr/bin/env bash\nexit 0\n")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ran"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		// The prompt proceeded unchanged; no injected context.
		if requests := adapter.Requests(); len(requests) != 1 {
			t.Fatalf("model was called %d times", len(requests))
		}
		if len(bridgeContexts(t, agent)) != 0 {
			t.Fatalf("contexts = %+v", bridgeContexts(t, agent))
		}
	})

	t.Run("a PreToolUse hook fires for a no-agent direct tool call (no session/turn to record into)", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "deny.sh", "#!/usr/bin/env bash\necho \"no\" >&2\nexit 2\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
		ran := false
		h.registerTool("echo", "e", tools.ParameterSchemaSpec{},
			func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				ran = true
				return []llm.ContentBlock{llm.TextBlock("x")}, nil
			})
		result, err := tooltestkit.ExecuteToolFixture(h.root, tools.ToolExecutionInput{
			CallID: "c1", Name: "echo", Arguments: []byte(`{}`), Signal: t.Context(),
		})
		if err != nil {
			t.Fatalf("tool call: %v", err)
		}
		if ran {
			t.Fatal("the tool ran despite the deny")
		}
		if !result.IsError {
			t.Fatal("the result is not an error")
		}
	})

	t.Run("a long stderr is truncated in the hook/result summary", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "long.sh", "#!/usr/bin/env bash\nprintf \"x%.0s\" {1..600} >&2\nexit 2\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result, _ := hookResult(t, agent)
		if result.StderrSummary == nil || !strings.HasSuffix(*result.StderrSummary, "…") {
			t.Fatalf("summary = %v", result.StderrSummary)
		}
		if units := len([]rune(*result.StderrSummary)); units != 501 { // default 500-char cap + ellipsis
			t.Fatalf("summary length = %d", units)
		}
	})

	t.Run("rejects a non-positive or fractional stderrSummaryMaxChars at load", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{})
		want := "hooks-claude-code: stderrSummaryMaxChars must be a positive integer"
		for _, bad := range []float64{0, -5, 1.5} {
			bad := bad
			composition, config := mountComposition(t, harnessOptions{stderrSummaryMaxChars: &bad})
			config["configPath"] = filepath.Join(dir, "hooks.json")
			if _, err := mountErr(composition.root, &Plugin{}, config); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v: got %v", bad, err)
			}
			_ = composition.root.DisposeAll()
		}
		// NaN cannot travel through the Go config JSON round-trip (encoding/json
		// refuses it), so a schema-bypassed apply carries that arm; the rendering
		// is DSH's (see PARITY).
		nan := math.NaN()
		composition, _ := mountComposition(t, harnessOptions{})
		if err := Apply(composition.root, Config{ConfigPath: filepath.Join(dir, "hooks.json"), StderrSummaryMaxChars: &nan}); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Fatalf("NaN: got %v", err)
		}
	})

	t.Run("the stderr summary cap is plugin config (stderrSummaryMaxChars)", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "long.sh", "#!/usr/bin/env bash\nprintf \"x%.0s\" {1..600} >&2\nexit 2\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{stderrSummaryMaxChars: numberPointer(40)})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result, _ := hookResult(t, agent)
		if result.StderrSummary == nil || *result.StderrSummary != strings.Repeat("x", 40)+"…" {
			t.Fatalf("summary = %v", result.StderrSummary)
		}
	})
}

func coverageSystemMessage(t *testing.T) {
	t.Run("a hook emitting a systemMessage is logged as not-yet-surfaced", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "sm.sh", "#!/usr/bin/env bash\necho '{\"systemMessage\":\"heads up\"}'\n")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !h.warned("systemMessage") {
			t.Fatalf("no systemMessage warning: %v", h.warnings())
		}
		// Not surfaced: the systemMessage text never reaches the model request.
		if text := h.requestText(); strings.Contains(text, "heads up") {
			t.Fatalf("the systemMessage leaked into the request: %s", text)
		}
	})
}

// --- stop ---

func coverageStopContinuation(t *testing.T) {
	t.Run("a Stop hook that blocks (exit 2) forces the turn to continue (CC dialect)", func(t *testing.T) {
		dir := configDir(t)
		marker := filepath.Join(dir, "fired")
		hook := script(t, dir, "stop.sh", fmt.Sprintf(
			"#!/usr/bin/env bash\nif [ -e %q ]; then exit 0; fi\ntouch %q\necho \"continue please\" >&2\nexit 2\n", marker, marker))
		writeHooks(t, dir, map[string]any{"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("one"), textResponse("two"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		requests := adapter.Requests()
		if len(requests) != 2 {
			t.Fatalf("model was called %d times", len(requests))
		}
		if text := h.requestText(); !strings.Contains(text, "continue please") {
			t.Fatalf("the steering reason did not reach the model: %s", text)
		}
	})

	t.Run("a Stop hook that blocks with EMPTY stderr still forces continuation", func(t *testing.T) {
		// A blocking Stop hook with no stderr yields `deny` without a reason.
		// The block still forces continuation; the script self-limits to one
		// block to avoid a loop.
		dir := configDir(t)
		marker := filepath.Join(dir, "fired")
		hook := script(t, dir, "stop.sh", fmt.Sprintf(
			"#!/usr/bin/env bash\nif [ -e %q ]; then exit 0; fi\ntouch %q\nexit 2\n", marker, marker))
		writeHooks(t, dir, map[string]any{"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("one"), textResponse("two"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if requests := adapter.Requests(); len(requests) != 2 {
			t.Fatalf("a second model request did not run: %d", len(requests))
		}
		// The steering carried the fallback reason (no stderr to use).
		if text := h.requestText(); !strings.Contains(text, "blocked by Stop hook") {
			t.Fatalf("the fallback reason did not reach the model: %s", text)
		}
	})

	t.Run("SubagentStart additionalContext is injected into a REGISTERED live child", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "sa.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SubagentStart\",\"additionalContext\":\"child guidance\"}}'\n")
		writeHooks(t, dir, map[string]any{"SubagentStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
		child := h.recordingChild("child-x")
		h.subagentStart(runInfo("run-x", "child-x"))
		waitFor(t, func() bool {
			for _, text := range child.injectedTexts() {
				if text == "child guidance" {
					return true
				}
			}
			return false
		})
	})

	t.Run("a throwing SubagentStart/SubagentStop hook run is contained (logged)", func(t *testing.T) {
		// A hook command that does not exist makes RunHook resolve a
		// non-blocking error (not a failure), so the error arm is reached by a
		// child whose inject fails — DSH's `vi.spyOn(agent, 'inject')`.
		dir := configDir(t)
		hook := script(t, dir, "sa.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SubagentStart\",\"additionalContext\":\"x\"}}'\n")
		writeHooks(t, dir, map[string]any{"SubagentStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
		child := h.recordingChild("child-y")
		child.injectErr = errors.New("inject boom")
		h.subagentStart(runInfo("run-y", "child-y"))
		waitFor(t, func() bool { return h.warned("SubagentStart hook failed") })
		if !h.warned("inject boom") {
			t.Fatalf("the failure detail was not logged: %v", h.warnings())
		}
	})
}

func coverageDefaultReasons(t *testing.T) {
	t.Run("PreToolUse deny with EMPTY stderr uses the default reason", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "deny.sh", "#!/usr/bin/env bash\nexit 2\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "x", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !containsText(result.Message, "blocked by PreToolUse hook") {
			t.Fatalf("content = %+v", result.Message.Content)
		}
		if result.Error == nil || result.Error.Name != "HookError" || result.Error.Code != "HOOK_DENIED" {
			t.Fatalf("error = %+v", result.Error)
		}
	})

	t.Run("PostToolUse deny with EMPTY stderr + no context uses the default feedback", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "block.sh", "#!/usr/bin/env bash\nexit 2\n")
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !containsText(result.Message, "blocked by PostToolUse hook") {
			t.Fatalf("content = %+v", result.Message.Content)
		}
		if result.Error == nil || result.Error.Code != "HOOK_BLOCKED" {
			t.Fatalf("error = %+v", result.Error)
		}
		if len(bridgeContexts(t, agent)) != 0 {
			t.Fatalf("a context was injected: %+v", bridgeContexts(t, agent))
		}
	})

	t.Run("SubagentStop with no registered child runs the hook cleanly (fire-and-forget)", func(t *testing.T) {
		// The agents registry has no entry for the id, so the child lookup
		// yields nil and the payload falls back to base(nil) — the observe-only
		// run still executes the hook without crashing.
		dir := configDir(t)
		marker := filepath.Join(dir, "stopran")
		hook := script(t, dir, "stop.sh", fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\n", marker))
		writeHooks(t, dir, map[string]any{"SubagentStop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
		h.subagentEnd(runEndInfo("run-z", "child-z"))
		waitFor(t, func() bool { return exists(marker) })
	})
}

func coverageSessionCwd(t *testing.T) {
	t.Run("runs an agent-scoped hook in the session workspace even when the executor default differs", func(t *testing.T) {
		// The server launch directory and session cwd deliberately differ. The
		// marker proves the bridge passes the session cwd instead of falling
		// back to the executor default.
		serverDir := configDir(t)
		sessionDir := configDir(t)
		writeHooks(t, serverDir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "pwd > where"}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, serverDir, adapter, harnessOptions{shellCwd: &serverDir})
		plainTool(h, "echo", "ok", nil)
		handle := h.createHandle("s1", sessionDir)
		h.followup(handle.Agent, "go")
		marker := filepath.Join(sessionDir, "where")
		if !exists(marker) {
			t.Fatal("the marker did not land in the SESSION dir")
		}
		where, err := os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.TrimSpace(string(where)), realPath(t, sessionDir); got != want {
			t.Fatalf("pwd = %q, want %q", got, want)
		}
		if err := handle.Dispose(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("runs a SubagentStop hook in the CHILD session workspace, not the server cwd", func(t *testing.T) {
		serverDir := configDir(t)
		childDir := configDir(t)
		currentDir := filepath.Join(childDir, "current")
		if err := os.MkdirAll(currentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(currentDir, "stopwhere")
		payloadPath := filepath.Join(currentDir, "stoppayload")
		writeHooks(t, serverDir, map[string]any{"SubagentStop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "cat > stoppayload.tmp; mv stoppayload.tmp stoppayload; pwd > stopwhere"}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter()
		h, _ := newHarness(t, serverDir, adapter, harnessOptions{shellCwd: &serverDir})

		handle := h.createHandle("child-stop-session", childDir)
		info := runInfo("run-stop", string(handle.Agent.ID()))
		// Start is the registry-backed capture edge; end deliberately follows
		// handle disposal, matching continuable Activation settlement.
		h.subagentStart(info)
		if _, err := h.directory.Set(context.Background(), handle.Agent, currentDir); err != nil {
			t.Fatal(err)
		}
		if err := handle.Dispose(); err != nil {
			t.Fatal(err)
		}
		if _, live := h.agents.Get(handle.Agent.ID()); live {
			t.Fatal("the child is still registered")
		}
		h.subagentEnd(subagentRunEnd(info))

		waitFor(t, func() bool { return exists(marker) })
		where, err := os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(where)); got != realPath(t, currentDir) {
			t.Fatalf("pwd = %q", got)
		}
		payload := readPayload(t, payloadPath)
		if payload["cwd"] != h.directory.Get(handle.Agent.Session()) {
			t.Fatalf("payload cwd = %v", payload["cwd"])
		}
		if payload["session_id"] != string(handle.Agent.ID()) {
			t.Fatalf("payload session_id = %v", payload["session_id"])
		}
		if payload["agent_type"] != "general-purpose" || payload["stop_hook_active"] != false {
			t.Fatalf("payload = %v", payload)
		}
	})
}

// --- context ---

func coverageContextArm(t *testing.T) {
	t.Run("a {\"continue\":false} hook is RECORDED as decision \"stop\" but does not halt the run", func(t *testing.T) {
		// The extension points cannot yet honor `continue:false` as a hard halt.
		// The log must still record the stop decision while execution and the
		// turn continue normally.
		dir := configDir(t)
		hook := script(t, dir, "stop.sh", "#!/usr/bin/env bash\necho '{\"continue\":false,\"stopReason\":\"halt\"}'\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		plainTool(h, "echo", "ok", &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result, _ := hookResult(t, agent)
		if result.Decision != "stop" {
			t.Fatalf("decision = %q", result.Decision)
		}
		if !ran.Load() {
			t.Fatal("the tool did not run; the halt was honored")
		}
		end := findEvent(agent, "turn/end")
		if end == nil {
			t.Fatal("no turn/end")
		}
		var data struct {
			Reason struct {
				Kind string `json:"kind"`
			} `json:"reason"`
		}
		if err := end.DecodeData(&data); err != nil {
			t.Fatal(err)
		}
		if data.Reason.Kind != "completed" {
			t.Fatalf("turn end kind = %q", data.Reason.Kind)
		}
	})

	t.Run("a PostToolUse hook that BOTH blocks AND attaches additionalContext", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "b.sh", "#!/usr/bin/env bash\necho '{\"decision\":\"block\",\"reason\":\"bad\",\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"context too\"}}'\n")
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !messageIsError(result.Message) || !containsText(result.Message, "bad") {
			t.Fatalf("result = %+v", result.Message)
		}
		// additionalContext also injected (the block + context arm).
		if !anyContextContains(t, agent, "context too") {
			t.Fatal("the context did not land")
		}
	})

	t.Run("a PreToolUse hook whose hookSpecificOutput names a DIFFERENT event does NOT deny the tool", func(t *testing.T) {
		// The block's hookEventName (UserPromptSubmit) mismatches the firing
		// event (PreToolUse), so its permissionDecision:"deny" is discarded.
		dir := configDir(t)
		hook := script(t, dir, "x.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"permissionDecision\":\"deny\"}}'\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		plainTool(h, "echo", "ok", &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !ran.Load() {
			t.Fatal("the mismatched deny was honored")
		}
	})

	t.Run("defaults CLAUDE_PROJECT_DIR to the session workspace when no projectDir is configured", func(t *testing.T) {
		// A stock CC hook that references $CLAUDE_PROJECT_DIR (shell expansion)
		// must still get the session workspace, not an empty string.
		dir := configDir(t)
		workspace := configDir(t)
		hook := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\nprintf '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"dir=%s\"}}' \"$CLAUDE_PROJECT_DIR\"\n")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ran"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{}) // NB: no projectDir
		handle := h.createHandle("s1", workspace)
		h.followup(handle.Agent, "go")
		if !anyContextContains(t, handle.Agent, "dir="+realPath(t, workspace)) {
			t.Fatalf("contexts = %+v", bridgeContexts(t, handle.Agent))
		}
		if err := handle.Dispose(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a context-only UserPromptSubmit hook DELEGATES so a later listener can still block", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"bridge ctx\"}}'\n")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("should not run"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		// A later listener that blocks every prompt (registered AFTER the
		// bridge).
		if _, err := coreagent.OnPreStep(h.root, func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
		}); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		// The downstream block won: the model was never called, no context was
		// recorded, and the (sole, fully-blocked) prompt closed the turn.
		if requests := adapter.Requests(); len(requests) != 0 {
			t.Fatalf("model was called %d times", len(requests))
		}
		if len(bridgeContexts(t, agent)) != 0 {
			t.Fatal("a context was recorded")
		}
		if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
			t.Fatalf("event types = %v", got)
		}
	})

	t.Run("preserves separate bridge and downstream prompt contexts with framing and metadata", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"from-bridge\"}}'\n")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		if _, err := coreagent.OnPreStep(h.root, func(_ context.Context, payload coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
			rewritten := payload.Messages[0]
			rewritten.Content = []llm.ContentBlock{llm.TextBlock("rewritten-prompt")}
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{
				rewritten,
				llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("from-downstream")}, llm.MessageSource{Kind: "policy"}),
			}}, nil
		}); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		request := h.requestText()
		for _, want := range []string{"from-bridge", "from-downstream", "rewritten-prompt"} {
			if !strings.Contains(request, want) {
				t.Fatalf("the request does not carry %q: %s", want, request)
			}
		}
		// The original prompt was replaced by the downstream rewrite.
		userMessages := findEvents(agent, "user/message")
		if len(userMessages) == 0 {
			t.Fatal("no user/message")
		}
		first, err := sessionDecodeMessage(userMessages[0])
		if err != nil {
			t.Fatal(err)
		}
		if !containsText(first, "rewritten-prompt") {
			t.Fatalf("first user message = %+v", first.Content)
		}
		contexts := contextMessages(t, agent)
		if len(contexts) != 2 || contexts[0].Source.Kind != "policy" || contexts[1].Source.Kind != SourceKind {
			t.Fatalf("contexts = %+v", sourceKinds(contexts))
		}
	})

	t.Run("folds the bridge PostToolUse context onto a downstream canonical value replacement", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"bridge-note\"}}'\n")
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		if _, err := tools.OnPostExecute(h.root, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
			decision := tools.AcceptDecision()
			decision.Content = []llm.ContentBlock{llm.TextBlock("rewritten-result")}
			return decision, nil
		}); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !containsText(result.Message, "rewritten-result") {
			t.Fatalf("result = %+v", result.Message.Content)
		}
		if !anyContextContains(t, agent, "bridge-note") {
			t.Fatal("the bridge context did not land")
		}
	})

	t.Run("keeps bridge and downstream PostToolUse contexts as separate sourced events", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"bridge-note\"}}'\n")
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		if _, err := tools.OnPostExecute(h.root, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
			decision := tools.AcceptDecision()
			decision.AdditionalContexts = []llm.Message{
				llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("downstream-note")}, llm.MessageSource{Kind: "policy"}),
			}
			return decision, nil
		}); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		contexts := contextMessages(t, agent)
		if len(contexts) != 2 || contexts[0].Source.Kind != SourceKind || contexts[1].Source.Kind != "policy" {
			t.Fatalf("contexts = %+v", sourceKinds(contexts))
		}
	})

	t.Run("folds the bridge PostToolUse context onto a downstream listener BLOCK", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "ctx.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"bridge-note\"}}'\n")
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		if _, err := tools.OnPostExecute(h.root, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
			return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("downstream-block")}}, nil
		}); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !messageIsError(result.Message) || !containsText(result.Message, "downstream-block") {
			t.Fatalf("result = %+v", result.Message)
		}
		// The bridge's context still landed (folded onto the block).
		if !anyContextContains(t, agent, "bridge-note") {
			t.Fatal("the bridge context did not land")
		}
	})
}

// --- edge paths ---

func coverageSparseArms(t *testing.T) {
	t.Run("UserPromptSubmit deny with EMPTY stderr uses the default block reason", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "block.sh", "#!/usr/bin/env bash\nexit 2\n")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("no"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
			t.Fatalf("event types = %v", got)
		}
	})

	t.Run("a PreToolUse ask with NO reason omits the reason (false arm)", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "ask.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PreToolUse\",\"permissionDecision\":\"ask\"}}'\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		plainTool(h, "echo", "x", &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		// ask (no reason) degrades to deny with the registry's generic message.
		if ran.Load() {
			t.Fatal("the tool ran despite the ask")
		}
		if !messageIsError(toolResult(t, agent).Message) {
			t.Fatal("the result is not an error")
		}
	})

	t.Run("a recorded clean exit-0 hook with no stderr omits exitCode-extra/stderrSummary fields", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "noop.sh", "#!/usr/bin/env bash\nexit 0\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result, raw := hookResult(t, agent)
		if result.ExitCode == nil || *result.ExitCode != 0 {
			t.Fatalf("exitCode = %v", result.ExitCode)
		}
		if raw.Has("stderrSummary") {
			t.Fatalf("stderrSummary is present: %+v", raw.Keys())
		}
	})
}

func coverageSchemaBypass(t *testing.T) {
	t.Run("a direct apply() (schema bypass) with only configPath runs", func(t *testing.T) {
		dir := configDir(t)
		marker := filepath.Join(dir, "ran")
		script(t, dir, "h.sh", fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\n", marker))
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": filepath.Join(dir, "h.sh")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := mountComposition(t, harnessOptions{})
		// Direct apply with only configPath — bypasses schemastery's defaults,
		// so the bridge must run on the raw minimal config (the per-hook timeout
		// is the protocol lib's reference default, not a config knob).
		if err := Apply(h.root, Config{ConfigPath: filepath.Join(dir, "hooks.json")}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.llm.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
			t.Fatal(err)
		}
		agent, err := h.loop.Create("a1", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		h.followup(agent, "go")
		if !exists(marker) {
			t.Fatal("the hook did not run")
		}
	})

	t.Run("a non-zero non-2 hook exit (e.g. a command-not-found 127) is a non-blocking error", func(t *testing.T) {
		dir := configDir(t)
		// `bash -c` of a missing program exits 127 — a non-blocking error (not
		// 0, not 2 → no decision), so the tool proceeds.
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "/nonexistent/definitely/not/a/command"}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		plainTool(h, "echo", "ok", &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !ran.Load() {
			t.Fatal("the tool did not run")
		}
		result, _ := hookResult(t, agent)
		if result.ExitCode == nil || *result.ExitCode != 127 {
			t.Fatalf("exitCode = %v", result.ExitCode)
		}
	})

	t.Run("a PostToolUse deny with empty stderr + no context uses the default feedback (no context arm)", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "block.sh", "#!/usr/bin/env bash\nexit 2\n")
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !messageIsError(toolResult(t, agent).Message) {
			t.Fatal("the result is not an error")
		}
	})
}

// brokenShell is the spec's rejected-executor stub: Resolve succeeds, Execute
// fails, so RunHook lands on the "executor down" outcome with no exit code.
type brokenShell struct{}

func (brokenShell) SandboxMode() sandbox.SandboxMode { return "" }

func (brokenShell) Resolve(shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return shell.ShellExecSpec{}, nil
}

func (brokenShell) Execute(shell.ShellExecSpec) (shell.ShellExecution, error) {
	return nil, errors.New("executor down")
}

func coverageExecutorReject(t *testing.T) {
	t.Run("when the bash executor REJECTS a hook run, the hook/result omits exitCode", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "h.sh", "#!/usr/bin/env bash\nexit 0\n")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{shell: brokenShell{}})
		plainTool(h, "echo", "ok", nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		_, raw := hookResult(t, agent)
		if raw.Has("exitCode") {
			t.Fatalf("exitCode is present: %+v", raw.Keys())
		}
	})
}

func coverageLifecycleErrors(t *testing.T) {
	t.Run("a throwing SessionStart inject is contained (logged, agent still runs)", func(t *testing.T) {
		dir := configDir(t)
		hook := script(t, dir, "start.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"additionalContext\":\"x\"}}'\n")
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(textResponse("ok")), harnessOptions{})
		// DSH spies on `agent.inject` to throw during creation. Go's creation
		// path builds the real agent, so the arm is reached through the registry
		// announcement with a structural agent whose inject fails — the same
		// containment branch.
		agent := h.recordingChild("a1")
		agent.injectErr = errors.New("inject boom")
		if err := h.agents.Announce(context.Background(), agent, coreagent.SourceStartup); err != nil {
			t.Fatalf("announce: %v", err)
		}
		if !h.warned("SessionStart hook failed") || !h.warned("inject boom") {
			t.Fatalf("the failure was not contained: %v", h.warnings())
		}
	})
}

func coverageSessionStartTiming(t *testing.T) {
	t.Run("does NOT crash or block when the prompt is sent immediately", func(t *testing.T) {
		// Session-start injection is detached, so an immediate prompt need not
		// observe it. Assert only the guaranteed behavior — no crash and a
		// completed turn — without pre-waiting away the race.
		dir := configDir(t)
		hook := script(t, dir, "start.sh", "#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"additionalContext\":\"late ctx\"}}'\n")
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": hook}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		// Send immediately — do NOT wait for the session-start inject.
		h.followup(agent, "go")
		if requests := adapter.Requests(); len(requests) != 1 {
			t.Fatalf("the turn ran %d requests", len(requests))
		}
	})
}
