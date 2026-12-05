// Port of DSH packages/experimental/hook-protocol/src/matcher.ts.
//
// Matching and command-group selection shared by both hook dialects. Claude
// treats alphanumeric/underscore/pipe patterns as literal alternatives and
// other patterns as regex; Codex treats every non-empty pattern as an
// unanchored regex. Missing, empty, and `*` match all. Runtime matching
// contains invalid regexes as non-matches; config parsers use
// MatcherDiagnostic to reject them with a diagnostic.

package hookprotocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// claudeLiteral is [A-Za-z0-9_|]+ — the regex-vs-literal discriminator for the
// Claude Code dialect.
var claudeLiteral = regexp.MustCompile(`^[A-Za-z0-9_|]+$`)

// isMatchAll is true for an absent / empty / "*" pattern — the match-all
// sentinels.
func isMatchAll(matcher *string) bool {
	return matcher == nil || *matcher == "" || *matcher == "*"
}

// compileRegex compiles an unanchored matcher regex; invalid patterns return
// nil.
func compileRegex(pattern string) *regexp.Regexp {
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		// RegExp construction is the only expected failure: malformed pattern
		// syntax.
		return nil
	}
	return compiled
}

// MatcherDiagnostic validates one matcher before a bridge accepts its config
// group. Match-all sentinels are valid. It returns "" for a valid matcher,
// otherwise a stable diagnostic.
func MatcherDiagnostic(matcher *string, mode MatcherMode) string {
	if isMatchAll(matcher) {
		return ""
	}
	pattern := *matcher
	if mode == MatcherModeClaudeCode && claudeLiteral.MatchString(pattern) {
		return ""
	}
	if compileRegex(pattern) == nil {
		return fmt.Sprintf("invalid %s regex matcher %s", mode, jsonQuote(pattern))
	}
	return ""
}

// MatchesMatcher reports whether matcher selects query under the given dialect.
// Claude literal patterns exact-match pipe-separated alternatives; all other
// patterns are unanchored regexes. Invalid regexes return false rather than
// panicking; bridge config parsers surface them through MatcherDiagnostic
// before use.
func MatchesMatcher(matcher *string, query string, mode MatcherMode) bool {
	if isMatchAll(matcher) {
		return true
	}
	// matcher is a non-empty string past the match-all guard.
	pattern := *matcher
	if mode == MatcherModeClaudeCode && claudeLiteral.MatchString(pattern) {
		return slicesContains(strings.Split(pattern, "|"), query)
	}
	compiled := compileRegex(pattern)
	return compiled != nil && compiled.MatchString(query)
}

// SelectHookGroups selects configured groups that have command hooks and match
// the event subject. An absent point (nil groups) selects no groups. Selected
// groups keep config order.
func SelectHookGroups(groups []MatcherGroup, query string, mode MatcherMode) []MatcherGroup {
	selected := []MatcherGroup{}
	for _, group := range groups {
		if len(group.Hooks) > 0 && MatchesMatcher(group.Matcher, query, mode) {
			selected = append(selected, group)
		}
	}
	return selected
}

func slicesContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// jsonQuote is JavaScript's JSON.stringify for a string (no HTML escaping).
func jsonQuote(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `"` + value + `"`
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}
