// Port of DSH packages/api/gateway/src/types.ts.
//
// Carrier-independent Typert Gateway request, service, and error contracts.

package gateway

import (
	"context"
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// PeerScope is the Peer a call speaks for.
type PeerScope = connection.PeerScope

// Principal is one caller identity.
type Principal = connection.Principal

// InvokeRemoteRequest is one Remote method request after a carrier has
// decoded its envelope.
type InvokeRemoteRequest struct {
	// Namespace is the Remote namespace selected by the descriptor.
	Namespace string
	// Method is the exported Service method name.
	Method string
	// Args are the named wire values; fields must exactly match the
	// descriptor.
	Args map[string]json.RawMessage
	// Uplink carries the Client uplink items of this logical stream; nil
	// means an immediately ended iterable.
	Uplink UplinkSource
	// UplinkWindow is the carrier-provided frame capacity; nil for carriers
	// without an encoded-frame inbox limit.
	UplinkWindow *RemoteUplinkWindow
	// Peer is the Peer the call speaks for; required.
	Peer PeerScope
	// Signal is the carrier or direct-caller cancellation (nil = never).
	Signal context.Context

	// argOrder is the wire member order of Args when decoded from a payload.
	argOrder []string
}

// RemoteUplinkWindow describes one stream's complete-frame inbox budget.
type RemoteUplinkWindow = protocol.RemoteUplinkWindow

// UplinkSource is a carrier's uplink item source (DSH AsyncIterable).
type UplinkSource interface {
	// Next blocks for the next item; ok is false once the Client half-closed.
	// An item without a value is a nil RawMessage.
	Next(ctx context.Context) (value json.RawMessage, ok bool, err error)
	// Return stops reading: later items are dropped, a pending read ends.
	Return()
}

// ResourceReader reads the resource ids one call or event touches from its
// positional arguments: a string, a []string, or nil for none.
type ResourceReader = protocol.ResourceReader

// TypertRemoteEventFrame is one Host Cordis notification forwarded unchanged
// to Client Remote subscribers.
type TypertRemoteEventFrame struct {
	// Event is the original Host Cordis event name.
	Event string
	// Args is the original argument list after the owner validated it for
	// JSON transport.
	Args []any
	// Resources are readers of the resources the arguments carry; empty for
	// a notification that touches the global resource.
	Resources map[string]ResourceReader
}

// TypertRemoteEventContext holds the live Host values used to project one
// scoped Remote Event.
type TypertRemoteEventContext struct {
	// Value is the live Agent Context that owns cancellation of the
	// forwarded waterfall.
	Value cordis.Context
	// Subject is the Agent object carried directly by the waterfall request
	// (`request["agent"]`).
	Subject any
	// AgentID is the Agent identity read from the scoped event subject.
	AgentID string
}

// TypertRemoteEventOutcome is the result returned from a Client waterfall
// (Kind "result" with Value) or delegation back to the Host chain (Kind
// "next").
type TypertRemoteEventOutcome struct {
	Kind  string
	Value json.RawMessage
}

// TypertRemoteEventInvocation is one scoped waterfall invocation yielded by
// the application event source.
type TypertRemoteEventInvocation struct {
	// Event is the original Host Cordis event name.
	Event string
	// Request is the sole request argument; it must carry the scoped Agent as
	// "agent" and may carry a context.Context cancellation as "signal".
	Request map[string]any
	Context TypertRemoteEventContext
	// Resolve resumes the source's listener with a Client result or next().
	Resolve func(outcome TypertRemoteEventOutcome)
	// Reject rejects the source's listener after cancellation, transport
	// failure, or Client rejection.
	Reject func(reason error)
}

// TypertRemoteEventDispatch is a notification (*TypertRemoteEventFrame) or a
// scoped waterfall (*TypertRemoteEventInvocation) accepted from the sole
// Remote Event source.
type TypertRemoteEventDispatch interface{ isRemoteEventDispatch() }

func (*TypertRemoteEventFrame) isRemoteEventDispatch()      {}
func (*TypertRemoteEventInvocation) isRemoteEventDispatch() {}

// TypertRemoteEventSource opens the application-selected event stream. The
// factory must attach all incremental Host listeners before it returns; the
// returned channel is closed when the stream ends.
type TypertRemoteEventSource func(signal context.Context) <-chan TypertRemoteEventDispatch

// TypertGatewayWireStream is the carrier-facing access to decoded Remote
// streams and their stable failures.
type TypertGatewayWireStream interface {
	// Open opens one logical stream from its wire endpoint and payload.
	Open(endpoint string, payload json.RawMessage, uplink UplinkSource, peer PeerScope, signal context.Context) (RemoteStream, error)
	// Failure converts a stream failure to carrier-safe Remote failure fields.
	Failure(err error) connection.ConnectionRpcFailure
}

// RemoteStream is a cancellation-aware pull iterator over stream values (DSH
// AsyncIterable).
type RemoteStream interface {
	// Next returns the next value; ok is false when the stream finished.
	Next(ctx context.Context) (value any, ok bool, err error)
	// Close stops the stream (DSH iterator.return()); idempotent.
	Close()
}

// PendingRemoteEventInfo is the public metadata of one unsettled forwarded
// Remote event.
type PendingRemoteEventInfo struct {
	Event   string `json:"event"`
	AgentID string `json:"agentId"`
}

// TypertGateway is the Host dispatcher consumed by Connection adapters.
type TypertGateway interface {
	WireStream() TypertGatewayWireStream
	// HasLiveClient reports whether an owner Client event stream is open.
	HasLiveClient() bool
	// GetPendingRemoteEvents returns detached metadata for all unsettled
	// forwarded events in arrival order.
	GetPendingRemoteEvents() []PendingRemoteEventInfo
	// RegisterRemoteEvents registers the application-selected
	// forwarded-event source; the returned func removes it and cancels its
	// active streams.
	RegisterRemoteEvents(source TypertRemoteEventSource, host RemoteEventHostInfo) (func(), error)
	// Invoke invokes one live unary Remote method.
	Invoke(request InvokeRemoteRequest) (any, error)
	// Stream opens one live stream Remote method.
	Stream(request InvokeRemoteRequest) (RemoteStream, error)
}
