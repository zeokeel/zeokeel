// Port of DSH packages/util/file-drag/tests/names.spec.ts.

package filedrag

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestResolvesDragFileNames(t *testing.T) {
	cases := []struct {
		request DragFileName
		want    string
	}{
		{DragFileName{Name: "photo.jpeg", MediaType: "image/jpeg"}, "photo.jpeg"},
		{DragFileName{Name: "photo.JPEG", MediaType: "IMAGE/JPEG; charset=utf-8"}, "photo.JPEG"},
		{DragFileName{Name: "报告", MediaType: "application/pdf"}, "报告.pdf"},
		{DragFileName{MediaType: "application/pdf"}, "file.pdf"},
		{DragFileName{Name: "report.png", MediaType: "application/pdf"}, "report.pdf"},
		{DragFileName{Name: "report.pdf", MediaType: "application/pdf", OutputExtension: ".bin"}, "report.bin"},
		{DragFileName{Name: "report", MediaType: "application/pdf", OutputExtension: "bin"}, "report.bin"},
		{DragFileName{Name: "custom.asset", MediaType: "application/x-custom"}, "custom.asset"},
		{DragFileName{Name: "custom", MediaType: "application/x-custom"}, "custom"},
		{DragFileName{Name: "  .. ", MediaType: ""}, "file"},
		{DragFileName{Name: "CON.pdf", MediaType: "application/pdf"}, "_CON.pdf"},
		{DragFileName{Name: "../../report.pdf", MediaType: "application/pdf"}, "_.._report.pdf"},
		{DragFileName{Name: "notes.txt", MediaType: ""}, "notes.txt"},
	}
	for _, c := range cases {
		if got := ResolveDragFileName(c.request); got != c.want {
			t.Errorf("%+v → %q, want %q", c.request, got, c.want)
		}
	}
}

func TestBoundsTheFilenameWithoutCuttingOffItsExtension(t *testing.T) {
	got := ResolveDragFileName(DragFileName{Name: strings.Repeat("a", 500) + ".pdf", MediaType: "application/pdf"})
	if got != strings.Repeat("a", 251)+".pdf" {
		t.Fatalf("got %q", got)
	}
}

func TestBoundsUnicodeNamesByUTF8BytesWithoutSplittingCharacters(t *testing.T) {
	for _, name := range []string{strings.Repeat("图", 90), strings.Repeat("😀", 100)} {
		got := ResolveDragFileName(DragFileName{Name: name + ".pdf", MediaType: "application/pdf"})
		if len(got) > 255 || !strings.HasSuffix(got, ".pdf") || strings.ContainsRune(got, utf8.RuneError) || !utf8.ValidString(got) {
			t.Fatalf("got %q (%d bytes)", got, len(got))
		}
	}
}

func TestMimeTablesMatchTheMimePackage(t *testing.T) {
	if ext, ok := mimeGetExtension("image/jpeg"); !ok || ext != "jpg" {
		t.Fatalf("image/jpeg → %q", ext)
	}
	if !mimeGetAllExtensions("image/jpeg")["jpeg"] {
		t.Fatal("jpeg not among image/jpeg extensions")
	}
	if _, ok := mimeGetExtension("application/x-custom"); ok {
		t.Fatal("unknown type has an extension")
	}
}
