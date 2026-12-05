// Port of the content cases of DSH
// packages/document/tool-document/tests/tool-document.spec.ts: the model-facing
// text and image blocks of a render, and the temporary-file instruction of a
// conversion.

package tooldocument

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// textOf joins the text blocks of one content slice.
func textOf(content []llm.ContentBlock) string {
	text := ""
	for _, block := range content {
		if block.Type == llm.BlockText {
			if text != "" {
				text += "\n"
			}
			text += block.Text
		}
	}
	return text
}

func TestRenderImagesContent(t *testing.T) {
	page := 2
	content := RenderImagesContent(OfficeRenderValue{
		Operation: "render", Path: "/work/deck.pptx", PageCount: 3, DPI: 96,
		MissingFonts: []string{}, Renderer: "libreoffice",
		Images: []OfficeRenderedImage{{
			Page: &page, AttachmentID: "sha256:abc", MediaType: attachment.MediaPNG,
			Bytes: 68, Width: 1, Height: 1,
		}},
	})
	if len(content) != 3 {
		t.Fatalf("blocks: %+v", content)
	}
	want := "Rendered 1 image of /work/deck.pptx (3 in the document) at 96 DPI with libreoffice.\nPage 2: 1x1 px"
	if got := textOf(content); got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	image := content[2]
	if image.Type != llm.BlockImage || image.Image == nil || image.Image.AttachmentID != "sha256:abc" ||
		image.Image.MediaType != attachment.MediaPNG || image.Image.Width != 1 || image.Image.Height != 1 {
		t.Fatalf("image block: %+v", image)
	}
}

func TestRenderImagesContentWorksheetLocationsAndFonts(t *testing.T) {
	content := RenderImagesContent(OfficeRenderValue{
		Operation: "render", Path: "/work/book.xlsx", PageCount: 2, DPI: 144,
		MissingFonts: []string{"Aptos"}, Renderer: "libreoffice",
		Images: []OfficeRenderedImage{
			{Sheet: "Data", Range: "A1:B2", AttachmentID: "sha256:one", MediaType: attachment.MediaPNG, Bytes: 1, Width: 1, Height: 1},
			{Sheet: "Data", AttachmentID: "sha256:two", MediaType: attachment.MediaPNG, Bytes: 1, Width: 1, Height: 1},
			{AttachmentID: "sha256:three", MediaType: attachment.MediaPNG, Bytes: 1, Width: 1, Height: 1},
		},
	})
	want := "Rendered 3 images of /work/book.xlsx (2 in the document) at 144 DPI with libreoffice.\n"
	want += "Fonts not installed and substituted: Aptos.\n"
	want += `Sheet "Data" A1:B2: 1x1 px` + "\n" + `Sheet "Data": 1x1 px` + "\n" + "Image: 1x1 px"
	if got := textOf(content); got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	if len(content) != 7 {
		t.Fatalf("blocks: %d", len(content))
	}
}

func TestRenderFileContent(t *testing.T) {
	content := RenderFileContent(OfficeFileValue{
		Operation: "convert", Path: "/work/report.docx", File: "/home/outputs/report.pdf",
		Format: "pdf", Bytes: 1234, MissingFonts: []string{},
	})
	want := "Converted /work/report.docx to pdf (1234 bytes): /home/outputs/report.pdf\n"
	want += "Copy this temporary file to its destination with the shell now; it may be deleted after a retention period or to free space, and is deleted when this conversation ends."
	if got := textOf(content); got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func TestRenderFileContentRecalculatedWithPagesAndFonts(t *testing.T) {
	pages := 1
	content := RenderFileContent(OfficeFileValue{
		Operation: "recalculate", Path: "/work/book.xlsx", File: "/home/outputs/book.xlsx",
		Format: "xlsx", Bytes: 0, PageCount: &pages, MissingFonts: []string{"Aptos", "Calibri"},
	})
	want := "Recalculated /work/book.xlsx to xlsx (0 bytes, 1 page): /home/outputs/book.xlsx\n"
	want += "Copy this temporary file to its destination with the shell now; it may be deleted after a retention period or to free space, and is deleted when this conversation ends."
	want += "\nFonts not installed and substituted: Aptos, Calibri."
	if got := textOf(content); got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}
