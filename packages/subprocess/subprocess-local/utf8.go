// Go-only helper: Node's Buffer#toString('utf8') decoding.

package subprocesslocal

import (
	"strings"
	"unicode/utf8"
)

// decodeUTF8 decodes bytes the way the WHATWG UTF-8 decoder (Node's
// `toString('utf8')`) does: every maximal invalid subpart becomes one U+FFFD.
func decodeUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	out.Grow(len(data))
	for index := 0; index < len(data); {
		r, size := utf8.DecodeRune(data[index:])
		if r != utf8.RuneError || size > 1 {
			out.WriteRune(r)
			index += size
			continue
		}
		out.WriteRune(utf8.RuneError)
		index += maximalSubpart(data[index:])
	}
	return out.String()
}

// maximalSubpart is the length of the invalid prefix consumed as one U+FFFD.
func maximalSubpart(data []byte) int {
	lead := data[0]
	var need int
	lower, upper := byte(0x80), byte(0xbf)
	switch {
	case lead >= 0xc2 && lead <= 0xdf:
		need = 1
	case lead == 0xe0:
		need, lower = 2, 0xa0
	case lead >= 0xe1 && lead <= 0xec, lead == 0xee, lead == 0xef:
		need = 2
	case lead == 0xed:
		need, upper = 2, 0x9f
	case lead == 0xf0:
		need, lower = 3, 0x90
	case lead >= 0xf1 && lead <= 0xf3:
		need = 3
	case lead == 0xf4:
		need, upper = 3, 0x8f
	default:
		return 1
	}
	consumed := 1
	for seen := 0; seen < need && consumed < len(data); seen++ {
		b := data[consumed]
		if b < lower || b > upper {
			break
		}
		lower, upper = 0x80, 0xbf
		consumed++
	}
	return consumed
}
