// Byte-level comparison with jsdiff 9.0.0 (`diff` on npm), the library DSH's
// src/compare.ts calls. The golden file is produced by
// `node tools/dshgolden/tool-fs-diff.mjs`, which imports only the published
// npm package, terminates both sides like `compareText`, and then applies the
// same call (`structuredPatch('', '', old, new, undefined, undefined,
// {context: 3, timeout})`).

package workspacechanges

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type compareGolden struct {
	Context int `json:"context"`
	Cases   []struct {
		Name    string              `json:"name"`
		Before  *string             `json:"before"`
		After   *string             `json:"after"`
		Coarse  bool                `json:"coarse"`
		Added   int                 `json:"added"`
		Deleted int                 `json:"deleted"`
		Hunks   []WorkspaceDiffHunk `json:"hunks"`
	} `json:"cases"`
}

func TestCompareTextMatchesJSDiff(t *testing.T) {
	raw, err := os.ReadFile("testdata/jsdiff-compare.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden compareGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.Context != contextLines {
		t.Fatalf("golden context %d != contextLines %d", golden.Context, contextLines)
	}
	if len(golden.Cases) < 10 {
		t.Fatalf("golden has only %d cases", len(golden.Cases))
	}
	for _, c := range golden.Cases {
		got := CompareText(c.Before, c.After, 30_000)
		if got.Coarse != c.Coarse || got.Added != c.Added || got.Deleted != c.Deleted {
			t.Fatalf("%s: %+v, want coarse=%v added=%d deleted=%d", c.Name, got, c.Coarse, c.Added, c.Deleted)
		}
		hunks := got.Hunks
		if hunks == nil {
			hunks = []WorkspaceDiffHunk{}
		}
		want := c.Hunks
		if want == nil {
			want = []WorkspaceDiffHunk{}
		}
		if !reflect.DeepEqual(hunks, want) {
			t.Fatalf("%s hunks:\n got %+v\nwant %+v", c.Name, hunks, want)
		}
	}
}
