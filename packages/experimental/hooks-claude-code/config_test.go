// Port of DSH packages/experimental/hooks-claude-code/tests/config.spec.ts.

package hooksclaudecode

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// parseConfig is the spec's `parseClaudeCodeConfig(raw)` with no substitution
// variables.
func parseConfig(t *testing.T, raw any) ParsedClaudeConfig {
	t.Helper()
	parsed, err := ParseClaudeCodeConfig(raw, SubstitutionVars{})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return parsed
}

// commandHook builds one parsed command hook.
func commandHook(command string) hookprotocol.CommandHook {
	return hookprotocol.CommandHook{Command: command}
}

// group builds one parsed matcher group; matcher "" means the key is absent.
func group(matcher string, hooks ...hookprotocol.CommandHook) hookprotocol.MatcherGroup {
	entry := hookprotocol.MatcherGroup{Hooks: hooks}
	if matcher != "" {
		value := matcher
		entry.Matcher = &value
	}
	return entry
}

func TestSubstituteCommandReplacesBothTokensEverywhere(t *testing.T) {
	pluginRoot, projectDir := "/p", "/d"
	if got := SubstituteCommand("${CLAUDE_PLUGIN_ROOT}/x.sh", SubstitutionVars{PluginRoot: &pluginRoot}); got != "/p/x.sh" {
		t.Fatalf("plugin root: %q", got)
	}
	if got := SubstituteCommand("${CLAUDE_PROJECT_DIR}/a ${CLAUDE_PROJECT_DIR}/b", SubstitutionVars{ProjectDir: &projectDir}); got != "/proj/a /proj/b" && got != "/d/a /d/b" {
		t.Fatalf("project dir: %q", got)
	}
	if got := SubstituteCommand("${CLAUDE_PLUGIN_ROOT}-${CLAUDE_PROJECT_DIR}", SubstitutionVars{PluginRoot: &pluginRoot, ProjectDir: &projectDir}); got != "/p-/d" {
		t.Fatalf("both: %q", got)
	}
}

func TestSubstituteCommandLeavesTheCommandUntouchedWithoutVars(t *testing.T) {
	if got := SubstituteCommand("${CLAUDE_PLUGIN_ROOT}/x", SubstitutionVars{}); got != "${CLAUDE_PLUGIN_ROOT}/x" {
		t.Fatalf("got %q", got)
	}
}

func TestParseClaudeCodeConfigParsesBareMapAndSettingsWrapperIdentically(t *testing.T) {
	groups := map[string]any{
		"PreToolUse": []any{map[string]any{
			"matcher": "Bash",
			"hooks":   []any{map[string]any{"type": "command", "command": "x.sh"}},
		}},
	}
	bare := parseConfig(t, groups)
	wrapped := parseConfig(t, map[string]any{"hooks": groups})
	if !reflect.DeepEqual(bare.Config, wrapped.Config) {
		t.Fatalf("bare %+v != wrapped %+v", bare.Config, wrapped.Config)
	}
	want := []hookprotocol.MatcherGroup{group("Bash", commandHook("x.sh"))}
	if !reflect.DeepEqual(bare.Config["PreToolUse"], want) {
		t.Fatalf("got %+v", bare.Config["PreToolUse"])
	}
}

func TestParseClaudeCodeConfigCarriesTimeoutAndSubstitutesTheCommand(t *testing.T) {
	pluginRoot := "/p"
	parsed, err := ParseClaudeCodeConfig(map[string]any{
		"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "${CLAUDE_PLUGIN_ROOT}/s.sh", "timeout": 30}},
		}},
	}, SubstitutionVars{PluginRoot: &pluginRoot})
	if err != nil {
		t.Fatal(err)
	}
	timeout := 30.0
	want := []hookprotocol.MatcherGroup{{Hooks: []hookprotocol.CommandHook{{Command: "/p/s.sh", TimeoutSec: &timeout}}}}
	if !reflect.DeepEqual(parsed.Config["Stop"], want) {
		t.Fatalf("got %+v", parsed.Config["Stop"])
	}
}

func TestParseClaudeCodeConfigSkipsNonCommandHooksAndKeepsCommandOnes(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"PreToolUse": []any{map[string]any{
			"hooks": []any{
				map[string]any{"type": "prompt", "prompt": "hi"},
				map[string]any{"type": "command", "command": "ok.sh"},
				map[string]any{"type": "http", "url": "http://x"},
			},
		}},
	})
	if want := []hookprotocol.MatcherGroup{group("", commandHook("ok.sh"))}; !reflect.DeepEqual(parsed.Config["PreToolUse"], want) {
		t.Fatalf("got %+v", parsed.Config["PreToolUse"])
	}
	want := []SkippedHook{{Event: "PreToolUse", Type: "prompt"}, {Event: "PreToolUse", Type: "http"}}
	if !reflect.DeepEqual(parsed.Skipped, want) {
		t.Fatalf("skipped %+v", parsed.Skipped)
	}
}

func TestParseClaudeCodeConfigTreatsAMissingTypeAsCommand(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"Stop": []any{map[string]any{"hooks": []any{map[string]any{"command": "d.sh"}}}},
	})
	if want := []hookprotocol.MatcherGroup{group("", commandHook("d.sh"))}; !reflect.DeepEqual(parsed.Config["Stop"], want) {
		t.Fatalf("got %+v", parsed.Config["Stop"])
	}
}

func TestParseClaudeCodeConfigDropsMalformedEntriesWithoutFailing(t *testing.T) {
	if parsed := parseConfig(t, map[string]any{"PreToolUse": "nope"}); len(parsed.Config) != 0 {
		t.Fatalf("got %+v", parsed.Config)
	}
	if parsed := parseConfig(t, map[string]any{"PreToolUse": []any{
		float64(42), map[string]any{"hooks": "no"}, map[string]any{"hooks": []any{float64(7), map[string]any{"type": "command"}}},
	}}); len(parsed.Config) != 0 {
		t.Fatalf("got %+v", parsed.Config)
	}
	// A group whose only hook lacks a command string drops the whole (empty)
	// group.
	if parsed := parseConfig(t, map[string]any{"Stop": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": 5}},
	}}}); len(parsed.Config) != 0 {
		t.Fatalf("got %+v", parsed.Config)
	}
}

func TestParseClaudeCodeConfigReturnsEmptyForNonObjectTopLevel(t *testing.T) {
	for _, raw := range []any{nil, float64(42), []any{float64(1), float64(2)}} {
		if parsed := parseConfig(t, raw); len(parsed.Config) != 0 || len(parsed.Skipped) != 0 {
			t.Fatalf("%v: got %+v", raw, parsed)
		}
	}
}

func TestParseClaudeCodeConfigOmitsTheMatcherKeyForMatchAll(t *testing.T) {
	parsed := parseConfig(t, map[string]any{"Stop": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": "s.sh"}},
	}}})
	if matcher := parsed.Config["Stop"][0].Matcher; matcher != nil {
		t.Fatalf("matcher %q should be absent", *matcher)
	}
}

func TestParseClaudeCodeConfigRejectsAnInvalidRegexMatcherWithItsEventName(t *testing.T) {
	_, err := ParseClaudeCodeConfig(map[string]any{
		"PreToolUse": []any{map[string]any{
			"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "x.sh"}},
		}},
	}, SubstitutionVars{})
	if err == nil || !strings.Contains(err.Error(), `invalid claude-code regex matcher "(" on event "PreToolUse"`) {
		t.Fatalf("got %v", err)
	}
}

func TestParseClaudeCodeConfigDiscardsMatchersOnEventsWithoutSubjectsBeforeValidation(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"UserPromptSubmit": []any{map[string]any{
			"matcher": "[", "hooks": []any{map[string]any{"type": "command", "command": "prompt.sh"}},
		}},
		"Stop": []any{map[string]any{
			"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "stop.sh"}},
		}},
	})
	want := ClaudeCodeHookConfig{
		"UserPromptSubmit": {group("", commandHook("prompt.sh"))},
		"Stop":             {group("", commandHook("stop.sh"))},
	}
	if !reflect.DeepEqual(parsed.Config, want) {
		t.Fatalf("got %+v", parsed.Config)
	}
}

func TestParseClaudeCodeConfigIgnoresInvalidMatchersOnUnsupportedEvents(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"Setup": []any{map[string]any{
			"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "ignored.sh"}},
		}},
		"PreToolUse": []any{map[string]any{
			"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "kept.sh"}},
		}},
	})
	want := ClaudeCodeHookConfig{"PreToolUse": {group("Bash", commandHook("kept.sh"))}}
	if !reflect.DeepEqual(parsed.Config, want) {
		t.Fatalf("got %+v", parsed.Config)
	}
}

func TestParseClaudeCodeConfigAcceptsTheJSParsedValueShape(t *testing.T) {
	// The bridge reads the file with the lossless JSON parser, so the parser
	// must accept the ordered-object/float64 shape it produces (not just Go
	// maps).
	value, err := sf.ParseJSON([]byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x.sh","timeout":30}]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	parsed := parseConfig(t, value)
	timeout := 30.0
	want := []hookprotocol.MatcherGroup{{Matcher: stringPointer("Bash"), Hooks: []hookprotocol.CommandHook{{Command: "x.sh", TimeoutSec: &timeout}}}}
	if !reflect.DeepEqual(parsed.Config["PreToolUse"], want) {
		t.Fatalf("got %+v", parsed.Config["PreToolUse"])
	}
}
