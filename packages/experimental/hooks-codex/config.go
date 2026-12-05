// Port of DSH packages/experimental/hooks-codex/src/config.ts.
//
// Parse Codex's five-event hook subset into shared
// hookprotocol.MatcherGroups. Only synchronous command hooks run; other types
// and `async: true` commands are recorded as skipped. Codex performs no
// command substitution.

package hookscodex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CodexEvents are the five Codex hook points this bridge supports, in DSH's
// order.
var CodexEvents = []string{"PreToolUse", "PostToolUse", "SessionStart", "UserPromptSubmit", "Stop"}

// CodexHookConfig is a parsed Codex config: event name → its matcher groups
// (command hooks only). DSH's `Record<string, MatcherGroup[]>`; a Go map drops
// the JavaScript insertion order, which no reader observes.
type CodexHookConfig map[string][]hookprotocol.MatcherGroup

// SkippedHook is a skipped non-command (or async) hook, surfaced so the bridge
// can warn.
type SkippedHook struct {
	Event string
	// Reason is the human-readable skip reason (`unsupported "prompt" hook`,
	// `async hook`).
	Reason string
}

// ParsedCodexConfig is the outcome of parsing one Codex config file.
type ParsedCodexConfig struct {
	Config  CodexHookConfig
	Skipped []SkippedHook
}

// syntaxError is the parse failure DSH throws from config parsing. DSH throws a
// JavaScript `SyntaxError`, whose `String(error)` rendering the bridge logs;
// Error reproduces that rendering (`SyntaxError: <message>`).
type syntaxError struct{ message string }

func (e *syntaxError) Error() string { return "SyntaxError: " + e.message }

// asObject is DSH's `asObject`: a plain (non-null, non-array) object, else not
// an object. Both the JS-shaped `*sf.Object` produced by sf.ParseJSON and a Go
// map are accepted (the config boundary is Go-side; see PARITY).
func asObject(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		if typed == nil {
			return nil, false
		}
		return typed, true
	case *sf.Object:
		if typed == nil {
			return nil, false
		}
		out := make(map[string]any, typed.Len())
		for _, key := range typed.Keys() {
			out[key] = typed.At(key)
		}
		return out, true
	default:
		return nil, false
	}
}

// asArray is DSH's `Array.isArray`.
func asArray(value any) ([]any, bool) {
	typed, ok := value.([]any)
	return typed, ok
}

// asString is DSH's `typeof value === 'string'`.
func asString(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

// asNumber is DSH's `typeof value === 'number'`.
func asNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// asTrue is DSH's `value === true`.
func asTrue(value any) bool {
	flag, ok := value.(bool)
	return ok && flag
}

// jsonQuote is JavaScript's JSON.stringify for a string (no HTML escaping),
// used for the event name in the parse diagnostic.
func jsonQuote(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `"` + value + `"`
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// ParseCodexConfig parses a wrapped or bare Codex event map. Unknown events and
// malformed entries are ignored rather than failing boot; unsupported or
// asynchronous hooks are returned in Skipped. Matcher fields on
// UserPromptSubmit and Stop are discarded because those events have no matcher
// subject. A matcher-bearing runnable group with an invalid regex returns a
// syntaxError, letting the bridge reject the complete config before listener
// registration.
func ParseCodexConfig(raw any) (ParsedCodexConfig, error) {
	config := CodexHookConfig{}
	skipped := []SkippedHook{}
	root, rootOK := asObject(raw)
	var hooksMap map[string]any
	if rootOK {
		if wrapped, ok := asObject(root["hooks"]); ok {
			hooksMap = wrapped
		} else {
			hooksMap = root
		}
	}
	if hooksMap == nil {
		return ParsedCodexConfig{Config: config, Skipped: skipped}, nil
	}

	for _, event := range CodexEvents {
		// Matcher-group parsing remains dialect-local because the supported hook
		// shapes and skip reasons differ from Claude Code's.
		rawGroups, ok := asArray(hooksMap[event])
		if !ok {
			continue
		}
		var groups []hookprotocol.MatcherGroup
		for _, rawGroup := range rawGroups {
			group, ok := asObject(rawGroup)
			if !ok {
				continue
			}
			rawHooks, ok := asArray(group["hooks"])
			if !ok {
				continue
			}
			var commands []hookprotocol.CommandHook
			for _, rawHook := range rawHooks {
				hook, ok := asObject(rawHook)
				if !ok {
					continue
				}
				hookType := "command"
				if declared, ok := asString(hook["type"]); ok {
					hookType = declared
				}
				if hookType != "command" {
					skipped = append(skipped, SkippedHook{Event: event, Reason: fmt.Sprintf("unsupported %s hook", jsonQuote(hookType))})
					continue
				}
				if asTrue(hook["async"]) {
					skipped = append(skipped, SkippedHook{Event: event, Reason: "async hook"})
					continue
				}
				command, ok := asString(hook["command"])
				if !ok {
					continue
				}
				// Codex accepts `timeout` or the `timeoutSec` alias.
				timeout, hasTimeout := asNumber(hook["timeout"])
				if !hasTimeout {
					timeout, hasTimeout = asNumber(hook["timeoutSec"])
				}
				entry := hookprotocol.CommandHook{Command: command}
				if hasTimeout {
					value := timeout
					entry.TimeoutSec = &value
				}
				commands = append(commands, entry)
			}
			if len(commands) == 0 {
				continue
			}
			var matcher *string
			if event != "UserPromptSubmit" && event != "Stop" {
				if declared, ok := asString(group["matcher"]); ok {
					value := declared
					matcher = &value
				}
			}
			if diagnostic := hookprotocol.MatcherDiagnostic(matcher, hookprotocol.MatcherModeCodex); diagnostic != "" {
				return ParsedCodexConfig{}, &syntaxError{message: fmt.Sprintf("%s on event %s", diagnostic, jsonQuote(event))}
			}
			groups = append(groups, hookprotocol.MatcherGroup{Matcher: matcher, Hooks: commands})
		}
		if len(groups) > 0 {
			config[event] = groups
		}
	}

	return ParsedCodexConfig{Config: config, Skipped: skipped}, nil
}
