// Go-only (no DSH file): the subset of jsdiff v9.0.0 (`diff` on npm, BSD-3)
// that src/diff.ts and src/position.ts use — `structuredPatch` over `diffLines`
// with default options, and `parsePatch`. The Myers walk, its diagonal pruning
// and tie-breaking, the line tokenizer, the hunk builder, and the unified-diff
// parser are transcribed from libesm/diff/base.js, libesm/diff/line.js,
// libesm/patch/create.js and libesm/patch/parse.js so hunks match DSH exactly.

package forgegitlab

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// jsdiffComponent is one change object (`{count, added, removed, value}`).
type jsdiffComponent struct {
	count             int
	added             bool
	removed           bool
	value             string
	previousComponent *jsdiffComponent
}

type jsdiffPath struct {
	oldPos        int
	lastComponent *jsdiffComponent
}

// jsdiffTokenizeLines is line.js `tokenize` without options: each token is one
// line including its `\n` (or `\r\n`) terminator.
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
			lastComponent: &jsdiffComponent{count: last.count + 1, added: added, removed: removed, previousComponent: last.previousComponent},
		}
	}
	return &jsdiffPath{
		oldPos:        path.oldPos + oldPosInc,
		lastComponent: &jsdiffComponent{count: 1, added: added, removed: removed, previousComponent: last},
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
		basePath.lastComponent = &jsdiffComponent{count: commonCount, previousComponent: basePath.lastComponent}
	}
	basePath.oldPos = oldPos
	return newPos
}

// jsdiffBuildValues is base.js `buildValues`: the linked components in order,
// with each one's value.
func jsdiffBuildValues(lastComponent *jsdiffComponent, newTokens, oldTokens []string) []*jsdiffComponent {
	components := []*jsdiffComponent{}
	for lastComponent != nil {
		components = append(components, lastComponent)
		next := lastComponent.previousComponent
		lastComponent.previousComponent = nil
		lastComponent = next
	}
	for left, right := 0, len(components)-1; left < right; left, right = left+1, right-1 {
		components[left], components[right] = components[right], components[left]
	}
	newPos, oldPos := 0, 0
	for _, component := range components {
		if !component.removed {
			end := newPos + component.count
			if end > len(newTokens) {
				end = len(newTokens)
			}
			component.value = strings.Join(newTokens[newPos:end], "")
			newPos += component.count
			if !component.added {
				oldPos += component.count
			}
			continue
		}
		end := oldPos + component.count
		if end > len(oldTokens) {
			end = len(oldTokens)
		}
		component.value = strings.Join(oldTokens[oldPos:end], "")
		oldPos += component.count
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
			removePath := bestPath[diagonalPath-1]
			if removePath != nil {
				delete(bestPath, diagonalPath-1)
			}
			addPath := bestPath[diagonalPath+1]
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

// jsdiffHunk is one hunk of a patch: the ranges it covers and its lines.
type jsdiffHunk struct {
	oldStart int
	oldLines int
	newStart int
	newLines int
	lines    []string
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

// jsdiffHunkHeader matches one `@@` line as parse.js splits it.
var jsdiffHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// errNotAPatch is what `parsePatch` throws for a diff whose hunk counts
// disagree with its lines.
var errNotAPatch = errors.New("jsdiff: hunk line counts do not match")

// jsdiffParseHunks is `parsePatch(diff)` flattened to its hunks. Only the
// hunk structure matters here (positions and hunks of one file), so file
// headers and extended headers are skipped; a malformed hunk still fails, as
// the parser throws.
func jsdiffParseHunks(patch string) ([]jsdiffHunk, error) {
	lines := strings.Split(patch, "\n")
	hunks := []jsdiffHunk{}
	for index := 0; index < len(lines); {
		line := lines[index]
		if !strings.HasPrefix(line, "@@ ") {
			index++
			continue
		}
		match := jsdiffHunkHeader.FindStringSubmatch(line)
		if match == nil {
			return nil, errNotAPatch
		}
		oldStart, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, errNotAPatch
		}
		oldLines := 1
		if match[2] != "" {
			if oldLines, err = strconv.Atoi(match[2]); err != nil {
				return nil, errNotAPatch
			}
		}
		newStart, err := strconv.Atoi(match[3])
		if err != nil {
			return nil, errNotAPatch
		}
		newLines := 1
		if match[4] != "" {
			if newLines, err = strconv.Atoi(match[4]); err != nil {
				return nil, errNotAPatch
			}
		}
		// A side with no lines is numbered from the line before it.
		if oldLines == 0 {
			oldStart++
		}
		if newLines == 0 {
			newStart++
		}
		hunk := jsdiffHunk{oldStart: oldStart, oldLines: oldLines, newStart: newStart, newLines: newLines}
		index++
		addCount, removeCount := 0, 0
		for index < len(lines) && (removeCount < oldLines || addCount < newLines || strings.HasPrefix(lines[index], "\\")) {
			text := lines[index]
			operation := byte(' ')
			if len(text) > 0 {
				operation = text[0]
			} else if index == len(lines)-1 {
				// The last line of a patch that ends with a newline is empty
				// and is not hunk body.
				return nil, errNotAPatch
			}
			switch operation {
			case '+':
				hunk.lines = append(hunk.lines, text)
				addCount++
			case '-':
				hunk.lines = append(hunk.lines, text)
				removeCount++
			case ' ':
				hunk.lines = append(hunk.lines, text)
				addCount++
				removeCount++
			case '\\':
				hunk.lines = append(hunk.lines, text)
			default:
				return nil, errNotAPatch
			}
			index++
		}
		if addCount == 0 && hunk.newLines == 1 {
			hunk.newLines = 0
		}
		if removeCount == 0 && hunk.oldLines == 1 {
			hunk.oldLines = 0
		}
		if addCount != hunk.newLines || removeCount != hunk.oldLines {
			return nil, errNotAPatch
		}
		// A line that looks like more hunk body means the counts were wrong,
		// unless it is a file header of the next file.
		if index < len(lines) && lines[index] != "" && strings.ContainsRune("+ -", rune(lines[index][0])) &&
			!isPatchFileHeader(lines[index]) {
			return nil, errNotAPatch
		}
		hunks = append(hunks, hunk)
	}
	return hunks, nil
}

// isPatchFileHeader reports whether line is a `--- ` or `+++ ` file header.
func isPatchFileHeader(line string) bool {
	return strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ")
}

// textPatch is the `---`, `+++`, and hunk lines of a patch with three lines of
// context, as Git writes them.
func textPatch(oldName, newName, before, after string) string {
	hunks := jsdiffStructuredPatch(before, after, 3)
	// Git numbers an empty side from the line before it, so an added or
	// deleted file's empty side starts at 0.
	start := func(line, count int) int {
		if count == 0 {
			return line - 1
		}
		return line
	}
	parts := make([]string, 0, len(hunks))
	for _, hunk := range hunks {
		parts = append(parts, fmt.Sprintf("@@ -%d,%d +%d,%d @@\n%s\n",
			start(hunk.oldStart, hunk.oldLines), hunk.oldLines, start(hunk.newStart, hunk.newLines), hunk.newLines,
			strings.Join(hunk.lines, "\n")))
	}
	return fmt.Sprintf("--- %s\n+++ %s\n%s", oldName, newName, strings.Join(parts, ""))
}
