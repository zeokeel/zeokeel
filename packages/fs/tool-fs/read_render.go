// Port of DSH packages/fs/tool-fs/src/read-render.ts.
//
// Pure read presentation: turn provider-decoded text into a bounded,
// line-numbered window and model-facing envelope. Chunk scanning caps the
// current line, so even one newline-free giant line cannot grow memory
// without bound. Line lengths count UTF-16 code units, as in DSH.

package toolfs

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	codelanguage "github.com/zeokeel/zeokeel/packages/util/code-language"
)

// READ_MAX_LINE_LENGTH is the default maximum characters returned for a
// single line (the `readMaxLineLength` config).
const READ_MAX_LINE_LENGTH = 2000

// READ_MAX_BYTES is the default maximum bytes returned for selected file
// lines (the `readMaxBytes` config).
const READ_MAX_BYTES = 50 * 1024

// ReadWindow is a resolved read window.
type ReadWindow struct {
	// Offset is the 1-based first line to return.
	Offset int
	// Limit is the maximum number of lines to return.
	Limit int
	// MaxLineLength is the maximum UTF-16 length of a returned line.
	MaxLineLength int
	// MaxBytes is the maximum bytes of selected output.
	MaxBytes int
}

// FileTextLine is one line returned from a text file.
type FileTextLine struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
}

// WindowResult is the window BuildWindow produces.
type WindowResult struct {
	Lines            []FileTextLine
	TotalLines       int
	TruncatedByBytes bool
}

// FileReadOutcome is what FormatReadOutput renders.
type FileReadOutcome struct {
	Offset           int
	Lines            []FileTextLine
	TotalLines       int
	TruncatedByBytes bool
}

type windowAccumulator struct {
	lines            []FileTextLine
	totalLines       int
	outputBytes      int
	truncatedByBytes bool
}

// truncateLine truncates a line (UTF-16 units) and decodes it; a lone
// surrogate left by the cut decodes to U+FFFD.
func truncateLine(line []uint16, maxLineLength int) string {
	if len(line) > maxLineLength {
		return string(utf16.Decode(line[:maxLineLength])) + fmt.Sprintf("... (line truncated to %d chars)", maxLineLength)
	}
	return string(utf16.Decode(line))
}

func lineByteSize(line string, currentLineCount int) int {
	if currentLineCount > 0 {
		return len(line) + 1
	}
	return len(line)
}

func (acc *windowAccumulator) wantsNextLine(request ReadWindow) bool {
	return !acc.truncatedByBytes && acc.totalLines+1 >= request.Offset && len(acc.lines) < request.Limit
}

func (acc *windowAccumulator) consumeLine(rawLine []uint16, request ReadWindow) {
	wanted := acc.wantsNextLine(request)
	acc.totalLines++
	if !wanted {
		return
	}
	text := truncateLine(rawLine, request.MaxLineLength)
	bytes := lineByteSize(text, len(acc.lines))
	if acc.outputBytes+bytes > request.MaxBytes {
		acc.truncatedByBytes = true
		return
	}
	acc.outputBytes += bytes
	acc.lines = append(acc.lines, FileTextLine{Number: acc.totalLines, Text: text})
}

// BuildWindow builds one window from streamed or whole-file chunks, enforcing
// line and byte caps while still scanning to an exact total line count, and
// failing `FS_NOT_FOUND` when the requested offset is past EOF.
func BuildWindow(chunks dshfs.TextStream, request ReadWindow, displayPath string) (WindowResult, error) {
	acc := &windowAccumulator{lines: []FileTextLine{}}
	// Two units past the truncation point still prove a line overflows after
	// a trailing `\r` is stripped.
	lineBufferCap := request.MaxLineLength + 2
	lineBuffer := make([]uint16, 0, min(lineBufferCap, 4096))
	lineHasText := false

	appendToLineBuffer := func(chunk string) {
		if len(lineBuffer) >= lineBufferCap || !acc.wantsNextLine(request) {
			return
		}
		for len(chunk) > 0 && len(lineBuffer) < lineBufferCap {
			r, size := utf8.DecodeRuneInString(chunk)
			chunk = chunk[size:]
			if r1, r2 := utf16.EncodeRune(r); r1 != utf8.RuneError || r2 != utf8.RuneError {
				lineBuffer = append(lineBuffer, uint16(r1))
				if len(lineBuffer) < lineBufferCap {
					lineBuffer = append(lineBuffer, uint16(r2))
				}
				continue
			}
			lineBuffer = append(lineBuffer, uint16(r))
		}
	}
	flushLine := func() {
		line := lineBuffer
		if n := len(line); n > 0 && line[n-1] == '\r' {
			line = line[:n-1]
		}
		acc.consumeLine(line, request)
		lineBuffer = lineBuffer[:0]
	}

	for chunk, err := range chunks {
		if err != nil {
			return WindowResult{}, err
		}
		for {
			newline := strings.IndexByte(chunk, '\n')
			if newline < 0 {
				break
			}
			appendToLineBuffer(chunk[:newline])
			flushLine()
			lineHasText = false
			chunk = chunk[newline+1:]
		}
		appendToLineBuffer(chunk)
		if len(chunk) > 0 {
			lineHasText = true
		}
	}
	if lineHasText {
		flushLine()
	}
	if !acc.truncatedByBytes && request.Offset > acc.totalLines && !(acc.totalLines == 0 && request.Offset == 1) {
		return WindowResult{}, dshfs.NewFsError(fmt.Sprintf(`offset %d is out of range for "%s" (%d lines)`, request.Offset, displayPath, acc.totalLines), "FS_NOT_FOUND", nil)
	}
	return WindowResult{Lines: acc.lines, TotalLines: acc.totalLines, TruncatedByBytes: acc.truncatedByBytes}, nil
}

// wholeText is a one-chunk TextStream.
func wholeText(text string) dshfs.TextStream {
	return func(yield func(string, error) bool) { yield(text, nil) }
}

// FormatReadOutput formats a read outcome as one line-numbered text block body.
func FormatReadOutput(displayPath string, outcome FileReadOutcome) string {
	endLine := max(0, outcome.Offset-1)
	if n := len(outcome.Lines); n > 0 {
		endLine = outcome.Lines[n-1].Number
	}
	var footer string
	switch {
	case outcome.TruncatedByBytes:
		footer = fmt.Sprintf("(Output capped. Showing lines %d-%d. Use offset=%d to continue.)", outcome.Offset, endLine, endLine+1)
	case endLine < outcome.TotalLines:
		footer = fmt.Sprintf("(Showing lines %d-%d of %d. Use offset=%d to continue.)", outcome.Offset, endLine, outcome.TotalLines, endLine+1)
	default:
		footer = fmt.Sprintf("(End of file - total %d lines)", outcome.TotalLines)
	}
	body := footer
	if len(outcome.Lines) > 0 {
		rendered := make([]string, len(outcome.Lines))
		for i, line := range outcome.Lines {
			rendered[i] = fmt.Sprintf("%d: %s", line.Number, line.Text)
		}
		body = strings.Join(rendered, "\n") + "\n\n" + footer
	}
	return "<path>" + displayPath + "</path>\n<type>file</type>\n<content>\n" + body + "\n</content>"
}

// LangFromPath derives the persisted `lang` hint from a read path's
// extension ("" when the extension maps to none).
func LangFromPath(path string) string {
	lang, _ := codelanguage.ReadLangHintForPath(path)
	return lang
}

// FsReadMeta is the `read` tool's private `tool/result` meta payload.
type FsReadMeta struct {
	Path       string         `json:"path"`
	Offset     int            `json:"offset"`
	Lines      []FileTextLine `json:"lines"`
	TotalLines int            `json:"totalLines"`
	Lang       string         `json:"lang,omitempty"`
}

// jsonInteger decodes a JSON number that is an integer.
func jsonInteger(raw json.RawMessage) (int, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !(trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9')) {
		return 0, false
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || math.Abs(value) > 1<<53 {
		return 0, false
	}
	return int(value), true
}

// ReadMetaFromMeta narrows opaque live or replayed metadata to a structured
// read window, enforcing the window's semantic contract; ok=false for
// absent, malformed, or semantically invalid data.
func ReadMetaFromMeta(meta json.RawMessage) (FsReadMeta, bool) {
	object, ok := metaObject(meta)
	if !ok {
		return FsReadMeta{}, false
	}
	path, ok := jsonString(object["path"])
	if !ok {
		return FsReadMeta{}, false
	}
	totalLines, okTotal := jsonInteger(object["totalLines"])
	offset, okOffset := jsonInteger(object["offset"])
	if !okTotal || !okOffset || offset < 1 || totalLines < 0 {
		return FsReadMeta{}, false
	}
	linesRaw := object["lines"]
	if !strings.HasPrefix(strings.TrimSpace(string(linesRaw)), "[") {
		return FsReadMeta{}, false
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(linesRaw, &entries); err != nil {
		return FsReadMeta{}, false
	}
	lines := make([]FileTextLine, 0, len(entries))
	for _, entry := range entries {
		line, ok := metaObject(entry)
		if !ok {
			return FsReadMeta{}, false
		}
		number, ok := jsonInteger(line["number"])
		if !ok || number < 1 {
			return FsReadMeta{}, false
		}
		text, ok := jsonString(line["text"])
		if !ok {
			return FsReadMeta{}, false
		}
		lines = append(lines, FileTextLine{Number: number, Text: text})
	}
	lang := ""
	if raw, present := object["lang"]; present {
		value, ok := jsonString(raw)
		if !ok {
			return FsReadMeta{}, false
		}
		lang = value
	}
	previous := offset - 1
	for _, line := range lines {
		if line.Number <= previous || line.Number > totalLines {
			return FsReadMeta{}, false
		}
		previous = line.Number
	}
	return FsReadMeta{Path: path, Offset: offset, Lines: lines, TotalLines: totalLines, Lang: lang}, true
}
