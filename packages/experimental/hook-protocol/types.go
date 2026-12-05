// Port of DSH packages/experimental/hook-protocol/src/types.ts.
//
// Dialect-neutral vocabulary and log-only events shared by the Claude Code and
// Codex hook bridges. Payload construction, matching differences, environment,
// and extension-point-specific decision mapping remain owned by each bridge.

package hookprotocol

// HookDialect is the bridge that ran a hook: the Claude Code bridge stamps
// "claude-code", the Codex bridge "codex". A native plugin at the interception
// points is not a bridge and writes no hook/* invocation/result records.
type HookDialect = string

// Hook dialects.
const (
	HookDialectClaudeCode HookDialect = "claude-code"
	HookDialectCodex      HookDialect = "codex"
)

// CommandHook is one configured command hook (the
// `{ type: 'command', command, timeout? }` shape shared by both dialects).
// Non-command hook types (CC's prompt/agent/http) are parsed-and-skipped by a
// bridge, so only this shape reaches the runner.
type CommandHook struct {
	// Command is the shell command line to run.
	Command string `json:"command"`
	// TimeoutSec is the per-hook timeout in SECONDS (the wire unit); the
	// runner converts to ms. nil = absent.
	TimeoutSec *float64 `json:"timeoutSec,omitempty"`
}

// MatcherGroup is one matcher group: a `matcher` pattern (absent / "" / "*" =
// match-all) plus the command hooks that run when it matches. Both dialects
// share this shape (CC's hooks.json and Codex's hooks.json).
type MatcherGroup struct {
	// Matcher is the configured pattern; nil = absent (dsh `undefined`).
	Matcher *string `json:"matcher,omitempty"`
	Hooks   []CommandHook
}

// MatcherMode is how a matcher pattern is interpreted. Claude Code uses the
// literal mode when the pattern is purely `[A-Za-z0-9_|]+` (pipe =
// exact-match alternation) and regex otherwise; Codex is always regex.
type MatcherMode = string

// Matcher modes.
const (
	// MatcherModeClaudeCode is the Claude Code dialect (literal-or-regex).
	MatcherModeClaudeCode MatcherMode = "claude-code"
	// MatcherModeCodex is the Codex dialect (always regex).
	MatcherModeCodex MatcherMode = "codex"
)

// Decision values a hook may express (HookOutput.Decision). The zero value ""
// means "no explicit decision", matching DSH's `undefined`.
type Decision = string

// Decisions.
const (
	DecisionApprove Decision = "approve"
	DecisionAllow   Decision = "allow"
	DecisionBlock   Decision = "block"
	DecisionDeny    Decision = "deny"
	DecisionAsk     Decision = "ask"
)

// HookOutput is the dialect-neutral OUTCOME a hook produced, parsed from its
// exit code + stdout JSON + stderr by ParseHookOutput. A bridge maps this onto
// an extension-point-specific typed Decision. Every field is optional because a
// hook may exercise any subset; the bridge decides which fields are meaningful
// for its hook point and which it ignores (faithful-but-degraded — e.g. Codex
// ignores allow/ask).
type HookOutput struct {
	// ExitCode is the raw process exit code (nil when the hook could not run).
	ExitCode *int `json:"exitCode"`
	// Stderr is the trimmed stderr — the block-reason source on a blocking
	// (exit 2) hook.
	Stderr string `json:"stderr"`
	// Stdout is the trimmed stdout, verbatim. On a clean exit a hook may emit
	// PLAIN (non-JSON) stdout that the protocol renders as output (CC) or
	// treats as `additionalContext` (Codex SessionStart/UserPromptSubmit) — so
	// the bridge needs the raw text, not just the parsed structured fields. ""
	// when the hook produced no stdout.
	Stdout string `json:"stdout"`
	// Continue is false ⇒ the hook asked to halt (CC/Codex `continue:false`);
	// pairs with StopReason. nil or true ⇒ proceed.
	Continue *bool `json:"continue,omitempty"`
	// StopReason is the human-readable reason shown when Continue is false.
	StopReason *string `json:"stopReason,omitempty"`
	// Decision is the neutral blocking decision a hook expressed, folded from
	// the two channels the reference protocols keep DISTINCT: the legacy
	// top-level `decision` (approve/block only) and
	// `hookSpecificOutput.permissionDecision` (allow/deny/ask). "" means no
	// explicit decision (exit code governs).
	Decision Decision `json:"decision,omitempty"`
	// Reason is the reason/explanation accompanying Decision.
	Reason string `json:"reason,omitempty"`
	// HookEventName is the event discriminator claimed by hookSpecificOutput.
	// On mismatch, ParseHookOutput preserves this value but discards
	// event-scoped fields.
	HookEventName string `json:"hookEventName,omitempty"`
	// AdditionalContext is extra context to inject for the next model request
	// (CC `additionalContext`).
	AdditionalContext string `json:"additionalContext,omitempty"`
	// SystemMessage is a warning surfaced to the user (CC `systemMessage`).
	SystemMessage string `json:"systemMessage,omitempty"`
	// UpdatedInput is a tool-input rewrite a hook requested (CC
	// `updatedInput`). PARSED but NOT honored — input rewrite is deferred; a
	// bridge logs + warns when this is present.
	UpdatedInput map[string]any `json:"updatedInput,omitempty"`
}

// SessionEventTypeHookInvoked is DSH's `hook/invoked` session event type: a
// log-only record (like `compaction/*`; NOT a surface event, carries no
// surfaceOp). `dialect` is the bridge that ran it, `point` the hook point
// (`PreToolUse`, `Stop`, …), `matcher` the matcher-group pattern that selected
// it (absent for match-all), `handlerId` a stable id for the command (so an
// invoked/result pair correlates). `turn` is the open turn the invocation lives
// inside. Data: `{turn, point, dialect, matcher?, handlerId}`.
const SessionEventTypeHookInvoked = "hook/invoked"

// SessionEventTypeHookResult is DSH's `hook/result` session event type:
// log-only outcome paired to `hook/invoked` by `handlerId`. Decision is the
// parsed permission result, `stop` for `continue:false`, or `pass`; exit code
// may be absent, stderr is bounded, and duration is wall-clock runtime. Data:
// `{turn, point, handlerId, decision, exitCode?, stderrSummary?, durationMs}`.
const SessionEventTypeHookResult = "hook/result"
