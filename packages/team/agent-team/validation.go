// Port of DSH packages/team/agent-team/src/validation.ts.
//
// Input normalization shared by Team roster and task commands.

package agentteam

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// drivePattern is the JS `^[a-z]:` drive-prefix test (case-insensitive).
var drivePattern = regexp.MustCompile(`^[a-zA-Z]:`)

// utf16Len is the JS `string.length` (UTF-16 code units).
func utf16Len(text string) int {
	return len(utf16.Encode([]rune(text)))
}

// requiredText normalizes one required human-authored string.
func requiredText(value, field string, maxLength int) (string, error) {
	text := strings.TrimSpace(value)
	if utf16Len(text) == 0 {
		return "", NewTeamError(field+" must be non-empty", CodeInvalidArgument)
	}
	if utf16Len(text) > maxLength {
		return "", NewTeamError(field+" exceeds "+strconv.Itoa(maxLength)+" characters", CodeInvalidArgument)
	}
	return text, nil
}

// writeScope normalizes one workspace-relative path prefix without treating
// it as a lock.
func writeScope(value string) (string, error) {
	normalized := strings.ReplaceAll(value, `\`, "/")
	normalized = strings.TrimPrefix(normalized, "./")
	normalized = strings.TrimRight(normalized, "/")
	if normalized == "" || strings.HasPrefix(normalized, "/") || drivePattern.MatchString(normalized) ||
		hasInvalidSegment(normalized) {
		quoted, err := json.Marshal(value)
		if err != nil {
			quoted = []byte(`""`)
		}
		return "", NewTeamError("invalid workspace-relative write scope "+string(quoted), CodeInvalidWriteScope)
	}
	return normalized, nil
}

// hasInvalidSegment reports whether any slash-separated segment is empty, `.`,
// or `..`.
func hasInvalidSegment(normalized string) bool {
	for _, segment := range strings.Split(normalized, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return true
		}
	}
	return false
}
