// Port of DSH packages/context/agent-instructions/src/digest.ts: content
// identity for workspace instruction duplicate suppression.

package agentinstructions

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
)

// InstructionContentSha1 computes the content identity used across
// instruction loading and session state: the lowercase hexadecimal SHA-1 of
// the exact UTF-8 text.
func InstructionContentSha1(content string) string {
	sum := sha1.Sum([]byte(content))
	return hex.EncodeToString(sum[:])
}

// TrimmedInstructionDigest computes the whitespace-insensitive identity used
// for per-directory duplicate suppression: leading and trailing whitespace is
// trimmed (JS `String.prototype.trim`) before hashing.
func TrimmedInstructionDigest(content string) string {
	return InstructionContentSha1(jsTrim(content))
}

// jsTrim is `String.prototype.trim`: it strips ECMAScript WhiteSpace and
// LineTerminator code points.
func jsTrim(value string) string {
	return strings.TrimFunc(value, isJSWhitespace)
}

func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}
