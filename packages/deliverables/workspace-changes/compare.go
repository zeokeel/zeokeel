// Port of DSH packages/deliverables/workspace-changes/src/compare.ts: line
// comparison of two whole-file texts, bounded by a timeout that degrades to
// whole-file replacement.

package workspacechanges

import (
	"strings"
	"time"
)

// contextLines is the context lines around each change, the unified-diff default.
const contextLines = 3

// Comparison is hunks, whether the timeout degraded them, and the
// changed-line totals they carry.
type Comparison struct {
	Hunks   []WorkspaceDiffHunk
	Coarse  bool
	Added   int
	Deleted int
}

// terminated is a side's text with every line terminated, so the last line
// compares by content alone and empty text reads as no lines rather than one
// empty line.
func terminated(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}

// textLines is the content lines of a terminated text; empty text is zero lines.
func textLines(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text[:len(text)-1], "\n")
}

// CompareText compares two texts line by line. A nil side means the file
// did not exist. A comparison exceeding timeoutMs yields one hunk that
// deletes every old line and adds every new line.
func CompareText(before, after *string, timeoutMs int) Comparison {
	oldText, newText := "", ""
	if before != nil {
		oldText = *before
	}
	if after != nil {
		newText = *after
	}
	oldText, newText = terminated(oldText), terminated(newText)
	hunks, ok := structuredPatchHunks(oldText, newText, contextLines, time.Duration(timeoutMs)*time.Millisecond)
	coarse := false
	if !ok {
		coarse = true
		oldLines, newLines := textLines(oldText), textLines(newText)
		lines := make([]string, 0, len(oldLines)+len(newLines))
		for _, line := range oldLines {
			lines = append(lines, "-"+line)
		}
		for _, line := range newLines {
			lines = append(lines, "+"+line)
		}
		hunks = []WorkspaceDiffHunk{{OldStart: 1, OldLines: len(oldLines), NewStart: 1, NewLines: len(newLines), Lines: lines}}
	}
	added, deleted := 0, 0
	for _, hunk := range hunks {
		for _, line := range hunk.Lines {
			if strings.HasPrefix(line, "+") {
				added++
			} else if strings.HasPrefix(line, "-") {
				deleted++
			}
		}
	}
	return Comparison{Hunks: hunks, Coarse: coarse, Added: added, Deleted: deleted}
}
