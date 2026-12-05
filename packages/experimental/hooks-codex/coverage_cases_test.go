// Port of DSH packages/experimental/hooks-codex/tests/coverage-cases.ts: the
// Codex bridge's coverage matrix, registered in independently schedulable
// groups. The three `coverage-*.spec.ts` files are the thin entry points that
// select their groups.

package hookscodex

import (
	"context"
	"encoding/json"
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

// defineCoverageCases registers the selected slices of the Codex coverage
// matrix (DSH `defineCoverageCases(groups)`).
func defineCoverageCases(t *testing.T, groups ...string) {
	selected := map[string]bool{}
	for _, group := range groups {
		selected[group] = true
	}
	if selected["prompt"] {
		t.Run("prompt decision mapping", coveragePrompt)
	}
	if selected["post-tool"] {
		t.Run("post-tool and session context mapping", coveragePostTool)
	}
	if selected["result-shape"] {
		t.Run("hook result shape and configuration", coverageResultShape)
	}
	if selected["edge-paths"] {
		t.Run("matching and no-agent edge paths", coverageEdgePaths)
	}
	if selected["payload"] {
		t.Run("continuation, payload, and cwd mapping", coveragePayload)
	}
}

// echoCall / bashCall / textResponse are the scripts most cases drive the model
// with.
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

// bashTool registers the `Bash` tool the Codex payloads model.
func bashTool(h *harness, ran *atomic.Bool) {
	h.registerTool("Bash", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
		func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			if ran != nil {
				ran.Store(true)
			}
			return []llm.ContentBlock{llm.TextBlock("ok")}, nil
		})
}

// --- prompt ---

func coveragePrompt(t *testing.T) {
	t.Run("degrades transcript_path to null even with persistence mounted", func(t *testing.T) {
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
		// The persistence seam exposes no artifact paths, so the field stays
		// null even with a persistence backend mounted.
		payload := readPayload(t, capture)
		value, present := payload["transcript_path"]
		if !present || value != nil {
			t.Fatalf("transcript_path = %v (present %v)", value, present)
		}
		if payload["permission_mode"] != "default" || payload["model"] != "test-model" || payload["hook_event_name"] != "PreToolUse" {
			t.Fatalf("payload = %v", payload)
		}
		if payload["turn_id"] != "0" && payload["turn_id"] != "1" {
			t.Fatalf("turn_id = %v", payload["turn_id"])
		}
	})

	t.Run("UserPromptSubmit block (exit 2) closes a blocked turn without a step", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "b.sh", "#!/usr/bin/env bash\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("no"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if requests := adapter.Requests(); len(requests) != 0 {
			t.Fatalf("model was called %d times", len(requests))
		}
		if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
			t.Fatalf("event types = %v", got)
		}
	})

	t.Run("UserPromptSubmit additionalContext is injected; a no-op hook proceeds", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "c.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"ctx-x\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if text := h.requestText(); !strings.Contains(text, "ctx-x") {
			t.Fatalf("the context did not reach the model: %s", text)
		}
	})

	t.Run("a context-only UserPromptSubmit hook DELEGATES so a later listener can still block", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "c.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"bridge ctx\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("should not run"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		if _, err := coreagent.OnPreStep(h.root, rejectEveryPrompt); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if requests := adapter.Requests(); len(requests) != 0 {
			t.Fatalf("model was called %d times", len(requests))
		}
		if len(findEvents(agent, "user/message")) != 0 {
			t.Fatal("a user message was recorded")
		}
		if got := turnEventTypes(agent); !equalStrings(got, []string{"turn/start", "hook/invoked", "hook/result", "turn/end"}) {
			t.Fatalf("event types = %v", got)
		}
	})

	t.Run("preserves separate bridge and downstream prompt contexts", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "c.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"UserPromptSubmit\",\"additionalContext\":\"from-bridge\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		if _, err := coreagent.OnPreStep(h.root, rewriteAndAddPolicyContext); err != nil {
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
		contexts := contextMessages(t, agent)
		if len(contexts) != 2 || contexts[0].Source.Kind != "policy" || contexts[1].Source.Kind != SourceKind {
			t.Fatalf("contexts = %+v", sourceKinds(contexts))
		}
	})
}

// --- post-tool ---

func coveragePostTool(t *testing.T) {
	t.Run("folds the bridge PostToolUse context onto a downstream canonical value replacement", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "pc.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"bridge-note\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		if _, err := tools.OnPostExecute(h.root, acceptRewritten); err != nil {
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
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "pc.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"bridge-note\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		if _, err := tools.OnPostExecute(h.root, acceptWithPolicyContext); err != nil {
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
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "pc.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"bridge-note\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(echoCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		plainTool(h, "echo", "ok", nil)
		if _, err := tools.OnPostExecute(h.root, blockEveryResult); err != nil {
			t.Fatal(err)
		}
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !messageIsError(result.Message) || !containsText(result.Message, "downstream-block") {
			t.Fatalf("result = %+v", result.Message)
		}
		if !anyContextContains(t, agent, "bridge-note") {
			t.Fatal("the bridge context did not land")
		}
	})

	t.Run("SessionStart additionalContext is injected for the first request", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "s.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"additionalContext\":\"start-ctx\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		waitFor(t, func() bool {
			for _, message := range agent.Inbox().NextStep() {
				if containsText(message, "start-ctx") {
					return true
				}
			}
			return false
		})
		h.followup(agent, "go")
		if text := h.requestText(); !strings.Contains(text, "start-ctx") {
			t.Fatalf("the context did not reach the first request: %s", text)
		}
	})

	t.Run("PostToolUse block (exit 2) becomes error feedback with the default reason", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "p.sh", "#!/usr/bin/env bash\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		bashTool(h, nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !messageIsError(result.Message) || !containsText(result.Message, "blocked by PostToolUse hook") {
			t.Fatalf("result = %+v", result.Message)
		}
		if result.Error == nil || result.Error.Name != "HookError" || result.Error.Code != "HOOK_BLOCKED" {
			t.Fatalf("error = %+v", result.Error)
		}
	})

	t.Run("PostToolUse additionalContext (clean exit) is attached after the result", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "pc.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"post-ctx\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		bashTool(h, nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !anyContextContains(t, agent, "post-ctx") {
			t.Fatal("the context did not land")
		}
	})
}

// --- result shape ---

func coverageResultShape(t *testing.T) {
	t.Run("PreToolUse for a tool call WITHOUT a command arg passes an empty command", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "pre.sh", "#!/usr/bin/env bash\ncat >/dev/null\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(
			agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "Bash", map[string]any{}, "")),
			textResponse("done"),
		)
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		plainTool(h, "Bash", "ok", &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !ran.Load() {
			t.Fatal("a clean-exit hook must allow the call")
		}
	})

	t.Run("a clean exit-0 hook records exitCode 0 and omits stderrSummary", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "n.sh", "#!/usr/bin/env bash\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		bashTool(h, nil)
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

	t.Run("a long stderr is truncated in the hook/result summary", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "l.sh", "#!/usr/bin/env bash\nprintf \"x%.0s\" {1..600} >&2\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		bashTool(h, nil)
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
		want := "hooks-codex: stderrSummaryMaxChars must be a positive integer"
		for _, bad := range []float64{0, -5, 1.5} {
			bad := bad
			composition, config := mountComposition(t, harnessOptions{stderrSummaryMaxChars: &bad})
			config["configPath"] = filepath.Join(dir, "hooks.json")
			if _, err := mountErr(composition.root, &Plugin{}, config); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v: got %v", bad, err)
			}
			_ = composition.root.DisposeAll()
		}
		// NaN cannot travel through the Go config JSON round-trip, so a
		// schema-bypassed apply carries that arm (see PARITY).
		nan := math.NaN()
		composition, _ := mountComposition(t, harnessOptions{})
		if err := Apply(composition.root, Config{ConfigPath: filepath.Join(dir, "hooks.json"), StderrSummaryMaxChars: &nan}); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Fatalf("NaN: got %v", err)
		}
	})

	t.Run("the stderr summary cap is plugin config (stderrSummaryMaxChars)", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "l.sh", "#!/usr/bin/env bash\nprintf \"x%.0s\" {1..600} >&2\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{stderrSummaryMaxChars: numberPointer(40)})
		bashTool(h, nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result, _ := hookResult(t, agent)
		if result.StderrSummary == nil || *result.StderrSummary != strings.Repeat("x", 40)+"…" {
			t.Fatalf("summary = %v", result.StderrSummary)
		}
	})

	t.Run("warns on a skipped async hook and a direct apply() (schema bypass) runs", func(t *testing.T) {
		dir := configDir(t)
		marker := filepath.Join(dir, "ran")
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{
				map[string]any{"type": "command", "command": "bg.sh", "async": true}, // skipped → warn
				map[string]any{"type": "command", "command": script(t, dir, "h.sh", fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\n", marker))},
			},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := mountComposition(t, harnessOptions{})
		// Direct apply (schema bypass) exercises the `model ?? ''` fallback.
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
			t.Fatal("the command hook did not run")
		}
		if !h.warned("async hook") {
			t.Fatalf("no async warning: %v", h.warnings())
		}
	})

	t.Run("a no-op clean hook proceeds (contextFrom empty → next)", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "n.sh", "#!/usr/bin/env bash\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		bashTool(h, &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !ran.Load() {
			t.Fatal("the tool did not run")
		}
	})

	t.Run("SessionStart with no additionalContext is a no-op (contextFrom empty)", func(t *testing.T) {
		dir := configDir(t)
		// The hook touches a marker so the case waits for it to ACTUALLY FINISH
		// before asserting absence.
		marker := filepath.Join(dir, "ss-ran")
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "s.sh",
				fmt.Sprintf("#!/usr/bin/env bash\ntouch %q\nexit 0\n", marker))}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		waitFor(t, func() bool { return exists(marker) })
		h.followup(agent, "go")
		if len(contextMessages(t, agent)) != 0 {
			t.Fatalf("a context was injected: %+v", sourceKinds(contextMessages(t, agent)))
		}
	})

	t.Run("a throwing SessionStart inject is contained (logged)", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "s.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"additionalContext\":\"x\"}}'\n")}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(textResponse("ok")), harnessOptions{})
		agent := h.recordingChild("a1")
		agent.injectErr = fmt.Errorf("inject boom")
		if err := h.agents.Announce(t.Context(), agent, coreagent.SourceStartup); err != nil {
			t.Fatalf("announce: %v", err)
		}
		if !h.warned("SessionStart hook failed") {
			t.Fatalf("the failure was not contained: %v", h.warnings())
		}
	})
}

// --- edge paths ---

func coverageEdgePaths(t *testing.T) {
	t.Run("a clean PreToolUse with no decision allows the tool", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "ok.sh", "#!/usr/bin/env bash\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		bashTool(h, &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !ran.Load() {
			t.Fatal("the tool did not run")
		}
	})

	t.Run("a non-matching regex matcher skips the hook", func(t *testing.T) {
		dir := configDir(t)
		// /^Edit$/ does not match the tool name "Bash" → the group is skipped.
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"matcher": "^Edit$", "hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "deny.sh", "#!/usr/bin/env bash\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		bashTool(h, &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !ran.Load() {
			t.Fatal("the tool did not run")
		}
		if len(findEvents(agent, "hook/invoked")) != 0 {
			t.Fatal("the hook was invoked")
		}
	})

	t.Run("a {\"continue\":false} hook is RECORDED as stop but does not halt the run", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "s.sh",
				"#!/usr/bin/env bash\necho '{\"continue\":false,\"stopReason\":\"halt\"}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		bashTool(h, &ran)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result, _ := hookResult(t, agent)
		if result.Decision != "stop" {
			t.Fatalf("decision = %q", result.Decision)
		}
		if !ran.Load() {
			t.Fatal("the tool did not run; the halt was honored")
		}
	})

	t.Run("PreToolUse deny with EMPTY stderr uses the default reason", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "d.sh", "#!/usr/bin/env bash\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		bashTool(h, nil)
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

	t.Run("PostToolUse block AND additionalContext are surfaced together", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "bc.sh",
				"#!/usr/bin/env bash\necho '{\"decision\":\"block\",\"reason\":\"bad\",\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"ctx too\"}}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		bashTool(h, nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		result := toolResult(t, agent)
		if !messageIsError(result.Message) || !containsText(result.Message, "bad") {
			t.Fatalf("result = %+v", result.Message)
		}
		if !anyContextContains(t, agent, "ctx too") {
			t.Fatal("the context did not land")
		}
	})

	t.Run("commandOf reads a non-string command arg as an empty command", func(t *testing.T) {
		dir := configDir(t)
		// The tool-call arguments carry `command` as a NUMBER, so commandOf's
		// string check fails and the payload's tool_input.command is "".
		capture := filepath.Join(dir, "payload")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "cap.sh",
				fmt.Sprintf("#!/usr/bin/env bash\ncat > %q\nexit 0\n", capture))}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(
			agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "Bash", map[string]any{"command": 7}, "")),
			textResponse("done"),
		)
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		h.registerTool("Bash", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "number"})},
			func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		payload := readPayload(t, capture)
		toolInput, ok := payload["tool_input"].(map[string]any)
		if !ok || toolInput["command"] != "" {
			t.Fatalf("tool_input = %v", payload["tool_input"])
		}
	})

	t.Run("a no-agent direct PreToolUse run uses process.cwd() and turn 0", func(t *testing.T) {
		dir := configDir(t)
		capture := filepath.Join(dir, "payload")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "cap.sh",
				fmt.Sprintf("#!/usr/bin/env bash\ncat > %q\necho \"denied\" >&2\nexit 2\n", capture))}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
		ran := false
		h.registerTool("Bash", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
			func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				ran = true
				return []llm.ContentBlock{llm.TextBlock("x")}, nil
			})
		result, err := tooltestkit.ExecuteToolFixture(h.root, tools.ToolExecutionInput{
			CallID: "c1", Name: "Bash", Arguments: []byte(`{"command":"x"}`), Signal: t.Context(),
		})
		if err != nil {
			t.Fatalf("tool call: %v", err)
		}
		if ran || !result.IsError {
			t.Fatalf("agent-less call: ran=%v isError=%v", ran, result.IsError)
		}
		payload := readPayload(t, capture)
		if payload["turn_id"] != "0" {
			t.Fatalf("turn_id = %v", payload["turn_id"])
		}
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if payload["cwd"] != cwd {
			t.Fatalf("cwd = %v, want %v", payload["cwd"], cwd)
		}
	})

	t.Run("a no-agent direct PostToolUse run attaches context with no session to record", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PostToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "pc.sh",
				"#!/usr/bin/env bash\necho '{\"hookSpecificOutput\":{\"hookEventName\":\"PostToolUse\",\"additionalContext\":\"x\"}}'\n")}},
		}}})
		h, _ := newHarness(t, dir, agentlooptestkit.NewMockAdapter(), harnessOptions{})
		h.registerTool("Bash", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
			func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
		result, err := tooltestkit.ExecuteToolFixture(h.root, tools.ToolExecutionInput{
			CallID: "c1", Name: "Bash", Arguments: []byte(`{"command":"x"}`), Signal: t.Context(),
		})
		if err != nil {
			t.Fatalf("tool call: %v", err)
		}
		if result.IsError {
			t.Fatalf("the call failed: %+v", result)
		}
		if len(result.AdditionalContexts) != 1 || !containsText(result.AdditionalContexts[0], "x") {
			t.Fatalf("contexts = %+v", result.AdditionalContexts)
		}
	})

	t.Run("when the bash executor REJECTS, the hook/result omits exitCode", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "h.sh", "#!/usr/bin/env bash\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{shell: brokenShell{}})
		bashTool(h, nil)
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		_, raw := hookResult(t, agent)
		if raw.Has("exitCode") {
			t.Fatalf("exitCode is present: %+v", raw.Keys())
		}
	})
}

// --- payload ---

func coveragePayload(t *testing.T) {
	t.Run("a blocking Stop hook with EMPTY stderr still forces continuation", func(t *testing.T) {
		dir := configDir(t)
		marker := filepath.Join(dir, "fired")
		writeHooks(t, dir, map[string]any{"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "s.sh", fmt.Sprintf(
				"#!/usr/bin/env bash\nif [ -e %q ]; then exit 0; fi\ntouch %q\nexit 2\n", marker, marker))}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("one"), textResponse("two"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if requests := adapter.Requests(); len(requests) != 2 {
			t.Fatalf("the empty-reason block did not force continuation: %d", len(requests))
		}
		if text := h.requestText(); !strings.Contains(text, "blocked by Stop hook") {
			t.Fatalf("the fallback reason did not reach the model: %s", text)
		}
	})

	t.Run("a clean UserPromptSubmit hook that prints PLAIN stdout injects it as context", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "ctx.sh",
				"#!/usr/bin/env bash\necho \"extra guidance from a plain hook\"\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if text := h.requestText(); !strings.Contains(text, "extra guidance from a plain hook") {
			t.Fatalf("the plain stdout did not become context: %s", text)
		}
	})

	t.Run("a NON-clean SessionStart hook (exit 2) does NOT inject its stdout as context", func(t *testing.T) {
		dir := configDir(t)
		marker := filepath.Join(dir, "ran")
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "b.sh", fmt.Sprintf(
				"#!/usr/bin/env bash\ntouch %q\necho \"stale\"\nexit 2\n", marker))}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		waitFor(t, func() bool { return exists(marker) })
		if anyContextContains(t, agent, "stale") {
			t.Fatal("a non-clean hook's stdout became context")
		}
	})

	t.Run("a UserPromptSubmit hook with a non-blocking error exit (1) + stdout does NOT inject it", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "e.sh",
				"#!/usr/bin/env bash\necho \"stale\"\nexit 1\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if requests := adapter.Requests(); len(requests) != 1 {
			t.Fatalf("exit 1 was treated as a block: %d requests", len(requests))
		}
		if text := h.requestText(); strings.Contains(text, "stale") {
			t.Fatalf("the error hook's stdout became context: %s", text)
		}
	})

	t.Run("a clean SessionStart hook that prints PLAIN stdout injects it (not JSON)", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"SessionStart": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "ss.sh",
				"#!/usr/bin/env bash\necho \"session preamble\"\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		waitFor(t, func() bool {
			for _, message := range agent.Inbox().NextStep() {
				if containsText(message, "session preamble") {
					return true
				}
			}
			return false
		})
		h.followup(agent, "go")
		if text := h.requestText(); !strings.Contains(text, "session preamble") {
			t.Fatalf("the plain stdout did not become context: %s", text)
		}
	})

	t.Run("a clean hook that prints JSON is NOT injected as prose", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "j.sh",
				"#!/usr/bin/env bash\necho '{\"unrelated\":\"json\"}'\nexit 0\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if text := h.requestText(); strings.Contains(text, "unrelated") {
			t.Fatalf("raw JSON leaked as prose: %s", text)
		}
	})

	t.Run("the PreToolUse payload carries the REAL tool name", func(t *testing.T) {
		dir := configDir(t)
		capture := filepath.Join(dir, "payload")
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "cap.sh",
				fmt.Sprintf("#!/usr/bin/env bash\ncat > %q\nexit 0\n", capture))}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(
			agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "shell", map[string]any{"command": "ls"}, "")),
			textResponse("done"),
		)
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		h.registerTool("shell", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
			func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		payload := readPayload(t, capture)
		if payload["tool_name"] != "shell" {
			t.Fatalf("tool_name = %v", payload["tool_name"])
		}
		toolInput, ok := payload["tool_input"].(map[string]any)
		if !ok || toolInput["command"] != "ls" {
			t.Fatalf("tool_input = %v", payload["tool_input"])
		}
	})

	t.Run("a Codex matcher on the REAL tool name fires", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"PreToolUse": []any{map[string]any{
			"matcher": "shell", "hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "d.sh", "#!/usr/bin/env bash\nexit 2\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(
			agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("c1", "shell", map[string]any{"command": "ls"}, "")),
			textResponse("done"),
		)
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		var ran atomic.Bool
		h.registerTool("shell", "b", tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{Type: "string"})},
			func(json.RawMessage, *tools.ToolExecution) ([]llm.ContentBlock, error) {
				ran.Store(true)
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if ran.Load() {
			t.Fatal("the matcher did not fire")
		}
		invoked, _ := hookInvoked(t, agent)
		if invoked.Point != "PreToolUse" {
			t.Fatalf("invoked = %+v", invoked)
		}
	})

	t.Run("a hook emitting a systemMessage is warned as not-yet-surfaced", func(t *testing.T) {
		dir := configDir(t)
		writeHooks(t, dir, map[string]any{"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": script(t, dir, "sm.sh",
				"#!/usr/bin/env bash\necho '{\"systemMessage\":\"heads up\"}'\n")}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(textResponse("ok"))
		h, _ := newHarness(t, dir, adapter, harnessOptions{})
		agent := h.createAgent("a1")
		h.followup(agent, "go")
		if !h.warned("systemMessage") {
			t.Fatalf("no systemMessage warning: %v", h.warnings())
		}
		if text := h.requestText(); strings.Contains(text, "heads up") {
			t.Fatalf("the systemMessage leaked into the request: %s", text)
		}
	})

	t.Run("runs an agent-scoped hook in the session cwd, not the executor default", func(t *testing.T) {
		serverDir := configDir(t)
		sessionDir := configDir(t)
		writeHooks(t, serverDir, map[string]any{"PreToolUse": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "pwd > where"}},
		}}})
		adapter := agentlooptestkit.NewMockAdapter(bashCall(), textResponse("done"))
		h, _ := newHarness(t, serverDir, adapter, harnessOptions{shellCwd: &serverDir})
		bashTool(h, nil)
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
}

// --- shared listener bodies (the downstream policy listeners the cases add) ---

// rejectEveryPrompt rejects every proposed step.
func rejectEveryPrompt(_ context.Context, _ coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
	return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
}

// rewriteAndAddPolicyContext rewrites the prompt and appends a policy context.
func rewriteAndAddPolicyContext(_ context.Context, payload coreagent.PreStepPayload, _ func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
	rewritten := payload.Messages[0]
	rewritten.Content = []llm.ContentBlock{llm.TextBlock("rewritten-prompt")}
	return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{
		rewritten,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("from-downstream")}, llm.MessageSource{Kind: "policy"}),
	}}, nil
}

// acceptRewritten accepts a result with a canonical content replacement.
func acceptRewritten(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, _ func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
	decision := tools.AcceptDecision()
	decision.Content = []llm.ContentBlock{llm.TextBlock("rewritten-result")}
	return decision, nil
}

// acceptWithPolicyContext accepts a result and adds its own context.
func acceptWithPolicyContext(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, _ func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
	decision := tools.AcceptDecision()
	decision.AdditionalContexts = []llm.Message{
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("downstream-note")}, llm.MessageSource{Kind: "policy"}),
	}
	return decision, nil
}

// blockEveryResult blocks every result.
func blockEveryResult(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, _ func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
	return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("downstream-block")}}, nil
}

// brokenShell is the spec's rejected-executor stub: Resolve succeeds, Execute
// fails, so RunHook lands on the "executor down" outcome with no exit code.
type brokenShell struct{}

func (brokenShell) SandboxMode() sandbox.SandboxMode { return "" }

func (brokenShell) Resolve(shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return shell.ShellExecSpec{}, nil
}

func (brokenShell) Execute(shell.ShellExecSpec) (shell.ShellExecution, error) {
	return nil, fmt.Errorf("executor down")
}
