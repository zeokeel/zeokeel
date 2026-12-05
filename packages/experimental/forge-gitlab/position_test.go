// Port of DSH tests/position.spec.ts.

package forgegitlab

import (
	"crypto/sha1"
	"encoding/hex"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// positionVersion is the diff version the position tests place comments in.
var positionVersion = PositionVersion{Base: repeated("b"), Start: repeated("c"), Head: repeated("a")}

// lineCode is the code GitLab computes for one line of one file.
func lineCode(path string, oldPos, newPos int) string {
	sum := sha1.Sum([]byte(path))
	return hex.EncodeToString(sum[:]) + "_" + jsInt(oldPos) + "_" + jsInt(newPos)
}

// changedFile is the diff GitLab recorded for a file that changes lines 5-6,
// deletes line 20, and inserts a line after line 30.
var changedFile = VersionFile{OldPath: "src/app.js", NewPath: "src/app.js", Diff: joinLines([]string{
	"--- a/src/app.js", "+++ b/src/app.js",
	"@@ -2,8 +2,8 @@ export const value1 = 1", " v2", " v3", " v4", "-v5", "-v6", "+five", "+six", " v7", " v8", " v9",
	"@@ -17,7 +17,6 @@ export const value16 = 16", " v17", " v18", " v19", "-v20", " v21", " v22", " v23",
	"@@ -28,6 +27,7 @@ export const value27 = 27", " v28", " v29", " v30", "+inserted", " v31", " v32", " v33", "\\ No newline at end of file",
})}

// lineComment is a comment on one side of a file.
func lineComment(side string, startLine int, endLine int) forge.ForgeLineComment {
	if endLine == 0 {
		endLine = startLine
	}
	return forge.ForgeLineComment{Path: "src/app.js", Side: side, StartLine: startLine, EndLine: endLine, Body: "x"}
}

func TestNamesTheVersionPathsAndAnAddedLineByItsNewLine(t *testing.T) {
	got := TextPosition(positionVersion, changedFile, lineComment("R", 6, 0))
	want := map[string]any{
		"position_type": "text", "base_sha": repeated("b"), "start_sha": repeated("c"), "head_sha": repeated("a"),
		"old_path": "src/app.js", "new_path": "src/app.js", "old_line": nil, "new_line": 6,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("position = %#v; want %#v", got, want)
	}
}

func TestNumbersLinesOnBothSides(t *testing.T) {
	cases := []struct {
		label   string
		side    string
		line    int
		oldLine any
		newLine any
	}{
		{"a deleted line", "L", 20, 20, nil},
		{"an unchanged line on the new side", "R", 4, 4, 4},
		{"an unchanged line on the old side", "L", 22, 22, 21},
		{"a line between hunks", "R", 12, 12, 12},
		{"a line after a deletion and before an insertion", "R", 26, 27, 26},
		{"a line after the last hunk", "R", 38, 38, 38},
		{"an old line after the last hunk", "L", 38, 38, 38},
		{"a line before the first hunk", "R", 1, 1, 1},
	}
	for _, entry := range cases {
		position := TextPosition(positionVersion, changedFile, lineComment(entry.side, entry.line, 0))
		if position == nil {
			t.Errorf("%s: no position", entry.label)
			continue
		}
		if !reflect.DeepEqual(position["old_line"], entry.oldLine) || !reflect.DeepEqual(position["new_line"], entry.newLine) {
			t.Errorf("%s: old_line = %#v, new_line = %#v; want %#v, %#v", entry.label,
				position["old_line"], position["new_line"], entry.oldLine, entry.newLine)
		}
	}
}

func TestPlacesARangeAtItsLastLineWithBothEnds(t *testing.T) {
	right := TextPosition(positionVersion, changedFile, lineComment("R", 3, 6))
	if right == nil {
		t.Fatal("no position")
	}
	rangeValue, ok := right["line_range"].(map[string]any)
	if !ok {
		t.Fatalf("line_range = %#v", right["line_range"])
	}
	wantStart := map[string]any{"type": nil, "old_line": 3, "new_line": 3, "line_code": lineCode("src/app.js", 3, 3)}
	wantEnd := map[string]any{"type": "new", "old_line": nil, "new_line": 6, "line_code": lineCode("src/app.js", 7, 6)}
	if !reflect.DeepEqual(rangeValue["start"], wantStart) || !reflect.DeepEqual(rangeValue["end"], wantEnd) {
		t.Errorf("range = %#v", rangeValue)
	}
	if right["old_line"] != nil || right["new_line"] != 6 {
		t.Errorf("position = %#v", right)
	}
	left := TextPosition(positionVersion, changedFile, lineComment("L", 4, 6))
	if left == nil {
		t.Fatal("no left position")
	}
	leftRange, ok := left["line_range"].(map[string]any)
	if !ok {
		t.Fatalf("line_range = %#v", left["line_range"])
	}
	wantEnd = map[string]any{"type": "old", "old_line": 6, "new_line": nil, "line_code": lineCode("src/app.js", 6, 5)}
	if !reflect.DeepEqual(leftRange["end"], wantEnd) || left["old_line"] != 6 || left["new_line"] != nil {
		t.Errorf("left = %#v", left)
	}
}

func TestNumbersAnAddedFileFromAnEmptySideAndHashesARenamedFile(t *testing.T) {
	added := VersionFile{OldPath: "new.js", NewPath: "new.js", Diff: "--- /dev/null\n+++ b/new.js\n@@ -0,0 +1,2 @@\n+a\n+b\n"}
	position := TextPosition(positionVersion, added, lineCommentOn("new.js", "R", 1, 2))
	rangeValue, ok := position["line_range"].(map[string]any)
	if !ok {
		t.Fatalf("added position = %#v", position)
	}
	start := rangeValue["start"].(map[string]any)
	end := rangeValue["end"].(map[string]any)
	if start["line_code"] != lineCode("new.js", 0, 1) || end["type"] != "new" || end["new_line"] != 2 ||
		end["line_code"] != lineCode("new.js", 0, 2) {
		t.Errorf("added range = %#v", rangeValue)
	}
	deleted := VersionFile{OldPath: "gone.js", NewPath: "gone.js", Diff: "@@ -1,2 +0,0 @@\n-a\n-b\n"}
	deletedPosition := TextPosition(positionVersion, deleted, lineCommentOn("gone.js", "L", 2, 0))
	if deletedPosition["old_line"] != 2 || deletedPosition["new_line"] != nil {
		t.Errorf("deleted position = %#v", deletedPosition)
	}
	renamed := VersionFile{OldPath: "old.js", NewPath: "new.js", Diff: "@@ -1,2 +1,2 @@\n a\n-b\n+c\n"}
	renamedPosition := TextPosition(positionVersion, renamed, lineCommentOn("new.js", "R", 1, 2))
	if renamedPosition["old_path"] != "old.js" || renamedPosition["new_path"] != "new.js" {
		t.Errorf("renamed position = %#v", renamedPosition)
	}
	rangeValue, ok = renamedPosition["line_range"].(map[string]any)
	if !ok || rangeValue["start"].(map[string]any)["line_code"] != lineCode("new.js", 1, 1) {
		t.Errorf("renamed range = %#v", renamedPosition["line_range"])
	}
}

func TestPlacesNoCommentOnAnImpossibleLineOrAnUnparseableDiff(t *testing.T) {
	if got := TextPosition(positionVersion, changedFile, lineComment("R", 0, 0)); got != nil {
		t.Errorf("line 0 = %#v", got)
	}
	if got := TextPosition(positionVersion, changedFile, lineComment("R", 0, 3)); got != nil {
		t.Errorf("range from 0 = %#v", got)
	}
	broken := changedFile
	broken.Diff = "@@ -1,5 +1,5 @@\n a\n@@ -9 +9 @@\n b\n"
	if got := TextPosition(positionVersion, broken, lineComment("R", 1, 0)); got != nil {
		t.Errorf("unparseable diff = %#v", got)
	}
}

// lineCommentOn is a comment on one side of a named file.
func lineCommentOn(path, side string, startLine, endLine int) forge.ForgeLineComment {
	if endLine == 0 {
		endLine = startLine
	}
	return forge.ForgeLineComment{Path: path, Side: side, StartLine: startLine, EndLine: endLine, Body: "x"}
}
