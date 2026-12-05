// Port of DSH packages/experimental/hook-protocol/src/events.ts.
//
// Append helpers for durable, log-only hook events. They carry no surface
// intent and must remain turn-enclosed and invoked/result paired. Mid-turn
// hook points satisfy that boundary; SessionStart records injected context
// instead and does not append hook/* outside a turn.

package hookprotocol

import (
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// HookInvocation is what identifies a hook invocation across its invoked/result
// pair.
type HookInvocation struct {
	// Turn is the open turn the invocation lives inside.
	Turn float64
	// Point is the hook point (`PreToolUse`, `Stop`, …).
	Point string
	// Dialect is the bridge dialect that ran it.
	Dialect HookDialect
	// HandlerID is a stable id correlating the invoked event with its result.
	HandlerID string
	// Matcher is the matcher-group pattern; nil is omitted from the event.
	Matcher *string
}

// HookResultRecord is the decided outcome half of the pair.
type HookResultRecord struct {
	Turn      float64
	Point     string
	HandlerID string
	// Output is the decoded outcome the run produced. AppendHookResult derives
	// the durable `decision`/`exitCode`/`stderrSummary` fields from it, so the
	// shared event's semantics live here, in the lib that declares it, not
	// per-bridge.
	Output HookOutput
	// StderrSummaryMaxChars is the character cap for the derived
	// `stderrSummary`. The bound is the bridge's to own (its
	// `stderrSummaryMaxChars` config) and is passed in explicitly —
	// DefaultStderrSummaryMaxChars is the reference default.
	StderrSummaryMaxChars int
	// DurationMs is the wall-clock duration of the run (from RunHook) —
	// durable audit timing.
	DurationMs float64
}

// DefaultStderrSummaryMaxChars is the reference default for
// HookResultRecord.StderrSummaryMaxChars (both bridges' config default). It
// lives here, once, next to the truncation rule it bounds, so the bridges
// cannot drift apart on the shared event's default cap.
const DefaultStderrSummaryMaxChars = 500

// SummarizeStderr truncates a hook's stderr for
// HookResultRecord.stderrSummary: trimmed, nil when empty, cut at maxChars with
// an ellipsis when over. The cap counts UTF-16 code units, like JavaScript's
// `string.length`.
func SummarizeStderr(stderr string, maxChars int) *string {
	trimmed := strings.TrimSpace(stderr)
	if len(trimmed) == 0 {
		return nil
	}
	units := utf16.Encode([]rune(trimmed))
	if len(units) <= maxChars {
		return &trimmed
	}
	if maxChars < 0 {
		maxChars = 0
	}
	cut := string(utf16.Decode(units[:maxChars])) + "…"
	return &cut
}

// AppendHookInvoked appends a `hook/invoked` event naming the handler and hook
// point to target. An absent matcher (nil) is omitted from the payload.
func AppendHookInvoked(target *session.Session, invocation HookInvocation) error {
	data := sf.NewObject(
		"turn", invocation.Turn,
		"point", invocation.Point,
		"dialect", invocation.Dialect,
		"handlerId", invocation.HandlerID,
	)
	if invocation.Matcher != nil {
		data.Set("matcher", *invocation.Matcher)
	}
	_, err := target.Append(SessionEventTypeHookInvoked, data, nil)
	return err
}

// AppendHookResult appends the durable result paired with `hook/invoked`. The
// recorded decision is the parsed decision, then `stop` for `continue:false`,
// else `pass`; stderr is trimmed and capped, and an absent process exit stays
// omitted.
func AppendHookResult(target *session.Session, record HookResultRecord) error {
	output := record.Output
	decision := output.Decision
	if decision == "" {
		if output.Continue != nil && !*output.Continue {
			decision = "stop"
		} else {
			decision = "pass"
		}
	}
	data := sf.NewObject(
		"turn", record.Turn,
		"point", record.Point,
		"handlerId", record.HandlerID,
		"decision", decision,
	)
	if output.ExitCode != nil {
		data.Set("exitCode", float64(*output.ExitCode))
	}
	if summary := SummarizeStderr(output.Stderr, record.StderrSummaryMaxChars); summary != nil {
		data.Set("stderrSummary", *summary)
	}
	data.Set("durationMs", record.DurationMs)
	_, err := target.Append(SessionEventTypeHookResult, data, nil)
	return err
}
