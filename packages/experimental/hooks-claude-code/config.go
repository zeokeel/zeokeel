// Port of DSH packages/experimental/hooks-claude-code/src/config.ts.
//
// Parse Claude Code's event-to-matcher-group hook format into shared
// hookprotocol.MatcherGroups. Only command hooks run; other hook types are
// returned as skipped so the bridge can warn. Plugin-root and
// project-directory substitutions are applied to commands at parse time.

package hooksclaudecode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ClaudeEvents are the hook events this bridge understands, in DSH's order.
var ClaudeEvents = []string{
	"SessionStart",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"Stop",
	"SubagentStart",
	"SubagentStop",
}

// ClaudeCodeHookConfig is a parsed CC config: event name → its matcher groups
// (command hooks only). DSH's `Record<string, MatcherGroup[]>`; a Go map
// drops the JavaScript insertion order, which no reader observes (the bridge
// looks groups up by event name).
type ClaudeCodeHookConfig map[string][]hookprotocol.MatcherGroup

// SkippedHook is a skipped non-command hook, surfaced so the bridge can warn
// about it.
type SkippedHook struct {
	Event string
	Type  string
}

// ParsedClaudeConfig is the outcome of parsing one config file: the runnable
// groups plus what was skipped.
type ParsedClaudeConfig struct {
	Config  ClaudeCodeHookConfig
	Skipped []SkippedHook
}

// SubstitutionVars are the substitution variables applied to each `command`
// string at parse time. A nil field is DSH's absent (`undefined`) variable —
// whose token stays verbatim — and an empty string is a real empty value.
type SubstitutionVars struct {
	// PluginRoot replaces `${CLAUDE_PLUGIN_ROOT}` — the plugin's root dir.
	PluginRoot *string
	// ProjectDir replaces `${CLAUDE_PROJECT_DIR}` — the project root.
	ProjectDir *string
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

// asString is DSH's `typeof value === 'string'`.
func asString(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

// asBool is DSH's `value === true`.
func asBool(value any) bool {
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

// SubstituteCommand applies `${CLAUDE_PLUGIN_ROOT}` / `${CLAUDE_PROJECT_DIR}`
// substitution to a command string. A token whose variable is unset stays
// verbatim; every occurrence of each set token is replaced.
func SubstituteCommand(command string, vars SubstitutionVars) string {
	out := command
	if vars.PluginRoot != nil {
		out = strings.ReplaceAll(out, "${CLAUDE_PLUGIN_ROOT}", *vars.PluginRoot)
	}
	if vars.ProjectDir != nil {
		out = strings.ReplaceAll(out, "${CLAUDE_PROJECT_DIR}", *vars.ProjectDir)
	}
	return out
}

// ParseClaudeCodeConfig parses either a settings `hooks` value or a bare
// `hooks.json` event map. Malformed entries are ignored rather than failing
// boot; unsupported events are ignored before their groups are parsed,
// non-command hooks are returned in Skipped, and substitutions are applied to
// every surviving command. Matcher fields on UserPromptSubmit and Stop are
// discarded because those events have no matcher subject. A matcher-bearing
// supported runnable group with an invalid regex returns a syntaxError, letting
// the bridge reject the complete config before listener registration.
func ParseClaudeCodeConfig(raw any, vars SubstitutionVars) (ParsedClaudeConfig, error) {
	config := ClaudeCodeHookConfig{}
	skipped := []SkippedHook{}
	// Accept either `{ hooks: { … } }` (a settings file) or the bare event map.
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
		return ParsedClaudeConfig{Config: config, Skipped: skipped}, nil
	}

	for _, event := range ClaudeEvents {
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
					skipped = append(skipped, SkippedHook{Event: event, Type: hookType})
					continue
				}
				command, ok := asString(hook["command"])
				if !ok {
					continue
				}
				entry := hookprotocol.CommandHook{Command: SubstituteCommand(command, vars)}
				if timeout, ok := asNumber(hook["timeout"]); ok {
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
			if diagnostic := hookprotocol.MatcherDiagnostic(matcher, hookprotocol.MatcherModeClaudeCode); diagnostic != "" {
				return ParsedClaudeConfig{}, &syntaxError{message: fmt.Sprintf("%s on event %s", diagnostic, jsonQuote(event))}
			}
			groups = append(groups, hookprotocol.MatcherGroup{Matcher: matcher, Hooks: commands})
		}
		if len(groups) > 0 {
			config[event] = groups
		}
	}

	return ParsedClaudeConfig{Config: config, Skipped: skipped}, nil
}
