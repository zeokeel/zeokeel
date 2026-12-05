// Port of DSH packages/experimental/hook-protocol/src/codec.ts.
//
// Decode hook process outcomes for both dialects. Exit 0 may carry structured
// JSON or plain stdout; exit 2 blocks with stderr as the reason; every other
// exit is a non-blocking error. Bridges decide which recognized fields apply.

package hookprotocol

import (
	"encoding/json"
	"strings"
)

// blockingExitCode is the exit code a hook uses to signal a blocking error
// (stderr → model).
const blockingExitCode = 2

// str reads a string field from a parsed object, or "" if absent/wrong type.
func str(obj map[string]any, key string) (string, bool) {
	value, ok := obj[key].(string)
	return value, ok
}

// boolOf reads a boolean field, or nil if absent/wrong type.
func boolOf(obj map[string]any, key string) *bool {
	if value, ok := obj[key].(bool); ok {
		return &value
	}
	return nil
}

// objOf reads a plain (non-nil, non-array) object, or nil.
func objOf(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case nil:
		return nil
	default:
		return nil
	}
}

// topLevelDecisionOf folds the legacy TOP-LEVEL `decision`, which is only
// approve/block in both reference schemas — allow/deny/ask are reserved for
// `hookSpecificOutput.permissionDecision`. So an out-of-band
// `{"decision":"deny"}` is invalid and ignored here.
func topLevelDecisionOf(value string, ok bool) Decision {
	if !ok {
		return ""
	}
	if value == DecisionApprove || value == DecisionBlock {
		return value
	}
	return ""
}

// permissionDecisionOf folds a `hookSpecificOutput.permissionDecision`, which
// is allow/deny/ask only.
func permissionDecisionOf(value string, ok bool) Decision {
	if !ok {
		return ""
	}
	switch value {
	case DecisionAllow, DecisionDeny, DecisionAsk:
		return value
	}
	return ""
}

// ParseHookOutput decodes process output into a dialect-neutral hook outcome.
// This function is total: malformed JSON remains plain stdout. When
// expectedEventName is non-nil, a missing or different
// `hookSpecificOutput.hookEventName` discards only its event-scoped fields;
// top-level fields and the claimed discriminator remain. Omitting the guard
// (nil) applies the block as-is.
func ParseHookOutput(exitCode *int, stdout, stderr string, expectedEventName *string) HookOutput {
	trimmedErr := strings.TrimSpace(stderr)
	trimmedOut := strings.TrimSpace(stdout)
	// Plain stdout remains available even when it is not JSON.
	output := HookOutput{ExitCode: exitCode, Stderr: trimmedErr, Stdout: trimmedOut}

	// Both dialects treat exit 2 as a block with stderr as its reason.
	if exitCode != nil && *exitCode == blockingExitCode {
		output.Decision = DecisionBlock
		if trimmedErr != "" {
			reason := trimmedErr
			output.Reason = reason
		}
	}

	// Structured stdout is valid only for a clean exit.
	if exitCode != nil && *exitCode == 0 {
		// Only attempt JSON when stdout looks like a JSON object — matches the
		// reference engines, which treat other stdout as plain text, not an
		// error.
		if strings.HasPrefix(trimmedOut, "{") {
			var parsed map[string]any
			// Malformed JSON on a clean exit = no structured output (lenient, as
			// the reference engines are). The plain stdout remains the bridge's
			// to use; so does a JSON `null`, which is not an object.
			if err := json.Unmarshal([]byte(trimmedOut), &parsed); err == nil && parsed != nil {
				applyStructured(&output, parsed, expectedEventName)
			}
		}
	}

	return output
}

// applyStructured folds a parsed structured-stdout object into output (mutates
// in place). expectedEventName (the firing event) gates the per-event
// `hookSpecificOutput` block: a block whose `hookEventName` names a different
// event — OR omits it — has its event-scoped fields discarded (any present
// `hookEventName` is still recorded).
func applyStructured(output *HookOutput, parsed map[string]any, expectedEventName *string) {
	if cont := boolOf(parsed, "continue"); cont != nil {
		output.Continue = cont
	}
	if stopReason, ok := str(parsed, "stopReason"); ok {
		value := stopReason
		output.StopReason = &value
	}
	if sysMsg, ok := str(parsed, "systemMessage"); ok {
		output.SystemMessage = sysMsg
	}

	// Top-level legacy `decision` (approve/block ONLY — allow/deny/ask there
	// are invalid per both schemas) + its `reason`.
	topDecision := topLevelDecisionOf(str(parsed, "decision"))
	if topDecision != "" {
		output.Decision = topDecision
	}
	if topReason, ok := str(parsed, "reason"); ok {
		output.Reason = topReason
	}

	// hookSpecificOutput: the per-event channel, keyed by `hookEventName`. The
	// permissionDecision (allow/deny/ask) OVERRIDES the legacy top-level
	// decision; additionalContext and updatedInput live here too.
	hso := objOf(parsed["hookSpecificOutput"])
	if hso == nil {
		return
	}
	eventName, hasEventName := str(hso, "hookEventName")
	// Always surface the discriminator (for the log/diagnostics), even on a
	// mismatch — the record should show what the malformed block claimed.
	if hasEventName {
		output.HookEventName = eventName
	}
	// A missing or mismatched discriminator cannot affect the firing event.
	if expectedEventName != nil && (!hasEventName || eventName != *expectedEventName) {
		return
	}
	if permission := permissionDecisionOf(str(hso, "permissionDecision")); permission != "" {
		output.Decision = permission
	}
	if permissionReason, ok := str(hso, "permissionDecisionReason"); ok {
		output.Reason = permissionReason
	}
	if addCtx, ok := str(hso, "additionalContext"); ok {
		output.AdditionalContext = addCtx
	}
	if updated := objOf(hso["updatedInput"]); updated != nil {
		output.UpdatedInput = updated
	}
}
