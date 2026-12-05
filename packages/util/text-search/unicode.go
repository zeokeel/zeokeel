// Go-only glue (no DSH counterpart): the JavaScript string semantics
// index.ts and fuzzysort rely on — `\p{L}`/`\p{N}`/`\p{Lu}`/`\p{Ll}` and
// Script_Extensions classes, `String.prototype.toLowerCase`, and
// `String.prototype.normalize('NFKD' | 'NFKC')` — over the generated tables
// in unicode_tables.go and golang.org/x/text/unicode/norm (Unicode 17.0 with
// go1.27, the same edition as Node 24; verified against Node over every code
// point).

package textsearch

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

type runeRange struct{ lo, hi rune }

type unicodeData struct {
	word, upper, lower, unspaced []runeRange
	cased, caseIgnorable         []runeRange
	lowerMap                     map[rune][]rune
}

var (
	tablesOnce sync.Once
	tables     unicodeData
)

func hexRune(s string) rune {
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		panic("textsearch: bad unicode table entry " + s)
	}
	return rune(v)
}

func parseRanges(data string) []runeRange {
	var out []runeRange
	for _, item := range strings.Split(data, ",") {
		lo, hi, ok := strings.Cut(item, "-")
		if !ok {
			hi = lo
		}
		out = append(out, runeRange{hexRune(lo), hexRune(hi)})
	}
	return out
}

func parseSequences(data string) map[rune][]rune {
	out := map[rune][]rune{}
	for _, item := range strings.Split(data, ";") {
		key, value, _ := strings.Cut(item, ":")
		var seq []rune
		for _, part := range strings.Split(value, ".") {
			seq = append(seq, hexRune(part))
		}
		out[hexRune(key)] = seq
	}
	return out
}

func data() *unicodeData {
	tablesOnce.Do(func() {
		tables.word = parseRanges(wordRanges)
		tables.upper = parseRanges(upperRanges)
		tables.lower = parseRanges(lowerRanges)
		tables.unspaced = parseRanges(unspacedRanges)
		tables.cased = parseRanges(casedRanges)
		tables.caseIgnorable = parseRanges(caseIgnorableRanges)
		tables.lowerMap = parseSequences(lowerData)
	})
	return &tables
}

func inRanges(ranges []runeRange, r rune) bool {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].hi >= r })
	return i < len(ranges) && ranges[i].lo <= r
}

// isWordChar is /[\p{L}\p{N}]/u.
func isWordChar(r rune) bool { return inRanges(data().word, r) }

// isUpper is /\p{Lu}/u.
func isUpper(r rune) bool { return inRanges(data().upper, r) }

// isLower is /\p{Ll}/u.
func isLower(r rune) bool { return inRanges(data().lower, r) }

// isUnspaced is /[\p{scx=Han}\p{scx=Hira}\p{scx=Kana}\p{scx=Hang}]/u.
func isUnspaced(r rune) bool { return inRanges(data().unspaced, r) }

// finalSigma is the Unicode Final_Sigma condition at in[i]: a cased letter
// before it and none after it, skipping case-ignorable code points.
func finalSigma(in []rune, i int) bool {
	d := data()
	before := false
	for j := i - 1; j >= 0; j-- {
		if inRanges(d.caseIgnorable, in[j]) {
			continue
		}
		before = inRanges(d.cased, in[j])
		break
	}
	if !before {
		return false
	}
	for j := i + 1; j < len(in); j++ {
		if inRanges(d.caseIgnorable, in[j]) {
			continue
		}
		return !inRanges(d.cased, in[j])
	}
	return true
}

// lowerRunes is String.prototype.toLowerCase over code points (lone
// surrogates pass through), including the context-sensitive Final_Sigma rule.
func lowerRunes(in []rune) []rune {
	d := data()
	out := make([]rune, 0, len(in))
	for i, r := range in {
		if r == 0x3a3 && finalSigma(in, i) {
			out = append(out, 0x3c2)
			continue
		}
		if r < 0x80 {
			if r >= 'A' && r <= 'Z' {
				r += 32
			}
			out = append(out, r)
			continue
		}
		if seq, ok := d.lowerMap[r]; ok {
			out = append(out, seq...)
			continue
		}
		out = append(out, r)
	}
	return out
}

// jsLower is toLowerCase on a Go string.
func jsLower(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return strings.ToLower(s)
	}
	return string(lowerRunes([]rune(s)))
}

// jsLowerU16 is toLowerCase on a UTF-16 string.
func jsLowerU16(s []uint16) []uint16 { return encodeU16(lowerRunes(decodeU16(s))) }

// decodeU16 decodes UTF-16, keeping lone surrogates as their own code points.
func decodeU16(s []uint16) []rune {
	out := make([]rune, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := rune(s[i])
		if c >= 0xd800 && c <= 0xdbff && i+1 < len(s) && s[i+1] >= 0xdc00 && s[i+1] <= 0xdfff {
			out = append(out, utf16.DecodeRune(c, rune(s[i+1])))
			i++
			continue
		}
		out = append(out, c)
	}
	return out
}

// encodeU16 encodes code points as UTF-16, writing lone surrogates as is.
func encodeU16(runes []rune) []uint16 {
	out := make([]uint16, 0, len(runes))
	for _, r := range runes {
		if r >= 0x10000 {
			hi, lo := utf16.EncodeRune(r)
			out = append(out, uint16(hi), uint16(lo))
			continue
		}
		out = append(out, uint16(r))
	}
	return out
}

func toU16(s string) []uint16 { return encodeU16([]rune(s)) }

func fromU16(s []uint16) string { return string(decodeU16(s)) }

// nfkdRunes is String.prototype.normalize('NFKD') over code points.
func nfkdRunes(in []rune) []rune { return []rune(norm.NFKD.String(string(in))) }

// composeRunes is canonical composition (NFC) of a decomposed sequence; on
// NFKD output it yields NFKC.
func composeRunes(in []rune) []rune { return []rune(norm.NFC.String(string(in))) }

// nfkd is String.prototype.normalize('NFKD').
func nfkd(s string) string { return norm.NFKD.String(s) }

// nfkc is String.prototype.normalize('NFKC').
func nfkc(s string) string { return norm.NFKC.String(s) }
