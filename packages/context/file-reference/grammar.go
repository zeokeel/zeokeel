// Port of DSH packages/context/file-reference/src/grammar.ts.
//
// Browser-safe `@file` token grammar shared by terminal and web clients.

package filereference

import (
	"regexp"
	"unicode/utf16"
)

// jsSpace is JS `\s` (Unicode white space and line terminators).
const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	quotedToken = regexp.MustCompile(`(?:^|[` + jsSpace + `])(@"([^"]*))$`)
	plainToken  = regexp.MustCompile(`(?:^|[` + jsSpace + `])(@([^` + jsSpace + `]*))$`)
	// unsafePath matches C0/C1 controls, DEL, and `"`.
	unsafePath = regexp.MustCompile(`[\x{0000}-\x{001f}\x{007f}-\x{009f}"]`)
	whitespace = regexp.MustCompile(`[` + jsSpace + `]`)
)

// ActiveAtTokenAt (DSH `activeAtToken`) extracts an `@path` or `@"path with spaces` token at the
// cursor; nil outside an `@` token. An `@` inside another token, such as an
// email address, is not a completion trigger. cursorCol counts UTF-16 code
// units, as a JavaScript editor column does.
func ActiveAtTokenAt(line string, cursorCol int) *ActiveAtToken {
	beforeCursor := sliceUTF16(line, cursorCol)
	if m := quotedToken.FindStringSubmatch(beforeCursor); m != nil {
		return &ActiveAtToken{Prefix: m[1], Query: m[2], Quoted: true}
	}
	if m := plainToken.FindStringSubmatch(beforeCursor); m != nil {
		return &ActiveAtToken{Prefix: m[1], Query: m[2], Quoted: false}
	}
	return nil
}

// FormatFileMention formats a selected path as prompt text. Whitespace uses
// the quoted `@"path"` grammar; a quoted directory keeps that quote open after
// its trailing slash so completion can descend another level. ok is false for
// a path the editor grammar cannot represent safely.
func FormatFileMention(candidate FileReferenceCandidate, preserveQuote bool) (string, bool) {
	path := candidate.Path
	if candidate.Kind == KindDirectory {
		path += "/"
	}
	if unsafePath.MatchString(path) {
		return "", false
	}
	quoted := preserveQuote || whitespace.MatchString(path)
	if !quoted {
		return "@" + path, true
	}
	if candidate.Kind == KindDirectory {
		return `@"` + path, true
	}
	return `@"` + path + `"`, true
}

// sliceUTF16 is JS `line.slice(0, end)` over UTF-16 code units.
func sliceUTF16(line string, end int) string {
	units := utf16.Encode([]rune(line))
	if end < 0 {
		end += len(units)
		if end < 0 {
			end = 0
		}
	}
	if end >= len(units) {
		return line
	}
	return string(utf16.Decode(units[:end]))
}
