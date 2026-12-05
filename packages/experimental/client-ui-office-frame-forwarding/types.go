// Port of DSH packages/experimental/client-ui-office-frame-forwarding/src/types.ts.
//
// Browser-safe values of the `officePreview` Remote namespace. Request
// numbers stay JSON numbers (float64) until the Host validates them, as DSH
// receives untrusted numbers over Remote. Union types are structs with a
// discriminating field and a MarshalJSON that writes exactly the keys of the
// active variant.

package officeframeforwarding

import (
	"bytes"
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	frameforwarding "github.com/zeokeel/zeokeel/packages/experimental/frame-forwarding"
)

// OfficeDocumentID is the Host-issued identity of one open native document,
// invalid after release.
type OfficeDocumentID string

// OfficeClientID is a renderer-instance identity; a new identity stops
// slideshows the previous renderer started.
type OfficeClientID string

// OfficeOpenRequest is the file and view identity for one open. The Host
// resolves Path in the Session named by the workspace-file scope and binds
// the resolved file to Address and Owner until release or expiry.
type OfficeOpenRequest struct {
	// Address is the document address retained as view identity, never
	// interpreted as a Host path.
	Address string `json:"address"`
	// Owner is the stable tab occurrence, independent of its document
	// revision.
	Owner string `json:"owner"`
	// Revision is a nonnegative safe integer. A different revision replaces
	// the document at this tab and address.
	Revision float64 `json:"revision"`
	// Path is an absolute path or a path relative to the Session workspace
	// root.
	Path string `json:"path"`
}

// Rect is an axis-aligned rectangle; each use names its coordinate unit.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// OfficeViewport is the visible document area in twips; the
// physical-pixel/twip ratio matches the render window, including render DPR.
type OfficeViewport struct {
	Rect
	// PixelSize is physical pixels along one render-window axis, paired with
	// TwipSize along that axis.
	PixelSize float64 `json:"pixelSize"`
	// TwipSize is the twips corresponding to PixelSize; the ratio also
	// controls native input and Calc layout.
	TwipSize float64 `json:"twipSize"`
}

// OfficePart is one page, sheet, or slide name.
type OfficePart struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
}

// OfficeDocumentInfo is the current page, sheet, or slide geometry in twips
// (also Kit's `EditorInfo`, whose RenderBackend may name a non-GPU backend).
type OfficeDocumentInfo struct {
	// DocumentType is `text`, `spreadsheet`, or `presentation`.
	DocumentType string `json:"documentType"`
	Width        int64  `json:"width"`
	Height       int64  `json:"height"`
	Part         int    `json:"part"`
	// Rectangles are semicolon-separated Writer page rectangles.
	Rectangles string       `json:"rectangles"`
	Parts      []OfficePart `json:"parts"`
	// RenderBackend is `ganesh` or `graphite`.
	RenderBackend string `json:"renderBackend"`
}

// OfficeNativeView is the document's frame-forwarding channel and the
// renderer's deadline for each frame it requests from it. The channel serves
// one engine and closes when that engine fails or the view releases or
// replaces the channel.
type OfficeNativeView struct {
	Rx frameforwarding.FrameRxID `json:"rx"`
	// FrameTimeoutMs is the deadline in milliseconds for a requested frame
	// and for the first slideshow frame of each viewport.
	FrameTimeoutMs int64 `json:"frameTimeoutMs"`
}

// OfficePreviewAvailability is whether this Host renders native previews for
// the connected workspace.
type OfficePreviewAvailability struct {
	// Local is true when a native Kit runtime, Desktop frame forwarding, and
	// the workspace files share this Host.
	Local bool `json:"local"`
}

// OfficeDocumentStatus is the status returned with every operation on an
// open document.
type OfficeDocumentStatus struct {
	DocumentID OfficeDocumentID `json:"documentId"`
	// NativeView is the document's frame-forwarding channel.
	NativeView *OfficeNativeView `json:"nativeView,omitempty"`
	// Failed is the engine failure; later operations other than `info` and
	// `release` reject with this message.
	Failed *string `json:"failed,omitempty"`
}

// OfficeDocumentGeometry is status and current geometry; geometry is absent
// after a renderer failure.
type OfficeDocumentGeometry struct {
	OfficeDocumentStatus
	Info *OfficeDocumentInfo `json:"info,omitempty"`
}

// OfficeReconnectResult is the outcome of a reconnect request. `reconnected`:
// the document's engine serves the channel in Status. `limited`: the document
// used its automatic reconnects for the current window, so only the user can
// reconnect it. `unavailable`: Desktop no longer presents native frames, for
// example after Chromium stopped compositing on the GPU; no reconnect helps
// until Desktop restarts.
type OfficeReconnectResult struct {
	// Outcome is `reconnected`, `limited`, or `unavailable`.
	Outcome string
	Status  OfficeDocumentStatus
	Reason  string
}

// MarshalJSON writes the keys of the active variant.
func (r OfficeReconnectResult) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"outcome":`)
	writeJSON(&b, r.Outcome)
	switch r.Outcome {
	case "reconnected":
		b.WriteString(`,"status":`)
		writeJSON(&b, r.Status)
	case "unavailable":
		b.WriteString(`,"reason":`)
		writeJSON(&b, r.Reason)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// OfficeRendering is the limits a document's view uses for drawing.
type OfficeRendering struct {
	// OperationTimeoutMs is the Client request deadline in milliseconds, from
	// the Host's existing `operationTimeoutMs` setting.
	OperationTimeoutMs int64 `json:"operationTimeoutMs"`
	// OverscanViewports is the render-window margin on each side, as a
	// fraction of the visible viewport, from 0 to 1.
	OverscanViewports float64 `json:"overscanViewports"`
	// ReanchorHysteresis is the fraction of the overscan margin reserved
	// before reanchoring, from 0 to 1.
	ReanchorHysteresis float64 `json:"reanchorHysteresis"`
	// ZoomSettleMs is the milliseconds without a zoom change before
	// requesting a new render window.
	ZoomSettleMs int64 `json:"zoomSettleMs"`
	// CreditRetryLimit is the consecutive texture-credit timeouts before
	// reclaiming idle surfaces through a visibility reset.
	CreditRetryLimit int64 `json:"creditRetryLimit"`
	// MaxPagePreviewBytes is the maximum RGBA bytes per page preview and
	// total bytes retained in the document's page-preview cache.
	MaxPagePreviewBytes int64 `json:"maxPagePreviewBytes"`
}

// OfficeOpenedDocument is a newly opened or reattached document with the
// limits its view uses for drawing.
type OfficeOpenedDocument struct {
	OfficeDocumentStatus
	Info OfficeDocumentInfo `json:"info"`
	// Format is `docx`, `xlsx`, or `pptx`.
	Format string `json:"format"`
	// Version is the source version read for this document.
	Version   string          `json:"version"`
	Rendering OfficeRendering `json:"rendering"`
}

// OfficeOpenProgress is a loading stage (`stage`) or the opened document
// (`opened`).
type OfficeOpenProgress struct {
	// Kind is `stage` or `opened`.
	Kind string
	// Stage is `fonts`, `engine`, or `document`.
	Stage    string
	Document *OfficeOpenedDocument
}

// MarshalJSON writes the keys of the active variant.
func (p OfficeOpenProgress) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"kind":`)
	writeJSON(&b, p.Kind)
	switch p.Kind {
	case "stage":
		b.WriteString(`,"stage":`)
		writeJSON(&b, p.Stage)
	case "opened":
		b.WriteString(`,"document":`)
		writeJSON(&b, p.Document)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// OfficeFrameRequest is an acknowledged frame-forwarding viewport version;
// Kit correlation stays inside the Host adapter.
type OfficeFrameRequest struct {
	// Generation is, for document painting, the version resolved by
	// `setContentWindow`, after the preceding paint completes.
	Generation float64 `json:"generation"`
}

// OfficePaintRequest is one document region in twips rendered into the
// document's shared view.
type OfficePaintRequest struct {
	Rect
	// Part is the zero-based slide; nil for the active view or Writer page
	// coordinates.
	Part        *float64           `json:"part,omitempty"`
	PixelWidth  float64            `json:"pixelWidth"`
	PixelHeight float64            `json:"pixelHeight"`
	Frame       OfficeFrameRequest `json:"frame"`
}

// OfficeFrameReply is the dimensions of a shared frame delivered through the
// document's view.
type OfficeFrameReply struct {
	OfficeDocumentStatus
	Width  int `json:"width"`
	Height int `json:"height"`
}

// OfficePagePreviewRequest is a static document region in twips, returned as
// bytes without a frame-forwarding request or generation.
type OfficePagePreviewRequest struct {
	Rect
	// Part is the zero-based slide; nil for the active view or Writer page
	// coordinates.
	Part *float64 `json:"part,omitempty"`
	// PixelWidth is the physical pixel width, from 1 to 4096; RGBA bytes must
	// fit `maxPagePreviewBytes`.
	PixelWidth float64 `json:"pixelWidth"`
	// PixelHeight is the physical pixel height, from 1 to 4096.
	PixelHeight float64 `json:"pixelHeight"`
}

// OfficePagePreviewReply is static page pixels and document status; each
// result owns tightly packed, straight-alpha RGBA bytes.
type OfficePagePreviewReply struct {
	OfficeDocumentStatus
	Width  int `json:"width"`
	Height int `json:"height"`
	// RGBA is exactly `width * height * 4` bytes, transported as a binary
	// field of the unary Remote result.
	RGBA gateway.Bytes `json:"rgba"`
}

// OfficeHeaderQuery is the Calc row and column boundaries for one visible
// area in twips.
type OfficeHeaderQuery struct {
	// Command is `ViewRowColumnHeaders`.
	Command string `json:"command"`
	Area    Rect   `json:"area"`
}

// OfficeQueryResult is LibreOfficeKit's JSON answer to a document query.
type OfficeQueryResult struct {
	Value string `json:"value"`
}

// OfficePresentationControl is a slideshow control; `stream` delivers frames
// directly through the shared view, each carrying StreamID as its frame
// correlation identifier for the given viewport generation.
type OfficePresentationControl struct {
	// Action is `start`, `resize`, `next`, `previous`, `stop`, `pause`, or
	// `stream`.
	Action      string  `json:"action"`
	PixelWidth  float64 `json:"pixelWidth,omitempty"`
	PixelHeight float64 `json:"pixelHeight,omitempty"`
	Part        float64 `json:"part,omitempty"`
	Paused      bool    `json:"paused,omitempty"`
	Enabled     bool    `json:"enabled,omitempty"`
	StreamID    string  `json:"streamId,omitempty"`
	Generation  float64 `json:"generation,omitempty"`
}

// OfficeSelectionText is copied selection text and document status.
type OfficeSelectionText struct {
	OfficeDocumentStatus
	Text string `json:"text"`
}

// UnoArgument is one UNO argument: Type is `string`, `boolean`, `long`,
// `short`, or `float`; Value a string, number, or boolean.
type UnoArgument struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// OfficeSelectionCommand is a selection or navigation command available to a
// read-only document.
type OfficeSelectionCommand struct {
	// Command is `SelectAll`, `GoToStartOfDoc`, `GoToEndOfDoc`, `GoToCell`,
	// or `Copy`.
	Command string `json:"command"`
	// Arguments are UNO arguments by documented name.
	Arguments map[string]UnoArgument `json:"arguments"`
}

// OfficeSelectionInput is pointer input in twips (`mouse`), or a navigation
// key using LibreOfficeKit's VCL key constants (`key`).
type OfficeSelectionInput struct {
	// Op is `mouse` or `key`.
	Op string `json:"op"`
	// Type is, for `mouse`, 0 press, 1 release, 2 move; for `key`, 0 or 1.
	Type      float64 `json:"type"`
	X         float64 `json:"x,omitempty"`
	Y         float64 `json:"y,omitempty"`
	Count     float64 `json:"count,omitempty"`
	Buttons   float64 `json:"buttons,omitempty"`
	Modifiers float64 `json:"modifiers,omitempty"`
	Character float64 `json:"character,omitempty"`
	Key       float64 `json:"key,omitempty"`
}

// OfficeEngineEvent is a transient native engine notification; never
// document content or a Session event: `callback`, `presentation`, or
// `failure`.
type OfficeEngineEvent struct {
	// Kind is `callback`, `presentation`, or `failure`.
	Kind    string
	Type    int
	Payload string
	Part    int
	Ended   bool
	Error   string
}

// MarshalJSON writes the keys of the active variant.
func (e OfficeEngineEvent) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"kind":`)
	writeJSON(&b, e.Kind)
	switch e.Kind {
	case "callback":
		b.WriteString(`,"type":`)
		writeJSON(&b, e.Type)
		b.WriteString(`,"payload":`)
		writeJSON(&b, e.Payload)
	case "presentation":
		b.WriteString(`,"part":`)
		writeJSON(&b, e.Part)
		b.WriteString(`,"ended":`)
		writeJSON(&b, e.Ended)
	case "failure":
		b.WriteString(`,"error":`)
		writeJSON(&b, e.Error)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// OfficeDocumentEvent is one engine notification with the current status of
// its document.
type OfficeDocumentEvent struct {
	OfficeDocumentStatus
	Event OfficeEngineEvent `json:"event"`
}

// OfficeRetentionFrame is the acknowledgement of a document lease, followed
// by slide changes on the same ordered stream.
type OfficeRetentionFrame struct {
	// Presentation is the current slideshow state, including a natural end
	// missed during disconnection.
	Presentation *OfficeEngineEvent `json:"presentation,omitempty"`
}

func writeJSON(b *bytes.Buffer, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		b.WriteString("null")
		return
	}
	b.Write(encoded)
}
