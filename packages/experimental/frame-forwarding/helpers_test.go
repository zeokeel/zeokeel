// Go-only test doubles for the frame-forwarding specs: a recording receiver,
// recording bindings, and a scripted Desktop shared-texture service (DSH's
// specs build the same doubles with `vi.fn`).

package frameforwarding

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
)

func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func ptr[T any](value T) *T { return &value }

type sendCall struct {
	connectionID FrameConnectionID
	json         string
}

type attachCall struct {
	rx        string
	sink      sharedtexture.SharedTextureNativeSink
	timeoutMs int64
}

// fakeReceiver records every call, as DSH's `mockReceiver`.
type fakeReceiver struct {
	tx    string
	order *recorder

	mu          sync.Mutex
	sends       []sendCall
	sendHooks   []func() error
	releases    []FrameForwardingDeliveryID
	attaches    []attachCall
	attachHooks []func() error
	gates       []*FrameForwardingDeliverable
	gateCalls   int
	closeCalls  int
	closeHooks  []func() *Future
}

func (r *fakeReceiver) Tx() string { return r.tx }

func (r *fakeReceiver) Send(connectionID FrameConnectionID, json string) error {
	r.mu.Lock()
	r.sends = append(r.sends, sendCall{connectionID, json})
	var hook func() error
	if len(r.sendHooks) > 0 {
		hook, r.sendHooks = r.sendHooks[0], r.sendHooks[1:]
	}
	r.mu.Unlock()
	if hook != nil {
		return hook()
	}
	return nil
}

func (r *fakeReceiver) Release(deliveryID FrameForwardingDeliveryID) bool {
	r.mu.Lock()
	r.releases = append(r.releases, deliveryID)
	r.mu.Unlock()
	if r.order != nil {
		r.order.add("release:" + connectionText(FrameConnectionID(deliveryID)))
	}
	return true
}

func (r *fakeReceiver) AttachSink(rx string, sink sharedtexture.SharedTextureNativeSink, timeoutMs int64) error {
	r.mu.Lock()
	r.attaches = append(r.attaches, attachCall{rx, sink, timeoutMs})
	var hook func() error
	if len(r.attachHooks) > 0 {
		hook, r.attachHooks = r.attachHooks[0], r.attachHooks[1:]
	}
	r.mu.Unlock()
	if hook != nil {
		return hook()
	}
	return nil
}

func (r *fakeReceiver) SetDeliverable(state *FrameForwardingDeliverable) {
	r.mu.Lock()
	r.gates = append(r.gates, state)
	r.gateCalls++
	r.mu.Unlock()
	if r.order != nil {
		encoded, _ := json.Marshal(state)
		r.order.add("gate:" + string(encoded))
	}
}

func (r *fakeReceiver) Close() *Future {
	r.mu.Lock()
	r.closeCalls++
	var hook func() *Future
	if len(r.closeHooks) > 0 {
		hook, r.closeHooks = r.closeHooks[0], r.closeHooks[1:]
	}
	r.mu.Unlock()
	if r.order != nil {
		r.order.add("close")
	}
	if hook != nil {
		return hook()
	}
	return Settled(nil)
}

func (r *fakeReceiver) gate() *FrameForwardingDeliverable {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.gates) == 0 {
		return nil
	}
	return r.gates[len(r.gates)-1]
}

func (r *fakeReceiver) lastSend() sendCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sends[len(r.sends)-1]
}

func (r *fakeReceiver) sendCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sends)
}

func (r *fakeReceiver) attachList() []attachCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]attachCall(nil), r.attaches...)
}

func (r *fakeReceiver) releaseList() []FrameForwardingDeliveryID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]FrameForwardingDeliveryID(nil), r.releases...)
}

func (r *fakeReceiver) closes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeCalls
}

func (r *fakeReceiver) onSend(hook func() error) {
	r.mu.Lock()
	r.sendHooks = append(r.sendHooks, hook)
	r.mu.Unlock()
}

func (r *fakeReceiver) onAttach(hook func() error) {
	r.mu.Lock()
	r.attachHooks = append(r.attachHooks, hook)
	r.mu.Unlock()
}

func (r *fakeReceiver) onClose(hook func() *Future) {
	r.mu.Lock()
	r.closeHooks = append(r.closeHooks, hook)
	r.mu.Unlock()
}

type recorder struct {
	mu    sync.Mutex
	items []string
}

func (r *recorder) add(item string) {
	r.mu.Lock()
	r.items = append(r.items, item)
	r.mu.Unlock()
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.items...)
}

type receiverCreation struct {
	options FrameForwardingReceiverOptions
	onEvent func(FrameForwardingReceiverEvent)
}

// fakeBindings records budgets and receivers; the next receiver comes from
// `next` when set, else the shared one.
type fakeBindings struct {
	mu        sync.Mutex
	receiver  *fakeReceiver
	next      []*fakeReceiver
	budgets   []int64
	creations []receiverCreation
}

func (b *fakeBindings) CreateBudget(maxBytes int64) (*FrameForwardingBudget, error) {
	b.mu.Lock()
	b.budgets = append(b.budgets, maxBytes)
	b.mu.Unlock()
	return &FrameForwardingBudget{}, nil
}

func (b *fakeBindings) CreateReceiver(options FrameForwardingReceiverOptions, onEvent func(FrameForwardingReceiverEvent)) (FrameForwardingReceiver, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.creations = append(b.creations, receiverCreation{options, onEvent})
	if len(b.next) > 0 {
		receiver := b.next[0]
		b.next = b.next[1:]
		return receiver, nil
	}
	return b.receiver, nil
}

func (b *fakeBindings) creationList() []receiverCreation {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]receiverCreation(nil), b.creations...)
}

func (b *fakeBindings) budgetList() []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]int64(nil), b.budgets...)
}

// onEvent is the callback of the last created receiver.
func (b *fakeBindings) onEvent() func(FrameForwardingReceiverEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.creations[len(b.creations)-1].onEvent
}

var sinkMarkers [2]byte

// The two opaque sinks equality checks tell apart.
var (
	firstSink  = sharedtexture.SharedTextureNativeSink{Pointer: unsafe.Pointer(&sinkMarkers[0])}
	secondSink = sharedtexture.SharedTextureNativeSink{Pointer: unsafe.Pointer(&sinkMarkers[1])}
)

type sinkAnswer struct {
	wait <-chan struct{}
	sink sharedtexture.SharedTextureNativeSink
	err  error
	get  func() (sharedtexture.SharedTextureNativeSink, error)
}

// fakeSharedTexture scripts Desktop's shared-texture service: queued answers
// first, then the defaults.
type fakeSharedTexture struct {
	mu               sync.Mutex
	capabilities     sharedtexture.SharedTextureCapabilities
	capabilityQueue  []func() (sharedtexture.SharedTextureCapabilities, error)
	capabilityCalls  int
	sink             sharedtexture.SharedTextureNativeSink
	sinkQueue        []func() (sharedtexture.SharedTextureNativeSink, error)
	sinkCalls        []time.Duration
	luid             string
	luidQueue        []func() (string, bool, error)
	luidCalls        []time.Duration
	released         int
	releaseOrderHook func()
}

func newSharedTexture() *fakeSharedTexture {
	return &fakeSharedTexture{capabilities: sharedtexture.SharedTextureCapabilities{Supported: true}, sink: firstSink, luid: "0:1234"}
}

func (s *fakeSharedTexture) Capabilities(context.Context, time.Duration) (sharedtexture.SharedTextureCapabilities, error) {
	s.mu.Lock()
	s.capabilityCalls++
	var next func() (sharedtexture.SharedTextureCapabilities, error)
	if len(s.capabilityQueue) > 0 {
		next, s.capabilityQueue = s.capabilityQueue[0], s.capabilityQueue[1:]
	}
	answer := s.capabilities
	s.mu.Unlock()
	if next != nil {
		return next()
	}
	return answer, nil
}

func (s *fakeSharedTexture) NativeSink(_ context.Context, timeout time.Duration) (sharedtexture.SharedTextureNativeSink, error) {
	s.mu.Lock()
	s.sinkCalls = append(s.sinkCalls, timeout)
	var next func() (sharedtexture.SharedTextureNativeSink, error)
	if len(s.sinkQueue) > 0 {
		next, s.sinkQueue = s.sinkQueue[0], s.sinkQueue[1:]
	}
	answer := s.sink
	s.mu.Unlock()
	if next != nil {
		return next()
	}
	return answer, nil
}

func (s *fakeSharedTexture) AdapterLUID(_ context.Context, timeout time.Duration) (string, bool, error) {
	s.mu.Lock()
	s.luidCalls = append(s.luidCalls, timeout)
	var next func() (string, bool, error)
	if len(s.luidQueue) > 0 {
		next, s.luidQueue = s.luidQueue[0], s.luidQueue[1:]
	}
	answer := s.luid
	s.mu.Unlock()
	if next != nil {
		return next()
	}
	return answer, true, nil
}

func (s *fakeSharedTexture) Release() {
	s.mu.Lock()
	s.released++
	hook := s.releaseOrderHook
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (s *fakeSharedTexture) queueCapabilities(answer func() (sharedtexture.SharedTextureCapabilities, error)) {
	s.mu.Lock()
	s.capabilityQueue = append(s.capabilityQueue, answer)
	s.mu.Unlock()
}

func (s *fakeSharedTexture) queueSink(answer func() (sharedtexture.SharedTextureNativeSink, error)) {
	s.mu.Lock()
	s.sinkQueue = append(s.sinkQueue, answer)
	s.mu.Unlock()
}

func (s *fakeSharedTexture) queueLUID(answer func() (string, bool, error)) {
	s.mu.Lock()
	s.luidQueue = append(s.luidQueue, answer)
	s.mu.Unlock()
}

func (s *fakeSharedTexture) sinkCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sinkCalls)
}

func (s *fakeSharedTexture) luidCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.luidCalls)
}

func (s *fakeSharedTexture) capabilityCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.capabilityCalls
}

func (s *fakeSharedTexture) setSink(sink sharedtexture.SharedTextureNativeSink) {
	s.mu.Lock()
	s.sink = sink
	s.mu.Unlock()
}

// eventLog records the forwarder's listener calls.
type eventLog struct {
	mu     sync.Mutex
	events []FrameForwardingEvent
	warns  []string
	// eventHooks and warnHooks run once each, before recording (DSH
	// `mockImplementationOnce`).
	eventHooks []func()
	warnHooks  []func()
}

func (l *eventLog) listeners() FrameForwarderListeners {
	return FrameForwarderListeners{
		Event: func(event FrameForwardingEvent) {
			l.mu.Lock()
			var hook func()
			if len(l.eventHooks) > 0 {
				hook, l.eventHooks = l.eventHooks[0], l.eventHooks[1:]
			}
			if hook == nil {
				l.events = append(l.events, event)
			}
			l.mu.Unlock()
			if hook != nil {
				hook()
			}
		},
		Warn: func(message string) {
			l.mu.Lock()
			var hook func()
			if len(l.warnHooks) > 0 {
				hook, l.warnHooks = l.warnHooks[0], l.warnHooks[1:]
			}
			if hook == nil {
				l.warns = append(l.warns, message)
			}
			l.mu.Unlock()
			if hook != nil {
				hook()
			}
		},
	}
}

func (l *eventLog) states(rx FrameRxID) []FrameChannelState {
	l.mu.Lock()
	defer l.mu.Unlock()
	var states []FrameChannelState
	for _, event := range l.events {
		if event.Kind == "state" && event.Rx == rx {
			states = append(states, event.Channel)
		}
	}
	return states
}

func (l *eventLog) lastState(t *testing.T, rx FrameRxID) FrameChannelState {
	t.Helper()
	states := l.states(rx)
	if len(states) == 0 {
		t.Fatalf("no state for %s", rx)
	}
	return states[len(states)-1]
}

func (l *eventLog) errors() []FrameForwardingEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var errors []FrameForwardingEvent
	for _, event := range l.events {
		if event.Kind == "error" {
			errors = append(errors, event)
		}
	}
	return errors
}

func (l *eventLog) warnings() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.warns...)
}

func errorIs(err error, text string) bool {
	return err != nil && strings.Contains(err.Error(), text)
}

var errTest = errors.New("test")

func t0() context.Context { return context.Background() }
