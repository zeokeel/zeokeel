// Port of DSH packages/session/session-format/src/filename.ts.
//
// Canonical raw log basename shared by every generation-addressed Session artifact.

package sessionformat

import (
	"fmt"
	"regexp"
	"strconv"
)

var canonicalLogFilename = regexp.MustCompile(`^session(?:\.v([1-9][0-9]*))?\.jsonl$`)

// SessionFormatLogFilename names the raw JSONL log of one immutable Session
// format generation. Version zero keeps the original `session.jsonl`; every
// later generation carries a lowercase numeric `.vN` component.
func SessionFormatLogFilename(version Value) (string, error) {
	generation, err := SessionFormatVersion(version, "Session log generation version")
	if err != nil {
		return "", err
	}
	if generation == 0 {
		return "session.jsonl", nil
	}
	return fmt.Sprintf("session.v%d.jsonl", generation), nil
}

// ParseSessionFormatLogFilename reads the generation named by one raw JSONL log
// basename; ok is false when the name is not canonical.
func ParseSessionFormatLogFilename(filename string) (version int, ok bool) {
	m := canonicalLogFilename.FindStringSubmatch(filename)
	if m == nil {
		return 0, false
	}
	if m[1] == "" {
		return 0, true
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil || !IsSafeInteger(n) {
		return 0, false
	}
	return int(n), true
}
