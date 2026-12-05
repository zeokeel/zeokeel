// Port of DSH packages/experimental/hook-protocol/tests/codec.spec.ts.

package hookprotocol_test

import (
	"encoding/json"
	"testing"

	hookprotocol "github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
)

// exitCodeOf brands an exit code.
func exitCodeOf(value int) *int { return &value }

// jsonOf renders a JSON object literal the way DSH's JSON.stringify does.
func jsonOf(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(encoded)
}

func TestParseHookOutputExitCodeSemantics(t *testing.T) {
	t.Run("exit 0 with no stdout is a neutral success", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), "", "", nil)
		if out.ExitCode == nil || *out.ExitCode != 0 {
			t.Fatalf("exitCode = %v", out.ExitCode)
		}
		if out.Decision != "" {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.Continue != nil {
			t.Fatalf("continue = %v", *out.Continue)
		}
	})

	t.Run("exit 2 is a blocking error: stderr becomes the block decision + reason", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(2), "", "this command is not allowed", nil)
		if out.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.Reason != "this command is not allowed" {
			t.Fatalf("reason = %q", out.Reason)
		}
		if out.Stderr != "this command is not allowed" {
			t.Fatalf("stderr = %q", out.Stderr)
		}
	})

	t.Run("exit 2 with empty stderr still blocks, with no reason", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(2), "", "   ", nil)
		if out.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.Reason != "" {
			t.Fatalf("reason = %q", out.Reason)
		}
	})

	t.Run("other non-zero exit is a non-blocking error (no decision, stderr recorded)", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(1), "", "some warning", nil)
		if out.Decision != "" {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.ExitCode == nil || *out.ExitCode != 1 {
			t.Fatalf("exitCode = %v", out.ExitCode)
		}
		if out.Stderr != "some warning" {
			t.Fatalf("stderr = %q", out.Stderr)
		}
	})

	t.Run("absent exit (could not run) carries no decision", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(nil, "", "spawn failed: ENOENT", nil)
		if out.ExitCode != nil {
			t.Fatalf("exitCode = %v", *out.ExitCode)
		}
		if out.Decision != "" {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.Stderr != "spawn failed: ENOENT" {
			t.Fatalf("stderr = %q", out.Stderr)
		}
	})
}

func TestParseHookOutputStructuredStdout(t *testing.T) {
	t.Run("parses top-level continue/stopReason/systemMessage", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"continue": false, "stopReason": "budget exceeded", "systemMessage": "heads up",
		}), "", nil)
		if out.Continue == nil || *out.Continue {
			t.Fatalf("continue = %v", out.Continue)
		}
		if out.StopReason == nil || *out.StopReason != "budget exceeded" {
			t.Fatalf("stopReason = %v", out.StopReason)
		}
		if out.SystemMessage != "heads up" {
			t.Fatalf("systemMessage = %q", out.SystemMessage)
		}
	})

	t.Run("parses legacy top-level decision + reason (approve/block ONLY)", func(t *testing.T) {
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{"decision": "block", "reason": "nope"}), "", nil); got.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q", got.Decision)
		}
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{"decision": "approve"}), "", nil); got.Decision != hookprotocol.DecisionApprove {
			t.Fatalf("decision = %q", got.Decision)
		}
	})

	t.Run("a top-level decision of allow/deny/ask is INVALID and ignored (reserved for permissionDecision)", func(t *testing.T) {
		// Both reference schemas restrict the legacy top-level `decision` to
		// approve/block; allow/deny/ask must come from
		// hookSpecificOutput.permissionDecision.
		for _, invalid := range []string{"deny", "allow", "ask"} {
			if got := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{"decision": invalid}), "", nil); got.Decision != "" {
				t.Fatalf("decision %q = %q, want none", invalid, got.Decision)
			}
		}
	})

	t.Run("captures hookEventName from hookSpecificOutput (the discriminator a bridge validates)", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny"},
		}), "", nil)
		if out.HookEventName != "PreToolUse" {
			t.Fatalf("hookEventName = %q", out.HookEventName)
		}
		if out.Decision != hookprotocol.DecisionDeny {
			t.Fatalf("decision = %q", out.Decision)
		}
	})

	t.Run("hookSpecificOutput.permissionDecision OVERRIDES the legacy top-level decision", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"decision":           "approve",
			"hookSpecificOutput": map[string]any{"permissionDecision": "deny", "permissionDecisionReason": "denied by policy"},
		}), "", nil)
		if out.Decision != hookprotocol.DecisionDeny {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.Reason != "denied by policy" {
			t.Fatalf("reason = %q", out.Reason)
		}
	})

	t.Run("parses allow/ask permissionDecision (the bridge decides whether to honor)", func(t *testing.T) {
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"permissionDecision": "allow"},
		}), "", nil); got.Decision != hookprotocol.DecisionAllow {
			t.Fatalf("decision = %q", got.Decision)
		}
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"permissionDecision": "ask"},
		}), "", nil); got.Decision != hookprotocol.DecisionAsk {
			t.Fatalf("decision = %q", got.Decision)
		}
	})

	t.Run("parses additionalContext and updatedInput from hookSpecificOutput", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"additionalContext": "remember X", "updatedInput": map[string]any{"command": "safe"}},
		}), "", nil)
		if out.AdditionalContext != "remember X" {
			t.Fatalf("additionalContext = %q", out.AdditionalContext)
		}
		if out.UpdatedInput["command"] != "safe" {
			t.Fatalf("updatedInput = %v", out.UpdatedInput)
		}
	})

	t.Run("an unknown decision string is ignored (not coerced)", func(t *testing.T) {
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{"decision": "maybe"}), "", nil); got.Decision != "" {
			t.Fatalf("decision = %q", got.Decision)
		}
	})

	t.Run("DISCARDS a hookSpecificOutput block whose hookEventName mismatches the firing event", func(t *testing.T) {
		// A PreToolUse block emitted on a Stop hook is malformed — its
		// event-scoped fields must not take effect (a stray PreToolUse deny must
		// not deny the Stop).
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName": "PreToolUse", "permissionDecision": "deny",
				"permissionDecisionReason": "no", "additionalContext": "x",
				"updatedInput": map[string]any{"command": "y"},
			},
		}), "", pattern("Stop"))
		if out.HookEventName != "PreToolUse" {
			t.Fatalf("hookEventName = %q (still recorded for the log)", out.HookEventName)
		}
		if out.Decision != "" || out.Reason != "" || out.AdditionalContext != "" || out.UpdatedInput != nil {
			t.Fatalf("event-scoped fields not discarded: %#v", out)
		}
	})

	t.Run("APPLIES a hookSpecificOutput block whose hookEventName matches the firing event", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny", "additionalContext": "x"},
		}), "", pattern("PreToolUse"))
		if out.Decision != hookprotocol.DecisionDeny {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.AdditionalContext != "x" {
			t.Fatalf("additionalContext = %q", out.AdditionalContext)
		}
	})

	t.Run("applies the block when expectedEventName is omitted (opt-out) even if it names an event", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny"},
		}), "", nil)
		if out.Decision != hookprotocol.DecisionDeny {
			t.Fatalf("decision = %q", out.Decision)
		}
	})

	t.Run("DISCARDS a block with NO hookEventName when a firing event is expected", func(t *testing.T) {
		// Under the keyed schema a missing discriminator is as malformed as a
		// mismatched one: a discriminator-less block must not apply its
		// event-scoped permission fields to whatever event happens to be firing.
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"permissionDecision": "deny", "additionalContext": "x"},
		}), "", pattern("Stop"))
		if out.HookEventName != "" {
			t.Fatalf("hookEventName = %q (none to record)", out.HookEventName)
		}
		if out.Decision != "" || out.AdditionalContext != "" {
			t.Fatalf("event-scoped fields not discarded: %#v", out)
		}
	})

	t.Run("applies a discriminator-less block when expectedEventName is omitted (opt-out)", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"hookSpecificOutput": map[string]any{"permissionDecision": "deny"},
		}), "", nil)
		if out.Decision != hookprotocol.DecisionDeny {
			t.Fatalf("decision = %q", out.Decision)
		}
	})

	t.Run("a mismatched block does NOT discard the event-agnostic top-level decision/continue", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), jsonOf(t, map[string]any{
			"decision": "block", "reason": "top", "continue": false, "stopReason": "halt",
			"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "allow"},
		}), "", pattern("Stop"))
		if out.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q (top-level survives)", out.Decision)
		}
		if out.Reason != "top" {
			t.Fatalf("reason = %q", out.Reason)
		}
		if out.Continue == nil || *out.Continue {
			t.Fatalf("continue = %v", out.Continue)
		}
		if out.StopReason == nil || *out.StopReason != "halt" {
			t.Fatalf("stopReason = %v", out.StopReason)
		}
	})

	t.Run("malformed JSON on a clean exit is lenient (no structured output, no panic)", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), "{ not valid json", "", nil)
		if out.Decision != "" || out.Continue != nil {
			t.Fatalf("unexpected structured output: %#v", out)
		}
	})

	t.Run("non-object stdout (plain text) on exit 0 is left for the bridge (no JSON attempt)", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), "just some text output", "", nil)
		if out.Decision != "" || out.Continue != nil {
			t.Fatalf("unexpected structured output: %#v", out)
		}
		// The raw stdout is preserved verbatim so the bridge can render/use it
		// (CC output; Codex additionalContext) — trimmed.
		if out.Stdout != "just some text output" {
			t.Fatalf("stdout = %q", out.Stdout)
		}
	})

	t.Run("preserves raw stdout (trimmed) alongside parsed structured fields", func(t *testing.T) {
		encoded := jsonOf(t, map[string]any{"decision": "block"})
		out := hookprotocol.ParseHookOutput(exitCodeOf(0), "  "+encoded+"  \n", "", nil)
		if out.Stdout != encoded {
			t.Fatalf("stdout = %q", out.Stdout)
		}
		if out.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q", out.Decision)
		}
	})

	t.Run("stdout is empty string when the hook emits none", func(t *testing.T) {
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), "", "", nil); got.Stdout != "" {
			t.Fatalf("stdout = %q", got.Stdout)
		}
	})

	t.Run("a JSON array stdout parses but yields no fields (not an object)", func(t *testing.T) {
		// Starts with '{'? No — '[' — so it is not even attempted. Neutral.
		if got := hookprotocol.ParseHookOutput(exitCodeOf(0), "[1,2,3]", "", nil); got.Decision != "" {
			t.Fatalf("decision = %q", got.Decision)
		}
	})

	t.Run("structured stdout is IGNORED on a blocking (exit 2) run — stderr is authoritative", func(t *testing.T) {
		out := hookprotocol.ParseHookOutput(exitCodeOf(2), jsonOf(t, map[string]any{"decision": "approve"}), "blocked", nil)
		// exit 2 forces block regardless of what stdout claims
		if out.Decision != hookprotocol.DecisionBlock {
			t.Fatalf("decision = %q", out.Decision)
		}
		if out.Reason != "blocked" {
			t.Fatalf("reason = %q", out.Reason)
		}
	})
}
