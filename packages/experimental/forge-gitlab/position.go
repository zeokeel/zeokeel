// Port of DSH packages/experimental/forge-gitlab/src/position.ts.
//
// Diff note positions on the lines of one file of a GitLab merge request diff
// version.

package forgegitlab

import (
	"crypto/sha1"
	"encoding/hex"
	"strconv"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// VersionFile is one changed file of a diff version.
type VersionFile struct {
	// OldPath is the path on the old side.
	OldPath string
	// NewPath is the path on the new side.
	NewPath string
	// Diff is the unified diff of the file, with or without its `---` and `+++`
	// lines.
	Diff string
}

// PositionVersion is the commits of the diff version a position addresses.
type PositionVersion struct {
	// Base is the merge base the version's diff starts at.
	Base string
	// Start is the target branch tip GitLab recorded with the version.
	Start string
	// Head is the head the version's diff ends at.
	Head string
}

// positionLine is one line of a file's diff as a diff note position names it.
type positionLine struct {
	// Type is `new` for an added line, `old` for a deleted line, nil for a
	// line both sides hold.
	Type *string
	// OldLine is the line number on the old side, nil for an added line.
	OldLine *int
	// NewLine is the line number on the new side, nil for a deleted line.
	NewLine *int
	// LineCode is GitLab's line code: the SHA-1 of the file path and the
	// line's numbers on both sides.
	LineCode string
}

// TextPosition builds the `position` of a diff note on the lines of a comment.
// GitLab places a note only on a line whose numbers on both sides it can match:
// an added line names its new line, a deleted line its old line, and a line both
// sides hold names both, inside or outside the file's hunks. A range is the
// position of its last line with a `line_range` from its first line to its last,
// each with GitLab's line code.
func TextPosition(version PositionVersion, file VersionFile, comment forge.ForgeLineComment) map[string]any {
	// GitLab's line codes hash the file's path on the new side, which a deleted
	// file keeps.
	sum := sha1.Sum([]byte(file.NewPath))
	hash := hex.EncodeToString(sum[:])
	end, ok := lineOf(file.Diff, comment.Side, comment.EndLine, hash)
	if !ok {
		return nil
	}
	start := end
	if comment.StartLine != comment.EndLine {
		start, ok = lineOf(file.Diff, comment.Side, comment.StartLine, hash)
		if !ok {
			return nil
		}
	}
	position := map[string]any{
		"position_type": "text",
		"base_sha":      version.Base,
		"start_sha":     version.Start,
		"head_sha":      version.Head,
		"old_path":      file.OldPath,
		"new_path":      file.NewPath,
		"old_line":      nil,
		"new_line":      nil,
	}
	if end.OldLine != nil {
		position["old_line"] = *end.OldLine
	}
	if end.NewLine != nil {
		position["new_line"] = *end.NewLine
	}
	if comment.StartLine != comment.EndLine {
		position["line_range"] = map[string]any{
			"start": positionLineJSON(start),
			"end":   positionLineJSON(end),
		}
	}
	return position
}

// positionLineJSON is one line of a `line_range`.
func positionLineJSON(line positionLine) map[string]any {
	value := map[string]any{"type": nil, "old_line": nil, "new_line": nil, "line_code": line.LineCode}
	if line.Type != nil {
		value["type"] = *line.Type
	}
	if line.OldLine != nil {
		value["old_line"] = *line.OldLine
	}
	if line.NewLine != nil {
		value["new_line"] = *line.NewLine
	}
	return value
}

// lineOf numbers one line of a side in a file's diff. Lines between and after
// hunks are unchanged, so their other side follows from the lines the hunks
// before them added and deleted.
func lineOf(diff, side string, line int, hash string) (positionLine, bool) {
	hunks, err := jsdiffParseHunks(diff)
	if err != nil {
		// A diff whose hunk counts disagree with its lines places no line.
		return positionLine{}, false
	}
	if line < 1 {
		return positionLine{}, false
	}
	found := func(kind *string, oldPos, newPos int) positionLine {
		entry := positionLine{Type: kind, LineCode: hash + "_" + strconv.Itoa(oldPos) + "_" + strconv.Itoa(newPos)}
		if kind == nil || *kind != "new" {
			old := oldPos
			entry.OldLine = &old
		}
		if kind == nil || *kind != "old" {
			current := newPos
			entry.NewLine = &current
		}
		return entry
	}
	// Unchanged lines after the hunks read so far number this many more lines
	// on the new side than on the old.
	shift := 0
	for _, hunk := range hunks {
		// Git numbers a side without lines from the line before it, which the
		// parser numbers from the line after.
		oldPos := hunk.oldStart
		if hunk.oldLines == 0 {
			oldPos = hunk.oldStart - 1
		}
		newPos := hunk.newStart
		if hunk.newLines == 0 {
			newPos = hunk.newStart - 1
		}
		first := oldPos
		if side == "R" {
			first = newPos
		}
		if line < first {
			break
		}
		for _, text := range hunk.lines {
			switch {
			case strings.HasPrefix(text, "+"):
				if side == "R" && newPos == line {
					kind := "new"
					return found(&kind, oldPos, newPos), true
				}
				newPos++
			case strings.HasPrefix(text, "-"):
				if side == "L" && oldPos == line {
					kind := "old"
					return found(&kind, oldPos, newPos), true
				}
				oldPos++
			case !strings.HasPrefix(text, "\\"):
				at := oldPos
				if side == "R" {
					at = newPos
				}
				if at == line {
					return found(nil, oldPos, newPos), true
				}
				oldPos++
				newPos++
			}
		}
		shift = newPos - oldPos
	}
	if side == "R" {
		return found(nil, line-shift, line), true
	}
	return found(nil, line, line+shift), true
}
