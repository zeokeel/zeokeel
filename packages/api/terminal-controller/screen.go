// Port of DSH packages/api/terminal-controller/src/screen.ts.
//
// Plain-text projection of a terminal emulator buffer for readers that
// cannot render control sequences. DSH reads an @xterm/headless IBuffer;
// this port reads the Go emulator buffer in vt.go.

package terminalcontroller

import (
	"strings"
	"unicode"
)

// TerminalScreenRequest is a newest-relative page of rendered screen lines.
type TerminalScreenRequest struct {
	// Offset is the number of lines to skip back from the newest line.
	Offset int `json:"offset"`
	// Count is the maximum number of lines to return.
	Count int `json:"count"`
	// MaxBytes is the maximum UTF-8 bytes of the returned text; the newest
	// bytes are kept.
	MaxBytes int `json:"maxBytes"`
}

// TerminalScreenPage is rendered screen text: wrapped rows are joined and
// control sequences are already applied.
type TerminalScreenPage struct {
	Text string `json:"text"`
	// TotalLines is the number of logical lines currently retained,
	// including scrollback.
	TotalLines int `json:"totalLines"`
	// LineBegin is the inclusive newest-relative offset of the page.
	LineBegin int `json:"lineBegin"`
	// LineEnd is the exclusive newest-relative offset after the returned lines.
	LineEnd int `json:"lineEnd"`
	// Truncated reports whether the byte bound dropped lines or cut a line
	// inside the requested range.
	Truncated bool `json:"truncated"`
}

// TerminalScreenLines is the result of TerminalScreenMark.Lines.
type TerminalScreenLines struct {
	Lines []string
	// Truncated means scrollback trimming discarded the marked row and
	// rendering starts at the oldest row.
	Truncated bool
}

// TerminalScreenMark is a screen position that follows scrollback
// trimming, used to render output written after it.
type TerminalScreenMark interface {
	// Lines renders logical lines from the marked row through the last
	// content row of the screen as applied so far; it fails with
	// AgentTerminalError `unavailable` after the screen is released.
	Lines() (TerminalScreenLines, error)
	// Dispose releases the emulator marker.
	Dispose()
}

// lastContentRow is the last buffer row that carries content: the cursor
// row or a later non-blank row (-1 for an empty buffer).
func lastContentRow(buffer *vtBuffer) int {
	row := len(buffer.lines) - 1
	cursor := buffer.ybase + buffer.y
	for row > cursor && buffer.lines[row].translate(true) == "" {
		row--
	}
	return row
}

// cursorLineStart is the first row of the logical line that holds the cursor.
func cursorLineStart(buffer *vtBuffer) int {
	row := buffer.ybase + buffer.y
	for row > 0 && buffer.lines[row].wrapped {
		row--
	}
	return row
}

// renderLines joins wrapped rows [from, to) into logical lines and trims
// each line's trailing cell padding; a range starting inside a wrapped line
// begins with that row.
func renderLines(buffer *vtBuffer, from, to int) []string {
	lines := []string{}
	var current *string
	for row := max(0, from); row < min(to, len(buffer.lines)); row++ {
		line := buffer.lines[row]
		if current != nil && line.wrapped {
			*current += line.translate(false)
			continue
		}
		if current != nil {
			lines = append(lines, trimEnd(*current))
		}
		text := line.translate(false)
		current = &text
	}
	if current != nil {
		lines = append(lines, trimEnd(*current))
	}
	return lines
}

// trimEnd is JS String.prototype.trimEnd (Unicode White_Space and line
// terminators).
func trimEnd(s string) string {
	return strings.TrimRightFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == 0xfeff })
}

// pageLines selects a newest-relative page and keeps its newest bytes
// within the byte bound; truncated reports dropped lines or a cut line
// within the selected range.
func pageLines(lines []string, request TerminalScreenRequest) TerminalScreenPage {
	end := max(0, len(lines)-request.Offset)
	begin := max(0, end-request.Count)
	selected := lines[begin:end]
	bytes := 0
	first := len(selected)
	for first > 0 {
		next := len(selected[first-1])
		if first != len(selected) {
			next++
		}
		if bytes+next > request.MaxBytes {
			break
		}
		bytes += next
		first--
	}
	kept := append([]string(nil), selected[first:]...)
	truncated := first > 0
	if len(kept) == 0 && len(selected) > 0 {
		kept = append(kept, tailWithin(selected[len(selected)-1], request.MaxBytes))
		truncated = true
	}
	return TerminalScreenPage{Text: strings.Join(kept, "\n"), TotalLines: len(lines), LineBegin: request.Offset,
		LineEnd: request.Offset + len(kept), Truncated: truncated}
}

// tailWithin keeps the newest whole graphemes of text within maxBytes.
// Graphemes are approximated as a base rune with its following combining
// marks, variation selectors and ZWJ-joined runes (DSH: Intl.Segmenter).
func tailWithin(text string, maxBytes int) string {
	graphemes := segmentGraphemes(text)
	bytes := 0
	start := len(graphemes)
	for start > 0 {
		size := len(graphemes[start-1])
		if bytes+size > maxBytes {
			break
		}
		bytes += size
		start--
	}
	return strings.Join(graphemes[start:], "")
}

func segmentGraphemes(text string) []string {
	var out []string
	joined := false
	for i, r := range text {
		extends := unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) || (r >= 0xfe00 && r <= 0xfe0f) || r == 0x200d ||
			(r >= 0x1f3fb && r <= 0x1f3ff) || (r >= 0xe0020 && r <= 0xe007f)
		if len(out) > 0 && (extends || joined) {
			out[len(out)-1] += text[i : i+len(string(r))]
		} else {
			out = append(out, text[i:i+len(string(r))])
		}
		joined = r == 0x200d
	}
	return out
}
