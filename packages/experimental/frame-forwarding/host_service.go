// Port of DSH packages/experimental/frame-forwarding/src/host/service.ts.
//
// The `frameForwarding` Host service operations, its Host-only channel values,
// and their Cordis service key.

package frameforwarding

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name (`ctx.frameForwarding`).
const ServiceName = "frameForwarding"

// Key is the `frameForwarding` service: present while frame forwarding is
// loaded, so read it with ctx.Get and probe Capabilities before opening a
// channel. It is an interface so consumers can be tested against fakes.
var Key = cordis.NewServiceKey[FrameForwardingService](ServiceName)

// FrameTx is the opaque, serializable credential that lets any process
// holding a copy connect a producer to one channel. It stays in the Host and
// its producers: never send it to a renderer, log it, or put it in
// diagnostics.
type FrameTx string

// FrameChannel is one channel: the producer credential and the receive
// identity the renderer connects to.
type FrameChannel struct {
	Tx FrameTx
	Rx FrameRxID
}

// FrameForwardingService is the operations a Host plugin uses to render
// through channels.
type FrameForwardingService interface {
	// Capabilities probes native frame support. Support ends when Desktop
	// stops compositing on the GPU, so probe again before opening a channel
	// that replaces a `lost` one.
	Capabilities(ctx context.Context) (FrameForwardingCapabilities, error)
	// Channel opens a channel owned by scope (DSH: the scope that read the
	// service). It serves at most one producer connection; once the producer
	// disconnects the channel closes permanently. Disposing scope closes it.
	Channel(ctx context.Context, scope cordis.Context) (FrameChannel, error)
	// IsOpen reports whether a channel still serves producers and its
	// renderer.
	IsOpen(rx FrameRxID) bool
	// Close closes a channel permanently: its credential stops connecting, the
	// current connection ends, and the renderer sees the channel closed. An
	// unknown channel is already closed.
	Close(rx FrameRxID) error
}
