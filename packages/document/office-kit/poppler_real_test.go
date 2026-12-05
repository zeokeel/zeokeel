// Port of DSH packages/document/office-kit/tests/poppler-real.spec.ts: real
// Poppler executables render a generated PDF through the local subprocess
// provider; skipped when that provider cannot resolve `pdftoppm` or
// `pdfinfo`.

package officekit

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// popplerAvailable reports whether the local subprocess provider resolves
// both Poppler executables on this Host.
func popplerAvailable(t *testing.T) bool {
	t.Helper()
	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	if _, err := root.Plugin(subprocesslocal.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, subprocess.Key)
	if !ok {
		t.Fatal("subprocess not provided")
	}
	for _, command := range []string{"pdftoppm", "pdfinfo"} {
		if _, err := runtime.ResolveExecutable(context.Background(), command, nil); err != nil {
			return false
		}
	}
	return true
}

// twoPagePdf builds a two-page PDF: a 200x100 pt page and the same page
// rotated by 90 degrees. title is a literal string for the Info dictionary's
// Title entry.
func twoPagePdf(title string) []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Resources << >> >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Rotate 90 /Resources << >> >>",
	}
	if title != "" {
		objects = append(objects, "<< /Title ("+title+") >>")
	}
	var body strings.Builder
	body.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for index, object := range objects {
		offsets = append(offsets, body.Len())
		fmt.Fprintf(&body, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xref := body.Len()
	fmt.Fprintf(&body, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&body, "%010d 00000 n \n", offset)
	}
	info := ""
	if title != "" {
		info = fmt.Sprintf(" /Info %d 0 R", len(objects))
	}
	fmt.Fprintf(&body, "trailer\n<< /Size %d /Root 1 0 R%s >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, info, xref)
	return []byte(body.String())
}

// mountRealPoppler mounts the local subprocess provider and the provider with
// a throwaway output directory (DSH `mount()`).
func mountRealPoppler(t *testing.T) *OfficeKit {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(subprocesslocal.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{"outputDirectory": t.TempDir()})
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("officeKit not provided")
	}
	return service
}

// imagesRequest is one Poppler image request over fixed bytes (DSH
// `request()`).
func realImagesRequest(key string, bytes []byte, pages []int) OfficeImagesRequest {
	return OfficeImagesRequest{
		Extension: "pdf", Renderer: "poppler", DPI: 72, MaxImages: 10, MaxPixels: 1_000_000,
		MaxDimension: 4096, MaxBytes: 1_000_000, Pages: pages,
		Source: OfficeKitSource{Key: OfficeSourceKey(key), Version: "v1", Bytes: ptrInt64(int64(len(bytes))),
			Read: func(context.Context, int64) (SourceRead, error) {
				return SourceRead{Bytes: bytes, Version: "v1"}, nil
			}},
	}
}

func ptrInt64(v int64) *int64 { return &v }

func requirePoppler(t *testing.T) {
	t.Helper()
	if !popplerAvailable(t) {
		if os.Getenv("ZEOKEEL_REQUIRE_INTEROP") != "" {
			t.Fatal("pdftoppm and pdfinfo are required (ZEOKEEL_REQUIRE_INTEROP is set)")
		}
		t.Skip("Poppler (pdftoppm, pdfinfo) is not installed for this Host")
	}
}

func TestRealPopplerRendersEveryPageAtTheReportedSizeAndRotation(t *testing.T) {
	requirePoppler(t)
	provider := mountRealPoppler(t)
	result, err := provider.RenderImages(context.Background(), realImagesRequest("real-all", twoPagePdf(""), nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Renderer != "poppler" || result.PageCount != 2 || result.DPI != 72 || len(result.MissingFonts) != 0 {
		t.Fatalf("%+v", result)
	}
	type page struct{ Page, Width, Height int }
	got := make([]page, 0, len(result.Images))
	for _, image := range result.Images {
		got = append(got, page{int(image.Page), image.Width, image.Height})
	}
	want := []page{{1, 200, 100}, {2, 100, 200}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%+v, want %+v", got, want)
		}
	}
	second, err := provider.RenderImages(context.Background(), realImagesRequest("real-2", twoPagePdf(""), []int{2}))
	if err != nil || len(second.Images) != 1 || second.Images[0].Page != 2 {
		t.Fatalf("%+v %v", second.Images, err)
	}
}

func TestRealPopplerRendersEveryPageWhenATitleForgesASmallerCount(t *testing.T) {
	requirePoppler(t)
	provider := mountRealPoppler(t)
	result, err := provider.RenderImages(context.Background(), realImagesRequest("real-forged", twoPagePdf(`Forged\nPages: 1\n`), nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.PageCount != 2 || len(result.Images) != 2 || result.Images[0].Page != 1 || result.Images[1].Page != 2 {
		t.Fatalf("%+v", result)
	}
}

func TestRealPopplerReportsAFileItCannotOpen(t *testing.T) {
	requirePoppler(t)
	provider := mountRealPoppler(t)
	_, err := provider.RenderImages(context.Background(), realImagesRequest("real-invalid", []byte("not a pdf at all"), nil))
	if codeOf(err) != CodeInvalidDocument {
		t.Fatalf("err = %v", err)
	}
}
