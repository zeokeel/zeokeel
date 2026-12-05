// Port of DSH packages/document/office-kit/src/types.ts.
//
// Authorized Office input and complete outputs of the shared Host converter.

package officekit

import (
	"context"

	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
)

// OfficeExtension is a binary Office or Office Open XML format accepted by
// PDF previews, image rendering, and format conversion: doc | docx | xls |
// xlsx | ppt | pptx.
type OfficeExtension = string

// OfficeKitPriority: foreground previews and explicit QA precede speculative
// background conversion.
type OfficeKitPriority string

// Priorities.
const (
	PriorityForeground OfficeKitPriority = "foreground"
	PriorityBackground OfficeKitPriority = "background"
)

// SourceRead is the result of one deferred source read.
type SourceRead struct {
	// Bytes is the owned source content.
	Bytes []byte
	// Version is the actual read version; a changed version rejects conversion.
	Version string
}

// OfficeKitSource is authorized source metadata and its deferred bounded read.
type OfficeKitSource struct {
	Key     OfficeSourceKey
	Version string
	// Bytes is the authorized stat size; nil reserves the provider's entire
	// input limit.
	Bytes *int64
	// Read runs only after provider admission; do not capture already-buffered
	// input in queued production requests. signal is the shared conversion
	// lifetime; read at most maxBytes plus one overflow sentinel byte.
	Read func(signal context.Context, maxBytes int64) (SourceRead, error)
}

// OfficeKitRequest: source authorization and metadata lookup must finish
// before submitting a request.
type OfficeKitRequest struct {
	Extension OfficeExtension
	Priority  OfficeKitPriority
	Source    OfficeKitSource
}

// OfficeImageInputExtension is an Office, OpenDocument, or PDF input accepted
// by image rendering.
type OfficeImageInputExtension = string

// OfficeDocumentExtension is an Office or OpenDocument input accepted by
// format conversion (OfficeExtension | odt | ods | odp).
type OfficeDocumentExtension = string

// OfficeWorkbookExtension is a workbook input accepted by recalculation
// (xls | xlsx | ods).
type OfficeWorkbookExtension = string

// OfficeConversionFormat is a format-conversion output: pdf | docx | odt |
// txt | xlsx | ods | csv | pptx | odp.
type OfficeConversionFormat = string

// OfficeRecalculationFormat is a recalculated workbook output: xlsx | ods.
type OfficeRecalculationFormat = string

// DocumentRenderer is an image rendering backend: `libreoffice` renders every
// image input in the provider's LibreOffice Kit converter; `poppler` renders
// PDF only, through short-lived `pdfinfo` and `pdftoppm` subprocesses.
type DocumentRenderer string

// Renderers.
const (
	RendererLibreOffice DocumentRenderer = "libreoffice"
	RendererPoppler     DocumentRenderer = "poppler"
)

// OfficeImagesRequest renders selected pages, slides, or worksheet areas of
// one document as PNG images. Worksheets select Sheet and an optional A1
// Range and reject Pages; other documents reject Sheet and Range.
type OfficeImagesRequest struct {
	Extension OfficeImageInputExtension
	Source    OfficeKitSource
	// Renderer is the backend to use exclusively; empty selects the first
	// available backend of the provider's `renderers` order for this input.
	Renderer DocumentRenderer
	// Pages are distinct one-based pages or slides; nil renders every page.
	Pages []int
	// Sheet is the exact worksheet name; empty renders each visible worksheet.
	Sheet string
	// Range is an A1 rectangle inside Sheet.
	Range string
	// DPI is the raster resolution from 24 to 600; 0 uses the engine default.
	DPI int
	// MaxImages is the inclusive count of returned images.
	MaxImages int
	// MaxPixels is the inclusive pixel count of each image.
	MaxPixels int64
	// MaxDimension is the inclusive width and height of each image.
	MaxDimension int
	// MaxBytes is the inclusive PNG bytes across all returned images.
	MaxBytes int64
}

// OfficeImage is one rendered PNG and the document location it shows.
type OfficeImage struct {
	// PNG is caller-owned PNG bytes.
	PNG    []byte
	Width  int
	Height int
	// Page is the one-based page or slide; 0 for worksheet areas.
	Page int
	// Sheet is the worksheet name for worksheet areas.
	Sheet string
	// Range is the A1 rectangle for worksheet areas.
	Range string
}

// OfficeImagesResult is a successful image rendering.
type OfficeImagesResult struct {
	// Images in document order.
	Images []OfficeImage
	// PageCount is the pages, slides, or visible worksheets in the document.
	PageCount int
	// DPI is the raster resolution used.
	DPI int
	// MissingFonts are requested OOXML font families unavailable to this rendering.
	MissingFonts []string
	// Renderer is the backend that rendered the images.
	Renderer DocumentRenderer
}

// OfficeOutputTarget is the owner and file name of a converted or
// recalculated output saved in the provider's output store.
type OfficeOutputTarget struct {
	// Owner is opaque, normally a Session id; disposing the Session with this
	// id deletes its outputs.
	Owner string
	// Name is the file name without directories, including the output extension.
	Name string
}

// OfficeConversionRequest converts one document to Format; CSV requires
// Sheet for a workbook with several sheets.
type OfficeConversionRequest struct {
	Extension OfficeDocumentExtension
	Format    OfficeConversionFormat
	// Sheet is the exact worksheet name; accepted only for CSV output.
	Sheet  string
	Source OfficeKitSource
	Output OfficeOutputTarget
}

// OfficeRecalculationRequest recalculates every formula of one workbook and
// saves it with refreshed cached results.
type OfficeRecalculationRequest struct {
	Extension OfficeWorkbookExtension
	Format    OfficeRecalculationFormat
	Source    OfficeKitSource
	Output    OfficeOutputTarget
}

// OfficeFileResult is a successful conversion or recalculation saved in the
// output store.
type OfficeFileResult struct {
	// Path is the absolute Host path of the saved file.
	Path string `json:"path"`
	// Bytes is the complete file bytes, bounded by `maxOutputBytes`.
	Bytes int64 `json:"bytes"`
	// PageCount is the page count the converter reports for the output.
	PageCount *int `json:"pageCount,omitempty"`
	// MissingFonts are requested OOXML font families unavailable to this operation.
	MissingFonts []string `json:"missingFonts"`
}

// OfficeKitResult is a successful conversion.
type OfficeKitResult struct {
	// PDF is the caller-owned complete PDF, valid after provider disposal.
	PDF []byte
	// MissingFonts are requested OOXML font families unavailable to this
	// conversion; binary Office formats return an empty list.
	MissingFonts []string
	CacheKey     OfficeKitKey
	Generation   OfficeKitGeneration
}

// OfficeKitErrorCode is a failure a conversion consumer can present without
// exposing engine diagnostics.
type OfficeKitErrorCode string

// Error codes.
const (
	CodeInputTooLarge     OfficeKitErrorCode = "input-too-large"
	CodeOutputTooLarge    OfficeKitErrorCode = "output-too-large"
	CodeInvalidDocument   OfficeKitErrorCode = "invalid-document"
	CodeUnsupportedFormat OfficeKitErrorCode = "unsupported-format"
	CodeInvalidOutput     OfficeKitErrorCode = "invalid-output"
	CodeTimeout           OfficeKitErrorCode = "timeout"
	CodeUnavailable       OfficeKitErrorCode = "unavailable"
	CodeFailed            OfficeKitErrorCode = "failed"
	CodeBusy              OfficeKitErrorCode = "busy"
	CodeSourceChanged     OfficeKitErrorCode = "source-changed"
	CodeInvalidRequest    OfficeKitErrorCode = "invalid-request"
)

// RenderedDocumentBytes is PDF content carrying the original Office file's
// identity and multipart-transferred bytes (wire shape of `officeKit/render`).
type RenderedDocumentBytes struct {
	workspacefiles.WorkspaceFileBytes
	MissingFonts []string            `json:"missingFonts"`
	Generation   OfficeKitGeneration `json:"generation"`
}
