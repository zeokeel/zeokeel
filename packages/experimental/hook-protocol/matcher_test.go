// Port of DSH packages/experimental/hook-protocol/tests/matcher.spec.ts.

package hookprotocol_test

import (
	"testing"

	hookprotocol "github.com/zeokeel/zeokeel/packages/experimental/hook-protocol"
)

// pattern brands a literal matcher pattern.
func pattern(value string) *string { return &value }

func TestMatchesMatcherMatchAllSentinels(t *testing.T) {
	for _, mode := range []hookprotocol.MatcherMode{hookprotocol.MatcherModeClaudeCode, hookprotocol.MatcherModeCodex} {
		t.Run(mode+": absent / empty / '*' match everything", func(t *testing.T) {
			if !hookprotocol.MatchesMatcher(nil, "Bash", mode) {
				t.Fatal("absent matcher must match")
			}
			if !hookprotocol.MatchesMatcher(pattern(""), "anything", mode) {
				t.Fatal(`"" matcher must match`)
			}
			if !hookprotocol.MatchesMatcher(pattern("*"), "whatever", mode) {
				t.Fatal(`"*" matcher must match`)
			}
		})
	}
}

func TestMatchesMatcherClaudeLiteral(t *testing.T) {
	t.Run("a pure word-char pattern is a LITERAL exact match (not substring)", func(t *testing.T) {
		if !hookprotocol.MatchesMatcher(pattern("Bash"), "Bash", hookprotocol.MatcherModeClaudeCode) {
			t.Fatal("Bash must match Bash")
		}
		// literal exact: "Bash" must NOT match "BashOutput" (a regex would, substring)
		if hookprotocol.MatchesMatcher(pattern("Bash"), "BashOutput", hookprotocol.MatcherModeClaudeCode) {
			t.Fatal("Bash must not match BashOutput in the claude dialect")
		}
	})

	t.Run("a pipe pattern is literal ALTERNATION (exact match any alternative)", func(t *testing.T) {
		mode := hookprotocol.MatcherModeClaudeCode
		if !hookprotocol.MatchesMatcher(pattern("Edit|Write"), "Edit", mode) {
			t.Fatal("Edit|Write must match Edit")
		}
		if !hookprotocol.MatchesMatcher(pattern("Edit|Write"), "Write", mode) {
			t.Fatal("Edit|Write must match Write")
		}
		if hookprotocol.MatchesMatcher(pattern("Edit|Write"), "Read", mode) {
			t.Fatal("Edit|Write must not match Read")
		}
		// still exact per-alternative, not substring
		if hookprotocol.MatchesMatcher(pattern("Edit|Write"), "EditFile", mode) {
			t.Fatal("Edit|Write must not match EditFile")
		}
	})

	t.Run("a non-word pattern falls through to regex (unanchored)", func(t *testing.T) {
		mode := hookprotocol.MatcherModeClaudeCode
		if !hookprotocol.MatchesMatcher(pattern("^Bash$"), "Bash", mode) {
			t.Fatal("^Bash$ must match Bash")
		}
		if !hookprotocol.MatchesMatcher(pattern("Bash.*"), "BashOutput", mode) {
			t.Fatal("Bash.* must match BashOutput")
		}
		if !hookprotocol.MatchesMatcher(pattern(`.*\.ts$`), "foo.ts", mode) {
			t.Fatal(`.*\.ts$ must match foo.ts`)
		}
		if hookprotocol.MatchesMatcher(pattern(`.*\.ts$`), "foo.js", mode) {
			t.Fatal(`.*\.ts$ must not match foo.js`)
		}
	})
}

func TestMatchesMatcherCodexAlwaysRegex(t *testing.T) {
	t.Run("a word pattern is an unanchored regex (substring matches, unlike claude literal)", func(t *testing.T) {
		mode := hookprotocol.MatcherModeCodex
		if !hookprotocol.MatchesMatcher(pattern("Bash"), "Bash", mode) {
			t.Fatal("Bash must match Bash")
		}
		// codex has NO literal fast path: "Bash" is /Bash/, so it DOES match a substring
		if !hookprotocol.MatchesMatcher(pattern("Bash"), "BashOutput", mode) {
			t.Fatal("Bash must match BashOutput in the codex dialect")
		}
	})

	t.Run("regex alternation and anchors work", func(t *testing.T) {
		mode := hookprotocol.MatcherModeCodex
		if !hookprotocol.MatchesMatcher(pattern("Edit|Write"), "Edit", mode) {
			t.Fatal("Edit|Write must match Edit")
		}
		if !hookprotocol.MatchesMatcher(pattern("^Bash$"), "Bash", mode) {
			t.Fatal("^Bash$ must match Bash")
		}
		if hookprotocol.MatchesMatcher(pattern("^Bash$"), "BashOutput", mode) {
			t.Fatal("^Bash$ must not match BashOutput")
		}
	})
}

func TestMatchesMatcherInvalidRegexIsANonMatch(t *testing.T) {
	t.Run("an unbalanced pattern matches nothing rather than panicking", func(t *testing.T) {
		// "(" is not the claude-literal charset, so it goes to the regex path and
		// is invalid.
		if hookprotocol.MatchesMatcher(pattern("("), "x", hookprotocol.MatcherModeClaudeCode) {
			t.Fatal("an invalid pattern must not match")
		}
		if hookprotocol.MatchesMatcher(pattern("["), "x", hookprotocol.MatcherModeCodex) {
			t.Fatal("an invalid pattern must not match")
		}
	})
}

func TestMatcherDiagnostic(t *testing.T) {
	t.Run("accepts match-all sentinels, Claude literals, and valid regexes", func(t *testing.T) {
		cases := []struct {
			matcher *string
			mode    hookprotocol.MatcherMode
		}{
			{nil, hookprotocol.MatcherModeClaudeCode},
			{pattern(""), hookprotocol.MatcherModeCodex},
			{pattern("*"), hookprotocol.MatcherModeCodex},
			{pattern("Edit|Write"), hookprotocol.MatcherModeClaudeCode},
			{pattern("^Bash$"), hookprotocol.MatcherModeClaudeCode},
			{pattern("Edit|Write"), hookprotocol.MatcherModeCodex},
		}
		for _, testCase := range cases {
			if diagnostic := hookprotocol.MatcherDiagnostic(testCase.matcher, testCase.mode); diagnostic != "" {
				t.Fatalf("matcher %v (%s): unexpected diagnostic %q", testCase.matcher, testCase.mode, diagnostic)
			}
		}
	})

	t.Run("returns a stable diagnostic for invalid regexes in either dialect", func(t *testing.T) {
		if got := hookprotocol.MatcherDiagnostic(pattern("("), hookprotocol.MatcherModeClaudeCode); got != `invalid claude-code regex matcher "("` {
			t.Fatalf("got %q", got)
		}
		if got := hookprotocol.MatcherDiagnostic(pattern("["), hookprotocol.MatcherModeCodex); got != `invalid codex regex matcher "["` {
			t.Fatalf("got %q", got)
		}
	})
}

func TestSelectHookGroups(t *testing.T) {
	for _, mode := range []hookprotocol.MatcherMode{hookprotocol.MatcherModeClaudeCode, hookprotocol.MatcherModeCodex} {
		t.Run(mode+": absent and empty hook points select no commands", func(t *testing.T) {
			if selected := hookprotocol.SelectHookGroups(nil, "Bash", mode); len(selected) != 0 {
				t.Fatalf("absent groups selected %d", len(selected))
			}
			if selected := hookprotocol.SelectHookGroups([]hookprotocol.MatcherGroup{}, "Bash", mode); len(selected) != 0 {
				t.Fatalf("empty groups selected %d", len(selected))
			}
		})

		t.Run(mode+": selects nonempty matching groups in config order", func(t *testing.T) {
			first := hookprotocol.MatcherGroup{Matcher: pattern("*"), Hooks: []hookprotocol.CommandHook{{Command: "first"}}}
			second := hookprotocol.MatcherGroup{Matcher: pattern("^Bash$"), Hooks: []hookprotocol.CommandHook{{Command: "second"}, {Command: "third"}}}
			groups := []hookprotocol.MatcherGroup{
				{Matcher: pattern("*"), Hooks: []hookprotocol.CommandHook{}},
				first,
				{Matcher: pattern("Read"), Hooks: []hookprotocol.CommandHook{{Command: "unmatched"}}},
				second,
			}
			selected := hookprotocol.SelectHookGroups(groups, "Bash", mode)
			if len(selected) != 2 {
				t.Fatalf("selected %d groups", len(selected))
			}
			// Values (not references) are what a Go caller observes; assert both
			// the selection order and that the source slice is untouched.
			if selected[0].Hooks[0].Command != "first" || selected[1].Hooks[0].Command != "second" {
				t.Fatalf("unexpected selection order: %v", selected)
			}
			if len(groups) != 4 {
				t.Fatalf("source groups mutated to %d", len(groups))
			}
		})
	}

	t.Run("keeps Claude literal matching distinct from Codex regex matching", func(t *testing.T) {
		group := hookprotocol.MatcherGroup{Matcher: pattern("Bash"), Hooks: []hookprotocol.CommandHook{{Command: "matched"}}}
		if selected := hookprotocol.SelectHookGroups([]hookprotocol.MatcherGroup{group}, "BashOutput", hookprotocol.MatcherModeClaudeCode); len(selected) != 0 {
			t.Fatalf("claude dialect selected %d", len(selected))
		}
		if selected := hookprotocol.SelectHookGroups([]hookprotocol.MatcherGroup{group}, "BashOutput", hookprotocol.MatcherModeCodex); len(selected) != 1 {
			t.Fatalf("codex dialect selected %d", len(selected))
		}
	})
}
