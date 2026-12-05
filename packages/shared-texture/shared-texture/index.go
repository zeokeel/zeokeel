// Port of DSH packages/shared-texture/shared-texture/src/index.ts.
//
// Service definition for the Host `ctx.sharedTexture` capability seam: an
// exclusive claim that submits GPU-backed frames from a Host process to its
// presentation host.

package sharedtexture

import (
	"context"
	"time"
	"unsafe"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// Name is the Cordis plugin name (DSH: the package's anonymous apply).
const Name = "shared-texture"

// ServiceName is the Cordis service name.
const ServiceName = "sharedTexture"

// Key is the `sharedTexture` service; absent in Hosts that do not present
// shared textures, so read it with ctx.Get. One consumer holds a claim at a
// time.
var Key = cordis.NewServiceKey[SharedTexture](ServiceName)

// DesktopFrameReceiverServiceName is the `desktopFrameReceiver` service the
// Desktop shell provides: the absolute path to the receiver addon.
const DesktopFrameReceiverServiceName = "desktopFrameReceiver"

// DesktopFrameReceiver is the `desktopFrameReceiver` service value.
type DesktopFrameReceiver struct {
	Path string `json:"path"`
}

// DesktopFrameReceiverKey is the `desktopFrameReceiver` service.
var DesktopFrameReceiverKey = cordis.NewServiceKey[*DesktopFrameReceiver](DesktopFrameReceiverServiceName)

// SharedTextureCapabilities reports whether the presentation host presents
// shared textures; Reason accompanies false.
type SharedTextureCapabilities struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

// SharedTextureNativeSink is the opaque native object through which a native
// addon in the Host process submits frames to the presentation host. It
// points to the `dsh_shared_texture_sink_v2` function table; Go only passes
// it to that addon.
type SharedTextureNativeSink struct {
	Pointer unsafe.Pointer
}

// SharedTextureService is the Host texture presentation that a claim grants.
// timeout is the deadline for the reply (DSH `timeoutMs`).
type SharedTextureService interface {
	// Capabilities asks the presentation host whether it presents shared
	// textures now.
	Capabilities(ctx context.Context, timeout time.Duration) (SharedTextureCapabilities, error)
	// NativeSink connects if needed and returns the native object of the
	// current connection; fails when the presentation host does not present
	// shared textures.
	NativeSink(ctx context.Context, timeout time.Duration) (SharedTextureNativeSink, error)
	// AdapterLUID identifies the adapter on which Chromium's Windows
	// compositor renders as `<HighPart>:<LowPart>` in lowercase hex; ok is
	// false (DSH null) outside Windows or when it cannot be read.
	AdapterLUID(ctx context.Context, timeout time.Duration) (luid string, ok bool, err error)
}

// SharedTextureClaim is an exclusive claim on `ctx.sharedTexture`, valid
// until Release or disposal of the claiming scope.
type SharedTextureClaim interface {
	SharedTextureService
	// Release ends the claim before its scope is disposed; repeated calls and
	// the later disposal do nothing.
	Release()
}

// SharedTexture is the abstract Host shared-texture service registered as
// `ctx.sharedTexture`. Implementations own exclusive-claim concurrency
// control and the native transport; provide one with Provide.
type SharedTexture interface {
	// Claim takes the only claim for the calling scope; it fails while
	// another claim is held or when the calling scope is inactive.
	Claim(scope cordis.Context) (SharedTextureClaim, error)
}

// Provide registers an implementation as `ctx.sharedTexture` on ctx (DSH:
// constructing a SharedTexture subclass); it is withdrawn with ctx's fiber.
func Provide(ctx cordis.Context, service SharedTexture) error {
	_, err := ctx.Provide(Key, service)
	return err
}

// Plugin is the Host Loader entry, which does nothing: the Loader mounts this
// package only to deliver its Client half.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Activate implements cordis.Plugin.
func (Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
