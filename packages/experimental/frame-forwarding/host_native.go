// Port of DSH packages/experimental/frame-forwarding/src/host/native.ts.
//
// Host binding to the frame-forwarding receiver addon shipped with Desktop.
// The build-record check and the wrapper over the addon's exports are ported;
// loading the addon itself is a Node-API `require` that a Go Host cannot
// perform (PARITY.md, C 类), so the default loader refuses after the record
// check and the forwarder reports the receiver unavailable.

package frameforwarding

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/internal/nodeos"
	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
)

// FrameForwardingProtocolVersion is the wire protocol version the receiver
// accepts; it equals `DSH_FRAME_FORWARDING_PROTOCOL_VERSION` in the receiver
// transport header, which the build records beside the addon.
const FrameForwardingProtocolVersion = 2

// FrameForwardingCapabilityNames are the handshake capabilities the receiver
// requires of producers, as declared in the addon build record (DSH
// `FRAME_FORWARDING_CAPABILITIES`).
var FrameForwardingCapabilityNames = []string{"transferable-tx", "producer-local-handles"}

// FrameForwardingAdapterID is an adapter identity valid for the current OS GPU
// devices.
type FrameForwardingAdapterID string

// FrameForwardingDeliveryID is a receiver-owned delivery identity;
// independent of reusable producer frame IDs.
type FrameForwardingDeliveryID int64

// FrameForwardingReceiverEvent is one receiver notification; each connection
// event names its connection. Type is `connected`, `frame`, `message`,
// `presentation-error`, `presentation-invalidated`, `disconnected`, `drained`,
// `drain-blocked`, `rejected`, or `failed`.
type FrameForwardingReceiverEvent struct {
	Type         string
	ConnectionID FrameConnectionID
	PID          int
	// Frame fields.
	FrameID               int64
	DeliveryID            FrameForwardingDeliveryID
	Width, Height, Stride int
	Metadata              string
	AdapterID             FrameForwardingAdapterID
	Transport             string
	Handle                []byte
	SourceKeyedMutex      bool
	PresentationAdapterID *FrameForwardingAdapterID
	// Source and RequestID describe a `presentation-error`.
	Source    FrameFailureSource
	RequestID *string
	// Text is the event's text; nil where DSH's `text` is absent (a
	// `disconnected` after a goodbye, a `presentation-invalidated` without
	// one).
	Text *string
}

// FrameForwardingDeliverable is the presentation gate: frames of ConnectionID
// whose generation is at most MaxGeneration while Visible.
type FrameForwardingDeliverable struct {
	ConnectionID  FrameConnectionID `json:"connectionId"`
	Visible       bool              `json:"visible"`
	MaxGeneration float64           `json:"maxGeneration"`
}

// Future is a settle-once completion several callers can wait on (DSH: a
// shared Promise).
type Future struct {
	once sync.Once
	done chan struct{}
	err  error
}

// NewFuture returns an unsettled future.
func NewFuture() *Future { return &Future{done: make(chan struct{})} }

// Settled returns a future already settled with err.
func Settled(err error) *Future {
	f := NewFuture()
	f.Settle(err)
	return f
}

// Settle settles the future; later calls do nothing.
func (f *Future) Settle(err error) {
	f.once.Do(func() {
		f.err = err
		close(f.done)
	})
}

// Done is closed once the future settles.
func (f *Future) Done() <-chan struct{} { return f.done }

// Wait blocks until the future settles and returns its error.
func (f *Future) Wait() error {
	<-f.done
	return f.err
}

// FrameForwardingReceiver is one channel's receiver; delivered frames stay
// retained until Release. While a Desktop sink is attached, the receiver
// presents each frame through it in native code, so only frames that arrive
// without an attached sink reach its event callback.
type FrameForwardingReceiver interface {
	// Tx is the producer credential; any process holding a copy may connect.
	Tx() string
	// Send sends JSON to one connection; fails unless it is the connected one,
	// or when larger than 16383 UTF-8 bytes.
	Send(connectionID FrameConnectionID, json string) error
	// Release releases after Desktop settled the texture; a duplicate release
	// returns false.
	Release(deliveryID FrameForwardingDeliveryID) bool
	// AttachSink presents later frames through a Desktop shared-texture sink,
	// replacing an attached one.
	AttachSink(rx string, sink sharedtexture.SharedTextureNativeSink, timeoutMs int64) error
	// SetDeliverable sets which frames the attached sink presents; nil
	// presents nothing.
	SetDeliverable(state *FrameForwardingDeliverable)
	// Close stops accepting producers and ends the current connection at
	// once; the future settles after GPU completion and worker exit.
	Close() *Future
}

// FrameForwardingBudget is the allocation budget shared by every receiver of
// one window, including producer idle surface pools (an opaque handle).
type FrameForwardingBudget struct{ _ byte }

// FrameForwardingReceiverOptions are the receiver options for one channel.
type FrameForwardingReceiverOptions struct {
	MaxFrames int
	MaxBytes  int64
	Budget    *FrameForwardingBudget
	// DisplayAdapter is Electron's display adapter for Windows shared
	// textures; nil (DSH null) on macOS.
	DisplayAdapter *FrameForwardingAdapterID
	// ReadbackTimeoutMs is the queued GPU readback and upload deadline, also
	// bounding a connecting producer's handshake.
	ReadbackTimeoutMs int64
}

// FrameForwardingBindings are the receiver operations of the loaded addon.
type FrameForwardingBindings interface {
	CreateBudget(maxBytes int64) (*FrameForwardingBudget, error)
	CreateReceiver(options FrameForwardingReceiverOptions, onEvent func(FrameForwardingReceiverEvent)) (FrameForwardingReceiver, error)
}

// Addon is the addon's raw export surface (DSH `interface Addon`); events
// arrive as the addon dispatches them, with a `presentation-error`'s fields
// as JSON Text.
type Addon interface {
	CreateBudget(maxBytes int64) (any, error)
	Create(maxFrames int, maxBytes int64, onEvent func(FrameForwardingReceiverEvent), budget any,
		displayAdapter string, readbackTimeoutMs int64) (native any, tx string, err error)
	Send(native any, connectionID FrameConnectionID, json string) error
	Release(native any, deliveryID FrameForwardingDeliveryID) bool
	AttachSink(native any, rx string, sink sharedtexture.SharedTextureNativeSink, timeoutMs int64) error
	SetDeliverable(native any, state *FrameForwardingDeliverable)
	Close(native any) *Future
}

// loadAddon is the Node-API `require(path)` of the receiver addon. A Go Host
// links no Node-API runtime, so it reports the addon unloadable (PARITY.md,
// C 类); tests replace it with a fake export surface.
var loadAddon = func(path string) (Addon, error) {
	return nil, fmt.Errorf("Frame-forwarding receiver at %s is a Node-API addon, which this Host cannot load", path)
}

// presentationError reads `{ source, requestId?, error }` from the addon's
// event text; other text is a presentation failure.
func presentationError(event FrameForwardingReceiverEvent) FrameForwardingReceiverEvent {
	text := ""
	if event.Text != nil {
		text = *event.Text
	}
	fallback := FrameForwardingReceiverEvent{Type: "presentation-error", ConnectionID: event.ConnectionID,
		Source: SourcePresentation, Text: &text}
	var fields any
	if err := json.Unmarshal([]byte(text), &fields); err != nil {
		return fallback
	}
	object, ok := fields.(map[string]any)
	if !ok {
		return fallback
	}
	source, hasSource := object["source"].(string)
	message, hasError := object["error"].(string)
	if !hasSource || !hasError || (source != string(SourceProducer) && source != string(SourcePresentation)) {
		return fallback
	}
	result := FrameForwardingReceiverEvent{Type: "presentation-error", ConnectionID: event.ConnectionID,
		Source: FrameFailureSource(source), Text: &message}
	if requestID, ok := object["requestId"].(string); ok {
		result.RequestID = &requestID
	}
	return result
}

var extension = regexp.MustCompile(`\.[^./\\]+$`)

// LoadFrameForwardingBindings loads the receiver addon after checking the
// build record beside it: path is the Desktop-owned addon file; its record
// has the same name with a `.json` extension. It fails when the addon or its
// record is absent, or the record names another platform, protocol version,
// or set of handshake capabilities.
func LoadFrameForwardingBindings(path string) (FrameForwardingBindings, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("Desktop frame receiver path must be absolute")
	}
	raw, err := os.ReadFile(extension.ReplaceAllString(path, ".json"))
	if err != nil {
		return nil, err
	}
	var record any
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	platform := nodeos.Platform() + "-" + nodeos.Arch()
	object, _ := record.(map[string]any)
	var capabilities []any
	if object != nil {
		capabilities, _ = object["capabilities"].([]any)
	}
	matches := object != nil && object["platform"] == platform &&
		object["protocolVersion"] == float64(FrameForwardingProtocolVersion) &&
		capabilities != nil && reflect.DeepEqual(capabilities, stringsAsAny(FrameForwardingCapabilityNames))
	if !matches {
		return nil, fmt.Errorf("Frame-forwarding receiver at %s was not built for %s at protocol version %d with %s; install a compatible Desktop build",
			path, platform, FrameForwardingProtocolVersion, strings.Join(FrameForwardingCapabilityNames, ", "))
	}
	addon, err := loadAddon(path)
	if err != nil {
		return nil, err
	}
	return WrapAddon(addon), nil
}

func stringsAsAny(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// WrapAddon wraps budgets and receivers over the addon's exports (the body of
// DSH `loadFrameForwardingBindings` after `require`).
func WrapAddon(addon Addon) FrameForwardingBindings {
	return &addonBindings{addon: addon, budgets: map[*FrameForwardingBudget]any{}}
}

type addonBindings struct {
	addon   Addon
	mu      sync.Mutex
	budgets map[*FrameForwardingBudget]any
}

func (b *addonBindings) CreateBudget(maxBytes int64) (*FrameForwardingBudget, error) {
	allocation, err := b.addon.CreateBudget(maxBytes)
	if err != nil {
		return nil, err
	}
	budget := &FrameForwardingBudget{}
	b.mu.Lock()
	b.budgets[budget] = allocation
	b.mu.Unlock()
	return budget, nil
}

func (b *addonBindings) CreateReceiver(options FrameForwardingReceiverOptions, onEvent func(FrameForwardingReceiverEvent)) (FrameForwardingReceiver, error) {
	b.mu.Lock()
	allocation, ok := b.budgets[options.Budget]
	b.mu.Unlock()
	if !ok {
		return nil, errors.New("Receiver requires a budget from createBudget()")
	}
	adapter := ""
	if options.DisplayAdapter != nil {
		adapter = string(*options.DisplayAdapter)
	}
	native, tx, err := b.addon.Create(options.MaxFrames, options.MaxBytes, func(event FrameForwardingReceiverEvent) {
		if event.Type == "presentation-error" {
			event = presentationError(event)
		}
		onEvent(event)
	}, allocation, adapter, options.ReadbackTimeoutMs)
	if err != nil {
		return nil, err
	}
	return &addonReceiver{addon: b.addon, native: native, tx: tx}, nil
}

type addonReceiver struct {
	addon  Addon
	native any
	tx     string
	mu     sync.Mutex
	closed *Future
}

func (r *addonReceiver) Tx() string { return r.tx }
func (r *addonReceiver) Send(connectionID FrameConnectionID, json string) error {
	return r.addon.Send(r.native, connectionID, json)
}
func (r *addonReceiver) Release(deliveryID FrameForwardingDeliveryID) bool {
	return r.addon.Release(r.native, deliveryID)
}
func (r *addonReceiver) AttachSink(rx string, sink sharedtexture.SharedTextureNativeSink, timeoutMs int64) error {
	return r.addon.AttachSink(r.native, rx, sink, timeoutMs)
}
func (r *addonReceiver) SetDeliverable(state *FrameForwardingDeliverable) {
	r.addon.SetDeliverable(r.native, state)
}
func (r *addonReceiver) Close() *Future {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed == nil {
		r.closed = r.addon.Close(r.native)
	}
	return r.closed
}
