// Port of DSH apps/desktop-host/src/shared-texture.ts (types only).
//
// DSH's Host joins `@deepseek-ai/dsh-shared-texture`: Main exports Chromium's
// compositor texture through a native hop addon, and the Host answers
// `shared-texture` control messages (`capabilities`, `adapter-luid`) over the
// child-process channel. That path is Electron/Chromium-specific: the shell
// hands frames to a native sink and the addon carries their settlements.
//
// ZeoKeel's shell is Wails (WebKitGTK, WebView2, WKWebView), which exposes no
// Chromium compositor adapter or shared-texture sink, so the control plane is
// not ported: the Host answers every shared-texture request with
// ErrSharedTextureUnavailable and the `sharedTexture` service stays the no-op
// seam it already is (packages/shared-texture/shared-texture).

package desktophost

import "errors"

// ErrSharedTextureUnavailable is the answer to every shared-texture control
// request under Wails.
var ErrSharedTextureUnavailable = errors.New("desktop-host: shared-texture is unavailable")

// SharedTextureCapabilities is what the `sharedTexture` service reports
// (DSH `SharedTextureCapabilities`).
type SharedTextureCapabilities struct {
	// Supported reports whether textures can be handed to the native sink.
	Supported bool `json:"supported"`
	// Platform is the native sink family when supported.
	Platform string `json:"platform,omitempty"`
}

// SharedTextureHostRequest is one Host control request (DSH
// `SharedTextureHostRequest`).
type SharedTextureHostRequest struct {
	// Op is `capabilities` or `adapter-luid`.
	Op string `json:"op"`
	// TimeoutMS is the adapter-LUID export deadline in milliseconds.
	TimeoutMS int64 `json:"timeoutMs,omitempty"`
}

// Capabilities reports the Wails capability set: no native texture path.
func Capabilities() SharedTextureCapabilities {
	return SharedTextureCapabilities{Supported: false}
}
