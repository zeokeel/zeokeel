// Port of DSH packages/fs/fs-patch/src/apply.ts.
//
// Pure text updates following OpenAI Codex rust-v0.158.0 NormalizeToLf
// behavior. Adapted from seek_sequence.rs and file_update.rs with structured
// match failures.
// Copyright 2025 OpenAI. Apache-2.0 portions and modification notice: LICENSE.

package fspatch

import (
	"sort"
	"strings"
)

func trimWhitespace(value string, leading bool) string {
	if leading {
		value = strings.TrimLeftFunc(value, isWhiteSpace)
	}
	return strings.TrimRightFunc(value, isWhiteSpace)
}

var punctuation = strings.NewReplacer(
	"‐", "-", "‑", "-", "‒", "-", "–", "-", "—", "-", "―", "-", "−", "-",
	"‘", "'", "’", "'", "‚", "'", "‛", "'",
	"“", `"`, "”", `"`, "„", `"`, "‟", `"`,
	" ", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ",
	" ", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ", "　", " ",
)

func normalizePunctuation(value string) string {
	return punctuation.Replace(trimWhitespace(value, true))
}

var matchPasses = []func(string) string{
	func(value string) string { return value },
	func(value string) string { return trimWhitespace(value, false) },
	func(value string) string { return trimWhitespace(value, true) },
	normalizePunctuation,
}

// seekSequence: NormalizeToLf checks only the tail candidate for EOF, even
// before the cursor. ok is false when no candidate matches.
func seekSequence(lines, pattern []string, start int, eof bool) (int, bool) {
	if len(pattern) == 0 {
		return start, true
	}
	if len(pattern) > len(lines) {
		return 0, false
	}
	last := len(lines) - len(pattern)
	first := start
	if eof {
		first = last
	}
	for _, normalize := range matchPasses {
		expected := make([]string, len(pattern))
		for i, line := range pattern {
			expected[i] = normalize(line)
		}
		for index := first; index <= last; index++ {
			matched := true
			for offset, line := range expected {
				if normalize(lines[index+offset]) != line {
					matched = false
					break
				}
			}
			if matched {
				return index, true
			}
		}
	}
	return 0, false
}

type replacement struct {
	start     int
	oldLength int
	newLines  []string
}

// ApplyHunks applies parsed hunks to LF-normalized text without I/O or input
// mutation. All searches use the original text; a failed search returns no
// partial text. Successful nonempty output ends in LF, including initially
// unterminated text. CR characters receive no line-ending handling; EOF
// searches follow NormalizeToLf tail semantics.
func ApplyHunks(before string, hunks []*PatchHunk) ApplyHunksResult {
	original := strings.Split(before, "\n")
	if original[len(original)-1] == "" {
		original = original[:len(original)-1]
	}
	replacements := []replacement{}
	lineIndex := 0

	for _, hunk := range hunks {
		if hunk.Context != nil {
			pattern := []string{*hunk.Context}
			found, ok := seekSequence(original, pattern, lineIndex, false)
			if !ok {
				return ApplyHunksResult{Failure: &HunkApplyFailure{hunk.LineNumber, StageContext, lineIndex, pattern}}
			}
			lineIndex = found + 1
		}
		if len(hunk.OldLines) == 0 {
			start := len(original)
			if start > 0 && original[start-1] == "" {
				start--
			}
			replacements = append(replacements, replacement{start, 0, hunk.NewLines})
			continue
		}

		pattern := hunk.OldLines
		newLines := hunk.NewLines
		found, ok := seekSequence(original, pattern, lineIndex, hunk.IsEndOfFile)
		if !ok && pattern[len(pattern)-1] == "" {
			pattern = pattern[:len(pattern)-1]
			if len(newLines) > 0 && newLines[len(newLines)-1] == "" {
				newLines = newLines[:len(newLines)-1]
			}
			found, ok = seekSequence(original, pattern, lineIndex, hunk.IsEndOfFile)
		}
		if !ok {
			return ApplyHunksResult{Failure: &HunkApplyFailure{hunk.LineNumber, StageOldLines, lineIndex, append([]string(nil), hunk.OldLines...)}}
		}
		replacements = append(replacements, replacement{found, len(pattern), newLines})
		lineIndex = found + len(pattern)
	}

	// Stable ordering also preserves patch order for insertions at the same
	// source index.
	sort.SliceStable(replacements, func(i, j int) bool { return replacements[i].start < replacements[j].start })
	lines := original
	for i := len(replacements) - 1; i >= 0; i-- {
		r := replacements[i]
		next := make([]string, 0, len(lines)-r.oldLength+len(r.newLines))
		next = append(next, lines[:r.start]...)
		next = append(next, r.newLines...)
		next = append(next, lines[min(r.start+r.oldLength, len(lines)):]...)
		lines = next
	}
	if len(lines) == 0 || lines[len(lines)-1] != "" {
		lines = append(lines, "")
	}
	return ApplyHunksResult{OK: true, After: strings.Join(lines, "\n")}
}
