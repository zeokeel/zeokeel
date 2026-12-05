// JavaScript encodeURIComponent / decodeURIComponent, which the DSH address
// grammar is defined in terms of.

package workspacepath

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const upperHex = "0123456789ABCDEF"

// componentUnreserved reports the characters encodeURIComponent leaves as is.
func componentUnreserved(c byte) bool {
	switch {
	case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("-_.!~*'()", c) >= 0
}

// EncodeURIComponent is JavaScript's encodeURIComponent (UTF-8, uppercase hex).
func EncodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if componentUnreserved(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&15])
	}
	return b.String()
}

// errURIMalformed is JavaScript's `URIError: URI malformed`.
var errURIMalformed = errors.New("URI malformed")

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// DecodeURIComponent is JavaScript's decodeURIComponent: every escape is
// decoded, and a malformed escape or an escape sequence that is not valid
// UTF-8 is an error.
func DecodeURIComponent(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	var out []byte
	for i := 0; i < len(s); {
		if s[i] != '%' {
			out = append(out, s[i])
			i++
			continue
		}
		// Collect one run of escapes and require it to form whole UTF-8
		// characters, as the JS decoder does per character.
		var run []byte
		for i < len(s) && s[i] == '%' {
			if i+2 >= len(s) {
				return "", errURIMalformed
			}
			hi, ok1 := unhex(s[i+1])
			lo, ok2 := unhex(s[i+2])
			if !ok1 || !ok2 {
				return "", errURIMalformed
			}
			run = append(run, hi<<4|lo)
			i += 3
		}
		if !utf8.Valid(run) {
			return "", errURIMalformed
		}
		out = append(out, run...)
	}
	return string(out), nil
}
