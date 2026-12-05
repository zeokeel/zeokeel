// Port of DSH packages/experimental/frame-forwarding/tests/service.host.spec.ts.
//
// The frame-forwarding Host service exposes channels to Host plugins and
// drives them from the renderer through its Remote.

package frameforwarding

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

const receiverAddon = "/desktop/frame-forwarding.node"

// mockForwarders is DSH's hoisted `forwarder` mock: every forwarder the
// service builds shares these operations.
type mockForwarders struct {
	mu            sync.Mutex
	constructions []*mockForwarder
	listeners     FrameForwarderListeners
	snapshot      []FrameChannelSnapshot
	isOpenOnce    []bool
	isOpenCalls   []FrameRxID
	channelOnce   []func() (FrameChannel, error)
	viewports     []FrameForwardingViewport
	closeCalls    []FrameRxID
	closeOnce     []error
	closeAllCalls int
	closeAllOnce  []error
	order         *recorder
	loads         []string
}

type mockForwarder struct {
	m             *mockForwarders
	sharedTexture sharedtexture.SharedTextureService
	load          func() (FrameForwardingBindings, error)
	limits        FrameForwardingLimits
}

func (f *mockForwarder) Capabilities(context.Context) (FrameForwardingCapabilities, error) {
	return FrameForwardingCapabilities{Supported: true}, nil
}

func (f *mockForwarder) Channel(context.Context) (FrameChannel, error) {
	f.m.mu.Lock()
	var next func() (FrameChannel, error)
	if len(f.m.channelOnce) > 0 {
		next, f.m.channelOnce = f.m.channelOnce[0], f.m.channelOnce[1:]
	}
	f.m.mu.Unlock()
	if next != nil {
		return next()
	}
	return FrameChannel{Tx: "tx", Rx: "rx-1"}, nil
}

func (f *mockForwarder) IsOpen(rx FrameRxID) bool {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.m.isOpenCalls = append(f.m.isOpenCalls, rx)
	if len(f.m.isOpenOnce) > 0 {
		answer := f.m.isOpenOnce[0]
		f.m.isOpenOnce = f.m.isOpenOnce[1:]
		return answer
	}
	return true
}

func (f *mockForwarder) SetViewport(_ FrameRxID, viewport FrameForwardingViewport) (FrameViewportResult, error) {
	f.m.mu.Lock()
	f.m.viewports = append(f.m.viewports, viewport)
	f.m.mu.Unlock()
	return FrameViewportResult{Applied: true, ConnectionID: 1}, nil
}

func (f *mockForwarder) Close(rx FrameRxID) error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.m.closeCalls = append(f.m.closeCalls, rx)
	if len(f.m.closeOnce) > 0 {
		err := f.m.closeOnce[0]
		f.m.closeOnce = f.m.closeOnce[1:]
		return err
	}
	return nil
}

func (f *mockForwarder) CloseAll() error {
	f.m.mu.Lock()
	f.m.closeAllCalls++
	var err error
	if len(f.m.closeAllOnce) > 0 {
		err, f.m.closeAllOnce = f.m.closeAllOnce[0], f.m.closeAllOnce[1:]
	}
	f.m.mu.Unlock()
	f.m.order.add("closeAll")
	return err
}

func (f *mockForwarder) Snapshot() []FrameChannelSnapshot {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	return append([]FrameChannelSnapshot(nil), f.m.snapshot...)
}

func (m *mockForwarders) setSnapshot(snapshot ...FrameChannelSnapshot) {
	m.mu.Lock()
	m.snapshot = snapshot
	m.mu.Unlock()
}

func (m *mockForwarders) event(event FrameForwardingEvent) {
	m.mu.Lock()
	listeners := m.listeners
	m.mu.Unlock()
	listeners.Event(event)
}

func (m *mockForwarders) closes() []FrameRxID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]FrameRxID(nil), m.closeCalls...)
}

func (m *mockForwarders) closeAlls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closeAllCalls
}

func (m *mockForwarders) built() []*mockForwarder {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*mockForwarder(nil), m.constructions...)
}

// mockFrames installs the forwarder, addon-loading and physical-memory seams.
func mockFrames(t *testing.T) *mockForwarders {
	t.Helper()
	m := &mockForwarders{order: &recorder{}}
	build, load, memory := newForwarder, loadBindings, physicalMemory
	newForwarder = func(sharedTexture sharedtexture.SharedTextureService, loadBindings func() (FrameForwardingBindings, error),
		limits FrameForwardingLimits, listeners FrameForwarderListeners) forwarderAPI {
		forwarder := &mockForwarder{m: m, sharedTexture: sharedTexture, load: loadBindings, limits: limits}
		m.mu.Lock()
		m.constructions = append(m.constructions, forwarder)
		m.listeners = listeners
		m.mu.Unlock()
		return forwarder
	}
	loadBindings = func(path string) (FrameForwardingBindings, error) {
		m.mu.Lock()
		m.loads = append(m.loads, path)
		m.mu.Unlock()
		return &fakeBindings{}, nil
	}
	physicalMemory = func() int64 { return testPhysical }
	t.Cleanup(func() { newForwarder, loadBindings, physicalMemory = build, load, memory })
	return m
}

const testPhysical = 16 * 1024 * 1024 * 1024

// claimingTexture is Desktop's `sharedTexture` service handing out claim.
type claimingTexture struct {
	mu     sync.Mutex
	claim  *fakeSharedTexture
	err    error
	claims int
}

func (s *claimingTexture) Claim(cordis.Context) (sharedtexture.SharedTextureClaim, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claims++
	if s.err != nil {
		return nil, s.err
	}
	return s.claim, nil
}

func (s *claimingTexture) claimCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claims
}

func (c *fakeSharedTexture) releases() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.released
}

type serviceFixture struct {
	t        *testing.T
	ctx      cordis.Context
	service  *FrameForwarding
	texture  *claimingTexture
	claim    *fakeSharedTexture
	m        *mockForwarders
	fiber    *cordis.Fiber
	disposed bool
}

type fixtureOptions struct {
	noDesktop  bool
	noReceiver bool
	config     map[string]any
	claimError error
}

func newServiceFixture(t *testing.T, m *mockForwarders, options fixtureOptions) *serviceFixture {
	t.Helper()
	ctx := cordis.Root()
	f := &serviceFixture{t: t, ctx: ctx, m: m}
	if !options.noReceiver {
		if _, err := ctx.Provide(sharedtexture.DesktopFrameReceiverKey, &sharedtexture.DesktopFrameReceiver{Path: receiverAddon}); err != nil {
			t.Fatal(err)
		}
	}
	f.claim = newSharedTexture()
	f.claim.releaseOrderHook = func() { m.order.add("release") }
	f.texture = &claimingTexture{claim: f.claim, err: options.claimError}
	if !options.noDesktop {
		if err := sharedtexture.Provide(ctx, f.texture); err != nil {
			t.Fatal(err)
		}
	}
	config := options.config
	if config == nil {
		config = map[string]any{}
	}
	fiber, err := ctx.Plugin(Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	f.fiber = fiber
	service, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("frameForwarding is not provided")
	}
	f.service = service.(*FrameForwarding)
	t.Cleanup(f.dispose)
	return f
}

func (f *serviceFixture) dispose() {
	if f.disposed {
		return
	}
	f.disposed = true
	_ = f.ctx.DisposeAll()
}

func (f *serviceFixture) warnings() []string {
	var out []string
	for _, record := range f.ctx.LoggerService().Records() {
		if record.Level == cordis.LogWarn {
			out = append(out, record.Message)
		}
	}
	return out
}

// scopePlugin runs activate as its Activate.
type scopePlugin struct {
	activate func(cordis.Context) error
}

func (scopePlugin) Name() string                                        { return "consumer" }
func (p scopePlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.activate(ctx) }

type subscription struct {
	mu       sync.Mutex
	received []FrameForwardingEvent
	done     chan struct{}
	cancel   context.CancelFunc
	// release lets an unread stream read on.
	release     chan struct{}
	releaseOnce sync.Once
}

func (s *subscription) read() {
	s.releaseOnce.Do(func() {
		if s.release != nil {
			close(s.release)
		}
	})
}

func subscribe(service *FrameForwarding) *subscription {
	signal, cancel := context.WithCancel(context.Background())
	s := &subscription{done: make(chan struct{}), cancel: cancel}
	go func() {
		defer close(s.done)
		_ = service.Events(signal, func(event FrameForwardingEvent) error {
			s.mu.Lock()
			s.received = append(s.received, event)
			s.mu.Unlock()
			return nil
		})
	}()
	return s
}

func (s *subscription) events() []FrameForwardingEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]FrameForwardingEvent(nil), s.received...)
}

func (s *subscription) wait(t *testing.T, count int) {
	t.Helper()
	waitFor(t, func() bool { return len(s.events()) >= count })
}

func (s *subscription) end(t *testing.T) {
	t.Helper()
	s.cancel()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("subscription did not end")
	}
}

const rx FrameRxID = "rx-1"

func stateEvent(channel string, sequence int64, connectionID int) FrameForwardingEvent {
	state := FrameChannelState{State: "idle"}
	if connectionID != 0 {
		state = FrameChannelState{State: "connected", ConnectionID: FrameConnectionID(connectionID)}
	}
	return FrameForwardingEvent{Kind: "state", Rx: FrameRxID(channel), Sequence: sequence, Channel: state}
}

func closure(channel string, sequence int64) FrameChannelSnapshot {
	return FrameChannelSnapshot{Rx: FrameRxID(channel), Sequence: sequence, Channel: closedState(CauseClosed, "Native channel closed")}
}

func snapshotEvent(channels ...FrameChannelSnapshot) FrameForwardingEvent {
	if channels == nil {
		channels = []FrameChannelSnapshot{}
	}
	return FrameForwardingEvent{Kind: "snapshot", Channels: channels}
}

func (s FrameChannelSnapshot) event() FrameForwardingEvent {
	return FrameForwardingEvent{Kind: "state", Rx: s.Rx, Sequence: s.Sequence, Channel: s.Channel}
}

var producerError = FrameForwardingEvent{Kind: "error", Rx: rx, ConnectionID: 1, Source: SourceProducer, Error: "stream failed"}

func TestResolvesNativeLayerLimitsAndRejectsInvalidConfiguration(t *testing.T) {
	config, err := ResolveConfig(map[string]any{})
	if err != nil || config.MaxFrames != 3 {
		t.Fatal(config, err)
	}
	if _, err := ResolveConfig(map[string]any{"maxFrames": 2}); err == nil {
		t.Fatal("accepted maxFrames 2")
	}
}

func TestPublishesOnlyTheRendererOperationsAsRemoteMethods(t *testing.T) {
	mockFrames(t)
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: Plugin{}, Config: map[string]any{}})
	registry, ok := h.Root.Get(typertregistry.Key)
	if !ok {
		t.Fatal("typert registry")
	}
	var methods [][2]string
	for _, descriptor := range registry.Local().List() {
		if descriptor.Namespace != ServiceName {
			continue
		}
		if descriptor.Service != "frameForwarding" {
			t.Fatal(descriptor.Service)
		}
		mode := descriptor.Mode
		if mode == "" {
			mode = "unary"
		}
		methods = append(methods, [2]string{descriptor.Method, mode})
	}
	if !reflect.DeepEqual(methods, [][2]string{{"viewport", "unary"}, {"events", "stream"}}) {
		t.Fatal(methods)
	}
	// Without Desktop the renderer's viewport is refused as unavailable.
	status, body := h.Call(t, "frameForwarding/viewport", `{"rx":"rx-1","viewport":{"version":1,"width":1,"height":1,"deviceScaleFactor":1,"visible":true}}`)
	if !strings.Contains(body, "Desktop shared textures are unavailable.") {
		t.Fatal(status, body)
	}
}

func TestBuildsOneForwarderOverTheDesktopServiceWithTheConfiguredLimitsAndForwardsConsumerOperations(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxFrames": 4, "maxBytes": 8192, "requestTimeoutMs": 500, "maxPendingRequests": 9}})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	m.isOpenOnce = []bool{false}
	if f.service.IsOpen(rx) {
		t.Fatal("open")
	}
	if got, _ := f.service.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: true}) {
		t.Fatal(got)
	}
	if got, err := f.service.Channel(t0(), f.ctx); err != nil || got != (FrameChannel{Tx: "tx", Rx: "rx-1"}) {
		t.Fatal(got, err)
	}
	if !f.service.IsOpen(rx) {
		t.Fatal("closed")
	}
	if got, err := f.service.Viewport(rx, FrameForwardingViewport{Version: 1, Width: 4, Height: 2, DeviceScaleFactor: 2, Visible: true}); err != nil ||
		got != (FrameViewportResult{Applied: true, ConnectionID: 1}) {
		t.Fatal(got, err)
	}
	if err := f.service.Close(rx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Close("unknown"); err != nil {
		t.Fatal(err)
	}
	built := m.built()[0]
	if built.sharedTexture != f.claim || built.limits.MaxFrames != 4 || built.limits.RequestTimeoutMs != 500 || built.limits.MaxPendingRequests != 9 {
		t.Fatalf("%+v", built)
	}
	if got := built.limits.MaxBytes(); got != 8192 {
		t.Fatal(got)
	}
	if len(f.warnings()) != 0 {
		t.Fatal(f.warnings())
	}
	if len(m.loads) != 0 {
		t.Fatal("loaded early")
	}
	if _, err := built.load(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.loads, []string{receiverAddon}) {
		t.Fatal(m.loads)
	}
	if !reflect.DeepEqual(m.isOpenCalls, []FrameRxID{rx, rx}) || m.viewports[0].Version != 1 {
		t.Fatal(m.isOpenCalls, m.viewports)
	}
	if got := m.closes(); !reflect.DeepEqual(got, []FrameRxID{rx, "unknown"}) {
		t.Fatal(got)
	}
	m.listeners.Warn("Native producer refused: channel-busy")
	if got := f.warnings(); !reflect.DeepEqual(got, []string{"Native producer refused: channel-busy"}) {
		t.Fatal(got)
	}
	f.dispose()
	if m.closeAlls() != 1 || f.claim.releases() != 1 {
		t.Fatal(m.closeAlls(), f.claim.releases())
	}
	if got := m.order.list(); !reflect.DeepEqual(got, []string{"closeAll", "release"}) {
		t.Fatal(got)
	}
}

func TestSizesTheWindowBudgetAtHalfOfPhysicalMemoryByDefaultAndReducesALargerBudgetToPhysicalMemoryWithAWarning(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	if got := m.built()[0].limits.MaxBytes(); got != max(256*1024*1024, testPhysical/2) {
		t.Fatal(got)
	}
	if len(f.warnings()) != 0 {
		t.Fatal(f.warnings())
	}
	f.dispose()
	large := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxBytes": testPhysical + 1}})
	waitFor(t, func() bool { return len(m.built()) == 2 })
	if got := m.built()[1].limits.MaxBytes(); got != testPhysical {
		t.Fatal(got)
	}
	want := fmt.Sprintf("Frame forwarding maxBytes %d exceeds the %d bytes of physical memory; the window budget is %d bytes.", testPhysical+1, testPhysical, testPhysical)
	if got := large.warnings(); !reflect.DeepEqual(got, []string{want}) {
		t.Fatal(got)
	}
	const gib = 1024 * 1024 * 1024
	const mib = 1024 * 1024
	for _, c := range []struct {
		maxBytes MaxBytes
		physical int64
		want     int64
	}{
		{MaxBytes{Auto: true}, 16 * gib, 8 * gib},
		{MaxBytes{Auto: true}, 300 * mib, 256 * mib},
		{MaxBytes{Auto: true}, 200 * mib, 200 * mib},
		{MaxBytes{Bytes: 16 * gib}, 16 * gib, 16 * gib},
		{MaxBytes{Bytes: 16*gib + 1}, 16 * gib, 16 * gib},
	} {
		if got := WindowBudget(c.maxBytes, c.physical); got != c.want {
			t.Fatal(c, got)
		}
	}
}

func TestClaimsDesktopSharedTexturesOnceTheDesktopHostProvidesThemAndReleasesTheClaimWhenTheyGoAway(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{noDesktop: true})
	unavailable := FrameForwardingCapabilities{Supported: false, Reason: "desktop-shared-texture-unavailable"}
	if got, _ := f.service.Capabilities(t0()); got != unavailable {
		t.Fatal(got)
	}
	provided, err := f.ctx.Provide(sharedtexture.Key, sharedtexture.SharedTexture(f.texture))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(m.built()) == 1 })
	if f.texture.claimCount() != 1 {
		t.Fatal(f.texture.claimCount())
	}
	if got, _ := f.service.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: true}) {
		t.Fatal(got)
	}
	if _, err := f.service.Channel(t0(), f.ctx); err != nil {
		t.Fatal(err)
	}
	provided.Dispose()
	waitFor(t, func() bool { return f.claim.releases() == 1 })
	if m.closeAlls() != 1 {
		t.Fatal(m.closeAlls())
	}
	if got, _ := f.service.Capabilities(t0()); got != unavailable {
		t.Fatal(got)
	}
	if f.service.IsOpen(rx) {
		t.Fatal("open")
	}
}

func TestStartsWithALateDesktopReceiverAndReleasesChannelsWhenTheProviderLeaves(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{noReceiver: true})
	if got, _ := f.service.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: false, Reason: "receiver-unavailable"}) {
		t.Fatal(got)
	}
	if _, err := f.service.Channel(t0(), f.ctx); !errorIs(err, "Desktop frame receiver is unavailable") {
		t.Fatal(err)
	}
	remove, err := f.ctx.Provide(sharedtexture.DesktopFrameReceiverKey, &sharedtexture.DesktopFrameReceiver{Path: receiverAddon})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return f.texture.claimCount() == 1 && len(m.built()) == 1 })
	if _, err := f.service.Channel(t0(), f.ctx); err != nil {
		t.Fatal(err)
	}
	remove.Dispose()
	waitFor(t, func() bool { return f.claim.releases() == 1 })
	if m.closeAlls() != 1 {
		t.Fatal(m.closeAlls())
	}
}

func TestReportsTheSharedTexturesClaimedWhenAnotherConsumerHoldsTheirClaim(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{claimError: errors.New("Desktop shared textures are already claimed")})
	waitFor(t, func() bool { return len(f.warnings()) == 1 })
	if got, _ := f.service.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: false, Reason: "desktop-shared-texture-claimed"}) {
		t.Fatal(got)
	}
	if _, err := f.service.Channel(t0(), f.ctx); !errorIs(err, "claimed by another consumer") {
		t.Fatal(err)
	}
	if got := f.warnings(); got[0] != "Desktop shared textures are already claimed" {
		t.Fatal(got)
	}
	if len(m.built()) != 0 {
		t.Fatal("forwarder built")
	}
}

func TestAChannelClosesWithTheScopeThatOpenedItAndAnExplicitCloseEndsThatBinding(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	owner, err := f.ctx.Plugin(scopePlugin{func(scope cordis.Context) error {
		_, err := f.service.Channel(t0(), scope)
		return err
	}}, nil)
	if err != nil || owner.State() != cordis.Active {
		t.Fatal(err, owner.Error())
	}
	if len(m.closes()) != 0 {
		t.Fatal(m.closes())
	}
	if err := owner.DisposeAsync(t0()); err != nil {
		t.Fatal(err)
	}
	if got := m.closes(); !reflect.DeepEqual(got, []FrameRxID{rx}) {
		t.Fatal(got)
	}
	m.channelOnce = append(m.channelOnce, func() (FrameChannel, error) { return FrameChannel{Tx: "tx", Rx: "rx-2"}, nil })
	closing, err := f.ctx.Plugin(scopePlugin{func(scope cordis.Context) error {
		channel, err := f.service.Channel(t0(), scope)
		if err != nil {
			return err
		}
		return f.service.Close(channel.Rx)
	}}, nil)
	if err != nil || closing.State() != cordis.Active {
		t.Fatal(err, closing.Error())
	}
	if err := closing.DisposeAsync(t0()); err != nil {
		t.Fatal(err)
	}
	if got := m.closes(); !reflect.DeepEqual(got, []FrameRxID{rx, "rx-2"}) {
		t.Fatal(got)
	}
	// A scope disposed while its channel opens cannot own it, so the channel
	// closes and the call fails.
	opening := make(chan struct{})
	m.mu.Lock()
	m.channelOnce = append(m.channelOnce, func() (FrameChannel, error) { <-opening; return FrameChannel{Tx: "tx", Rx: "rx-3"}, nil })
	m.mu.Unlock()
	late := make(chan error, 1)
	gone, err := f.ctx.Plugin(scopePlugin{func(scope cordis.Context) error {
		go func() { _, err := f.service.Channel(t0(), scope); late <- err }()
		return nil
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := gone.DisposeAsync(t0()); err != nil {
		t.Fatal(err)
	}
	close(opening)
	if err := <-late; !errors.Is(err, cordis.ErrDisposed) && !errors.Is(err, cordis.ErrInactiveEffect) {
		t.Fatal(err)
	}
	if got := m.closes(); !reflect.DeepEqual(got, []FrameRxID{rx, "rx-2", "rx-3"}) {
		t.Fatal(got)
	}
}

func TestReportsUnsupportedWithoutDesktopSharedTexturesAndRefusesChannelsWhileCloseStaysIdempotent(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{noDesktop: true})
	if got, _ := f.service.Capabilities(t0()); got != (FrameForwardingCapabilities{Supported: false, Reason: "desktop-shared-texture-unavailable"}) {
		t.Fatal(got)
	}
	if _, err := f.service.Channel(t0(), f.ctx); err == nil || err.Error() != "Desktop shared textures are unavailable." {
		t.Fatal(err)
	}
	if _, err := f.service.Viewport(rx, FrameForwardingViewport{Version: 1, Width: 1, Height: 1, DeviceScaleFactor: 1, Visible: true}); !errorIs(err, "unavailable") {
		t.Fatal(err)
	}
	if err := f.service.Close(rx); err != nil {
		t.Fatal(err)
	}
	events := subscribe(f.service)
	events.wait(t, 1)
	sameJSON(t, events.events(), []FrameForwardingEvent{snapshotEvent()})
	events.end(t)
	if len(m.built()) != 0 {
		t.Fatal("forwarder built")
	}
}

func TestStartsEverySubscriptionWithASnapshotAndReplacesAnEarlierRenderer(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	empty := subscribe(f.service)
	empty.wait(t, 1)
	sameJSON(t, empty.events(), []FrameForwardingEvent{snapshotEvent()})
	if _, err := f.service.Channel(t0(), f.ctx); err != nil {
		t.Fatal(err)
	}
	m.setSnapshot(FrameChannelSnapshot{Rx: "rx-1", Sequence: 1, Channel: FrameChannelState{State: "idle"}})
	first := subscribe(f.service)
	<-empty.done
	first.wait(t, 1)
	sameJSON(t, first.events()[0], snapshotEvent(m.Snapshot()...))
	m.event(stateEvent("rx-1", 2, 1))
	first.wait(t, 2)
	sameJSON(t, first.events()[1], stateEvent("rx-1", 2, 1))
	second := subscribe(f.service)
	<-first.done
	second.end(t)
	m.event(stateEvent("rx-1", 3, 0))
}

func (m *mockForwarders) Snapshot() []FrameChannelSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]FrameChannelSnapshot(nil), m.snapshot...)
}

// unread subscribes and waits until the stream took its first snapshot, so
// the events that follow wait unread.
func unread(t *testing.T, service *FrameForwarding) *subscription {
	t.Helper()
	gate := make(chan struct{})
	signal, cancel := context.WithCancel(context.Background())
	s := &subscription{done: make(chan struct{}), cancel: cancel, release: gate}
	var once sync.Once
	go func() {
		defer close(s.done)
		_ = service.Events(signal, func(event FrameForwardingEvent) error {
			s.mu.Lock()
			s.received = append(s.received, event)
			s.mu.Unlock()
			once.Do(func() { <-gate })
			return nil
		})
	}()
	s.wait(t, 1)
	t.Cleanup(s.read)
	return s
}

func TestKeepsTheNewestStatePerChannelAndResynchronizesWithASnapshotWhenUnreadEventsExceedTheLimit(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxQueuedEvents": 2}})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	if _, err := f.service.Channel(t0(), f.ctx); err != nil {
		t.Fatal(err)
	}
	events := unread(t, f.service)
	m.event(stateEvent("rx-1", 1, 0))
	m.event(stateEvent("rx-1", 2, 1))
	m.event(producerError)
	m.setSnapshot(
		FrameChannelSnapshot{Rx: "rx-1", Sequence: 2, Channel: connected(1, nil)},
		FrameChannelSnapshot{Rx: "rx-2", Sequence: 3, Channel: FrameChannelState{State: "idle"}},
	)
	m.event(stateEvent("rx-2", 3, 0))
	m.event(stateEvent("rx-2", 4, 2))
	events.read()
	events.wait(t, 3)
	events.end(t)
	sameJSON(t, events.events(), []FrameForwardingEvent{snapshotEvent(), snapshotEvent(m.Snapshot()...), stateEvent("rx-2", 4, 2)})
	f.dispose()

	limited := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxQueuedEvents": 1}})
	waitFor(t, func() bool { return len(m.built()) == 2 })
	if _, err := limited.service.Channel(t0(), limited.ctx); err != nil {
		t.Fatal(err)
	}
	m.setSnapshot()
	one := unread(t, limited.service)
	m.event(stateEvent("rx-1", 1, 0))
	m.setSnapshot(
		FrameChannelSnapshot{Rx: "rx-1", Sequence: 1, Channel: FrameChannelState{State: "idle"}},
		FrameChannelSnapshot{Rx: "rx-2", Sequence: 2, Channel: FrameChannelState{State: "idle"}},
	)
	m.event(stateEvent("rx-2", 2, 0))
	one.read()
	one.wait(t, 2)
	one.end(t)
	sameJSON(t, one.events(), []FrameForwardingEvent{snapshotEvent(), snapshotEvent(m.Snapshot()...)})
}

func TestAResynchronizingSnapshotKeepsTheUnreadClosuresOfChannelsTheForwarderAlreadyForgot(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxQueuedEvents": 2}})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	events := unread(t, f.service)
	failed := FrameChannelSnapshot{Rx: "rx-failed", Sequence: 1, Channel: closedState(CauseFailed, "Native channel failed: device lost")}
	closed := FrameChannelSnapshot{Rx: rx, Sequence: 3, Channel: closedState(CauseClosed, "Native channel closed")}
	// rx-failed published its closure and completed its teardown before the
	// renderer read the closure.
	m.event(failed.event())
	m.event(producerError)
	m.setSnapshot(FrameChannelSnapshot{Rx: "rx-1", Sequence: 2, Channel: FrameChannelState{State: "idle"}})
	m.event(stateEvent("rx-1", 2, 0))
	// rx-1 is still closing, so the forwarder's snapshot already carries its
	// closure; the earlier snapshot carries rx-failed's.
	m.setSnapshot(closed)
	m.event(closed.event())
	m.event(producerError)
	events.read()
	events.wait(t, 2)
	events.end(t)
	sameJSON(t, events.events(), []FrameForwardingEvent{snapshotEvent(), snapshotEvent(closed, failed)})
}

func TestAResynchronizingSnapshotKeepsEveryCurrentChannelAndOnlyTheNewestForgottenClosures(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxQueuedEvents": 2}})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	events := unread(t, f.service)
	live := FrameChannelSnapshot{Rx: "rx-live", Sequence: 1, Channel: FrameChannelState{State: "idle"}}
	// An unread renderer sees ten channels open and close; each closure is
	// still closing when it is published.
	for index := 1; index <= 10; index++ {
		closing := closure(fmt.Sprintf("rx-%d", index), int64(index+1))
		m.setSnapshot(live, closing)
		m.event(closing.event())
	}
	events.read()
	events.wait(t, 3)
	events.end(t)
	// Without the bound the snapshot would carry all nine closures preceding
	// the last one.
	sameJSON(t, events.events(), []FrameForwardingEvent{
		snapshotEvent(),
		snapshotEvent(live, closure("rx-9", 10), closure("rx-7", 8), closure("rx-8", 9)),
		closure("rx-10", 11).event(),
	})
}

func TestAResynchronizingSnapshotKeepsTheNewestClosureOfAChannelThatSeveralUnreadEventsCarry(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{config: map[string]any{"maxQueuedEvents": 3}})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	events := unread(t, f.service)
	for range 3 {
		m.event(producerError)
	}
	m.setSnapshot(closure("rx-a", 5), closure("rx-b", 6))
	m.event(stateEvent("rx-live", 7, 0))
	m.event(closure("rx-a", 8).event())
	m.event(closure("rx-b", 2).event())
	m.setSnapshot(FrameChannelSnapshot{Rx: "rx-live", Sequence: 9, Channel: FrameChannelState{State: "idle"}})
	m.event(stateEvent("rx-live", 9, 0))
	events.read()
	events.wait(t, 2)
	events.end(t)
	sameJSON(t, events.events()[1], snapshotEvent(append(m.Snapshot(), closure("rx-b", 6), closure("rx-a", 8))...))
}

func TestAChannelTheForwarderClosedItselfReleasesTheScopeThatOpenedIt(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	owner, err := f.ctx.Plugin(scopePlugin{func(scope cordis.Context) error {
		_, err := f.service.Channel(t0(), scope)
		return err
	}}, nil)
	if err != nil || owner.State() != cordis.Active {
		t.Fatal(err, owner.Error())
	}
	m.mu.Lock()
	m.closeOnce = append(m.closeOnce, errors.New("receiver teardown failed"))
	m.mu.Unlock()
	m.event(FrameForwardingEvent{Kind: "state", Rx: rx, Sequence: 5, Channel: closedState(CauseLost, "Desktop invalidated a presented frame")})
	waitFor(t, func() bool { return len(m.closes()) == 1 })
	if err := owner.DisposeAsync(t0()); err != nil {
		t.Fatal(err)
	}
	if got := m.closes(); !reflect.DeepEqual(got, []FrameRxID{rx}) {
		t.Fatal(got)
	}
	// A closed state without an owner, such as one the owner's own close
	// published, changes nothing.
	m.event(FrameForwardingEvent{Kind: "state", Rx: rx, Sequence: 6, Channel: closedState(CauseClosed, "Native channel closed")})
	time.Sleep(10 * time.Millisecond)
	if got := m.closes(); !reflect.DeepEqual(got, []FrameRxID{rx}) {
		t.Fatal(got)
	}
}

func TestDisposalEndsTheRendererStreamAndLogsAFailedReceiverCleanup(t *testing.T) {
	m := mockFrames(t)
	f := newServiceFixture(t, m, fixtureOptions{})
	waitFor(t, func() bool { return len(m.built()) == 1 })
	events := subscribe(f.service)
	events.wait(t, 1)
	if _, err := f.service.Channel(t0(), f.ctx); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.closeAllOnce = append(m.closeAllOnce, errors.New("cleanup failed"))
	m.mu.Unlock()
	f.dispose()
	select {
	case <-events.done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end")
	}
	found := false
	for _, warning := range f.warnings() {
		found = found || warning == "cleanup failed"
	}
	if !found {
		t.Fatal(f.warnings())
	}
}
