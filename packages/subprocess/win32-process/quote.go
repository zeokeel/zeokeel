// Port of the pure helpers of DSH packages/subprocess/win32-process/src/process.ts
// (quoteArg, buildCommandLine, encodeWindowsEnvironment).

package win32process

import (
	"sort"
	"strings"
	"unicode/utf16"
)

// QuoteArg quotes one argument according to CommandLineToArgvW parsing.
func QuoteArg(argument string) string {
	if argument == "" {
		return `""`
	}
	if !strings.ContainsAny(argument, " \t\n\v\f\r\u00a0\u2028\u2029\"") && !containsUnicodeSpace(argument) {
		return argument
	}
	var quoted strings.Builder
	quoted.WriteByte('"')
	runes := []rune(argument)
	for index := 0; index < len(runes); index++ {
		backslashes := 0
		for index < len(runes) && runes[index] == '\\' {
			backslashes++
			index++
		}
		switch {
		case index == len(runes):
			quoted.WriteString(strings.Repeat(`\`, backslashes*2))
		case runes[index] == '"':
			quoted.WriteString(strings.Repeat(`\`, backslashes*2+1) + `"`)
		default:
			quoted.WriteString(strings.Repeat(`\`, backslashes))
			quoted.WriteRune(runes[index])
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}

// containsUnicodeSpace mirrors the rest of JavaScript's `\s` (with the `u` flag).
func containsUnicodeSpace(value string) bool {
	for _, r := range value {
		switch {
		case r == 0x1680, r >= 0x2000 && r <= 0x200a, r == 0x202f, r == 0x205f, r == 0x3000, r == 0xfeff:
			return true
		}
	}
	return false
}

// BuildCommandLine builds the mutable command line accepted by CreateProcessW.
func BuildCommandLine(program string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, QuoteArg(program))
	for _, arg := range args {
		parts = append(parts, QuoteArg(arg))
	}
	return strings.Join(parts, " ")
}

// EncodeWindowsEnvironment encodes a UTF-16 environment block sorted by
// case-folded name and terminated by two NULs. Names that fold together (a
// Windows process environment cannot hold both, but this helper is also used
// on arbitrary data) tie-break by raw key so the encoding is deterministic;
// DSH would keep the JavaScript object's insertion order, which a Go map does
// not have.
func EncodeWindowsEnvironment(env map[string]string) []uint16 {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		foldedLeft, foldedRight := strings.ToUpper(keys[i]), strings.ToUpper(keys[j])
		if foldedLeft != foldedRight {
			return foldedLeft < foldedRight
		}
		return keys[i] < keys[j]
	})
	var block []uint16
	for _, key := range keys {
		block = append(block, utf16.Encode([]rune(key+"="+env[key]))...)
		block = append(block, 0)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0)
}
