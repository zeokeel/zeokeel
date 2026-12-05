// Port of DSH packages/fs/fs-patch/src/parse.ts.
//
// Batch parser following OpenAI Codex rust-v0.158.0 parser.rs and
// streaming_parser.rs. Adapted into a pure parser with original-input
// diagnostics and no environment routing.
// Copyright 2025 OpenAI. Apache-2.0 portions and modification notice: LICENSE.

package fspatch

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	markerBegin  = "*** Begin Patch"
	markerEnd    = "*** End Patch"
	markerEOF    = "*** End of File"
	markerMove   = "*** Move to: "
	markerAdd    = "*** Add File: "
	markerDelete = "*** Delete File: "
	markerUpdate = "*** Update File: "
)

// PatchParseError is a syntax failure with a one-based line in the original
// input, including any wrapper.
type PatchParseError struct {
	LineNumber int
	Reason     string
}

// Name is the DSH error name.
func (*PatchParseError) Name() string { return "PatchParseError" }

func (e *PatchParseError) Error() string {
	return fmt.Sprintf("Invalid patch at line %d: %s", e.LineNumber, e.Reason)
}

// isWhiteSpace is `\p{White_Space}` (Rust char::is_whitespace); every
// White_Space code point is in the BMP, so rune iteration equals the UTF-16
// scan of DSH.
func isWhiteSpace(r rune) bool { return unicode.Is(unicode.White_Space, r) }

// trim scans the ends to avoid regex backtracking over interior whitespace.
func trim(value string) string { return strings.TrimFunc(value, isWhiteSpace) }

func trimEnd(value string) string { return strings.TrimRightFunc(value, isWhiteSpace) }

type inputLine struct {
	text   string
	number int
}

var lineBreak = regexp.MustCompile(`\r?\n`)

func patchLines(patch string) ([]inputLine, error) {
	leading := patch[:len(patch)-len(strings.TrimLeftFunc(patch, isWhiteSpace))]
	offset := strings.Count(leading, "\n")
	parts := lineBreak.Split(trim(patch), -1)
	lines := make([]inputLine, len(parts))
	for index, text := range parts {
		lines[index] = inputLine{text: text, number: offset + index + 1}
	}
	first, last := lines[0], lines[len(lines)-1]
	if (first.text == "<<EOF" || first.text == "<<'EOF'" || first.text == `<<"EOF"`) &&
		strings.HasSuffix(last.text, "EOF") && len(lines) >= 4 {
		lines = lines[1 : len(lines)-1]
	}
	start, end := lines[0], lines[len(lines)-1]
	if trim(start.text) != markerBegin {
		return nil, &PatchParseError{start.number, fmt.Sprintf("Expected '%s'", markerBegin)}
	}
	if trim(end.text) != markerEnd {
		return nil, &PatchParseError{end.number, fmt.Sprintf("Expected '%s'", markerEnd)}
	}
	// Codex joins Rust str::lines output, then its streaming parser strips CR
	// before LF again.
	for index := 0; index < len(lines)-1; index++ {
		lines[index].text = strings.TrimSuffix(lines[index].text, "\r")
	}
	return lines, nil
}

func emptyHunk(hunk *PatchHunk) bool { return len(hunk.OldLines) == 0 && len(hunk.NewLines) == 0 }

func ensureUpdate(operation *PatchOperation, lineNumber int) error {
	if operation == nil || operation.Kind != KindUpdate {
		return nil
	}
	if len(operation.Hunks) == 0 {
		return &PatchParseError{operation.LineNumber, fmt.Sprintf("Update for '%s' requires at least one hunk", operation.Path)}
	}
	if emptyHunk(operation.Hunks[len(operation.Hunks)-1]) {
		return &PatchParseError{lineNumber, "Update hunk must contain context, added, or removed lines"}
	}
	return nil
}

func newHunk(lineNumber int) *PatchHunk {
	return &PatchHunk{LineNumber: lineNumber, OldLines: []string{}, NewLines: []string{}}
}

func readUpdate(operation *PatchOperation, line inputLine) error {
	text := trimEnd(line.text)
	var previous *PatchHunk
	if len(operation.Hunks) > 0 {
		previous = operation.Hunks[len(operation.Hunks)-1]
	}
	marker := text == "@@" || strings.HasPrefix(text, "@@ ")
	if previous != nil && previous.IsEndOfFile {
		if text == "" {
			return nil
		}
		if !marker {
			return &PatchParseError{line.number, "Expected '@@' after '*** End of File'"}
		}
	}
	if previous == nil && operation.MoveTo == nil && strings.HasPrefix(text, markerMove) {
		moveTo := text[len(markerMove):]
		operation.MoveTo = &moveTo
		return nil
	}
	if marker {
		if previous != nil && emptyHunk(previous) {
			return &PatchParseError{line.number, "Update hunk must contain context, added, or removed lines"}
		}
		hunk := newHunk(line.number)
		if strings.HasPrefix(text, "@@ ") {
			context := text[3:]
			hunk.Context = &context
		}
		operation.Hunks = append(operation.Hunks, hunk)
		return nil
	}
	if text == markerEOF {
		if previous != nil {
			if emptyHunk(previous) {
				return &PatchParseError{line.number, "Update hunk must contain context, added, or removed lines"}
			}
			previous.IsEndOfFile = true
		}
		return nil
	}
	var prefix byte
	if line.text != "" {
		prefix = line.text[0]
		if prefix != ' ' && prefix != '+' && prefix != '-' {
			return &PatchParseError{line.number, "Expected a context (' '), added ('+'), removed ('-') line, or '@@'"}
		}
	}
	hunk := previous
	if hunk == nil {
		hunk = newHunk(line.number)
		operation.Hunks = append(operation.Hunks, hunk)
	}
	content := ""
	if line.text != "" {
		content = line.text[1:]
	}
	switch prefix {
	case '+':
		hunk.NewLines = append(hunk.NewLines, content)
	case '-':
		hunk.OldLines = append(hunk.OldLines, content)
	default:
		hunk.OldLines = append(hunk.OldLines, content)
		hunk.NewLines = append(hunk.NewLines, content)
	}
	return nil
}

// ParsePatch parses a complete Codex-style patch without reading or
// modifying files. patch may be wrapped in a literal EOF heredoc. It returns
// ordered operations (an empty patch returns an empty slice) or a
// *PatchParseError for malformed syntax or an unsupported Environment ID
// header.
func ParsePatch(patch string) ([]*PatchOperation, error) {
	lines, err := patchLines(patch)
	if err != nil {
		return nil, err
	}
	operations := []*PatchOperation{}
	ended := false
	lastIndex := len(lines) - 1
	for index := 1; index < len(lines); index++ {
		line := lines[index]
		var operation *PatchOperation
		if len(operations) > 0 {
			operation = operations[len(operations)-1]
		}
		// The final marker is trimmed even in update mode by Codex's
		// batch-parser finish step.
		header := trim(line.text)
		if operation != nil && operation.Kind == KindUpdate && index != lastIndex {
			header = trimEnd(line.text)
		}
		if ended && index != lastIndex {
			if trim(line.text) != "" {
				return nil, &PatchParseError{line.number, fmt.Sprintf("Unexpected content after '%s'", markerEnd)}
			}
			continue
		}
		switch {
		case header == markerEnd:
			if err := ensureUpdate(operation, line.number); err != nil {
				return nil, err
			}
			ended = true
		case strings.HasPrefix(header, markerAdd):
			if err := ensureUpdate(operation, line.number); err != nil {
				return nil, err
			}
			operations = append(operations, &PatchOperation{Kind: KindAdd, Path: header[len(markerAdd):], LineNumber: line.number})
		case strings.HasPrefix(header, markerDelete):
			if err := ensureUpdate(operation, line.number); err != nil {
				return nil, err
			}
			operations = append(operations, &PatchOperation{Kind: KindDelete, Path: header[len(markerDelete):], LineNumber: line.number})
		case strings.HasPrefix(header, markerUpdate):
			if err := ensureUpdate(operation, line.number); err != nil {
				return nil, err
			}
			operations = append(operations, &PatchOperation{Kind: KindUpdate, Path: header[len(markerUpdate):], LineNumber: line.number, Hunks: []*PatchHunk{}})
		case len(operations) == 0 && strings.HasPrefix(header, "*** Environment ID:"):
			return nil, &PatchParseError{line.number, "Environment ID headers are unsupported; the caller selects the filesystem provider"}
		case operation != nil && operation.Kind == KindAdd && strings.HasPrefix(line.text, "+"):
			operation.Content += line.text[1:] + "\n"
		case operation != nil && operation.Kind == KindUpdate:
			if err := readUpdate(operation, line); err != nil {
				return nil, err
			}
		default:
			return nil, &PatchParseError{line.number, "Expected an Add File, Delete File, or Update File header; added content must start with +"}
		}
	}
	return operations, nil
}
