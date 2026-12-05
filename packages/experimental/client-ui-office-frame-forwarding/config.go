// Port of DSH packages/experimental/client-ui-office-frame-forwarding/src/config.ts.
//
// Desktop-local preview engine limits.

package officeframeforwarding

import (
	"math"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

const maxSafeInteger = 1<<53 - 1

// fraction is a number from 0 to 1 that must also be finite (NaN passes
// Schemastery's min/max checks). DSH sees every JSON number as one JavaScript
// number; the Go port also accepts the integer forms a Go caller or a YAML
// decode can hand in, and always returns the float64 the schema resolved.
func fraction() *z.Schema {
	return z.Transform(z.Number().Min(0).Max(1), func(value any, options *z.Options) (any, error) {
		number, ok := cosmokit.ToNumber(value)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, z.NewValidationError("Expected a finite fraction from 0 to 1.", options)
		}
		return number, nil
	})
}

// ConfigSchema is DSH's validated deployment settings for read-only native
// preview.
var ConfigSchema = z.Object(
	z.Field("overscanViewports", fraction().Default(0.5)),
	z.Field("reanchorHysteresis", fraction().Default(0.25)),
	z.Field("zoomSettleMs", z.Natural().Max(2_147_483_646).Default(120)),
	z.Field("creditRetryLimit", z.Natural().Min(1).Max(maxSafeInteger).Default(3)),
	z.Field("maxPagePreviewBytes", z.Natural().Min(1024*1024).Max(512*1024*1024).Default(32*1024*1024)),
	z.Field("renderBackend", z.Union(z.Const("ganesh"), z.Const("graphite")).Default("ganesh")),
	z.Field("presentationFrameRate", z.Natural().Min(1).Max(240).Default(60)),
	z.Field("maxDocumentBytes", z.Natural().Min(1).Max(256*1024*1024).Default(64*1024*1024)),
	z.Field("orphanRetentionMs", z.Natural().Min(1).Max(2_147_483_647).Default(60_000)),
	z.Field("operationTimeoutMs", z.Natural().Min(1000).Max(300000).Default(30000)),
	z.Field("channelConnectTimeoutMs", z.Natural().Min(1).Max(299999).Default(10_000)),
	z.Field("frameTimeoutMs", z.Natural().Min(1).Max(2_147_483_646).Default(10_000)),
	z.Field("automaticReconnects", z.Natural().Max(16).Default(1)),
	z.Field("automaticReconnectWindowMs", z.Natural().Min(1000).Max(86_400_000).Default(600_000)),
)

// Config is the resolved settings passed to the Host service.
type Config struct {
	// OverscanViewports is the render-window margin on each side, as a
	// fraction of the visible viewport, from 0 to 1.
	OverscanViewports float64 `json:"overscanViewports"`
	// ReanchorHysteresis is the fraction of the overscan margin reserved
	// before reanchoring, from 0 to 1.
	ReanchorHysteresis float64 `json:"reanchorHysteresis"`
	// ZoomSettleMs is the milliseconds without a zoom change before requesting
	// a new render window; 0 redraws immediately.
	ZoomSettleMs int64 `json:"zoomSettleMs"`
	// CreditRetryLimit is the consecutive texture-credit timeouts before
	// requesting a visibility reset to reclaim idle surfaces.
	CreditRetryLimit int64 `json:"creditRetryLimit"`
	// MaxPagePreviewBytes is the maximum RGBA bytes in one page preview and
	// total bytes retained in the document's page-preview cache.
	MaxPagePreviewBytes int64 `json:"maxPagePreviewBytes"`
	// RenderBackend is the native GPU rendering backend: `ganesh` selects Skia
	// Ganesh and `graphite` selects Skia Graphite through WebGPU. Opening fails
	// when the selected GPU backend is unavailable; the view uses its
	// format-specific fallback.
	RenderBackend string `json:"renderBackend"`
	// PresentationFrameRate is the native slideshow scheduling target in
	// frames per second; delivery may be slower.
	PresentationFrameRate int64 `json:"presentationFrameRate"`
	// MaxDocumentBytes is the maximum source document size in bytes.
	MaxDocumentBytes int64 `json:"maxDocumentBytes"`
	// OrphanRetentionMs is the milliseconds an open document can wait for its
	// first or next renderer lease.
	OrphanRetentionMs int64 `json:"orphanRetentionMs"`
	// OperationTimeoutMs is the deadline for the initial open and for each
	// native operation after an editor has started.
	OperationTimeoutMs int64 `json:"operationTimeoutMs"`
	// ChannelConnectTimeoutMs is the deadline for an engine to connect to its
	// frame-forwarding channel; shorter than OperationTimeoutMs, whose expiry
	// ends the engine.
	ChannelConnectTimeoutMs int64 `json:"channelConnectTimeoutMs"`
	// FrameTimeoutMs is the renderer deadline for a requested frame and for
	// the first slideshow frame of each viewport, in milliseconds.
	FrameTimeoutMs int64 `json:"frameTimeoutMs"`
	// AutomaticReconnects is the channels a document may replace without the
	// user asking within AutomaticReconnectWindowMs, after Desktop lost its
	// frames; 0 leaves every replacement to the user. A frame of the new
	// channel can crash Chromium's GPU process again, and Chromium stops
	// compositing on the GPU after 3 recent crashes, forgiving one every 5
	// minutes; one replacement per 10 minutes keeps the crashes such
	// replacements cause below that limit.
	AutomaticReconnects int64 `json:"automaticReconnects"`
	// AutomaticReconnectWindowMs is the sliding window of
	// AutomaticReconnects, in milliseconds.
	AutomaticReconnectWindowMs int64 `json:"automaticReconnectWindowMs"`
}

// ResolveConfig validates a raw config against ConfigSchema and decodes it
// (DSH `OfficePreview.Config(value)`).
func ResolveConfig(value any) (Config, error) {
	resolved, err := ConfigSchema.Validate(value)
	if err != nil {
		return Config{}, err
	}
	var config Config
	if err := z.Decode(resolved, &config); err != nil {
		return Config{}, err
	}
	return config, nil
}
