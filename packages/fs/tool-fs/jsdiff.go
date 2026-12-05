// Go-only (no DSH file): the subset of jsdiff v9.0.0 (`diff` on npm, BSD-3)
// that src/diff.ts uses — `structuredPatch` over `diffLines` with default
// options. The Myers walk, its diagonal pruning and tie-breaking, the line
// tokenizer, and the hunk builder are transcribed from
// libesm/diff/base.js, libesm/diff/line.js and libesm/patch/create.js so
// hunks match DSH exactly.

package toolfs

import "strings"

// jsdiffComponent is one change object (`{count, added, removed, value}`).
type jsdiffComponent struct {
	count    int
	added    bool
	removed  bool
	value    string
	previous *jsdiffComponent
}

type jsdiffPath struct {
	oldPos        int
	lastComponent *jsdiffComponent
}

// jsdiffTokenizeLines is line.js `tokenize` without options: each token is
// one line including its `\n` (or `\r\n`) terminator; empty tokens dropped.
func jsdiffTokenizeLines(value string) []string {
	tokens := []string{}
	for len(value) > 0 {
		index := strings.IndexByte(value, '\n')
		if index < 0 {
			tokens = append(tokens, value)
			break
		}
		tokens = append(tokens, value[:index+1])
		value = value[index+1:]
	}
	return tokens
}

func jsdiffAddToPath(path *jsdiffPath, added, removed bool, oldPosInc int) *jsdiffPath {
	last := path.lastComponent
	if last != nil && last.added == added && last.removed == removed {
		return &jsdiffPath{
			oldPos:        path.oldPos + oldPosInc,
			lastComponent: &jsdiffComponent{count: last.count + 1, added: added, removed: removed, previous: last.previous},
		}
	}
	return &jsdiffPath{
		oldPos:        path.oldPos + oldPosInc,
		lastComponent: &jsdiffComponent{count: 1, added: added, removed: removed, previous: last},
	}
}

func jsdiffExtractCommon(basePath *jsdiffPath, newTokens, oldTokens []string, diagonalPath int) int {
	newLen, oldLen := len(newTokens), len(oldTokens)
	oldPos := basePath.oldPos
	newPos := oldPos - diagonalPath
	commonCount := 0
	for newPos+1 < newLen && oldPos+1 < oldLen && oldTokens[oldPos+1] == newTokens[newPos+1] {
		newPos++
		oldPos++
		commonCount++
	}
	if commonCount > 0 {
		basePath.lastComponent = &jsdiffComponent{count: commonCount, previous: basePath.lastComponent}
	}
	basePath.oldPos = oldPos
	return newPos
}

func jsdiffBuildValues(lastComponent *jsdiffComponent, newTokens, oldTokens []string) []*jsdiffComponent {
	components := []*jsdiffComponent{}
	for lastComponent != nil {
		components = append(components, lastComponent)
		next := lastComponent.previous
		lastComponent.previous = nil
		lastComponent = next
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

// jsdiffDiffLines is `diffLines(oldStr, newStr)` with default options.
func jsdiffDiffLines(oldStr, newStr string) []*jsdiffComponent {
	oldTokens := jsdiffTokenizeLines(oldStr)
	newTokens := jsdiffTokenizeLines(newStr)
	newLen, oldLen := len(newTokens), len(oldTokens)
	editLength := 1
	maxEditLength := newLen + oldLen
	bestPath := map[int]*jsdiffPath{0: {oldPos: -1}}
	newPos := jsdiffExtractCommon(bestPath[0], newTokens, oldTokens, 0)
	if bestPath[0].oldPos+1 >= oldLen && newPos+1 >= newLen {
		return jsdiffBuildValues(bestPath[0].lastComponent, newTokens, oldTokens)
	}
	const inf = int(^uint(0) >> 1)
	minDiagonalToConsider, maxDiagonalToConsider := -inf, inf
	for editLength <= maxEditLength {
		for diagonalPath := max(minDiagonalToConsider, -editLength); diagonalPath <= min(maxDiagonalToConsider, editLength); diagonalPath += 2 {
			removePath, addPath := bestPath[diagonalPath-1], bestPath[diagonalPath+1]
			if removePath != nil {
				delete(bestPath, diagonalPath-1)
			}
			canAdd := false
			if addPath != nil {
				addPathNewPos := addPath.oldPos - diagonalPath
				canAdd = 0 <= addPathNewPos && addPathNewPos < newLen
			}
			canRemove := removePath != nil && removePath.oldPos+1 < oldLen
			if !canAdd && !canRemove {
				delete(bestPath, diagonalPath)
				continue
			}
			var basePath *jsdiffPath
			if !canRemove || (canAdd && removePath.oldPos < addPath.oldPos) {
				basePath = jsdiffAddToPath(addPath, true, false, 0)
			} else {
				basePath = jsdiffAddToPath(removePath, false, true, 1)
			}
			newPos = jsdiffExtractCommon(basePath, newTokens, oldTokens, diagonalPath)
			if basePath.oldPos+1 >= oldLen && newPos+1 >= newLen {
				return jsdiffBuildValues(basePath.lastComponent, newTokens, oldTokens)
			}
			bestPath[diagonalPath] = basePath
			if basePath.oldPos+1 >= oldLen {
				maxDiagonalToConsider = min(maxDiagonalToConsider, diagonalPath-1)
			}
			if newPos+1 >= newLen {
				minDiagonalToConsider = max(minDiagonalToConsider, diagonalPath+1)
			}
		}
		editLength++
	}
	return nil
}

// jsdiffHunk is one structuredPatch hunk.
type jsdiffHunk struct {
	oldStart, oldLines, newStart, newLines int
	lines                                  []string
}

// jsdiffSplitLines is create.js `splitLines`.
func jsdiffSplitLines(text string) []string {
	hasTrailingNl := strings.HasSuffix(text, "\n")
	parts := strings.Split(text, "\n")
	result := make([]string, len(parts))
	for i, part := range parts {
		result[i] = part + "\n"
	}
	if hasTrailingNl {
		result = result[:len(result)-1]
	} else {
		last := result[len(result)-1]
		result[len(result)-1] = last[:len(last)-1]
	}
	return result
}

// jsdiffStructuredPatch is `structuredPatch(”, ”, oldStr, newStr,
// undefined, undefined, { context })`, returning only the hunks.
func jsdiffStructuredPatch(oldStr, newStr string, context int) []jsdiffHunk {
	diff := jsdiffDiffLines(oldStr, newStr)
	type entry struct {
		added, removed bool
		lines          []string
	}
	entries := make([]entry, 0, len(diff)+1)
	for _, component := range diff {
		entries = append(entries, entry{added: component.added, removed: component.removed, lines: jsdiffSplitLines(component.value)})
	}
	entries = append(entries, entry{lines: []string{}})
	contextLines := func(lines []string) []string {
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = " " + line
		}
		return out
	}
	hunks := []jsdiffHunk{}
	oldRangeStart, newRangeStart := 0, 0
	curRange := []string{}
	oldLine, newLine := 1, 1
	for i := range entries {
		current := entries[i]
		lines := current.lines
		if current.added || current.removed {
			if oldRangeStart == 0 {
				oldRangeStart = oldLine
				newRangeStart = newLine
				if i > 0 {
					prev := entries[i-1].lines
					curRange = []string{}
					if context > 0 {
						curRange = contextLines(prev[max(0, len(prev)-context):])
					}
					oldRangeStart -= len(curRange)
					newRangeStart -= len(curRange)
				}
			}
			for _, line := range lines {
				if current.added {
					curRange = append(curRange, "+"+line)
				} else {
					curRange = append(curRange, "-"+line)
				}
			}
			if current.added {
				newLine += len(lines)
			} else {
				oldLine += len(lines)
			}
		} else {
			if oldRangeStart != 0 {
				if len(lines) <= context*2 && i < len(entries)-2 {
					curRange = append(curRange, contextLines(lines)...)
				} else {
					contextSize := min(len(lines), context)
					curRange = append(curRange, contextLines(lines[:contextSize])...)
					hunks = append(hunks, jsdiffHunk{
						oldStart: oldRangeStart,
						oldLines: oldLine - oldRangeStart + contextSize,
						newStart: newRangeStart,
						newLines: newLine - newRangeStart + contextSize,
						lines:    curRange,
					})
					oldRangeStart, newRangeStart = 0, 0
					curRange = []string{}
				}
			}
			oldLine += len(lines)
			newLine += len(lines)
		}
	}
	for h := range hunks {
		lines := hunks[h].lines
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			if strings.HasSuffix(line, "\n") {
				out = append(out, line[:len(line)-1])
			} else {
				out = append(out, line, "\\ No newline at end of file")
			}
		}
		hunks[h].lines = out
	}
	return hunks
}
