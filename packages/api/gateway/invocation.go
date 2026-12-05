// Part of the port of DSH packages/api/gateway/src/index.ts: GatewayInvocation,
// UplinkDecoder, cancellableStream, streamAbortFailure and remoteCancelled.

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// InvocationRequest is the decoded endpoint and wire arguments of one call
// (RemoteInvocation.request).
type InvocationRequest struct {
	Namespace string
	Method    string
	Args      map[string]json.RawMessage
}

// Invocation is the context of one Remote call as the receiving method reads
// it (DSH `this.ctx.invocation`).
type Invocation struct {
	Request InvocationRequest
	// Service is the Cordis service key of the receiver ("" when none).
	Service string
	// Peer is the Peer the call speaks for.
	Peer PeerScope
	// Signal is the signal the method observes.
	Signal context.Context
	// Ctx is the receiver Context: the Gateway's Context for direct methods,
	// the resolved scoped Context for `@RemoteScope` methods.
	Ctx cordis.Context

	endpoint string
	uplink   uplinkSource

	mu      sync.Mutex
	decoder *Uplink
	taken   bool
}

// RemotePeer implements protocol.RemoteInvocation.
func (i *Invocation) RemotePeer() PeerScope {
	if i == nil {
		return nil
	}
	return i.Peer
}

// uplinkSource holds the carrier inputs Uplink() decodes on first use.
type uplinkSource struct {
	window *RemoteUplinkWindow
	source UplinkSource
	codec  Decoder
	abort  func(reason error)
}

// UplinkWindow is the carrier frame capacity; nil when the carrier has none.
func (i *Invocation) UplinkWindow() *RemoteUplinkWindow { return i.uplink.window }

// Endpoint is the canonical `<namespace>/<method>`.
func (i *Invocation) Endpoint() string { return i.endpoint }

// Uplink returns the decoded Client uplink; available once per call.
func (i *Invocation) Uplink() (*Uplink, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.taken {
		return nil, fmt.Errorf("typert gateway: %s: invocation.uplink() is available once per call", i.endpoint)
	}
	i.taken = true
	i.decoder = &Uplink{source: i.uplink.source, codec: i.uplink.codec, endpoint: i.endpoint, signal: i.Signal, abort: i.uplink.abort}
	return i.decoder, nil
}

// close releases the uplink once the downlink finished: unread items are
// dropped and a later Uplink() fails like a second one would.
func (i *Invocation) close() {
	i.mu.Lock()
	decoder := i.decoder
	i.taken = true
	i.mu.Unlock()
	if decoder != nil {
		decoder.Return()
		return
	}
	releaseUplink(i.uplink.source)
}

// Uplink is the iterator `invocation.uplink()` returns. Each item passes the
// method's uplink codec, or the JSON-safety check, before delivery; a rejected
// item fails the whole logical stream.
type Uplink struct {
	source   UplinkSource
	codec    Decoder
	endpoint string
	signal   context.Context
	abort    func(reason error)

	mu     sync.Mutex
	closed bool
}

// Next blocks for the next decoded item; ok is false once the Client
// half-closed or the downlink finished. It fails when the stream is cancelled.
func (u *Uplink) Next() (value any, ok bool, err error) {
	if u.signal.Err() != nil {
		return nil, false, streamAbortFailure(u.endpoint, context.Cause(u.signal))
	}
	u.mu.Lock()
	closed := u.closed
	u.mu.Unlock()
	if closed || u.source == nil {
		return nil, false, nil
	}
	raw, more, err := u.source.Next(u.signal)
	if u.signal.Err() != nil {
		return nil, false, streamAbortFailure(u.endpoint, context.Cause(u.signal))
	}
	if err != nil {
		return nil, false, err
	}
	if !more {
		u.finish()
		return nil, false, nil
	}
	if raw == nil && u.codec == nil {
		// A top-level absent value is the item itself without a codec.
		return nil, true, nil
	}
	decoded, err := decodeWire(u.codec, raw, u.endpoint, "uplink")
	if err != nil {
		u.abort(err)
		return nil, false, err
	}
	return decoded, true, nil
}

// Return stops reading: unread uplink items are dropped.
func (u *Uplink) Return() {
	u.mu.Lock()
	already := u.closed
	u.mu.Unlock()
	if !already {
		u.finish()
		releaseUplink(u.source)
	}
}

func (u *Uplink) finish() {
	u.mu.Lock()
	u.closed = true
	u.mu.Unlock()
}

// releaseUplink returns a carrier uplink nobody will read, so it drops later
// items instead of buffering them.
func releaseUplink(source UplinkSource) {
	if source != nil {
		source.Return()
	}
}

// streamAbortFailure is the failure a stream surfaces for its abort: a Remote
// failure used as the reason is the Gateway or carrier failing the stream
// itself; any other abort is a cancellation.
func streamAbortFailure(endpoint string, reason error) error {
	if RemoteErrorOf(reason) != nil {
		return reason
	}
	return remoteCancelled(endpoint, reason)
}

// remoteCancelled is carrier-signal cancellation as the shared failure
// vocabulary expresses it.
func remoteCancelled(endpoint string, cause error) *RemoteError {
	return &RemoteError{Code: CodeCancelled, Message: fmt.Sprintf("Remote invocation %q was aborted", endpoint), Details: map[string]any{}, Cause: cause}
}

// errStreamClosed is the cause of a stream signal after its consumer closed
// it (DSH iterator.return()).
var errStreamClosed = errors.New("typert gateway: Remote stream was closed")

// methodStream runs one stream method's Open on its own goroutine and hands
// items over an unbuffered channel, so the method blocks in yield until the
// carrier pulls (DSH cancellableStream over the method's iterable).
type methodStream struct {
	endpoint   string
	invocation *Invocation
	cancel     context.CancelCauseFunc
	items      chan any
	done       chan struct{}
	err        error
	closeOnce  sync.Once
	finished   bool
}

func startMethodStream(method *Method, invocation *Invocation, args []any, cancel context.CancelCauseFunc) *methodStream {
	stream := &methodStream{
		endpoint: invocation.endpoint, invocation: invocation, cancel: cancel,
		items: make(chan any), done: make(chan struct{}),
	}
	go func() {
		defer close(stream.done)
		defer func() {
			if recovered := recover(); recovered != nil {
				stream.err = fmt.Errorf("%v", recovered)
			}
		}()
		signal := invocation.Signal
		stream.err = method.Open(invocation, args, func(item any) error {
			if signal.Err() != nil {
				return streamAbortFailure(stream.endpoint, context.Cause(signal))
			}
			select {
			case stream.items <- item:
				return nil
			case <-signal.Done():
				return streamAbortFailure(stream.endpoint, context.Cause(signal))
			}
		})
	}()
	return stream
}

// Next returns the next stream value; ok is false when the method returned.
func (s *methodStream) Next(ctx context.Context) (any, bool, error) {
	if s.finished {
		return nil, false, nil
	}
	signal := s.invocation.Signal
	if signal.Err() != nil {
		s.Close()
		return nil, false, streamAbortFailure(s.endpoint, context.Cause(signal))
	}
	var carrier <-chan struct{}
	if ctx != nil {
		carrier = ctx.Done()
	}
	select {
	case item := <-s.items:
		return item, true, nil
	case <-s.done:
		s.finished = true
		err := s.err
		s.Close()
		if err != nil {
			if signal.Err() != nil && context.Cause(signal) != errStreamClosed {
				return nil, false, streamAbortFailure(s.endpoint, context.Cause(signal))
			}
			return nil, false, err
		}
		return nil, false, nil
	case <-signal.Done():
		s.Close()
		return nil, false, streamAbortFailure(s.endpoint, context.Cause(signal))
	case <-carrier:
		return nil, false, ctx.Err()
	}
}

// Close stops the stream: the uplink closes first, then the method's yield
// fails and its Signal is cancelled. Idempotent.
func (s *methodStream) Close() {
	s.closeOnce.Do(func() {
		s.invocation.close()
		s.cancel(errStreamClosed)
	})
}
