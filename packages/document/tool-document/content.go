// Port of DSH packages/document/tool-document/src/content.ts.
//
// Canonical Office tool results and their model-facing content.

package tooldocument

import (
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// OfficeRenderedImage is one rendered image and the document location it
// shows. Field order is DSH's object order.
type OfficeRenderedImage struct {
	// Page is the one-based page or slide; absent for worksheet areas.
	Page *int `json:"page,omitempty"`
	// Sheet is the worksheet of a worksheet area.
	Sheet string `json:"sheet,omitempty"`
	// Range is the A1 rectangle of a worksheet area.
	Range string `json:"range,omitempty"`
	// AttachmentID names the stored image.
	AttachmentID string `json:"attachmentId"`
	// MediaType names the stored encoding.
	MediaType attachment.ImageMediaType `json:"mediaType"`
	// Bytes is the stored byte length.
	Bytes int `json:"bytes"`
	// Width is the stored image width.
	Width int `json:"width"`
	// Height is the stored image height.
	Height int `json:"height"`
	// OriginalDimensions are present when storage normalization reduced the
	// image.
	OriginalDimensions *attachment.Dimensions `json:"originalDimensions,omitempty"`
}

// OfficeRenderValue is the canonical result of `render`.
type OfficeRenderValue struct {
	Operation string `json:"operation"`
	// Path is the canonical absolute input path in the execution world.
	Path string `json:"path"`
	// PageCount is the pages or slides of a document, or visible worksheets.
	PageCount int `json:"pageCount"`
	DPI       int `json:"dpi"`
	// MissingFonts are requested font families that were substituted.
	MissingFonts []string `json:"missingFonts"`
	// Renderer is the backend that rendered the images.
	Renderer string `json:"renderer"`
	// Images are the rendered images in document order.
	Images []OfficeRenderedImage `json:"images"`
}

// OfficeFileValue is the canonical result of `convert` and `recalculate`.
type OfficeFileValue struct {
	Operation string `json:"operation"`
	// Path is the canonical absolute input path in the execution world.
	Path string `json:"path"`
	// File is the absolute path of the temporary output file in the execution
	// world.
	File   string `json:"file"`
	Format string `json:"format"`
	Bytes  int64  `json:"bytes"`
	// PageCount is the page count the converter reports for the output.
	PageCount *int `json:"pageCount,omitempty"`
	// MissingFonts are requested font families that were substituted.
	MissingFonts []string `json:"missingFonts"`
}

// fontsLine renders the substituted-font notice.
func fontsLine(missingFonts []string) string {
	if len(missingFonts) == 0 {
		return ""
	}
	return "\nFonts not installed and substituted: " + strings.Join(missingFonts, ", ") + "."
}

// location names one rendered image's document location.
func location(image OfficeRenderedImage) string {
	if image.Page != nil {
		return "Page " + itoa(*image.Page)
	}
	if image.Sheet == "" {
		return "Image"
	}
	if image.Range == "" {
		return `Sheet "` + image.Sheet + `"`
	}
	return `Sheet "` + image.Sheet + `" ` + image.Range
}

// itoa renders one integer.
func itoa(value int) string { return strconv.Itoa(value) }

// RenderImagesContent projects a render into a summary, then one label and
// image per rendered page or area.
func RenderImagesContent(value OfficeRenderValue) []llm.ContentBlock {
	count := len(value.Images)
	plural := "s"
	if count == 1 {
		plural = ""
	}
	blocks := []llm.ContentBlock{llm.TextBlock(
		"Rendered " + itoa(count) + " image" + plural + " of " + value.Path + " (" + itoa(value.PageCount) +
			" in the document) at " + itoa(value.DPI) + " DPI with " + value.Renderer + "." + fontsLine(value.MissingFonts))}
	for _, image := range value.Images {
		blocks = append(blocks, llm.TextBlock(location(image)+": "+itoa(image.Width)+"x"+itoa(image.Height)+" px"))
		blocks = append(blocks, llm.ImageBlock(attachment.ImageAttachmentRef{
			AttachmentID:       attachment.AttachmentID(image.AttachmentID),
			MediaType:          image.MediaType,
			Bytes:              image.Bytes,
			Width:              image.Width,
			Height:             image.Height,
			OriginalDimensions: image.OriginalDimensions,
		}))
	}
	return blocks
}

// RenderFileContent projects a conversion or recalculation into its temporary
// file and the copy instruction.
func RenderFileContent(value OfficeFileValue) []llm.ContentBlock {
	verb := "Converted"
	if value.Operation == OperationRecalculate {
		verb = "Recalculated"
	}
	pages := ""
	if value.PageCount != nil {
		plural := "s"
		if *value.PageCount == 1 {
			plural = ""
		}
		pages = ", " + itoa(*value.PageCount) + " page" + plural
	}
	return []llm.ContentBlock{llm.TextBlock(verb + " " + value.Path + " to " + value.Format + " (" + itoa64(value.Bytes) + " bytes" + pages + "): " + value.File + "\n" +
		"Copy this temporary file to its destination with the shell now; it may be deleted after a retention period or to free space, and is deleted when this conversation ends." +
		fontsLine(value.MissingFonts))}
}

// itoa64 renders one byte count.
func itoa64(value int64) string { return strconv.FormatInt(value, 10) }
