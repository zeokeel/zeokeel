// Port of the drop validation the DSH renderer performs before asking Main for
// a path (apps/desktop/src/file-drag.ts).

package main

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestNormalizeDropPathsKeepsAbsoluteUniqueFiles(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "a.txt")
	second := filepath.Join(root, "b.txt")
	files, err := NormalizeDropPaths([]string{first, " ", second, first, filepath.Join(root, ".", "a.txt")})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files = %+v; want two unique files", files)
	}
	if files[0].Path != first || files[0].Name != "a.txt" || files[1].Path != second {
		t.Fatalf("files = %+v; want the first-appearance order", files)
	}
}

func TestNormalizeDropPathsRejectsNonFileDrops(t *testing.T) {
	for _, paths := range [][]string{
		{"relative/path.txt"},
		{"https://example.com/file.txt"},
		{"", "   "},
	} {
		if _, err := NormalizeDropPaths(paths); !errors.Is(err, ErrUnsupportedDrop) {
			t.Fatalf("NormalizeDropPaths(%v) error = %v; want the unsupported-drop failure", paths, err)
		}
	}
	// A mixed drop keeps the valid entries and reports nothing.
	files, err := NormalizeDropPaths([]string{"/tmp/ok.txt", "https://example.com/x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != "/tmp/ok.txt" {
		t.Fatalf("files = %+v; want the local entry only", files)
	}
}
