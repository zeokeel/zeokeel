// Ports of DSH packages/deliverables/workspace-changes/tests/numstat.spec.ts,
// paths.spec.ts, capture.spec.ts, and compare.spec.ts.

package workspacechanges

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestParseNumstatReadsPlainBinaryAndRenameRecords(t *testing.T) {
	output := strings.Join([]string{"3\t1\tsrc/a.ts", "-\t-\timg.png", "2\t0\t", "old.txt", "new.txt", ""}, "\x00")
	got, err := ParseNumstat(output)
	if err != nil {
		t.Fatal(err)
	}
	want := []NumstatEntry{
		{Path: "src/a.ts", Added: 3, Deleted: 1},
		{Path: "img.png", Binary: true},
		{Path: "new.txt", OldPath: "old.txt", Added: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if got, _ := ParseNumstat(""); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	for input, message := range map[string]string{
		"1\t1\ta.txt":           "NUL-terminated",
		"garbage\x00":           "malformed numstat record",
		"1\t0\t\x00old.txt\x00": "rename",
		"1\ta.txt\x00":          "malformed numstat record",
	} {
		if _, err := ParseNumstat(input); err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("%q: %v", input, err)
		}
	}
	tabs, err := ParseNumstat(strings.Join([]string{"1\t0\ta\tb.txt", "2\t0\t", "old\tx", "new\ty", ""}, "\x00"))
	if err != nil || !reflect.DeepEqual(tabs, []NumstatEntry{{Path: "a\tb.txt", Added: 1}, {Path: "new\ty", OldPath: "old\tx", Added: 2}}) {
		t.Fatalf("%+v %v", tabs, err)
	}
}

func TestDisplayAndDurablePaths(t *testing.T) {
	if filepath.Separator != '/' {
		t.Skip("POSIX path fixtures")
	}
	cwd, root, home := "/home/u/proj/pkg", "/home/u/proj", "/home/u"
	for _, c := range [][2]string{
		{DisplayPathOf("/home/u/proj/pkg/src/a.ts", cwd, root, home), "src/a.ts"},
		{DisplayPathOf("/home/u/proj/other/b.ts", cwd, root, home), "../other/b.ts"},
		{DisplayPathOf("/home/u/.zshrc", cwd, root, home), "~/.zshrc"},
		{DisplayPathOf("/etc/hosts", cwd, root, home), "/etc/hosts"},
		{DisplayPathOf("/home/u/.zshrc", cwd, root, ""), "/home/u/.zshrc"},
		{DurablePathOf("/home/u/proj/pkg/a.ts", cwd), "a.ts"},
		{DurablePathOf("/home/u/proj/b.ts", cwd), "/home/u/proj/b.ts"},
	} {
		if c[0] != c[1] {
			t.Fatalf("%q != %q", c[0], c[1])
		}
	}
}

func TestTemporaryRoots(t *testing.T) {
	if filepath.Separator != '/' {
		t.Skip("POSIX path fixtures")
	}
	roots := TemporaryRoots(nil)
	if !slices.Contains(roots, "/tmp") {
		t.Fatal(roots)
	}
	if !IsTemporaryPath(filepath.Join(tmpdir(), "scratch.txt"), roots) || !IsTemporaryPath("/tmp/x", roots) {
		t.Fatal("temp paths not matched")
	}
	if IsTemporaryPath("/tmpfoo/x", roots) || IsTemporaryPath("/home/u/x", roots) {
		t.Fatal("non-temp path matched")
	}
	if got := TemporaryRoots([]string{"/definitely/missing/root"}); !reflect.DeepEqual(got, []string{"/definitely/missing/root"}) {
		t.Fatal(got)
	}
}

func TestCanonicalPathResolvesThroughTheNearestExistingAncestor(t *testing.T) {
	root := scratchDir(t, "dsh-canonical-")
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(real, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	resolved := realpathT(t, real)
	for input, want := range map[string]string{
		filepath.Join(root, "link", "nested"):                       filepath.Join(resolved, "nested"),
		filepath.Join(root, "link", "nested", "new.txt"):            filepath.Join(resolved, "nested", "new.txt"),
		filepath.Join(root, "link", "missing", "deeper", "new.txt"): filepath.Join(resolved, "missing", "deeper", "new.txt"),
		filepath.Join(root, "link", "a"):                            filepath.Join(resolved, "a"),
	} {
		if got := CanonicalPath(input); got != want {
			t.Fatalf("%s: %s != %s", input, got, want)
		}
	}
	if filepath.Separator == '/' {
		if got := CanonicalPath("/definitely/missing/root/file"); got != "/definitely/missing/root/file" {
			t.Fatal(got)
		}
	}
}

func TestCompareDisplayOrdersByCodeUnits(t *testing.T) {
	files := []WorkspaceChangedFile{{Display: "src/b"}, {Display: "~/x"}, {Display: "../a"}, {Display: "/etc/h"}, {Display: "src/a"}}
	slices.SortFunc(files, CompareDisplay)
	var got []string
	for _, file := range files {
		got = append(got, file.Display)
	}
	if !reflect.DeepEqual(got, []string{"../a", "/etc/h", "src/a", "src/b", "~/x"}) {
		t.Fatal(got)
	}
	if CompareDisplay(WorkspaceChangedFile{Display: "a"}, WorkspaceChangedFile{Display: "a"}) != 0 {
		t.Fatal("equal displays differ")
	}
}

func TestCaptureFileStoresClassifiesAndCompares(t *testing.T) {
	root := scratchDir(t, "dsh-capture-")
	store := filepath.Join(root, "captures")
	writeFile(t, filepath.Join(root, "a.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(root, "same.txt"), "one\ntwo\n")
	writeFile(t, filepath.Join(root, "big.txt"), strings.Repeat("x", 17))
	writeFile(t, filepath.Join(root, "bin.dat"), "A\x00B")
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	capture := func(name string) *Capture {
		t.Helper()
		c, err := CaptureFile(filepath.Join(root, name), store, 16)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, same := capture("a.txt"), capture("same.txt")
	if a.Kind != CaptureKindFile || a.Binary || *same != *a {
		t.Fatalf("%+v %+v", a, same)
	}
	if data, _ := os.ReadFile(a.File); string(data) != "one\ntwo\n" {
		t.Fatal(string(data))
	}
	if entries, _ := os.ReadDir(store); len(entries) != 1 {
		t.Fatal(entries)
	}
	if c := capture("big.txt"); *c != (Capture{Kind: CaptureKindOversized}) {
		t.Fatal(c)
	}
	if c := capture("missing.txt"); *c != (Capture{Kind: CaptureKindAbsent}) {
		t.Fatal(c)
	}
	if c := capture("bin.dat"); c.Kind != CaptureKindFile || !c.Binary {
		t.Fatal(c)
	}
	if c := capture("dir"); c != nil {
		t.Fatal(c)
	}
	// The cap is inclusive: exactly `maxBytes` is stored, one byte more is not.
	writeFile(t, filepath.Join(root, "edge.txt"), strings.Repeat("y", 16))
	if c := capture("edge.txt"); c.Kind != CaptureKindFile {
		t.Fatal(c)
	}
	absent, oversized := Capture{Kind: CaptureKindAbsent}, Capture{Kind: CaptureKindOversized}
	if !SameCapture(absent, absent) || SameCapture(absent, oversized) || !SameCapture(*a, *same) {
		t.Fatal("sameCapture")
	}
	if SameCapture(*a, Capture{Kind: CaptureKindFile, File: "elsewhere"}) {
		t.Fatal("different copies match")
	}
	// Unread content is never known to match: two oversized sides may differ.
	if SameCapture(oversized, oversized) || SameCapture(oversized, *a) {
		t.Fatal("oversized matched")
	}
}

func strp(s string) *string { return &s }

func TestCompareTextYieldsUnifiedHunks(t *testing.T) {
	before := strings.Join([]string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}, "\n")
	after := strings.Join([]string{"a", "b", "c", "D", "e", "f", "g", "h", "i", "j", "k"}, "\n")
	result := CompareText(&before, &after, 100)
	if result.Coarse || result.Added != 2 || result.Deleted != 1 {
		t.Fatalf("%+v", result)
	}
	want := []WorkspaceDiffHunk{{OldStart: 1, OldLines: 10, NewStart: 1, NewLines: 11, Lines: []string{" a", " b", " c", "-d", "+D", " e", " f", " g", " h", " i", " j", "+k"}}}
	if !reflect.DeepEqual(result.Hunks, want) {
		t.Fatalf("%+v", result.Hunks)
	}
	far := CompareText(strp(before+"\n"+strings.Repeat("z\n", 10)+"end"), strp(after+"\n"+strings.Repeat("z\n", 10)+"END"), 100)
	var ranges [][4]int
	for _, hunk := range far.Hunks {
		ranges = append(ranges, [4]int{hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines})
	}
	if !reflect.DeepEqual(ranges, [][4]int{{1, 13, 1, 14}, {18, 4, 19, 4}}) {
		t.Fatal(ranges)
	}
}

func TestCompareTextMissingSidesAndUnterminatedLines(t *testing.T) {
	created := CompareText(nil, strp("x\ny\n"), 100)
	if created.Added != 2 || created.Deleted != 0 || len(created.Hunks) != 1 || created.Hunks[0].OldStart != 1 || created.Hunks[0].OldLines != 0 || created.Hunks[0].NewStart != 1 || created.Hunks[0].NewLines != 2 {
		t.Fatalf("%+v", created)
	}
	if removed := CompareText(strp("x\n"), nil, 100); removed.Added != 0 || removed.Deleted != 1 {
		t.Fatalf("%+v", removed)
	}
	if grown := CompareText(strp("last"), strp("last\nadded"), 100); grown.Added != 1 || grown.Deleted != 0 {
		t.Fatalf("%+v", grown)
	}
	empty := Comparison{Hunks: []WorkspaceDiffHunk{}}
	if same := CompareText(strp("same\n"), strp("same\n"), 100); !reflect.DeepEqual(same, empty) {
		t.Fatalf("%+v", same)
	}
	if none := CompareText(nil, nil, 100); !reflect.DeepEqual(none, empty) {
		t.Fatalf("%+v", none)
	}
}

func TestCompareTextDegradesToWholeFileReplacement(t *testing.T) {
	var oldLines, newLines []string
	for i := range 4000 {
		oldLines = append(oldLines, "old "+itoa(i))
		newLines = append(newLines, "new "+itoa(i))
	}
	before, after := strings.Join(oldLines, "\n"), strings.Join(newLines, "\n")
	result := CompareText(&before, &after, 1)
	if !result.Coarse || result.Added != 4000 || result.Deleted != 4000 || len(result.Hunks) != 1 {
		t.Fatalf("coarse %v %d %d %d", result.Coarse, result.Added, result.Deleted, len(result.Hunks))
	}
	hunk := result.Hunks[0]
	if hunk.OldStart != 1 || hunk.OldLines != 4000 || hunk.NewStart != 1 || hunk.NewLines != 4000 || hunk.Lines[0] != "-old 0" || hunk.Lines[len(hunk.Lines)-1] != "+new 3999" {
		t.Fatalf("%d %d %q %q", hunk.OldLines, hunk.NewLines, hunk.Lines[0], hunk.Lines[len(hunk.Lines)-1])
	}
	// DSH uses the same 8000 lines here; Go walks a pure insertion within 1ms,
	// so the timeout path is exercised with a larger created file.
	grown := strings.Repeat(after+"\n"+before+"\n", 25)
	created := CompareText(nil, &grown, 1)
	if !created.Coarse || created.Added != 200000 || created.Deleted != 0 || created.Hunks[0].OldLines != 0 || created.Hunks[0].NewLines != 200000 {
		t.Fatalf("created %v %d %d", created.Coarse, created.Added, created.Deleted)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
