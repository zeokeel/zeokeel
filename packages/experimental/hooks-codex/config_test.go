// Port of DSH packages/experimental/hooks-codex/tests/config.spec.ts.

package hookscodex

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
)

// parseConfig is the spec's `parseCodexConfig(raw)`.
func parseConfig(t *testing.T, raw any) ParsedCodexConfig {
	t.Helper()
	parsed, err := ParseCodexConfig(raw)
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

func TestParseCodexConfigHonorsOnlyTheFiveSupportedEvents(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"PreToolUse":   []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "a.sh"}}}},
		"SubagentStop": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "b.sh"}}}}, // current Codex event, unsupported by this bridge
		"Notification": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "c.sh"}}}}, // unknown to current Codex
	})
	var keys []string
	for key := range parsed.Config {
		keys = append(keys, key)
	}
	if len(keys) != 1 || keys[0] != "PreToolUse" {
		t.Fatalf("keys = %v", keys)
	}
	if !containsString(CodexEvents, "PreToolUse") || containsString(CodexEvents, "SubagentStop") {
		t.Fatalf("events = %v", CodexEvents)
	}
}

func TestParseCodexConfigAcceptsTimeoutAndTheTimeoutSecAlias(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "${NOT_SUBSTITUTED}/s.sh", "timeout": 10}},
		}},
		"UserPromptSubmit": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": "u.sh", "timeoutSec": 20}},
		}},
	})
	// The parser performs no config-time substitution; shell expansion happens
	// later.
	ten, twenty := 10.0, 20.0
	if want := []hookprotocol.MatcherGroup{{Hooks: []hookprotocol.CommandHook{{Command: "${NOT_SUBSTITUTED}/s.sh", TimeoutSec: &ten}}}}; !reflect.DeepEqual(parsed.Config["Stop"], want) {
		t.Fatalf("Stop = %+v", parsed.Config["Stop"])
	}
	if want := []hookprotocol.MatcherGroup{{Hooks: []hookprotocol.CommandHook{{Command: "u.sh", TimeoutSec: &twenty}}}}; !reflect.DeepEqual(parsed.Config["UserPromptSubmit"], want) {
		t.Fatalf("UserPromptSubmit = %+v", parsed.Config["UserPromptSubmit"])
	}
}

func TestParseCodexConfigSkipsNonCommandAndAsyncHooks(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"PreToolUse": []any{map[string]any{
			"hooks": []any{
				map[string]any{"type": "prompt"},
				map[string]any{"type": "command", "command": "sync.sh"},
				map[string]any{"type": "command", "command": "bg.sh", "async": true},
			},
		}},
	})
	if want := []hookprotocol.MatcherGroup{group("", commandHook("sync.sh"))}; !reflect.DeepEqual(parsed.Config["PreToolUse"], want) {
		t.Fatalf("got %+v", parsed.Config["PreToolUse"])
	}
	want := []SkippedHook{
		{Event: "PreToolUse", Reason: `unsupported "prompt" hook`},
		{Event: "PreToolUse", Reason: "async hook"},
	}
	if !reflect.DeepEqual(parsed.Skipped, want) {
		t.Fatalf("skipped %+v", parsed.Skipped)
	}
}

func TestParseCodexConfigParsesTheWrapperAndBareMapIdentically(t *testing.T) {
	groups := map[string]any{"Stop": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": "s.sh"}},
	}}}
	if !reflect.DeepEqual(parseConfig(t, groups).Config, parseConfig(t, map[string]any{"hooks": groups}).Config) {
		t.Fatal("the wrapper and the bare map differ")
	}
}

func TestParseCodexConfigDropsMalformedEntriesWithoutFailing(t *testing.T) {
	if parsed := parseConfig(t, nil); len(parsed.Config) != 0 {
		t.Fatalf("got %+v", parsed.Config)
	}
	if parsed := parseConfig(t, map[string]any{"PreToolUse": "no"}); len(parsed.Config) != 0 {
		t.Fatalf("got %+v", parsed.Config)
	}
	if parsed := parseConfig(t, map[string]any{"Stop": []any{
		float64(7), map[string]any{"hooks": "x"}, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": 9}}},
	}}); len(parsed.Config) != 0 {
		t.Fatalf("got %+v", parsed.Config)
	}
}

func TestParseCodexConfigSkipsANonObjectElementKeepingTheValidSibling(t *testing.T) {
	parsed := parseConfig(t, map[string]any{"Stop": []any{map[string]any{
		"hooks": []any{nil, float64(7), map[string]any{"type": "command", "command": "s.sh"}},
	}}})
	if want := []hookprotocol.MatcherGroup{group("", commandHook("s.sh"))}; !reflect.DeepEqual(parsed.Config["Stop"], want) {
		t.Fatalf("got %+v", parsed.Config["Stop"])
	}
}

func TestParseCodexConfigTreatsAMissingTypeAsCommand(t *testing.T) {
	parsed := parseConfig(t, map[string]any{"Stop": []any{map[string]any{
		"hooks": []any{map[string]any{"command": "s.sh"}},
	}}})
	if want := []hookprotocol.MatcherGroup{group("", commandHook("s.sh"))}; !reflect.DeepEqual(parsed.Config["Stop"], want) {
		t.Fatalf("got %+v", parsed.Config["Stop"])
	}
}

func TestParseCodexConfigOmitsTheMatcherKeyForMatchAll(t *testing.T) {
	parsed := parseConfig(t, map[string]any{"Stop": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": "s.sh"}},
	}}})
	if matcher := parsed.Config["Stop"][0].Matcher; matcher != nil {
		t.Fatalf("matcher %q should be absent", *matcher)
	}
}

func TestParseCodexConfigKeepsAMatcherWhenPresent(t *testing.T) {
	parsed := parseConfig(t, map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "^Bash$", "hooks": []any{map[string]any{"type": "command", "command": "b.sh"}},
	}}})
	matcher := parsed.Config["PreToolUse"][0].Matcher
	if matcher == nil || *matcher != "^Bash$" {
		t.Fatalf("matcher = %v", matcher)
	}
}

func TestParseCodexConfigRejectsAnInvalidRegexMatcherWithItsEventName(t *testing.T) {
	_, err := ParseCodexConfig(map[string]any{
		"PreToolUse": []any{map[string]any{
			"matcher": "[", "hooks": []any{map[string]any{"type": "command", "command": "s.sh"}},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), `invalid codex regex matcher "[" on event "PreToolUse"`) {
		t.Fatalf("got %v", err)
	}
}

func TestParseCodexConfigDiscardsMatchersOnEventsWithoutSubjectsBeforeValidation(t *testing.T) {
	parsed := parseConfig(t, map[string]any{
		"UserPromptSubmit": []any{map[string]any{
			"matcher": "[", "hooks": []any{map[string]any{"type": "command", "command": "prompt.sh"}},
		}},
		"Stop": []any{map[string]any{
			"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "stop.sh"}},
		}},
	})
	want := CodexHookConfig{
		"UserPromptSubmit": {group("", commandHook("prompt.sh"))},
		"Stop":             {group("", commandHook("stop.sh"))},
	}
	if !reflect.DeepEqual(parsed.Config, want) {
		t.Fatalf("got %+v", parsed.Config)
	}
}

// containsString reports membership in a string slice.
func containsString(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}
