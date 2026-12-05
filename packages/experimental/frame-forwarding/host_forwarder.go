// Port of DSH packages/experimental/frame-forwarding/src/host/forwarder.ts.
//
// Host-side owner of frame-forwarding channels. Each channel's receiver hands
// accepted frames in native code to the native sink of Desktop's
// shared-texture service; this module attaches that sink and keeps each
// receiver's presentation gate current.
//
// Concurrency (PARITY.md): DSH runs on one JavaScript thread. Here every state
// change runs under one mutex; receiver events that arrive while it is held
// (including events a receiver method raises synchronously) queue and run in
// arrival order as soon as it is released, and listener calls queue under the
// mutex and are delivered in publication order after it is released, so a
// listener may call back into the forwarder.

package frameforwarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/nodeos"
	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// maxPresentationTimeoutMs is the longest presentation deadline Desktop's
// native sink accepts.
const maxPresentationTimeoutMs = 30_000

// currentPlatform is Node's `process.platform`; tests replace it as DSH's
// specs redefine `process.platform`.
var currentPlatform = nodeos.Platform

// consoleError is DSH's `console.error(message, error)`.
var consoleError = func(message string, err any) { fmt.Fprintln(os.Stderr, message, err) }

// randomUUID is `node:crypto` `randomUUID`.
var randomUUID = func() string { return string(crypto.RandomUUID()) }

// FrameForwardingLimits are the native receiver limits for the Desktop window.
type FrameForwardingLimits struct {
	// MaxFrames is the maximum surfaces per channel held at once by the
	// producer's submissions, the Host, Desktop, and the renderer.
	MaxFrames int
	// MaxBytes returns the window allocation budget including idle pooled
	// surfaces, in bytes. It is read once, when the first channel opens after
	// the receiver loads.
	MaxBytes func() int64
	// RequestTimeoutMs is the deadline for adapter detection, Desktop's sink,
	// frame delivery, producer handshakes, and producer acknowledgements; each
	// frame's presentation through Desktop's sink waits at most 30000 of them.
	RequestTimeoutMs int64
	// MaxPendingRequests is the maximum control requests per connection
	// awaiting producer acknowledgement.
	MaxPendingRequests int
}

// FrameForwarderListeners are the diagnostics and renderer-facing events of
// the forwarder.
type FrameForwarderListeners struct {
	// Event receives every channel state and frame error, in publication order.
	Event func(FrameForwardingEvent)
	// Warn receives producer refusals, disconnect reasons, and blocked drains;
	// never a credential.
	Warn func(string)
}

// AggregateError is DSH's `AggregateError`: Message plus every failure.
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string { return e.Message }

// Unwrap exposes the failures to errors.Is/As.
func (e *AggregateError) Unwrap() []error { return e.Errors }

type pendingRequest struct {
	result *Future
	timer  *time.Timer
}

type connection struct {
	id FrameConnectionID
	// confirmed is the newest viewport version this connection acknowledged.
	confirmed *float64
	// pending are the viewport requests sent to this connection and awaiting
	// acknowledgement, by request identifier.
	pending map[string]*pendingRequest
}

type channel struct {
	rx       FrameRxID
	receiver FrameForwardingReceiver
	state    FrameChannelState
	sequence int64
	// connection is the channel's single producer connection, once connected.
	connection *connection
	// viewport is the latest renderer viewport; applied on initial connection
	// if submitted while idle.
	viewport *FrameForwardingViewport
	// closing is the receiver's close; closed settles after the channel is
	// forgotten.
	closing *Future
	closed  *Future
}

type windowBudget struct {
	native *FrameForwardingBudget
	bytes  int64
}

type sinkRequest struct {
	done *Future
	sink sharedtexture.SharedTextureNativeSink
}

type outgoing struct {
	event *FrameForwardingEvent
	warn  string
}

// FrameForwarder owns channels, their producer connections, viewports, and the
// Desktop sink their receivers present frames through.
type FrameForwarder struct {
	sharedTexture sharedtexture.SharedTextureService
	loadBindings  func() (FrameForwardingBindings, error)
	limits        FrameForwardingLimits
	listeners     FrameForwarderListeners

	mu       sync.Mutex
	channels map[FrameRxID]*channel
	order    []FrameRxID
	// budget is the window budget and its size, created when the first
	// channel opens.
	budget         *windowBudget
	bindingsLoaded bool
	bindings       FrameForwardingBindings
	bindingsErr    error
	// sinkRequest is the one outstanding `nativeSink` request.
	sinkRequest *sinkRequest
	generation  int
	sequence    int64
	operations  map[*Future]struct{}
	resetting   *Future

	qmu      sync.Mutex
	incoming []func()
	outbox   []outgoing
	emitMu   sync.Mutex
}

// NewFrameForwarder builds a forwarder: sharedTexture is Desktop's
// shared-texture service (a claim), whose native sink receives every frame
// from the receiver addon; loadBindings loads the receiver addon and is
// called at most once, on the first native operation.
func NewFrameForwarder(sharedTexture sharedtexture.SharedTextureService, loadBindings func() (FrameForwardingBindings, error),
	limits FrameForwardingLimits, listeners FrameForwarderListeners) *FrameForwarder {
	return &FrameForwarder{
		sharedTexture: sharedTexture, loadBindings: loadBindings, limits: limits, listeners: listeners,
		channels: map[FrameRxID]*channel{}, operations: map[*Future]struct{}{},
	}
}

// unlock releases the state mutex, then runs receiver events that queued
// meanwhile and delivers queued listener calls.
func (f *FrameForwarder) unlock() {
	f.mu.Unlock()
	f.drain()
}

// dispatch runs one receiver event under the state mutex, after the events
// queued before it.
func (f *FrameForwarder) dispatch(run func()) {
	f.qmu.Lock()
	f.incoming = append(f.incoming, run)
	f.qmu.Unlock()
	f.drain()
}

func (f *FrameForwarder) drain() {
	for {
		f.qmu.Lock()
		empty := len(f.incoming) == 0
		f.qmu.Unlock()
		if empty || !f.mu.TryLock() {
			break
		}
		for {
			f.qmu.Lock()
			if len(f.incoming) == 0 {
				f.qmu.Unlock()
				break
			}
			run := f.incoming[0]
			f.incoming = f.incoming[1:]
			f.qmu.Unlock()
			run()
		}
		f.mu.Unlock()
	}
	f.flush()
}

func (f *FrameForwarder) flush() {
	for {
		if !f.emitMu.TryLock() {
			return
		}
		for {
			f.qmu.Lock()
			if len(f.outbox) == 0 {
				f.qmu.Unlock()
				break
			}
			item := f.outbox[0]
			f.outbox = f.outbox[1:]
			f.qmu.Unlock()
			f.deliver(item)
		}
		f.emitMu.Unlock()
		f.qmu.Lock()
		empty := len(f.outbox) == 0
		f.qmu.Unlock()
		if empty {
			return
		}
	}
}

func (f *FrameForwarder) deliver(item outgoing) {
	defer func() {
		if failure := recover(); failure != nil {
			if item.event != nil {
				consoleError("Native channel event listener failed", failure)
			} else {
				consoleError("Native channel warning listener failed", failure)
			}
		}
	}()
	if item.event != nil {
		if f.listeners.Event != nil {
			f.listeners.Event(*item.event)
		}
	} else if f.listeners.Warn != nil {
		f.listeners.Warn(item.warn)
	}
}

func (f *FrameForwarder) notify(event FrameForwardingEvent) {
	f.qmu.Lock()
	f.outbox = append(f.outbox, outgoing{event: &event})
	f.qmu.Unlock()
}

func (f *FrameForwarder) warn(message string) {
	f.qmu.Lock()
	f.outbox = append(f.outbox, outgoing{warn: message})
	f.qmu.Unlock()
}

// beginOperation tracks one operation closeAll waits for; call under mu.
func (f *FrameForwarder) beginOperation() *Future {
	operation := NewFuture()
	f.operations[operation] = struct{}{}
	return operation
}

func (f *FrameForwarder) endOperation(operation *Future) {
	f.mu.Lock()
	delete(f.operations, operation)
	f.unlock()
	operation.Settle(nil)
}

// loaded loads the addon once; call under mu. A packaged build verifies the
// addon; a build that cannot load it reports the receiver unavailable.
func (f *FrameForwarder) loaded() (FrameForwardingBindings, error) {
	if !f.bindingsLoaded {
		f.bindingsLoaded = true
		f.bindings, f.bindingsErr = f.loadBindings()
		if f.bindingsErr == nil && f.bindings == nil {
			f.bindingsErr = errors.New("frame-forwarding receiver bindings are missing")
		}
	}
	return f.bindings, f.bindingsErr
}

func (f *FrameForwarder) requestTimeout() time.Duration {
	return time.Duration(f.limits.RequestTimeoutMs) * time.Millisecond
}

// Capabilities probes native frame support: whether Desktop presents textures
// on this platform and the receiver addon loads.
func (f *FrameForwarder) Capabilities(ctx context.Context) (FrameForwardingCapabilities, error) {
	if platform := currentPlatform(); platform != "darwin" && platform != "win32" {
		return FrameForwardingCapabilities{Supported: false, Reason: "unsupported-platform"}, nil
	}
	f.mu.Lock()
	_, err := f.loaded()
	f.unlock()
	if err != nil {
		return FrameForwardingCapabilities{Supported: false, Reason: "receiver-unavailable: " + err.Error()}, nil
	}
	desktop, err := f.sharedTexture.Capabilities(ctx, f.requestTimeout())
	if err != nil {
		return FrameForwardingCapabilities{}, err
	}
	if !desktop.Supported {
		reason := desktop.Reason
		if reason == "" {
			reason = "desktop-shared-texture-unavailable"
		}
		return FrameForwardingCapabilities{Supported: false, Reason: reason}, nil
	}
	return FrameForwardingCapabilities{Supported: true}, nil
}

// Channel opens a channel with its own receiver under the window budget,
// attached to Desktop's native sink, and returns the producer credential and
// the receive identity; it fails when Desktop provides no native sink.
func (f *FrameForwarder) Channel(ctx context.Context) (FrameChannel, error) {
	f.mu.Lock()
	if f.resetting != nil {
		f.unlock()
		return FrameChannel{}, errors.New("Native channels are closing")
	}
	operation := f.beginOperation()
	f.unlock()
	defer f.endOperation(operation)
	return f.openChannel(ctx)
}

type submissionError struct{ cause error }

func (e *submissionError) Error() string {
	return "Desktop native frame submission is unavailable: " + e.cause.Error()
}
func (e *submissionError) Unwrap() error { return e.cause }

func (f *FrameForwarder) openChannel(ctx context.Context) (FrameChannel, error) {
	f.mu.Lock()
	generation := f.generation
	bindings, err := f.loaded()
	f.unlock()
	if err != nil {
		return FrameChannel{}, fmt.Errorf("Frame-forwarding receiver is unavailable: %s", err.Error())
	}
	// Software compositing can begin at any time, so every channel asks
	// Desktop before relying on cached state.
	desktop, err := f.sharedTexture.Capabilities(ctx, f.requestTimeout())
	if err != nil {
		return FrameChannel{}, err
	}
	if !desktop.Supported {
		reason := desktop.Reason
		if reason == "" {
			reason = "unsupported"
		}
		return FrameChannel{}, fmt.Errorf("Desktop shared textures are unavailable: %s", reason)
	}
	// The sink and the Windows adapter both precede the receiver, so their
	// failures leave nothing to discard.
	sink, err := f.nativeSink()
	if err != nil {
		return FrameChannel{}, &submissionError{err}
	}
	displayAdapter, err := f.displayAdapter(ctx)
	if err != nil {
		return FrameChannel{}, err
	}
	f.mu.Lock()
	if generation != f.generation {
		f.unlock()
		return FrameChannel{}, errors.New("Native channel creation cancelled")
	}
	if f.budget == nil {
		bytes := f.limits.MaxBytes()
		native, err := bindings.CreateBudget(bytes)
		if err != nil {
			f.unlock()
			return FrameChannel{}, err
		}
		f.budget = &windowBudget{native: native, bytes: bytes}
	}
	rx := FrameRxID(randomUUID())
	var created FrameForwardingReceiver
	var createdMu sync.Mutex
	receiver, err := bindings.CreateReceiver(FrameForwardingReceiverOptions{
		MaxFrames: f.limits.MaxFrames, MaxBytes: f.budget.bytes, Budget: f.budget.native, DisplayAdapter: displayAdapter,
		ReadbackTimeoutMs: f.limits.RequestTimeoutMs,
	}, func(event FrameForwardingReceiverEvent) {
		f.dispatch(func() {
			if channel := f.channels[rx]; channel != nil {
				f.receive(channel, event)
			} else if event.Type == "frame" {
				createdMu.Lock()
				owner := created
				createdMu.Unlock()
				if owner != nil {
					owner.Release(event.DeliveryID)
				}
			}
		})
	})
	if err != nil {
		f.unlock()
		return FrameChannel{}, err
	}
	createdMu.Lock()
	created = receiver
	createdMu.Unlock()
	if err := receiver.AttachSink(string(rx), sink, f.presentationTimeoutMs()); err != nil {
		// No producer holds the credential before it is returned, so the
		// discarded receiver has no frames to drain.
		closing := receiver.Close()
		f.unlock()
		if closeErr := closing.Wait(); closeErr != nil {
			consoleError("Native receiver teardown failed", closeErr)
		}
		return FrameChannel{}, &submissionError{err}
	}
	channel := &channel{rx: rx, receiver: receiver, state: FrameChannelState{State: "idle"}}
	f.channels[rx] = channel
	f.order = append(f.order, rx)
	f.publish(channel, FrameChannelState{State: "idle"})
	f.unlock()
	return FrameChannel{Tx: FrameTx(receiver.Tx()), Rx: rx}, nil
}

// startSinkRequest asks Desktop for the native sink of its current
// connection; requests made while one is outstanding share it. Call under mu.
func (f *FrameForwarder) startSinkRequest() *sinkRequest {
	if f.sinkRequest != nil {
		return f.sinkRequest
	}
	request := &sinkRequest{done: NewFuture()}
	f.sinkRequest = request
	go func() {
		sink, err := f.sharedTexture.NativeSink(context.Background(), f.requestTimeout())
		request.sink = sink
		f.mu.Lock()
		if f.sinkRequest == request {
			f.sinkRequest = nil
		}
		f.unlock()
		request.done.Settle(err)
	}()
	return request
}

// nativeSink is Desktop's native sink of its current connection. Desktop's
// service keeps that connection and replaces it after a disconnect, so every
// channel asks it.
func (f *FrameForwarder) nativeSink() (sharedtexture.SharedTextureNativeSink, error) {
	f.mu.Lock()
	request := f.startSinkRequest()
	f.unlock()
	if err := request.done.Wait(); err != nil {
		return sharedtexture.SharedTextureNativeSink{}, err
	}
	return request.sink, nil
}

// presentationTimeoutMs is the deadline of each presentation through
// Desktop's sink: the request deadline, up to the sink's limit.
func (f *FrameForwarder) presentationTimeoutMs() int64 {
	return min(f.limits.RequestTimeoutMs, maxPresentationTimeoutMs)
}

// refreshSink runs when a receiver delivered a frame to the Host, so it has
// no usable sink: request Desktop's current one unless a request is
// outstanding, and attach it to every open channel. Call under mu.
func (f *FrameForwarder) refreshSink() {
	if f.sinkRequest != nil || f.resetting != nil {
		return
	}
	request := f.startSinkRequest()
	operation := f.beginOperation()
	go func() {
		defer f.endOperation(operation)
		err := request.done.Wait()
		f.mu.Lock()
		if err != nil {
			f.warn("Desktop native frame submission is unavailable: " + err.Error())
		} else {
			for _, rx := range f.order {
				channel := f.channels[rx]
				if channel == nil || channel.closing != nil {
					continue
				}
				if err := channel.receiver.AttachSink(string(channel.rx), request.sink, f.presentationTimeoutMs()); err != nil {
					f.warn("Native channel could not attach Desktop's sink: " + err.Error())
				}
			}
		}
		f.unlock()
	}()
}

// displayAdapter is Chromium's compositor adapter, nil on macOS. Every
// Windows channel asks Desktop, whose answer follows the GPU process across
// restarts.
func (f *FrameForwarder) displayAdapter(ctx context.Context) (*FrameForwardingAdapterID, error) {
	if currentPlatform() != "win32" {
		return nil, nil
	}
	luid, ok, err := f.sharedTexture.AdapterLUID(ctx, f.requestTimeout())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("Desktop shared textures are unavailable: Electron graphics adapter could not be identified")
	}
	adapter := FrameForwardingAdapterID(luid)
	return &adapter, nil
}

// IsOpen reports whether a channel exists and is not closing.
func (f *FrameForwarder) IsOpen(rx FrameRxID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	channel := f.channels[rx]
	return channel != nil && channel.closing == nil
}

// Snapshot reads every channel's latest published state, including channels
// still closing: one entry per channel, for a new renderer subscription.
func (f *FrameForwarder) Snapshot() []FrameChannelSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	entries := make([]FrameChannelSnapshot, 0, len(f.order))
	for _, rx := range f.order {
		channel := f.channels[rx]
		entries = append(entries, FrameChannelSnapshot{Rx: channel.rx, Sequence: channel.sequence, Channel: channel.state})
	}
	return entries
}

// SetViewport keeps a renderer viewport for the channel and applies it to the
// channel's producer connection: value is untrusted, validated here. It
// returns the retained version for a stale submission, or the outcome of
// delivering a newer one; producer refusal and acknowledgement timeout fail
// the request and leave the channel open.
func (f *FrameForwarder) SetViewport(rx FrameRxID, value FrameForwardingViewport) (FrameViewportResult, error) {
	f.mu.Lock()
	channel, err := f.open(rx)
	if err != nil {
		f.unlock()
		return FrameViewportResult{}, err
	}
	viewport, err := ParseFrameForwardingViewport(value)
	if err != nil {
		f.unlock()
		return FrameViewportResult{}, err
	}
	if channel.viewport != nil && viewport.Version <= channel.viewport.Version {
		current := channel.viewport.Version
		f.unlock()
		return FrameViewportResult{Applied: false, Reason: "stale-viewport", CurrentVersion: current}, nil
	}
	channel.viewport = &viewport
	f.updateDeliverable(channel)
	connection := channel.connection
	if connection == nil {
		f.unlock()
		return FrameViewportResult{Applied: false, Reason: "no-producer"}, nil
	}
	operation := f.beginOperation()
	result := f.applyViewport(channel, connection, viewport)
	f.unlock()
	err = result.Wait()
	f.endOperation(operation)
	if err != nil {
		return FrameViewportResult{}, err
	}
	return FrameViewportResult{Applied: true, ConnectionID: connection.id}, nil
}

func (f *FrameForwarder) open(rx FrameRxID) (*channel, error) {
	channel := f.channels[rx]
	if channel == nil || channel.closing != nil {
		return nil, errors.New("Native channel is closed")
	}
	return channel, nil
}

func (f *FrameForwarder) publish(channel *channel, state FrameChannelState) {
	channel.state = state
	f.sequence++
	channel.sequence = f.sequence
	f.notify(FrameForwardingEvent{Kind: "state", Rx: channel.rx, Sequence: channel.sequence, Channel: state})
}

// publishConnected publishes the current connection's state.
func (f *FrameForwarder) publishConnected(channel *channel, connection *connection) {
	state := FrameChannelState{State: "connected", ConnectionID: connection.id}
	if connection.confirmed != nil {
		confirmed := *connection.confirmed
		state.ViewportVersion = &confirmed
	}
	f.publish(channel, state)
}

type viewportMessage struct {
	Type      string                  `json:"type"`
	Viewport  FrameForwardingViewport `json:"viewport"`
	RequestID string                  `json:"requestId"`
}

// applyViewport sends one viewport to a connection; the request is bound to
// that connection and fails when it ends. Call under mu.
func (f *FrameForwarder) applyViewport(channel *channel, connection *connection, viewport FrameForwardingViewport) *Future {
	if len(connection.pending) >= f.limits.MaxPendingRequests {
		return Settled(errors.New("Native control queue is full"))
	}
	requestID := randomUUID()
	result := NewFuture()
	request := &pendingRequest{result: result}
	request.timer = time.AfterFunc(f.requestTimeout(), func() {
		f.mu.Lock()
		current := connection.pending[requestID] == request
		if current {
			delete(connection.pending, requestID)
		}
		f.unlock()
		if current {
			result.Settle(errors.New("Native producer acknowledgement timed out"))
		}
	})
	connection.pending[requestID] = request
	message, _ := json.Marshal(viewportMessage{Type: "viewport", Viewport: viewport, RequestID: requestID})
	if err := channel.receiver.Send(connection.id, string(message)); err != nil {
		// The addon refuses sends once the connection ended, before its
		// disconnect event reaches this thread.
		request.timer.Stop()
		delete(connection.pending, requestID)
		result.Settle(errors.New("Native channel is closed"))
	}
	return result
}

func (f *FrameForwarder) settle(connection *connection, requestID any, failure error) {
	id, ok := requestID.(string)
	if !ok {
		return
	}
	request := connection.pending[id]
	if request == nil {
		return
	}
	delete(connection.pending, id)
	request.timer.Stop()
	request.result.Settle(failure)
}

func (f *FrameForwarder) end(connection *connection, failure func() error) {
	for id, request := range connection.pending {
		request.timer.Stop()
		request.result.Settle(failure())
		delete(connection.pending, id)
	}
}

// closeOnEvent closes a channel after a receiver event; call under mu.
func (f *FrameForwarder) closeOnEvent(channel *channel, cause FrameChannelCloseCause, reason string) {
	closed := f.closeChannel(channel, cause, reason)
	go func() {
		if err := closed.Wait(); err != nil {
			consoleError("Native receiver teardown failed", err)
		}
	}()
}

func connectionText(id FrameConnectionID) string { return strconv.FormatInt(int64(id), 10) }

func text(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// receive handles one receiver event; call under mu.
func (f *FrameForwarder) receive(channel *channel, event FrameForwardingReceiverEvent) {
	switch event.Type {
	case "connected":
		if channel.closing != nil {
			return
		}
		if channel.connection != nil {
			f.closeOnEvent(channel, CauseFailed, "Native channel received an unexpected second producer")
			return
		}
		connection := &connection{id: event.ConnectionID, pending: map[string]*pendingRequest{}}
		channel.connection = connection
		f.updateDeliverable(channel)
		f.publishConnected(channel, connection)
		if channel.viewport != nil {
			operation := f.beginOperation()
			result := f.applyViewport(channel, connection, *channel.viewport)
			go func() {
				defer f.endOperation(operation)
				if err := result.Wait(); err != nil {
					f.mu.Lock()
					if channel.closing == nil {
						f.warn("Native initial viewport apply failed: " + err.Error())
					}
					f.unlock()
				}
			}()
		}
	case "message":
		f.message(channel, event.ConnectionID, text(event.Text))
	case "frame":
		// A frame reaches the Host only while its receiver has no usable
		// Desktop sink.
		channel.receiver.Release(event.DeliveryID)
		f.refreshSink()
	case "presentation-error":
		f.notify(FrameForwardingEvent{Kind: "error", Rx: channel.rx, ConnectionID: event.ConnectionID, Source: event.Source,
			RequestID: event.RequestID, Error: text(event.Text)})
	case "presentation-invalidated":
		f.closeOnEvent(channel, CauseLost, "Desktop invalidated a presented frame")
	case "disconnected":
		if channel.closing != nil || channel.connection == nil || channel.connection.id != event.ConnectionID {
			return
		}
		cause, reason := CauseClosed, "Native producer disconnected"
		if event.Text != nil {
			f.warn("Native producer " + connectionText(event.ConnectionID) + " disconnected: " + *event.Text)
			cause, reason = CauseFailed, "Native producer disconnected: "+*event.Text
		}
		f.closeOnEvent(channel, cause, reason)
	case "drained":
	case "drain-blocked":
		f.warn("Native producer " + connectionText(event.ConnectionID) + " drain is blocked: " + text(event.Text))
	case "rejected":
		f.warn("Native producer refused: " + text(event.Text))
	case "failed":
		f.closeOnEvent(channel, CauseFailed, "Native channel failed: "+text(event.Text))
	}
}

func safeInteger(value float64) bool {
	return value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

func messageText(value any, fallback string) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

// message handles a control message; it only affects the channel's single
// connection while open. Call under mu.
func (f *FrameForwarder) message(channel *channel, connectionID FrameConnectionID, raw string) {
	connection := channel.connection
	if channel.closing != nil || connection == nil || connection.id != connectionID {
		return
	}
	var decoded any
	err := json.Unmarshal([]byte(raw), &decoded)
	message, isObject := decoded.(map[string]any)
	if err != nil || !isObject {
		f.notify(FrameForwardingEvent{Kind: "error", Rx: channel.rx, ConnectionID: connectionID, Source: SourceProducer,
			Error: "Native producer sent an invalid control message"})
		return
	}
	switch message["type"] {
	case "viewport-applied":
		if version, ok := message["version"].(float64); ok && safeInteger(version) &&
			(connection.confirmed == nil && version > -1 || connection.confirmed != nil && version > *connection.confirmed) {
			connection.confirmed = &version
			f.publishConnected(channel, connection)
		}
		f.settle(connection, message["requestId"], nil)
	case "viewport-rejected":
		f.settle(connection, message["requestId"], errors.New(messageText(message["error"], "Native producer rejected viewport")))
	case "error":
		f.notify(FrameForwardingEvent{Kind: "error", Rx: channel.rx, ConnectionID: connectionID, Source: SourceProducer,
			Error: messageText(message["message"], "Native producer failed")})
	default:
		// Input acknowledgements and other application messages carry no
		// channel state.
	}
}

// updateDeliverable pushes the receiver's presentation gate: frames of the
// channel's connection while the latest viewport is visible, up to that
// viewport's version. The gate moves before the viewport is sent, so it
// admits a frame of the new generation even when that frame reaches the
// receiver before the acknowledgement is handled. Call under mu.
func (f *FrameForwarder) updateDeliverable(channel *channel) {
	if channel.closing == nil && channel.connection != nil && channel.viewport != nil {
		channel.receiver.SetDeliverable(&FrameForwardingDeliverable{ConnectionID: channel.connection.id,
			Visible: channel.viewport.Visible, MaxGeneration: channel.viewport.Version})
		return
	}
	channel.receiver.SetDeliverable(nil)
}

// closeChannel stops the receiver before returning, so a frame released after
// this call returns no credit; the result settles once the channel is
// forgotten. Call under mu.
func (f *FrameForwarder) closeChannel(channel *channel, cause FrameChannelCloseCause, reason string) *Future {
	if channel.closing != nil {
		return channel.closed
	}
	channel.receiver.SetDeliverable(nil)
	closing := channel.receiver.Close()
	channel.closing = closing
	channel.closed = NewFuture()
	if channel.connection != nil {
		f.end(channel.connection, func() error { return errors.New("Native channel closed") })
	}
	f.publish(channel, FrameChannelState{State: "closed", Cause: cause, Reason: reason})
	go func() {
		err := closing.Wait()
		f.mu.Lock()
		if f.channels[channel.rx] == channel {
			delete(f.channels, channel.rx)
			for i, rx := range f.order {
				if rx == channel.rx {
					f.order = append(f.order[:i:i], f.order[i+1:]...)
					break
				}
			}
		}
		f.unlock()
		channel.closed.Settle(err)
	}()
	return channel.closed
}

// Close closes a channel permanently; an unknown channel is already closed.
// It returns after native resource and connection teardown.
func (f *FrameForwarder) Close(rx FrameRxID) error {
	f.mu.Lock()
	channel := f.channels[rx]
	if channel == nil {
		f.unlock()
		return nil
	}
	closed := f.closeChannel(channel, CauseClosed, "Native channel closed")
	f.unlock()
	return closed.Wait()
}

// CloseAll closes every channel; presented textures stay owned by the
// renderer until Desktop settles them. It returns after native I/O teardown.
func (f *FrameForwarder) CloseAll() error {
	f.mu.Lock()
	if f.resetting != nil {
		resetting := f.resetting
		f.unlock()
		return resetting.Wait()
	}
	resetting := NewFuture()
	f.resetting = resetting
	f.generation++
	closures := make([]*Future, 0, len(f.order))
	for _, rx := range append([]FrameRxID(nil), f.order...) {
		closures = append(closures, f.closeChannel(f.channels[rx], CauseClosed, "Native channel closed"))
	}
	f.unlock()
	var failures []error
	for _, closure := range closures {
		if err := closure.Wait(); err != nil {
			failures = append(failures, err)
		}
	}
	f.mu.Lock()
	operations := make([]*Future, 0, len(f.operations))
	for operation := range f.operations {
		operations = append(operations, operation)
	}
	f.unlock()
	for _, operation := range operations {
		_ = operation.Wait()
	}
	var err error
	if len(failures) > 0 {
		err = &AggregateError{Message: "Native receiver cleanup failed", Errors: failures}
	}
	f.mu.Lock()
	f.resetting = nil
	f.unlock()
	resetting.Settle(err)
	return err
}
