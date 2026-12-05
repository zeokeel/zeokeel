// Go-only: the interactive Kit editor surface this package drives (DSH
// imports `EditorDocument`, `EditorInfo`, `EditorViewport`, `EditorEvent` and
// `PresentationControl` from `@deepseek-ai/dsh-office-kit`, which re-exports
// `@deepseek-ai/libreoffice-kit/editor`). The Go office-kit port only types
// the document's ownership (`officekit.EditorDocument`, Close), so the full
// native surface is declared here and asserted on the document office-kit
// returns.

package officeframeforwarding

import (
	officekit "github.com/zeokeel/zeokeel/packages/document/office-kit"
	frameforwarding "github.com/zeokeel/zeokeel/packages/experimental/frame-forwarding"
)

// EditorRect is a validated rectangle in twips.
type EditorRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// EditorViewport is a validated visible area plus the render window's
// physical-pixel/twip ratio.
type EditorViewport struct {
	EditorRect
	PixelSize int `json:"pixelSize"`
	TwipSize  int `json:"twipSize"`
}

// RenderArea is a validated document region; Part is the zero-based slide, or
// nil for the active view or Writer page coordinates.
type RenderArea struct {
	EditorRect
	Part *int `json:"part,omitempty"`
}

// SurfaceTransportOptions bounds the engine's connection to its channel.
type SurfaceTransportOptions struct {
	TimeoutMs int64 `json:"timeoutMs"`
}

// FrameRequest is Kit's frame correlation: a Host-chosen RequestID and the
// acknowledged viewport Generation.
type FrameRequest struct {
	RequestID  string `json:"requestId"`
	Generation int64  `json:"generation"`
}

// RenderedPixels is a static rendering: tightly packed, straight-alpha RGBA.
type RenderedPixels struct {
	Width    int
	Height   int
	Pixels   []byte
	Revision int
}

// SharedFrame is a frame delivered through the document's shared view.
type SharedFrame struct {
	Width     int
	Height    int
	Shared    bool
	RequestID string
	Revision  int
}

// PresentationControl is Kit's slideshow control: `start` (PixelWidth,
// PixelHeight, Part), `resize` (PixelWidth, PixelHeight), `next`,
// `previous`, `stop`, `pause` (Paused), or `stream` (Enabled, RequestID,
// Generation, and FrameRate when enabled).
type PresentationControl struct {
	Action      string
	PixelWidth  int
	PixelHeight int
	Part        int
	Paused      bool
	Enabled     bool
	RequestID   string
	Generation  int64
	FrameRate   int64
}

// EditorInput is validated pointer input (`mouse`) or a navigation key
// (`key`).
type EditorInput struct {
	Op        string
	Type      int
	X         int
	Y         int
	Count     int
	Buttons   int
	Modifiers int
	Character int
	Key       int
}

// EditorEvent is one engine notification: `callback` (Type, Payload),
// `presentation` (Part, Ended), `revision` (Revision), or `failure` (Error).
type EditorEvent struct {
	Kind     string
	Type     int
	Payload  string
	Part     int
	Ended    bool
	Revision int
	Error    error
}

// EditorDocument is an open interactive Kit document. Methods may emit events
// synchronously to OnEvent listeners.
type EditorDocument interface {
	officekit.EditorDocument
	// InitialInfo is the geometry reported when the document opened.
	InitialInfo() OfficeDocumentInfo
	// OnEvent registers listener and returns its unsubscribe function.
	OnEvent(listener func(EditorEvent)) (unsubscribe func())
	AttachSurfaceTransport(tx frameforwarding.FrameTx, options SurfaceTransportOptions) error
	DetachSurfaceTransport() error
	GetInfo() (OfficeDocumentInfo, error)
	SetPart(part int) (OfficeDocumentInfo, error)
	SetViewport(viewport EditorViewport) error
	GetValues(command string, area EditorRect) (string, error)
	Render(area RenderArea, width, height int) (RenderedPixels, error)
	RenderSurface(area RenderArea, width, height int, request FrameRequest) (SharedFrame, error)
	Presentation(control PresentationControl) error
	GetSelection(mime string) (string, error)
	Dispatch(command string, arguments map[string]UnoArgument) error
	Input(input EditorInput) error
}

// officeKitService is the `officeKit` members this package calls
// (*officekit.OfficeKit implements it).
type officeKitService interface {
	DiscoverRuntime() (officekit.RuntimeInfo, error)
	OpenDocument(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error)
}

var _ officeKitService = (*officekit.OfficeKit)(nil)
