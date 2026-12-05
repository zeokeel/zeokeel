// Go-only port of the subset of jsdiff 9.0.0 (`diff` npm package; BSD-3)
// that src/compare.ts uses: `structuredPatch` over `diffLines` with the
// `context` and `timeout` options (libesm/diff/base.js, diff/line.js,
// patch/create.js). The Myers path selection is reproduced exactly so hunks
// match DSH line for line.

package workspacechanges

import (
	"strings"
	"time"
)

type diffComponent struct {
	count    int
	added    bool
	removed  bool
	previous *diffComponent
	value    string
	lines    []string
}

type diffPath struct {
	oldPos int
	last   *diffComponent
}

// tokenizeLines is jsdiff's line tokenize: split on `\n` / `\r\n` keeping each
// separator on its line; a final empty token is dropped.
func tokenizeLines(value string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(value); i++ {
		if value[i] == '\n' {
			end := i
			if end > start && value[end-1] == '\r' {
				end--
			}
			parts = append(parts, value[start:end], value[end:i+1])
			start = i + 1
		}
	}
	parts = append(parts, value[start:])
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	var lines []string
	for i, part := range parts {
		if i%2 == 1 {
			lines[len(lines)-1] += part
		} else {
			lines = append(lines, part)
		}
	}
	// removeEmpty
	out := lines[:0]
	for _, line := range lines {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func addToPath(path *diffPath, added, removed bool, oldPosInc int) *diffPath {
	last := path.last
	if last != nil && last.added == added && last.removed == removed {
		return &diffPath{oldPos: path.oldPos + oldPosInc, last: &diffComponent{count: last.count + 1, added: added, removed: removed, previous: last.previous}}
	}
	return &diffPath{oldPos: path.oldPos + oldPosInc, last: &diffComponent{count: 1, added: added, removed: removed, previous: last}}
}

func extractCommon(base *diffPath, newTokens, oldTokens []string, diagonal int) int {
	newLen, oldLen := len(newTokens), len(oldTokens)
	oldPos := base.oldPos
	newPos := oldPos - diagonal
	common := 0
	for newPos+1 < newLen && oldPos+1 < oldLen && oldTokens[oldPos+1] == newTokens[newPos+1] {
		newPos++
		oldPos++
		common++
	}
	if common > 0 {
		base.last = &diffComponent{count: common, previous: base.last}
	}
	base.oldPos = oldPos
	return newPos
}

func buildValues(last *diffComponent, newTokens, oldTokens []string) []*diffComponent {
	var components []*diffComponent
	for last != nil {
		components = append(components, last)
		next := last.previous
		last.previous = nil
		last = next
	}
	for i, j := 0, len(components)-1; i < j; i, j = i+1, j-1 {
		components[i], components[j] = components[j], components[i]
	}
	newPos, oldPos := 0, 0
	for _, component := range components {
		if !component.removed {
			component.value = strings.Join(newTokens[newPos:newPos+component.count], "")
			newPos += component.count
			if !component.added {
				oldPos += component.count
			}
		} else {
			component.value = strings.Join(oldTokens[oldPos:oldPos+component.count], "")
			oldPos += component.count
		}
	}
	return components
}

// diffLines is jsdiff `diffLines(old, new, { timeout })`; ok is false when
// the timeout passed before the edit script was found.
func diffLines(oldStr, newStr string, timeout time.Duration) ([]*diffComponent, bool) {
	oldTokens := tokenizeLines(oldStr)
	newTokens := tokenizeLines(newStr)
	newLen, oldLen := len(newTokens), len(oldTokens)
	editLength := 1
	maxEditLength := newLen + oldLen
	deadline := time.Now().Add(timeout)
	// bestPath is indexed by diagonal; offset keeps negative diagonals addressable.
	offset := maxEditLength + 1
	bestPath := make([]*diffPath, 2*offset+1)
	bestPath[offset] = &diffPath{oldPos: -1}
	newPos := extractCommon(bestPath[offset], newTokens, oldTokens, 0)
	if bestPath[offset].oldPos+1 >= oldLen && newPos+1 >= newLen {
		return buildValues(bestPath[offset].last, newTokens, oldTokens), true
	}
	const inf = int(^uint(0) >> 1)
	minDiagonal, maxDiagonal := -inf, inf
	for editLength <= maxEditLength && !time.Now().After(deadline) {
		low := max(minDiagonal, -editLength)
		high := min(maxDiagonal, editLength)
		for diagonal := low; diagonal <= high; diagonal += 2 {
			removePath := bestPath[offset+diagonal-1]
			addPath := bestPath[offset+diagonal+1]
			if removePath != nil {
				bestPath[offset+diagonal-1] = nil
			}
			canAdd := false
			if addPath != nil {
				addPathNewPos := addPath.oldPos - diagonal
				canAdd = 0 <= addPathNewPos && addPathNewPos < newLen
			}
			canRemove := removePath != nil && removePath.oldPos+1 < oldLen
			if !canAdd && !canRemove {
				bestPath[offset+diagonal] = nil
				continue
			}
			var basePath *diffPath
			if !canRemove || (canAdd && removePath.oldPos < addPath.oldPos) {
				basePath = addToPath(addPath, true, false, 0)
			} else {
				basePath = addToPath(removePath, false, true, 1)
			}
			newPos = extractCommon(basePath, newTokens, oldTokens, diagonal)
			if basePath.oldPos+1 >= oldLen && newPos+1 >= newLen {
				return buildValues(basePath.last, newTokens, oldTokens), true
			}
			bestPath[offset+diagonal] = basePath
			if basePath.oldPos+1 >= oldLen {
				maxDiagonal = min(maxDiagonal, diagonal-1)
			}
			if newPos+1 >= newLen {
				minDiagonal = max(minDiagonal, diagonal+1)
			}
		}
		editLength++
	}
	return nil, false
}

// splitPatchLines is jsdiff create.js `splitLines`.
func splitPatchLines(text string) []string {
	trailing := strings.HasSuffix(text, "\n")
	parts := strings.Split(text, "\n")
	result := make([]string, len(parts))
	for i, part := range parts {
		result[i] = part + "\n"
	}
	if trailing {
		return result[:len(result)-1]
	}
	last := result[len(result)-1]
	result[len(result)-1] = last[:len(last)-1]
	return result
}

// structuredPatchHunks is jsdiff `structuredPatch(...).hunks` with the given
// context; ok is false when the line diff timed out.
func structuredPatchHunks(oldStr, newStr string, context int, timeout time.Duration) ([]WorkspaceDiffHunk, bool) {
	diff, ok := diffLines(oldStr, newStr, timeout)
	if !ok {
		return nil, false
	}
	diff = append(diff, &diffComponent{lines: []string{}})
	contextLines := func(lines []string) []string {
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = " " + line
		}
		return out
	}
	hunks := []WorkspaceDiffHunk{}
	oldRangeStart, newRangeStart := 0, 0
	var curRange []string
	oldLine, newLine := 1, 1
	for i, current := range diff {
		lines := current.lines
		if lines == nil {
			lines = splitPatchLines(current.value)
		}
		current.lines = lines
		if current.added || current.removed {
			if oldRangeStart == 0 {
				oldRangeStart = oldLine
				newRangeStart = newLine
				if i > 0 {
					prev := diff[i-1].lines
					if context > 0 {
						curRange = contextLines(prev[max(0, len(prev)-context):])
					} else {
						curRange = []string{}
					}
					oldRangeStart -= len(curRange)
					newRangeStart -= len(curRange)
				}
			}
			prefix := "-"
			if current.added {
				prefix = "+"
			}
			for _, line := range lines {
				curRange = append(curRange, prefix+line)
			}
			if current.added {
				newLine += len(lines)
			} else {
				oldLine += len(lines)
			}
		} else {
			if oldRangeStart != 0 {
				if len(lines) <= context*2 && i < len(diff)-2 {
					curRange = append(curRange, contextLines(lines)...)
				} else {
					contextSize := min(len(lines), context)
					curRange = append(curRange, contextLines(lines[:contextSize])...)
					hunks = append(hunks, WorkspaceDiffHunk{
						OldStart: oldRangeStart, OldLines: oldLine - oldRangeStart + contextSize,
						NewStart: newRangeStart, NewLines: newLine - newRangeStart + contextSize,
						Lines: curRange,
					})
					oldRangeStart, newRangeStart = 0, 0
					curRange = nil
				}
			}
			oldLine += len(lines)
			newLine += len(lines)
		}
	}
	for h := range hunks {
		var lines []string
		for _, line := range hunks[h].Lines {
			if strings.HasSuffix(line, "\n") {
				lines = append(lines, line[:len(line)-1])
			} else {
				lines = append(lines, line, "\\ No newline at end of file")
			}
		}
		if lines == nil {
			lines = []string{}
		}
		hunks[h].Lines = lines
	}
	return hunks, true
}
