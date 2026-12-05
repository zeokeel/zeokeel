// Port of DSH packages/sdk/server/src/query-input.ts.
//
// Desktop text-input recognition for the SDK; command execution stays with the
// native registry.

package sdkserver

import (
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/interaction/commands"
)

// ecmaWhitespace is ECMAScript's `\s` class. Go's `\s` is ASCII-only, but the
// Desktop input contract (and this package's spec) relies on Unicode separators
// such as U+3000 and U+00A0.
const ecmaWhitespace = `[\t\v\f\x{FEFF}\x{0020}\x{00A0}\x{1680}\x{2000}-\x{200A}\x{202F}\x{205F}\x{3000}\n\r\x{2028}\x{2029}]`

// whitespaceStart matches the first whitespace character (DSH `/\s/u`).
var whitespaceStart = regexp.MustCompile(ecmaWhitespace)

// firstNonSeparator matches one leading character that is whitespace but
// neither a space nor a tab/CR/LF (DSH `/^[^\S \t\r\n]/u`).
var firstNonSeparator = regexp.MustCompile(`^[\v\f\x{FEFF}\x{00A0}\x{1680}\x{2000}-\x{200A}\x{202F}\x{205F}\x{3000}\x{2028}\x{2029}]`)

// QueryCommand recognizes compact, explicit permission changes, plan, and goal
// by their definition identities. Canonical and Chinese aliases follow the
// effective registered name; unrelated exact names remain prompts. Other text
// remains a prompt. It returns the supported command line using its registered
// name and a native-compatible separator, or "" when the text is a prompt.
func QueryCommand(text string, descriptors []commands.CommandDescriptor) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return ""
	}
	separator := whitespaceStart.FindStringIndex(trimmed)
	name := trimmed[1:]
	rawInput := ""
	if separator != nil {
		name = trimmed[1:separator[0]]
		rawInput = firstNonSeparator.ReplaceAllString(trimmed[separator[0]:], " ")
	}
	index := commands.ResolveCommand(name, descriptors)
	if index < 0 {
		return ""
	}
	descriptor := descriptors[index]
	builtin, ok := commands.BuiltinCommandNameOf(descriptor)
	if ok {
		switch builtin {
		case commands.BuiltinCompact:
			if separator == nil {
				return "/" + descriptor.Name
			}
		case commands.BuiltinPermission:
			if separator != nil {
				return "/" + descriptor.Name + rawInput
			}
		case commands.BuiltinPlan, commands.BuiltinGoal:
			return "/" + descriptor.Name + rawInput
		}
	}
	return ""
}
