// Port of DSH packages/experimental/read-aloud/src/segments.ts.
//
// Spoken-length estimate and segmentation of read-aloud text. Each segment is
// synthesized by one request, so a reading that stops early never submits the
// segments after it. All offsets are UTF-16 code units, as in DSH.

package readaloud

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// strongMarks end a sentence; a line break counts as one.
const strongMarks = "。！？；.!?;\n"

// weakMarks end a clause.
const weakMarks = "，,"

// unitCap is the longest run, in UTF-16 code units, kept as one unit when it
// holds no pausing mark.
const unitCap = 100

// TextRange is a half-open range of UTF-16 code units in the read-aloud text.
type TextRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// SegmentRule is how long segments are and how much text one request may
// carry.
type SegmentRule struct {
	// TargetMs is the estimated spoken length, in milliseconds, at which a
	// segment closes at the next sentence end.
	TargetMs float64
	// MaxCharacters is the longest segment in UTF-16 code units.
	MaxCharacters int
}

type unit struct {
	TextRange
	ms float64
	// tail is `strong` after a sentence end, `weak` after a clause mark or a
	// space, `hard` for a cut inside a run.
	tail     string
	readable bool
}

// codePoint is one element of JavaScript `Array.from(text)`: a code point (a
// lone surrogate stays one element) and its length in code units.
type codePoint struct {
	char  rune
	units int
}

func codePoints(text []uint16) []codePoint {
	var out []codePoint
	for index := 0; index < len(text); {
		first := rune(text[index])
		if utf16.IsSurrogate(first) && first < 0xDC00 && index+1 < len(text) && text[index+1] >= 0xDC00 && text[index+1] <= 0xDFFF {
			out = append(out, codePoint{utf16.DecodeRune(first, rune(text[index+1])), 2})
			index += 2
			continue
		}
		out = append(out, codePoint{first, 1})
		index++
	}
	return out
}

func isReadable(char rune) bool {
	return !utf16.IsSurrogate(char) && (unicode.IsLetter(char) || unicode.IsNumber(char))
}

// isIdeographic: ideographs, kana, Hangul syllables, and the CJK blocks
// around them; one such character is one spoken syllable.
func isIdeographic(char rune) bool {
	return (char >= 0x2E80 && char <= 0x9FFF) || (char >= 0xAC00 && char <= 0xD7AF) || (char >= 0xF900 && char <= 0xFAFF) ||
		(char >= 0x20000 && char <= 0x3FFFF)
}

func isASCIIAlphanumeric(char rune) bool {
	return (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9')
}

// pauses: a mark pauses unless it is an ASCII mark directly followed by an
// ASCII letter or digit, as in `3.14` or `a,b`.
func pauses(mark rune, next *rune) bool {
	if !strings.ContainsRune(strongMarks, mark) && !strings.ContainsRune(weakMarks, mark) {
		return false
	}
	return mark == '\n' || mark > 0x7F || next == nil || !isASCIIAlphanumeric(*next)
}

func weight(char rune, next *rune) float64 {
	if isReadable(char) {
		if isIdeographic(char) || unicode.IsNumber(char) {
			return 200
		}
		return 70
	}
	if char == '、' || char == '：' {
		return 150
	}
	if !pauses(char, next) {
		return 0
	}
	if strings.ContainsRune(strongMarks, char) {
		return 300
	}
	return 150
}

func nextOf(chars []codePoint, index int) *rune {
	if index+1 < len(chars) {
		return &chars[index+1].char
	}
	return nil
}

func estimate(text []uint16) float64 {
	chars := codePoints(text)
	total := 0.0
	for index, char := range chars {
		total += weight(char.char, nextOf(chars, index))
	}
	return total
}

// SpeechEstimateMs estimates how long a voice takes to read a text: 200 ms
// for an ideograph, kana, Hangul syllable or digit, 70 ms for any other
// letter, 300 ms for a sentence end, and 150 ms for a clause mark.
func SpeechEstimateMs(text string) float64 { return estimate(utf16.Encode([]rune(text))) }

// clauses are ranges that each end right after a pausing mark, or at the end
// of the text.
func clauses(text []uint16) []TextRange {
	var out []TextRange
	chars := codePoints(text)
	start, offset := 0, 0
	for index, char := range chars {
		offset += char.units
		if !pauses(char.char, nextOf(chars, index)) {
			continue
		}
		out = append(out, TextRange{start, offset})
		start = offset
	}
	if start < len(text) {
		out = append(out, TextRange{start, len(text)})
	}
	return out
}

// lastIndexOfSpace is JavaScript `text.lastIndexOf(' ', from)`.
func lastIndexOfSpace(text []uint16, from int) int {
	for index := min(from, len(text)-1); index >= 0; index-- {
		if text[index] == ' ' {
			return index
		}
	}
	return -1
}

// capped cuts a clause longer than cap after its last space inside each
// window, or at the window end when it has none.
func capped(text []uint16, clause TextRange, cap int) []TextRange {
	var out []TextRange
	start := clause.Start
	for clause.End-start > cap {
		end := start + cap
		if space := lastIndexOfSpace(text, end-1); space > start {
			end = space + 1
		} else if end-1 > start && end < len(text) && text[end]&0xFC00 == 0xDC00 {
			// A cut between the halves of a surrogate pair moves before the
			// pair.
			end--
		}
		out = append(out, TextRange{start, end})
		start = end
	}
	return append(out, TextRange{start, clause.End})
}

func hasReadable(text []uint16) bool {
	for _, char := range codePoints(text) {
		if isReadable(char.char) {
			return true
		}
	}
	return false
}

func unitOf(text []uint16, r TextRange) unit {
	slice := text[r.Start:r.End]
	tail := "hard"
	if len(slice) > 0 {
		last := rune(slice[len(slice)-1])
		switch {
		case strings.ContainsRune(strongMarks, last):
			tail = "strong"
		case strings.ContainsRune(weakMarks, last) || last == ' ':
			tail = "weak"
		}
	} else {
		// `'…'.includes('')` is true.
		tail = "strong"
	}
	return unit{TextRange: r, ms: estimate(slice), tail: tail, readable: hasReadable(slice)}
}

// SegmentSpeech splits read-aloud text into the segments that are
// synthesized one request each. A segment closes at a sentence end once its
// estimate reaches the target, at a clause mark or space from 1.5 times the
// target, and anywhere from twice the target. A remainder estimated at half
// the target or less stays in the segment before it. Every segment starts at
// a letter or digit's unit and holds at most MaxCharacters code units; text
// without a letter or digit before, between or after segments is in no
// segment. It returns ranges in reading order; empty when the text holds no
// letter or digit.
func SegmentSpeech(text string, rule SegmentRule) []TextRange {
	return segmentUnits(utf16.Encode([]rune(text)), rule)
}

func segmentUnits(text []uint16, rule SegmentRule) []TextRange {
	cap := min(unitCap, rule.MaxCharacters)
	var units []unit
	for _, clause := range clauses(text) {
		for _, piece := range capped(text, clause, cap) {
			units = append(units, unitOf(text, piece))
		}
	}
	total := 0.0
	for _, piece := range units {
		total += piece.ms
	}
	// readableAfter[i]: whether a unit after i holds a letter or digit.
	readableAfter := make([]bool, len(units))
	later := false
	for index := len(units) - 1; index >= 0; index-- {
		readableAfter[index] = later
		later = later || units[index].readable
	}
	segments := []TextRange{}
	start, end, ms, spent, readable := 0, 0, 0.0, 0.0, false
	for index, piece := range units {
		spent += piece.ms
		if !readable && !piece.readable {
			start = piece.End
			continue
		}
		readable = true
		ms += piece.ms
		if piece.readable {
			end = piece.End
		}
		// The last segment ends at the last readable unit, so a segment
		// closes only while readable text follows it.
		if index+1 == len(units) || !readableAfter[index] {
			continue
		}
		next := units[index+1]
		full := next.End-start > rule.MaxCharacters
		factor := 2.0
		if piece.tail == "weak" {
			factor = 1.5
		}
		due := ms >= rule.TargetMs && total-spent > rule.TargetMs/2 && (piece.tail == "strong" || ms >= rule.TargetMs*factor)
		if !full && !due {
			continue
		}
		segments = append(segments, TextRange{start, piece.End})
		start, ms, readable = piece.End, 0, false
	}
	if readable {
		segments = append(segments, TextRange{start, end})
	}
	return slices.Clip(segments)
}
