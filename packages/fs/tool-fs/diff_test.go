// Port of DSH packages/fs/tool-fs/tests/diff.spec.ts.

package toolfs

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func numberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line%d\n", i)
	}
	return b.String()
}

func TestComputeHunkDiffs(t *testing.T) {
	before := numberedLines(8)
	if got := toJSON(t, ComputeHunkDiffs("f.txt", before, strings.Replace(before, "line4", "CHANGED", 1))); got != `[{"path":"f.txt","oldText":"line1\nline2\nline3\nline4\nline5\nline6\nline7","newText":"line1\nline2\nline3\nCHANGED\nline5\nline6\nline7"}]` {
		t.Fatal(got)
	}
	before = numberedLines(20)
	diffs := ComputeHunkDiffs("f.txt", before, strings.Replace(strings.Replace(before, "line3\n", "A\n", 1), "line16", "B", 1))
	if len(diffs) != 2 || !strings.Contains(*diffs[0].OldText, "line3") || !strings.Contains(diffs[0].NewText, "A") ||
		!strings.Contains(*diffs[1].OldText, "line16") || !strings.Contains(diffs[1].NewText, "B") ||
		strings.Contains(diffs[0].NewText, "B") || strings.Contains(diffs[1].NewText, "\nA\n") {
		t.Fatal(toJSON(t, diffs))
	}
	if got := toJSON(t, ComputeHunkDiffs("f.txt", "same\n", "same\n")); got != "[]" {
		t.Fatal(got)
	}
	if got := toJSON(t, ComputeHunkDiffs("f.txt", "", "brand new\n")); got != `[{"path":"f.txt","oldText":null,"newText":"brand new"}]` {
		t.Fatal(got)
	}
	if got := toJSON(t, ComputeHunkDiffs("f.txt", "gone\n", "")); got != `[{"path":"f.txt","oldText":"gone","newText":""}]` {
		t.Fatal(got)
	}
	if got := toJSON(t, ComputeHunkDiffs("f.txt", "x", "y")); got != `[{"path":"f.txt","oldText":"x","newText":"y"}]` {
		t.Fatal(got)
	}
	if DIFF_CONTEXT != 3 {
		t.Fatal(DIFF_CONTEXT)
	}
	diff := ComputeHunkDiffs("f.txt", before, strings.Replace(before, "line10", "CHANGED", 1))[0]
	if old := strings.Split(*diff.OldText, "\n"); len(old) != 7 || old[0] != "line7" || len(strings.Split(diff.NewText, "\n")) != 7 {
		t.Fatal(toJSON(t, diff))
	}
}

func TestDiffsFromMeta(t *testing.T) {
	for _, good := range []string{`[{"path":"f.txt","oldText":"a","newText":"b"}]`, `[{"path":"f.txt","oldText":null,"newText":"x"}]`} {
		if got := toJSON(t, DiffsFromMeta(json.RawMessage(`{"diffs":`+good+`}`))); got != good {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{"", "null", `"nope"`, "[]", "{}", `{"diffs":[]}`, `{"diffs":"x"}`,
		`{"diffs":[{"path":"f.txt","oldText":"a"}]}`, `{"diffs":[{"path":1,"oldText":"a","newText":"b"}]}`,
		`{"diffs":[{"path":"f","oldText":5,"newText":"b"}]}`, `{"diffs":[{"path":"f","oldText":"a","newText":7}]}`,
		`{"diffs":[null]}`, `{"diffs":["x"]}`, `{"diffs":[[]]}`} {
		var raw json.RawMessage
		if bad != "" {
			raw = json.RawMessage(bad)
		}
		if DiffsFromMeta(raw) != nil {
			t.Fatal(bad)
		}
	}
}
