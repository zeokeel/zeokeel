// Byte-level comparison with jsdiff 9.0.0 (`diff` on npm), the library DSH's
// src/diff.ts calls. The golden file is produced by
// `node tools/dshgolden/tool-fs-diff.mjs`, which imports only the published
// npm package and applies the same call DSH makes
// (`structuredPatch('', '', before, after, undefined, undefined, {context: 3})`)
// followed by the same per-hunk projection `computeHunkDiffs` performs.

package toolfs

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

type jsdiffGolden struct {
	Context int `json:"context"`
	Cases   []struct {
		Name   string           `json:"name"`
		Before string           `json:"before"`
		After  string           `json:"after"`
		Diffs  []tools.FileDiff `json:"diffs"`
	} `json:"cases"`
}

func TestComputeHunkDiffsMatchesJSDiff(t *testing.T) {
	raw, err := os.ReadFile("testdata/jsdiff-hunks.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden jsdiffGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.Context != DIFF_CONTEXT {
		t.Fatalf("golden context %d != DIFF_CONTEXT %d", golden.Context, DIFF_CONTEXT)
	}
	if len(golden.Cases) < 10 {
		t.Fatalf("golden has only %d cases", len(golden.Cases))
	}
	for _, c := range golden.Cases {
		got := ComputeHunkDiffs("f.txt", c.Before, c.After)
		if len(got) != len(c.Diffs) {
			t.Fatalf("%s: %d hunks, want %d\n got %+v\nwant %+v", c.Name, len(got), len(c.Diffs), got, c.Diffs)
		}
		for i := range got {
			if !sameTextPtr(got[i].OldText, c.Diffs[i].OldText) || got[i].NewText != c.Diffs[i].NewText || got[i].Path != c.Diffs[i].Path {
				t.Fatalf("%s hunk %d:\n got %+v\nwant %+v", c.Name, i, got[i], c.Diffs[i])
			}
		}
	}
}

func sameTextPtr(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
