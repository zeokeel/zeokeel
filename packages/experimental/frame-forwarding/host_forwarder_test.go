// Port of DSH packages/experimental/frame-forwarding/tests/forwarder.host.spec.ts.
//
// The Host forwarder owns channels, follows their producer connections,
// attaches Desktop's native sink to each receiver, keeps each receiver's
// presentation gate current, and reports the receiver's presentation
// failures.

package frameforwarding

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
)

const testBudget = 128 * 1024 * 1024

type forwarderFixture struct {
	t         *testing.T
	texture   *fakeSharedTexture
	bindings  *fakeBindings
	receiver  *fakeReceiver
	order     *recorder
	log       *eventLog
	limits    FrameForwardingLimits
	forwarder *FrameForwarder

	mu            sync.Mutex
	maxBytesCalls int
	console       []string
	loadFailure   error
}

func newForwarderFixture(t *testing.T) *forwarderFixture {
	t.Helper()
	f := &forwarderFixture{t: t, texture: newSharedTexture(), order: &recorder{}, log: &eventLog{}}
	f.receiver = &fakeReceiver{tx: "1|1|secret|ai.deepseek.render.name", order: f.order}
	f.bindings = &fakeBindings{receiver: f.receiver}
	f.limits = FrameForwardingLimits{MaxFrames: 3, MaxBytes: func() int64 {
		f.mu.Lock()
		f.maxBytesCalls++
		f.mu.Unlock()
		return testBudget
	}, RequestTimeoutMs: 10000, MaxPendingRequests: 128}
	platform, console := currentPlatform, consoleError
	currentPlatform = func() string { return "darwin" }
	consoleError = func(message string, _ any) {
		f.mu.Lock()
		f.console = append(f.console, message)
		f.mu.Unlock()
	}
	f.forwarder = f.build(f.limits)
	t.Cleanup(func() {
		_ = f.forwarder.CloseAll()
		currentPlatform, consoleError = platform, console
	})
	return f
}

func (f *forwarderFixture) build(limits FrameForwardingLimits) *FrameForwarder {
	return NewFrameForwarder(f.texture, func() (FrameForwardingBindings, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.loadFailure != nil {
			return nil, f.loadFailure
		}
		return f.bindings, nil
	}, limits, f.log.listeners())
}

func (f *forwarderFixture) maxBytesCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxBytesCalls
}

func (f *forwarderFixture) consoleLines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.console...)
}

func (f *forwarderFixture) open() FrameRxID {
	f.t.Helper()
	channel, err := f.forwarder.Channel(t0())
	if err != nil {
		f.t.Fatal(err)
	}
	return channel.Rx
}

func (f *forwarderFixture) connect(id int) {
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "connected", ConnectionID: FrameConnectionID(id), PID: 4000 + id})
}

type request struct {
	connectionID FrameConnectionID
	requestID    string
	version      float64
}

func (f *forwarderFixture) lastRequest(receiver *fakeReceiver) request {
	call := receiver.lastSend()
	var message struct {
		RequestID string `json:"requestId"`
		Viewport  struct {
			Version float64 `json:"version"`
		} `json:"viewport"`
	}
	if err := json.Unmarshal([]byte(call.json), &message); err != nil {
		f.t.Fatal(err)
	}
	return request{call.connectionID, message.RequestID, message.Viewport.Version}
}

func (f *forwarderFixture) message(id int, value any) {
	text, ok := value.(string)
	if !ok {
		encoded, _ := json.Marshal(value)
		text = string(encoded)
	}
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "message", ConnectionID: FrameConnectionID(id), Text: &text})
}

func (f *forwarderFixture) ack() {
	r := f.lastRequest(f.receiver)
	f.message(int(r.connectionID), map[string]any{"type": "viewport-applied", "requestId": r.requestID, "version": r.version})
}

type viewportOutcome struct {
	result FrameViewportResult
	err    error
}

// setViewport starts SetViewport, returning once it either finished or sent
// a request to the producer.
func (f *forwarderFixture) setViewport(forwarder *FrameForwarder, receiver *fakeReceiver, rx FrameRxID, value FrameForwardingViewport) <-chan viewportOutcome {
	sent := receiver.sendCount()
	outcome := make(chan viewportOutcome, 1)
	go func() {
		result, err := forwarder.SetViewport(rx, value)
		outcome <- viewportOutcome{result, err}
	}()
	waitFor(f.t, func() bool { return receiver.sendCount() > sent || len(outcome) > 0 })
	return outcome
}

func (f *forwarderFixture) applyViewport(rx FrameRxID, value FrameForwardingViewport) FrameViewportResult {
	f.t.Helper()
	pending := f.setViewport(f.forwarder, f.receiver, rx, value)
	f.ack()
	outcome := <-pending
	if outcome.err != nil {
		f.t.Fatal(outcome.err)
	}
	return outcome.result
}

// ready is a connected channel whose producer acknowledged viewport 1.
func (f *forwarderFixture) ready() FrameRxID {
	f.t.Helper()
	rx := f.open()
	f.connect(1)
	f.applyViewport(rx, viewport(1, true))
	return rx
}

func viewport(version float64, visible bool) FrameForwardingViewport {
	return FrameForwardingViewport{Version: version, Width: 512, Height: 512, DeviceScaleFactor: 1, Visible: visible}
}

func frame(connectionID int, deliveryID int64) FrameForwardingReceiverEvent {
	return FrameForwardingReceiverEvent{Type: "frame", ConnectionID: FrameConnectionID(connectionID), FrameID: 7,
		DeliveryID: FrameForwardingDeliveryID(deliveryID), Width: 512, Height: 512, Stride: 2048, Transport: "shared-texture",
		AdapterID: "0:1234", Handle: make([]byte, 8), Metadata: `{"requestId":"tile","generation":1,"revision":0}`}
}

func open1(maxGeneration float64, visible bool) *FrameForwardingDeliverable {
	return &FrameForwardingDeliverable{ConnectionID: 1, Visible: visible, MaxGeneration: maxGeneration}
}

func connected(id int, version *float64) FrameChannelState {
	return FrameChannelState{State: "connected", ConnectionID: FrameConnectionID(id), ViewportVersion: version}
}

func closedState(cause FrameChannelCloseCause, reason string) FrameChannelState {
	return FrameChannelState{State: "closed", Cause: cause, Reason: reason}
}

func sameJSON(t *testing.T, got, want any) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("got %s, want %s", a, b)
	}
}

// --- channel creation ---

func TestOpensAnOrderedReceiverUnderTheSharedWindowBudgetAttachesTheSinkAndPublishesItIdle(t *testing.T) {
	f := newForwarderFixture(t)
	if f.maxBytesCount() != 0 {
		t.Fatal("budget read early")
	}
	channel, err := f.forwarder.Channel(t0())
	if err != nil {
		t.Fatal(err)
	}
	if string(channel.Tx) != f.receiver.tx {
		t.Fatal(channel.Tx)
	}
	if got := f.bindings.budgetList(); !reflect.DeepEqual(got, []int64{testBudget}) {
		t.Fatal(got)
	}
	options := f.bindings.creationList()[0].options
	if options.MaxFrames != 3 || options.MaxBytes != testBudget || options.DisplayAdapter != nil || options.ReadbackTimeoutMs != 10000 {
		t.Fatalf("%+v", options)
	}
	if f.texture.sinkCount() != 1 || f.texture.sinkCalls[0] != 10*time.Second {
		t.Fatal(f.texture.sinkCalls)
	}
	if got := f.receiver.attachList(); !reflect.DeepEqual(got, []attachCall{{string(channel.Rx), firstSink, 10000}}) {
		t.Fatal(got)
	}
	if f.texture.luidCount() != 0 {
		t.Fatal("adapter read on macOS")
	}
	sameJSON(t, f.log.states(channel.Rx), []FrameChannelState{{State: "idle"}})
	if !f.forwarder.IsOpen(channel.Rx) || f.forwarder.IsOpen("missing") {
		t.Fatal("isOpen")
	}
	sameJSON(t, f.forwarder.Snapshot(), []FrameChannelSnapshot{{Rx: channel.Rx, Sequence: 1, Channel: FrameChannelState{State: "idle"}}})
	// The next channel reuses the window budget and asks Desktop for the sink
	// of its current connection, which a disconnect replaced.
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) { return secondSink, nil })
	second, err := f.forwarder.Channel(t0())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.bindings.budgetList()) != 1 || f.maxBytesCount() != 1 || f.texture.sinkCount() != 2 {
		t.Fatal("budget or sink reuse")
	}
	attaches := f.receiver.attachList()
	if last := attaches[len(attaches)-1]; last != (attachCall{string(second.Rx), secondSink, 10000}) {
		t.Fatal(last)
	}
}

func TestRequestsTheSinkOnceForChannelsOpeningTogetherBeforeAllocatingReceivers(t *testing.T) {
	f := newForwarderFixture(t)
	requested := make(chan struct{})
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) { <-requested; return secondSink, nil })
	results := make(chan FrameChannel, 2)
	for range 2 {
		go func() {
			channel, err := f.forwarder.Channel(t0())
			if err != nil {
				t.Error(err)
			}
			results <- channel
		}()
	}
	waitFor(t, func() bool { return f.texture.sinkCount() == 1 })
	time.Sleep(20 * time.Millisecond)
	if len(f.bindings.creationList()) != 0 {
		t.Fatal("receiver allocated before the sink")
	}
	close(requested)
	first, second := <-results, <-results
	if f.texture.sinkCount() != 1 {
		t.Fatal(f.texture.sinkCount())
	}
	attaches := f.receiver.attachList()
	if len(attaches) != 2 || attaches[0].sink != secondSink || attaches[1].sink != secondSink {
		t.Fatal(attaches)
	}
	seen := map[string]bool{attaches[0].rx: true, attaches[1].rx: true}
	if !seen[string(first.Rx)] || !seen[string(second.Rx)] {
		t.Fatal("rx")
	}
}

func TestGivesTheSinkAPresentationDeadlineOfAtMost30000Ms(t *testing.T) {
	f := newForwarderFixture(t)
	limits := f.limits
	limits.RequestTimeoutMs = 60_000
	f.forwarder = f.build(limits)
	rx := f.open()
	if f.texture.sinkCalls[0] != 60*time.Second {
		t.Fatal(f.texture.sinkCalls)
	}
	if got := f.receiver.attachList(); !reflect.DeepEqual(got, []attachCall{{string(rx), firstSink, 30_000}}) {
		t.Fatal(got)
	}
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) { return secondSink, nil })
	f.bindings.onEvent()(frame(1, 7007))
	waitFor(t, func() bool {
		attaches := f.receiver.attachList()
		return attaches[len(attaches)-1] == attachCall{string(rx), secondSink, 30_000}
	})
}

func TestFailsTheChannelWithoutAReceiverWhenDesktopProvidesNoSinkAndDiscardsARefusingReceiver(t *testing.T) {
	f := newForwarderFixture(t)
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) {
		return sharedtexture.SharedTextureNativeSink{}, errors.New("Desktop shared textures are unavailable")
	})
	if _, err := f.forwarder.Channel(t0()); err == nil || err.Error() != "Desktop native frame submission is unavailable: Desktop shared textures are unavailable" {
		t.Fatal(err)
	}
	if len(f.bindings.creationList()) != 0 {
		t.Fatal("receiver created")
	}
	// The failed request is not cached; a refusal of the sink is reported too.
	f.receiver.onAttach(func() error { return errors.New("Unsupported Desktop shared-texture sink ABI") })
	f.receiver.onClose(func() *Future { return Settled(errors.New("close failed")) })
	if _, err := f.forwarder.Channel(t0()); err == nil || err.Error() != "Desktop native frame submission is unavailable: Unsupported Desktop shared-texture sink ABI" {
		t.Fatal(err)
	}
	if got := f.consoleLines(); !reflect.DeepEqual(got, []string{"Native receiver teardown failed"}) {
		t.Fatal(got)
	}
	if f.texture.sinkCount() != 2 || f.receiver.closes() != 1 || len(f.forwarder.Snapshot()) != 0 {
		t.Fatal("state")
	}
}

func TestGivesAWindowsReceiverTheLUIDOfChromiumsCompositorAdapter(t *testing.T) {
	f := newForwarderFixture(t)
	currentPlatform = func() string { return "win32" }
	f.open()
	if f.texture.luidCount() != 1 || f.texture.luidCalls[0] != 10*time.Second {
		t.Fatal(f.texture.luidCalls)
	}
	if adapter := f.bindings.creationList()[0].options.DisplayAdapter; adapter == nil || *adapter != "0:1234" {
		t.Fatal(adapter)
	}
}

func TestAsksDesktopForTheWindowsAdapterForEveryChannel(t *testing.T) {
	f := newForwarderFixture(t)
	currentPlatform = func() string { return "win32" }
	f.open()
	f.texture.queueLUID(func() (string, bool, error) { return "0:5678", true, nil })
	f.open()
	if f.texture.luidCount() != 2 {
		t.Fatal(f.texture.luidCount())
	}
	creations := f.bindings.creationList()
	if *creations[0].options.DisplayAdapter != "0:1234" || *creations[1].options.DisplayAdapter != "0:5678" {
		t.Fatal("adapters")
	}
}

func TestCancelsAWindowsCreationThatCloseAllOvertakesWhileDesktopReadsTheAdapter(t *testing.T) {
	f := newForwarderFixture(t)
	currentPlatform = func() string { return "win32" }
	reading := make(chan struct{})
	f.texture.queueLUID(func() (string, bool, error) { <-reading; return "0:1234", true, nil })
	creation := make(chan error, 1)
	go func() { _, err := f.forwarder.Channel(t0()); creation <- err }()
	waitFor(t, func() bool { return f.texture.luidCount() == 1 })
	closing := make(chan error, 1)
	go func() { closing <- f.forwarder.CloseAll() }()
	waitFor(t, func() bool { f.forwarder.mu.Lock(); defer f.forwarder.mu.Unlock(); return f.forwarder.resetting != nil })
	close(reading)
	if err := <-creation; !errorIs(err, "creation cancelled") {
		t.Fatal(err)
	}
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
	if len(f.bindings.creationList()) != 0 {
		t.Fatal("receiver created")
	}
}

func TestRejectsAnUnidentifiedOrUnreadWindowsAdapterBeforeAllocatingNativeResources(t *testing.T) {
	f := newForwarderFixture(t)
	currentPlatform = func() string { return "win32" }
	f.texture.queueLUID(func() (string, bool, error) { return "", false, nil })
	if _, err := f.forwarder.Channel(t0()); err == nil || err.Error() != "Desktop shared textures are unavailable: Electron graphics adapter could not be identified" {
		t.Fatal(err)
	}
	f.texture.queueLUID(func() (string, bool, error) { return "", false, errors.New("Desktop adapter reading timed out") })
	if _, err := f.forwarder.Channel(t0()); !errorIs(err, "Desktop adapter reading timed out") {
		t.Fatal(err)
	}
	if len(f.bindings.creationList()) != 0 {
		t.Fatal("receiver created")
	}
	f.open()
	if f.texture.luidCount() != 3 || *f.bindings.creationList()[0].options.DisplayAdapter != "0:1234" {
		t.Fatal("retry")
	}
}

func TestRefusesChannelsWhenDesktopReportsTexturesUnsupportedOrTheAddonDoesNotLoad(t *testing.T) {
	f := newForwarderFixture(t)
	f.texture.queueCapabilities(func() (sharedtexture.SharedTextureCapabilities, error) {
		return sharedtexture.SharedTextureCapabilities{Supported: false, Reason: "no-electron"}, nil
	})
	if _, err := f.forwarder.Channel(t0()); !errorIs(err, "unavailable: no-electron") {
		t.Fatal(err)
	}
	f.texture.queueCapabilities(func() (sharedtexture.SharedTextureCapabilities, error) {
		return sharedtexture.SharedTextureCapabilities{Supported: false}, nil
	})
	if _, err := f.forwarder.Channel(t0()); err == nil || err.Error() != "Desktop shared textures are unavailable: unsupported" {
		t.Fatal(err)
	}
	f.loadFailure = errors.New("frame-forwarding.node is missing")
	unloaded := f.build(f.limits)
	capabilities, err := unloaded.Capabilities(t0())
	if err != nil || capabilities != (FrameForwardingCapabilities{Supported: false, Reason: "receiver-unavailable: frame-forwarding.node is missing"}) {
		t.Fatal(capabilities, err)
	}
	if _, err := unloaded.Channel(t0()); !errorIs(err, "receiver is unavailable") {
		t.Fatal(err)
	}
	if len(f.bindings.creationList()) != 0 || f.maxBytesCount() != 0 {
		t.Fatal("allocated")
	}
}

func TestReportsCapabilityOnDarwinAndWin32FromDesktopAndTheAddon(t *testing.T) {
	for _, platform := range []string{"darwin", "win32"} {
		t.Run(platform, func(t *testing.T) {
			f := newForwarderFixture(t)
			currentPlatform = func() string { return platform }
			if got, _ := f.forwarder.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: true}) {
				t.Fatal(got)
			}
			f.texture.queueCapabilities(func() (sharedtexture.SharedTextureCapabilities, error) {
				return sharedtexture.SharedTextureCapabilities{Supported: false, Reason: "desktop-says-no"}, nil
			})
			if got, _ := f.forwarder.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: false, Reason: "desktop-says-no"}) {
				t.Fatal(got)
			}
			f.texture.queueCapabilities(func() (sharedtexture.SharedTextureCapabilities, error) {
				return sharedtexture.SharedTextureCapabilities{Supported: false}, nil
			})
			if got, _ := f.forwarder.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: false, Reason: "desktop-shared-texture-unavailable"}) {
				t.Fatal(got)
			}
		})
	}
}

func TestReportsOtherPlatformsUnsupportedWithoutAskingDesktop(t *testing.T) {
	f := newForwarderFixture(t)
	currentPlatform = func() string { return "linux" }
	if got, _ := f.forwarder.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: false, Reason: "unsupported-platform"}) {
		t.Fatal(got)
	}
	if f.texture.capabilityCount() != 0 {
		t.Fatal("asked Desktop")
	}
}

func TestCancelsACreationThatOutlivesCloseAll(t *testing.T) {
	f := newForwarderFixture(t)
	probing := make(chan struct{})
	f.texture.queueCapabilities(func() (sharedtexture.SharedTextureCapabilities, error) {
		<-probing
		return sharedtexture.SharedTextureCapabilities{Supported: true}, nil
	})
	creation := make(chan error, 1)
	go func() { _, err := f.forwarder.Channel(t0()); creation <- err }()
	waitFor(t, func() bool { return f.texture.capabilityCount() == 1 })
	closing := make(chan error, 1)
	go func() { closing <- f.forwarder.CloseAll() }()
	waitFor(t, func() bool { f.forwarder.mu.Lock(); defer f.forwarder.mu.Unlock(); return f.forwarder.resetting != nil })
	if _, err := f.forwarder.Channel(t0()); !errorIs(err, "closing") {
		t.Fatal(err)
	}
	close(probing)
	if err := <-creation; !errorIs(err, "creation cancelled") {
		t.Fatal(err)
	}
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
	if len(f.bindings.creationList()) != 0 {
		t.Fatal("receiver created")
	}
}

func TestCancelsACreationThatCloseAllOvertakesWhileTheSinkIsRequested(t *testing.T) {
	f := newForwarderFixture(t)
	requested := make(chan struct{})
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) { <-requested; return firstSink, nil })
	creation := make(chan error, 1)
	go func() { _, err := f.forwarder.Channel(t0()); creation <- err }()
	waitFor(t, func() bool { return f.texture.sinkCount() == 1 })
	closing := make(chan error, 1)
	go func() { closing <- f.forwarder.CloseAll() }()
	waitFor(t, func() bool { f.forwarder.mu.Lock(); defer f.forwarder.mu.Unlock(); return f.forwarder.resetting != nil })
	close(requested)
	if err := <-creation; !errorIs(err, "creation cancelled") {
		t.Fatal(err)
	}
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
	if len(f.bindings.creationList()) != 0 || len(f.order.list()) != 0 {
		t.Fatal("allocated")
	}
}

// --- producer connections ---

func TestAppliesAViewportSubmittedWhileIdleOnceTheProducerConnects(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.open()
	if result, err := f.forwarder.SetViewport(rx, viewport(1, true)); err != nil || result != (FrameViewportResult{Reason: "no-producer"}) {
		t.Fatal(result, err)
	}
	stale := FrameViewportResult{Reason: "stale-viewport", CurrentVersion: 1}
	if result, _ := f.forwarder.SetViewport(rx, viewport(1, true)); result != stale {
		t.Fatal(result)
	}
	if f.receiver.sendCount() != 0 {
		t.Fatal("sent")
	}
	f.connect(1)
	waitFor(t, func() bool { return f.receiver.sendCount() == 1 })
	if result, _ := f.forwarder.SetViewport(rx, viewport(1, true)); result != stale {
		t.Fatal(result)
	}
	if r := f.lastRequest(f.receiver); r.connectionID != 1 || r.version != 1 {
		t.Fatal(r)
	}
	sameJSON(t, f.log.lastState(t, rx), connected(1, nil))
	f.ack()
	sameJSON(t, f.log.lastState(t, rx), connected(1, ptr(1.0)))
	if result := f.applyViewport(rx, viewport(2, true)); result != (FrameViewportResult{Applied: true, ConnectionID: 1}) {
		t.Fatal(result)
	}
	sameJSON(t, f.log.lastState(t, rx), connected(1, ptr(2.0)))
}

func TestClosesTheChannelPermanentlyWhenItsProducerDisconnects(t *testing.T) {
	f := newForwarderFixture(t)
	failed := f.ready()
	pending := f.setViewport(f.forwarder, f.receiver, failed, viewport(2, true))
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "disconnected", ConnectionID: 99})
	if !f.forwarder.IsOpen(failed) {
		t.Fatal("closed by another connection")
	}
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "disconnected", ConnectionID: 1, Text: ptr("connection lost")})
	if outcome := <-pending; !errorIs(outcome.err, "Native channel closed") {
		t.Fatal(outcome.err)
	}
	if got := f.log.warnings(); !reflect.DeepEqual(got, []string{"Native producer 1 disconnected: connection lost"}) {
		t.Fatal(got)
	}
	if f.forwarder.IsOpen(failed) {
		t.Fatal("open")
	}
	sameJSON(t, f.log.lastState(t, failed), closedState(CauseFailed, "Native producer disconnected: connection lost"))
	waitFor(t, func() bool { return len(f.forwarder.Snapshot()) == 0 })
	clean := f.ready()
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "disconnected", ConnectionID: 1})
	if f.forwarder.IsOpen(clean) {
		t.Fatal("open")
	}
	sameJSON(t, f.log.lastState(t, clean), closedState(CauseClosed, "Native producer disconnected"))
	if len(f.log.warnings()) != 1 {
		t.Fatal(f.log.warnings())
	}
	waitFor(t, func() bool { return len(f.forwarder.Snapshot()) == 0 })
}

func TestFailsTheChannelIfAnUnexpectedSecondProducerConnectsAndRejectsRefusedSends(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	f.receiver.onSend(func() error { return errors.New("Frame-forwarding connection is not active") })
	if _, err := f.forwarder.SetViewport(rx, viewport(2, true)); !errorIs(err, "Native channel is closed") {
		t.Fatal(err)
	}
	f.connect(2)
	if f.forwarder.IsOpen(rx) {
		t.Fatal("open")
	}
	sameJSON(t, f.log.lastState(t, rx), closedState(CauseFailed, "Native channel received an unexpected second producer"))
	waitFor(t, func() bool { return len(f.forwarder.Snapshot()) == 0 })
}

func TestRejectsATimedOutOrRefusedViewportWhileTheChannelStaysOpen(t *testing.T) {
	f := newForwarderFixture(t)
	limits := f.limits
	limits.RequestTimeoutMs, limits.MaxPendingRequests = 100, 1
	bounded := f.build(limits)
	t.Cleanup(func() { _ = bounded.CloseAll() })
	channel, err := bounded.Channel(t0())
	if err != nil {
		t.Fatal(err)
	}
	rx := channel.Rx
	f.connect(1)
	timedOut := f.setViewport(bounded, f.receiver, rx, viewport(1, true))
	late := f.lastRequest(f.receiver)
	if _, err := bounded.SetViewport(rx, viewport(2, true)); !errorIs(err, "queue is full") {
		t.Fatal(err)
	}
	if outcome := <-timedOut; !errorIs(outcome.err, "acknowledgement timed out") {
		t.Fatal(outcome.err)
	}
	if !bounded.IsOpen(rx) {
		t.Fatal("closed")
	}
	f.message(1, map[string]any{"type": "viewport-applied", "requestId": late.requestID, "version": late.version})
	sameJSON(t, f.log.lastState(t, rx), connected(1, ptr(1.0)))
	rejected := f.setViewport(bounded, f.receiver, rx, viewport(3, true))
	f.message(1, map[string]any{"type": "viewport-rejected", "requestId": f.lastRequest(f.receiver).requestID, "error": "too large"})
	if outcome := <-rejected; !errorIs(outcome.err, "too large") {
		t.Fatal(outcome.err)
	}
	unnamed := f.setViewport(bounded, f.receiver, rx, viewport(4, true))
	f.message(1, map[string]any{"type": "viewport-rejected", "requestId": f.lastRequest(f.receiver).requestID})
	if outcome := <-unnamed; outcome.err == nil || outcome.err.Error() != "Native producer rejected viewport" {
		t.Fatal(outcome.err)
	}
	if !bounded.IsOpen(rx) {
		t.Fatal("closed")
	}
	if err := bounded.CloseAll(); err != nil {
		t.Fatal(err)
	}
}

func TestValidatesViewportsRequiresIncreasingVersionsAndRefusesClosedChannels(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	if _, err := f.forwarder.SetViewport("missing", viewport(2, true)); !errorIs(err, "channel is closed") {
		t.Fatal(err)
	}
	invalid := viewport(2, true)
	invalid.Width = 0
	if _, err := f.forwarder.SetViewport(rx, invalid); err == nil {
		t.Fatal("accepted width 0")
	}
	if result, err := f.forwarder.SetViewport(rx, viewport(1, true)); err != nil || result != (FrameViewportResult{Reason: "stale-viewport", CurrentVersion: 1}) {
		t.Fatal(result, err)
	}
	if err := f.forwarder.Close(rx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.forwarder.SetViewport(rx, viewport(2, true)); !errorIs(err, "channel is closed") {
		t.Fatal(err)
	}
}

func TestWarnsWhenAnInitialViewportFailsButNotWhenTheChannelClosedMeanwhile(t *testing.T) {
	f := newForwarderFixture(t)
	limits := f.limits
	limits.RequestTimeoutMs = 50
	f.forwarder = f.build(limits)
	first := f.open()
	if _, err := f.forwarder.SetViewport(first, viewport(1, true)); err != nil {
		t.Fatal(err)
	}
	f.connect(1)
	waitFor(t, func() bool { return len(f.log.warnings()) == 1 })
	if got := f.log.warnings(); got[0] != "Native initial viewport apply failed: Native producer acknowledgement timed out" {
		t.Fatal(got)
	}
	second := f.open()
	if _, err := f.forwarder.SetViewport(second, viewport(1, true)); err != nil {
		t.Fatal(err)
	}
	f.connect(1)
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "disconnected", ConnectionID: 1})
	time.Sleep(100 * time.Millisecond)
	if len(f.log.warnings()) != 1 {
		t.Fatal(f.log.warnings())
	}
}

func TestReportsProducerErrorsAndInvalidControlMessagesOfTheConnectedProducerOnly(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	f.message(1, map[string]any{"type": "error", "message": "PPT stream rendering failed"})
	f.message(1, map[string]any{"type": "error"})
	f.message(1, "{")
	f.message(1, "null")
	f.message(1, "[]")
	f.message(2, map[string]any{"type": "error", "message": "not current"})
	for _, value := range []map[string]any{{"type": "input-applied"}, {"type": "viewport-applied"}, {"type": "viewport-applied", "requestId": "missing", "version": "x"}} {
		f.message(1, value)
	}
	var messages []string
	for _, event := range f.log.errors() {
		messages = append(messages, event.Error)
		if event.Rx != rx || event.ConnectionID != 1 || event.Source != SourceProducer {
			t.Fatalf("%+v", event)
		}
	}
	want := []string{"PPT stream rendering failed", "Native producer failed", "Native producer sent an invalid control message",
		"Native producer sent an invalid control message", "Native producer sent an invalid control message"}
	if !reflect.DeepEqual(messages, want) {
		t.Fatal(messages)
	}
	sameJSON(t, f.log.lastState(t, rx), connected(1, ptr(1.0)))
}

func TestReportsRefusalsAndBlockedDrainsAndClosesAChannelWhoseListenerFailed(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "rejected", Text: ptr("channel-busy")})
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "drain-blocked", ConnectionID: 1, Text: ptr("GPU cleanup is stalled")})
	if got := f.log.warnings(); !reflect.DeepEqual(got, []string{"Native producer refused: channel-busy", "Native producer 1 drain is blocked: GPU cleanup is stalled"}) {
		t.Fatal(got)
	}
	sameJSON(t, f.log.lastState(t, rx), connected(1, ptr(1.0)))
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "failed", Text: ptr("listener failed")})
	if f.forwarder.IsOpen(rx) {
		t.Fatal("open")
	}
	sameJSON(t, f.log.lastState(t, rx), closedState(CauseFailed, "Native channel failed: listener failed"))
	waitFor(t, func() bool { return len(f.forwarder.Snapshot()) == 0 })
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "drained", ConnectionID: 1})
	// A frame of a forgotten channel returns its credit without asking Desktop
	// for a sink.
	f.bindings.onEvent()(frame(1, 7007))
	if got := f.receiver.releaseList(); !reflect.DeepEqual(got, []FrameForwardingDeliveryID{7007}) {
		t.Fatal(got)
	}
	if f.texture.sinkCount() != 1 {
		t.Fatal(f.texture.sinkCount())
	}
	sameJSON(t, f.log.lastState(t, rx), closedState(CauseFailed, "Native channel failed: listener failed"))
}

// --- presentation gate ---

func TestAdmitsEachViewportsGenerationBeforeSendingItWithoutWaitingForItsAcknowledgement(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.open()
	if f.receiver.gateCalls != 0 {
		t.Fatal("gate pushed")
	}
	if _, err := f.forwarder.SetViewport(rx, viewport(1, true)); err != nil {
		t.Fatal(err)
	}
	if f.receiver.gate() != nil {
		t.Fatal(f.receiver.gate())
	}
	// A producer's frame can reach the receiver before its acknowledgement.
	var atSend []*FrameForwardingDeliverable
	var atSendMu sync.Mutex
	record := func() error {
		atSendMu.Lock()
		atSend = append(atSend, f.receiver.gate())
		atSendMu.Unlock()
		return nil
	}
	f.receiver.onSend(record)
	f.receiver.onSend(record)
	f.connect(1)
	waitFor(t, func() bool { return f.receiver.sendCount() == 1 })
	replay := f.lastRequest(f.receiver)
	pending := f.setViewport(f.forwarder, f.receiver, rx, viewport(2, true))
	atSendMu.Lock()
	sameJSON(t, atSend, []*FrameForwardingDeliverable{open1(1, true), open1(2, true)})
	atSendMu.Unlock()
	f.message(1, map[string]any{"type": "viewport-applied", "requestId": replay.requestID, "version": 1})
	f.ack()
	if outcome := <-pending; outcome.err != nil {
		t.Fatal(outcome.err)
	}
	// Acknowledgements leave the gate alone, including one of a version the
	// renderer never sent.
	pushed := f.receiver.gateCalls
	f.message(1, map[string]any{"type": "viewport-applied", "requestId": "forged", "version": 5})
	if f.receiver.gateCalls != pushed {
		t.Fatal("gate moved")
	}
	sameJSON(t, f.receiver.gate(), open1(2, true))
	f.applyViewport(rx, viewport(3, false))
	sameJSON(t, f.receiver.gate(), open1(3, false))
	f.applyViewport(rx, viewport(4, true))
	sameJSON(t, f.receiver.gate(), open1(4, true))
}

func TestTheGateClosesWhenTheProducerDisconnectsOrTheChannelCloses(t *testing.T) {
	f := newForwarderFixture(t)
	disconnected := f.ready()
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "disconnected", ConnectionID: 1})
	if f.receiver.gate() != nil {
		t.Fatal("gate open")
	}
	order := f.order.list()
	if !reflect.DeepEqual(order[len(order)-2:], []string{"gate:null", "close"}) {
		t.Fatal(order)
	}
	waitFor(t, func() bool { return len(f.forwarder.Snapshot()) == 0 })
	if f.forwarder.IsOpen(disconnected) {
		t.Fatal("open")
	}
	explicit := f.ready()
	if err := f.forwarder.Close(explicit); err != nil {
		t.Fatal(err)
	}
	order = f.order.list()
	if !reflect.DeepEqual(order[len(order)-2:], []string{"gate:null", "close"}) {
		t.Fatal(order)
	}
}

// --- frames delivered to the Host ---

func TestReturnsTheFramesCreditAtOnceAndAttachesANewSinkToEveryOpenChannel(t *testing.T) {
	f := newForwarderFixture(t)
	first := f.ready()
	onFirst := f.bindings.onEvent()
	other := &fakeReceiver{tx: "1|1|other|ai.deepseek.render.other"}
	f.bindings.mu.Lock()
	f.bindings.next = append(f.bindings.next, other)
	f.bindings.mu.Unlock()
	second := f.open()
	// A closing channel receives no sink.
	closingRx := f.open()
	release := NewFuture()
	f.receiver.onClose(func() *Future { return release })
	closing := make(chan error, 1)
	go func() { closing <- f.forwarder.Close(closingRx) }()
	waitFor(t, func() bool { return !f.forwarder.IsOpen(closingRx) })
	f.receiver.mu.Lock()
	f.receiver.attaches = nil
	f.receiver.mu.Unlock()
	// Desktop's service replaced its connection, so every later request
	// returns the new sink.
	f.texture.setSink(secondSink)
	onFirst(frame(1, 7007))
	if got := f.receiver.releaseList(); !reflect.DeepEqual(got, []FrameForwardingDeliveryID{7007}) {
		t.Fatal(got)
	}
	waitFor(t, func() bool {
		attaches := other.attachList()
		return len(attaches) == 2 && attaches[1] == attachCall{string(second), secondSink, 10000}
	})
	if got := f.receiver.attachList(); !reflect.DeepEqual(got, []attachCall{{string(first), secondSink, 10000}}) {
		t.Fatal(got)
	}
	release.Settle(nil)
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
	if f.texture.sinkCount() != 4 {
		t.Fatal(f.texture.sinkCount())
	}
	// The next channel asks Desktop again and gets the sink of its current
	// connection.
	f.open()
	if f.texture.sinkCount() != 5 {
		t.Fatal(f.texture.sinkCount())
	}
	attaches := f.receiver.attachList()
	if attaches[len(attaches)-1].sink != secondSink {
		t.Fatal(attaches)
	}
}

func TestRequestsOneSinkForFramesArrivingWhileARequestIsOutstanding(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	requested := make(chan struct{})
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) { <-requested; return secondSink, nil })
	f.bindings.onEvent()(frame(1, 7007))
	f.bindings.onEvent()(frame(1, 7008))
	if got := f.receiver.releaseList(); !reflect.DeepEqual(got, []FrameForwardingDeliveryID{7007, 7008}) {
		t.Fatal(got)
	}
	waitFor(t, func() bool { return f.texture.sinkCount() == 2 })
	f.receiver.onAttach(func() error { return errors.New("Unsupported Desktop shared-texture sink ABI") })
	close(requested)
	waitFor(t, func() bool { return len(f.log.warnings()) == 1 })
	if got := f.log.warnings(); got[0] != "Native channel could not attach Desktop's sink: Unsupported Desktop shared-texture sink ABI" {
		t.Fatal(got)
	}
	if f.texture.sinkCount() != 2 || !f.forwarder.IsOpen(rx) {
		t.Fatal("state")
	}
}

func TestWarnsWhenDesktopProvidesNoSinkAndRequestsAgainOnlyOnTheNextFrame(t *testing.T) {
	f := newForwarderFixture(t)
	f.ready()
	f.texture.queueSink(func() (sharedtexture.SharedTextureNativeSink, error) {
		return sharedtexture.SharedTextureNativeSink{}, errors.New("Desktop connection is lost")
	})
	f.bindings.onEvent()(frame(1, 7007))
	waitFor(t, func() bool { return len(f.log.warnings()) == 1 })
	if got := f.log.warnings(); got[0] != "Desktop native frame submission is unavailable: Desktop connection is lost" {
		t.Fatal(got)
	}
	time.Sleep(10 * time.Millisecond)
	if f.texture.sinkCount() != 2 {
		t.Fatal(f.texture.sinkCount())
	}
	f.bindings.onEvent()(frame(1, 7008))
	waitFor(t, func() bool { return len(f.receiver.attachList()) == 2 })
	if f.texture.sinkCount() != 3 {
		t.Fatal(f.texture.sinkCount())
	}
}

func TestRequestsNoSinkWhileEveryChannelCloses(t *testing.T) {
	f := newForwarderFixture(t)
	f.ready()
	release := NewFuture()
	f.receiver.onClose(func() *Future { return release })
	resetting := make(chan error, 1)
	go func() { resetting <- f.forwarder.CloseAll() }()
	waitFor(t, func() bool { f.forwarder.mu.Lock(); defer f.forwarder.mu.Unlock(); return f.forwarder.resetting != nil })
	f.bindings.onEvent()(frame(1, 7007))
	if got := f.receiver.releaseList(); !reflect.DeepEqual(got, []FrameForwardingDeliveryID{7007}) {
		t.Fatal(got)
	}
	release.Settle(nil)
	if err := <-resetting; err != nil {
		t.Fatal(err)
	}
	if f.texture.sinkCount() != 1 {
		t.Fatal(f.texture.sinkCount())
	}
}

// --- presentation events ---

func TestReportsTheReceiversPresentationErrorsWithTheirSourceAndRequest(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "presentation-error", ConnectionID: 1, Source: SourcePresentation,
		RequestID: ptr("tile"), Text: ptr("Native frame transfer failed (source=0:1, presentation=IOSurface): renderer import failed")})
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "presentation-error", ConnectionID: 1, Source: SourceProducer,
		Text: ptr("Invalid native frame metadata: metadata is not valid JSON")})
	sameJSON(t, f.log.errors(), []FrameForwardingEvent{
		{Kind: "error", Rx: rx, ConnectionID: 1, Source: SourcePresentation, RequestID: ptr("tile"),
			Error: "Native frame transfer failed (source=0:1, presentation=IOSurface): renderer import failed"},
		{Kind: "error", Rx: rx, ConnectionID: 1, Source: SourceProducer, Error: "Invalid native frame metadata: metadata is not valid JSON"},
	})
	if !f.forwarder.IsOpen(rx) {
		t.Fatal("closed")
	}
}

func TestClosesTheChannelAsLostWhenDesktopInvalidatedAPresentedFrame(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "presentation-invalidated", ConnectionID: 1, Text: ptr("Desktop invalidated a presented frame")})
	if f.forwarder.IsOpen(rx) {
		t.Fatal("open")
	}
	sameJSON(t, f.log.lastState(t, rx), closedState(CauseLost, "Desktop invalidated a presented frame"))
	waitFor(t, func() bool { return len(f.forwarder.Snapshot()) == 0 })
	if f.receiver.closes() != 1 {
		t.Fatal(f.receiver.closes())
	}
}

// --- teardown ---

func TestClosesAChannelOnceEndingItsConnectionAndRejectingItsPendingRequests(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	pending := f.setViewport(f.forwarder, f.receiver, rx, viewport(2, true))
	errs := make(chan error, 2)
	go func() { errs <- f.forwarder.Close(rx) }()
	go func() { errs <- f.forwarder.Close(rx) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if outcome := <-pending; !errorIs(outcome.err, "Native channel closed") {
		t.Fatal(outcome.err)
	}
	if err := f.forwarder.Close(rx); err != nil {
		t.Fatal(err)
	}
	if f.receiver.closes() != 1 {
		t.Fatal(f.receiver.closes())
	}
	var closed []FrameChannelState
	for _, state := range f.log.states(rx) {
		if state.State == "closed" {
			closed = append(closed, state)
		}
	}
	sameJSON(t, closed, []FrameChannelState{closedState(CauseClosed, "Native channel closed")})
}

func TestIgnoresConnectionEventsAndMessagesWhileAChannelCloses(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.open()
	release := NewFuture()
	f.receiver.onClose(func() *Future { return release })
	closed := make(chan error, 1)
	go func() { closed <- f.forwarder.Close(rx) }()
	waitFor(t, func() bool { return !f.forwarder.IsOpen(rx) })
	f.connect(1)
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "disconnected", ConnectionID: 1})
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "drained", ConnectionID: 1})
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "drain-blocked", ConnectionID: 1, Text: ptr("stalled")})
	f.message(1, map[string]any{"type": "error", "message": "late"})
	sameJSON(t, f.log.states(rx), []FrameChannelState{{State: "idle"}, closedState(CauseClosed, "Native channel closed")})
	sameJSON(t, f.forwarder.Snapshot(), []FrameChannelSnapshot{{Rx: rx, Sequence: 2, Channel: closedState(CauseClosed, "Native channel closed")}})
	release.Settle(nil)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

func TestContainsThrowingListenersAndAsynchronousReceiverTeardownFailures(t *testing.T) {
	f := newForwarderFixture(t)
	rx := f.ready()
	f.log.mu.Lock()
	f.log.eventHooks = append(f.log.eventHooks, func() { panic(errors.New("listener exploded")) })
	f.log.warnHooks = append(f.log.warnHooks, func() { panic(errors.New("logger exploded")) })
	f.log.mu.Unlock()
	f.receiver.onClose(func() *Future { return Settled(errors.New("close failed")) })
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "rejected", Text: ptr("channel-busy")})
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "failed", Text: ptr("device lost")})
	waitFor(t, func() bool { return len(f.consoleLines()) == 3 })
	lines := map[string]bool{}
	for _, line := range f.consoleLines() {
		lines[line] = true
	}
	for _, want := range []string{"Native receiver teardown failed", "Native channel event listener failed", "Native channel warning listener failed"} {
		if !lines[want] {
			t.Fatal(f.consoleLines())
		}
	}
	if f.forwarder.IsOpen(rx) {
		t.Fatal("open")
	}
	invalidated := f.ready()
	f.receiver.onClose(func() *Future { return Settled(errors.New("close failed again")) })
	f.bindings.onEvent()(FrameForwardingReceiverEvent{Type: "presentation-invalidated", ConnectionID: 1})
	waitFor(t, func() bool { return len(f.consoleLines()) == 4 })
	if f.forwarder.IsOpen(invalidated) {
		t.Fatal("open")
	}
}

func TestContainsNativeCloseFailuresAndWaitsForAFailedCleanupBeforeAcceptingNewChannels(t *testing.T) {
	f := newForwarderFixture(t)
	f.ready()
	release := NewFuture()
	f.receiver.onClose(func() *Future { return release })
	closing := make(chan error, 1)
	go func() { closing <- f.forwarder.CloseAll() }()
	waitFor(t, func() bool { f.forwarder.mu.Lock(); defer f.forwarder.mu.Unlock(); return f.forwarder.resetting != nil })
	if _, err := f.forwarder.Channel(t0()); !errorIs(err, "closing") {
		t.Fatal(err)
	}
	release.Settle(errors.New("native close failed"))
	if err := <-closing; !errorIs(err, "cleanup failed") {
		t.Fatal(err)
	}
	f.open()
}

// --- concurrent channels ---

func TestKeepsEachChannelsProducerViewportsGateAndClosureToItself(t *testing.T) {
	f := newForwarderFixture(t)
	first := f.ready()
	second := &fakeReceiver{tx: "1|1|other|ai.deepseek.render.other"}
	f.bindings.mu.Lock()
	f.bindings.next = append(f.bindings.next, second)
	f.bindings.mu.Unlock()
	other := f.open()
	onSecond := f.bindings.onEvent()
	// Both channels open under the one window budget.
	if len(f.bindings.budgetList()) != 1 {
		t.Fatal(f.bindings.budgetList())
	}
	if got := second.attachList(); !reflect.DeepEqual(got, []attachCall{{string(other), firstSink, 10000}}) {
		t.Fatal(got)
	}
	onSecond(FrameForwardingReceiverEvent{Type: "connected", ConnectionID: 1, PID: 5001})
	applying := f.setViewport(f.forwarder, second, other, viewport(1, false))
	r := f.lastRequest(second)
	text := fmt.Sprintf(`{"type":"viewport-applied","requestId":%q,"version":1}`, r.requestID)
	onSecond(FrameForwardingReceiverEvent{Type: "message", ConnectionID: r.connectionID, Text: &text})
	if outcome := <-applying; outcome.err != nil || outcome.result != (FrameViewportResult{Applied: true, ConnectionID: 1}) {
		t.Fatal(outcome)
	}
	if f.receiver.sendCount() != 1 {
		t.Fatal(f.receiver.sendCount())
	}
	sameJSON(t, second.gate(), open1(1, false))
	sameJSON(t, f.receiver.gate(), open1(1, true))
	// Closing one channel leaves the other serving its producer.
	if err := f.forwarder.Close(first); err != nil {
		t.Fatal(err)
	}
	if f.receiver.closes() != 1 || second.closes() != 0 || !f.forwarder.IsOpen(other) {
		t.Fatal("isolation")
	}
	sameJSON(t, second.gate(), open1(1, false))
}

var _ = errTest
