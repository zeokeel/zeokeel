// Port of DSH packages/experimental/frame-forwarding/src/index.ts.
//
// Native frame forwarding for Host plugins: channels whose producers present
// frames in the Desktop renderer through Desktop's shared-texture service.
// Consumers open channels and hand their credentials to producers through the
// `frameForwarding` service; the renderer applies viewports and follows
// channel states through the `frameForwarding` Remote namespace.

package frameforwarding

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
)

// Name is the Cordis plugin name.
const Name = "frame-forwarding"

// forwarderAPI is the forwarder surface the service uses (the operations DSH's
// service spec mocks).
type forwarderAPI interface {
	Capabilities(ctx context.Context) (FrameForwardingCapabilities, error)
	Channel(ctx context.Context) (FrameChannel, error)
	IsOpen(rx FrameRxID) bool
	SetViewport(rx FrameRxID, viewport FrameForwardingViewport) (FrameViewportResult, error)
	Close(rx FrameRxID) error
	CloseAll() error
	Snapshot() []FrameChannelSnapshot
}

// newForwarder builds the forwarder over a shared-texture claim (a seam the
// service tests replace, as DSH's spec mocks `FrameForwarder`).
var newForwarder = func(sharedTexture sharedtexture.SharedTextureService, loadBindings func() (FrameForwardingBindings, error),
	limits FrameForwardingLimits, listeners FrameForwarderListeners) forwarderAPI {
	return NewFrameForwarder(sharedTexture, loadBindings, limits, listeners)
}

// loadBindings loads the receiver addon at Desktop's path.
var loadBindings = LoadFrameForwardingBindings

// physicalMemory is Node's `os.totalmem()`.
var physicalMemory = totalMemory

// compact merges the closures the unread events still carry for channels
// absent from the forwarder's snapshot. Only the newest maxClosed of them are
// kept, so an unread queue never grows the snapshot without bound. The result
// is the current channels, then the kept closures in publication order.
func compact(unread []FrameForwardingEvent, channels []FrameChannelSnapshot, maxClosed int) []FrameChannelSnapshot {
	current := map[FrameRxID]bool{}
	for _, entry := range channels {
		current[entry.Rx] = true
	}
	closures := map[FrameRxID]FrameChannelSnapshot{}
	var order []FrameRxID
	for _, event := range unread {
		var entries []FrameChannelSnapshot
		switch event.Kind {
		case "snapshot":
			entries = event.Channels
		case "state":
			entries = []FrameChannelSnapshot{{Rx: event.Rx, Sequence: event.Sequence, Channel: event.Channel}}
		}
		for _, entry := range entries {
			if entry.Channel.State != "closed" || current[entry.Rx] {
				continue
			}
			known, ok := closures[entry.Rx]
			if !ok {
				order = append(order, entry.Rx)
			}
			if !ok || known.Sequence < entry.Sequence {
				closures[entry.Rx] = entry
			}
		}
	}
	forgotten := make([]FrameChannelSnapshot, 0, len(order))
	for _, rx := range order {
		forgotten = append(forgotten, closures[rx])
	}
	sort.SliceStable(forgotten, func(i, j int) bool { return forgotten[i].Sequence < forgotten[j].Sequence })
	result := append([]FrameChannelSnapshot{}, channels...)
	return append(result, forgotten[max(0, len(forgotten)-maxClosed):]...)
}

const (
	unavailableShared  = "desktop-shared-texture-unavailable"
	unavailableClaimed = "desktop-shared-texture-claimed"
)

type subscriber struct {
	events []FrameForwardingEvent
	wake   chan struct{}
	ended  bool
}

func (s *subscriber) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// FrameForwarding is the channels for every consumer of this Host, plus the
// Remote the renderer uses to drive them.
type FrameForwarding struct {
	ctx    cordis.Context
	config Config

	mu sync.Mutex
	// forwarder is the forwarder over the claimed Desktop shared textures;
	// nil while frame forwarding holds no claim.
	forwarder forwarderAPI
	// unavailable is why no forwarder exists: Desktop provides no shared
	// textures, or another consumer holds their claim.
	unavailable string
	// owners dispose the effects that bind each open channel to the scope
	// that opened it.
	owners     map[FrameRxID]func() error
	subscriber *subscriber
}

var _ FrameForwardingService = (*FrameForwarding)(nil)

// NewFrameForwarding builds the service over ctx (the Host scope; Desktop's
// `sharedTexture` service is claimed whenever it is provided).
func NewFrameForwarding(ctx cordis.Context, config Config) (*FrameForwarding, error) {
	service := &FrameForwarding{ctx: ctx, config: config, unavailable: unavailableShared, owners: map[FrameRxID]func() error{}}
	// Physical memory is read only when a forwarder opens its first channel,
	// so a Host that never loads the receiver never reads it. A budget above
	// physical memory is reduced with a warning.
	maxBytes := func() int64 {
		physical := physicalMemory()
		bytes := WindowBudget(config.MaxBytes, physical)
		if !config.MaxBytes.Auto && bytes < config.MaxBytes.Bytes {
			ctx.Logger().Warn(fmt.Sprintf("Frame forwarding maxBytes %d exceeds the %d bytes of physical memory; the window budget is %d bytes.",
				config.MaxBytes.Bytes, physical, bytes), nil)
		}
		return bytes
	}
	// The Desktop Host provides shared textures after the profile loads.
	// Frame forwarding holds their only claim while both are loaded and
	// closes every channel before releasing it.
	if _, err := ctx.Inject([]string{sharedtexture.ServiceName, sharedtexture.DesktopFrameReceiverServiceName}, func(scope cordis.Context) error {
		_, err := scope.EffectAsyncLabeled("frame-forwarding: shared-texture claim", func() cordis.AsyncEffect {
			texture, _ := cordis.Get(scope, sharedtexture.Key)
			receiver, _ := cordis.Get(scope, sharedtexture.DesktopFrameReceiverKey)
			claim, err := texture.Claim(scope)
			if err != nil {
				ctx.Logger().Warn(err.Error(), nil)
				service.setUnavailable(unavailableClaimed)
				return cordis.AsyncEffect{func(context.Context) error {
					service.setUnavailable(unavailableShared)
					return nil
				}}
			}
			path := ""
			if receiver != nil {
				path = receiver.Path
			}
			var forwarder forwarderAPI
			forwarder = newForwarder(claim, func() (FrameForwardingBindings, error) { return loadBindings(path) }, FrameForwardingLimits{
				MaxFrames: config.MaxFrames, MaxBytes: maxBytes, RequestTimeoutMs: config.RequestTimeoutMs,
				MaxPendingRequests: config.MaxPendingRequests,
			}, FrameForwarderListeners{
				Event: func(event FrameForwardingEvent) {
					service.publish(event, forwarder)
					if event.Kind == "state" && event.Channel.State == "closed" {
						service.disown(event.Rx)
					}
				},
				Warn: func(message string) { ctx.Logger().Warn(message, nil) },
			})
			service.mu.Lock()
			service.forwarder = forwarder
			service.mu.Unlock()
			return cordis.AsyncEffect{func(context.Context) error {
				service.mu.Lock()
				service.forwarder = nil
				owners := make([]func() error, 0, len(service.owners))
				for _, dispose := range service.owners {
					owners = append(owners, dispose)
				}
				service.mu.Unlock()
				// Every channel closes with the claim, so the scopes that
				// opened them stop tracking them.
				for _, dispose := range owners {
					go func() { _ = dispose() }()
				}
				if err := forwarder.CloseAll(); err != nil {
					ctx.Logger().Warn(err.Error(), nil)
				}
				claim.Release()
				return nil
			}}
		})
		return err
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{service.endSubscriber} }); err != nil {
		return nil, err
	}
	return service, nil
}

func (s *FrameForwarding) setUnavailable(reason string) {
	s.mu.Lock()
	s.unavailable = reason
	s.mu.Unlock()
}

func (s *FrameForwarding) current() forwarderAPI {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forwarder
}

func (s *FrameForwarding) missingReceiver() bool {
	_, texture := cordis.Get(s.ctx, sharedtexture.Key)
	_, receiver := cordis.Get(s.ctx, sharedtexture.DesktopFrameReceiverKey)
	return texture && !receiver
}

func (s *FrameForwarding) frames() (forwarderAPI, error) {
	s.mu.Lock()
	forwarder, unavailable := s.forwarder, s.unavailable
	s.mu.Unlock()
	if forwarder != nil {
		return forwarder, nil
	}
	if s.missingReceiver() {
		return nil, errors.New("Desktop frame receiver is unavailable.")
	}
	if unavailable == unavailableClaimed {
		return nil, errors.New("Desktop shared textures are claimed by another consumer.")
	}
	return nil, errors.New("Desktop shared textures are unavailable.")
}

// publish queues one event for the current renderer. A queued state is
// superseded by a newer state of its channel, so the queue keeps the latest
// state per channel. Beyond the limit the unread events become one snapshot
// of every channel, which keeps each channel's latest state and drops unread
// frame errors; at most the newest `maxQueuedEvents` closures of forgotten
// channels move into it. The first snapshot never waits here: the stream
// takes it on its first read.
func (s *FrameForwarding) publish(event FrameForwardingEvent, forwarder forwarderAPI) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subscriber := s.subscriber
	if subscriber == nil || subscriber.ended {
		return
	}
	if event.Kind == "state" {
		for index, queued := range subscriber.events {
			if queued.Kind == "state" && queued.Rx == event.Rx {
				subscriber.events = append(subscriber.events[:index:index], subscriber.events[index+1:]...)
				break
			}
		}
	}
	limit := s.config.MaxQueuedEvents
	if len(subscriber.events) >= limit {
		subscriber.events = []FrameForwardingEvent{{Kind: "snapshot", Channels: compact(subscriber.events, forwarder.Snapshot(), limit)}}
	} else {
		subscriber.events = append(subscriber.events, event)
	}
	subscriber.signal()
}

// disown releases the scope that opened a channel the forwarder closed
// itself, after a lost frame or a failed receiver.
func (s *FrameForwarding) disown(rx FrameRxID) {
	s.mu.Lock()
	owner := s.owners[rx]
	s.mu.Unlock()
	if owner == nil {
		return
	}
	// The forwarder reports the teardown failure of a channel it closed
	// itself.
	go func() { _ = owner() }()
}

func (s *FrameForwarding) endSubscriber() {
	s.mu.Lock()
	subscriber := s.subscriber
	s.subscriber = nil
	if subscriber != nil {
		subscriber.ended = true
		subscriber.signal()
	}
	s.mu.Unlock()
}

// Capabilities probes native frame support.
func (s *FrameForwarding) Capabilities(ctx context.Context) (FrameForwardingCapabilities, error) {
	s.mu.Lock()
	forwarder, unavailable := s.forwarder, s.unavailable
	s.mu.Unlock()
	if forwarder == nil {
		if s.missingReceiver() {
			unavailable = "receiver-unavailable"
		}
		return FrameForwardingCapabilities{Supported: false, Reason: unavailable}, nil
	}
	return forwarder.Capabilities(ctx)
}

// Channel opens a channel; disposing scope (the consumer's scope, DSH: the
// scope that read this service) closes it.
func (s *FrameForwarding) Channel(ctx context.Context, scope cordis.Context) (FrameChannel, error) {
	forwarder, err := s.frames()
	if err != nil {
		return FrameChannel{}, err
	}
	channel, err := forwarder.Channel(ctx)
	if err != nil {
		return FrameChannel{}, err
	}
	rx := channel.Rx
	disposer, err := scope.EffectAsyncLabeled("frameForwarding.channel()", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			s.mu.Lock()
			delete(s.owners, rx)
			current := s.forwarder
			s.mu.Unlock()
			if current == nil {
				return nil
			}
			return current.Close(rx)
		}}
	})
	if err != nil {
		_ = forwarder.Close(rx)
		return FrameChannel{}, err
	}
	s.mu.Lock()
	s.owners[rx] = func() error { return disposer.DisposeAsync(context.Background()) }
	s.mu.Unlock()
	return channel, nil
}

// IsOpen reports whether a channel still serves producers and its renderer.
func (s *FrameForwarding) IsOpen(rx FrameRxID) bool {
	forwarder := s.current()
	return forwarder != nil && forwarder.IsOpen(rx)
}

// Close closes a channel permanently, ending its binding to the scope that
// opened it.
func (s *FrameForwarding) Close(rx FrameRxID) error {
	s.mu.Lock()
	owner := s.owners[rx]
	forwarder := s.forwarder
	s.mu.Unlock()
	if owner != nil {
		return owner()
	}
	if forwarder != nil {
		return forwarder.Close(rx)
	}
	return nil
}

// Viewport keeps the renderer's physical viewport for a channel and applies it
// to the channel's producer connection; if submitted before the producer
// connects, it is applied on connection before its frames are delivered
// (Remote `frameForwarding/viewport`).
func (s *FrameForwarding) Viewport(rx FrameRxID, viewport FrameForwardingViewport) (FrameViewportResult, error) {
	forwarder, err := s.frames()
	if err != nil {
		return FrameViewportResult{}, err
	}
	return forwarder.SetViewport(rx, viewport)
}

// Events delivers channel states and frame errors to the current renderer,
// starting with a snapshot of every channel; each subscription replaces the
// previous one (Remote `frameForwarding/events`). It returns on replacement,
// cancellation, or disposal.
func (s *FrameForwarding) Events(signal context.Context, yield func(FrameForwardingEvent) error) error {
	s.endSubscriber()
	var channels []FrameChannelSnapshot
	if forwarder := s.current(); forwarder != nil {
		channels = forwarder.Snapshot()
	}
	subscriber := &subscriber{events: []FrameForwardingEvent{{Kind: "snapshot", Channels: channels}}, wake: make(chan struct{}, 1)}
	s.mu.Lock()
	s.subscriber = subscriber
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.subscriber == subscriber {
			s.subscriber = nil
		}
		s.mu.Unlock()
	}()
	for {
		s.mu.Lock()
		if signal.Err() != nil || subscriber.ended {
			s.mu.Unlock()
			return nil
		}
		if len(subscriber.events) > 0 {
			next := subscriber.events[0]
			subscriber.events = subscriber.events[1:]
			s.mu.Unlock()
			if err := yield(next); err != nil {
				return err
			}
			continue
		}
		s.mu.Unlock()
		select {
		case <-signal.Done():
		case <-subscriber.wake:
		}
	}
}

type viewportArgs struct {
	Rx       FrameRxID               `remote:"rx"`
	Viewport FrameForwardingViewport `remote:"viewport"`
}

// Plugin is the Loader entry `@deepseek-ai/dsh-frame-forwarding`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides `frameForwarding` and registers its Remote methods.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ResolveConfig(value)
	if err != nil {
		return err
	}
	service, err := NewFrameForwarding(ctx, config)
	if err != nil {
		return err
	}
	if _, err := cordis.Provide(ctx, Key, FrameForwardingService(service)); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, frameForwardingMethods...)
	return err
}

// frameForwardingOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func frameForwardingOf(inv *gateway.Invocation) *FrameForwarding {
	return gateway.MustReceiver[*FrameForwarding](inv)
}

// frameForwardingMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var frameForwardingMethods = []gateway.Method{
	gateway.Unary(ServiceName, "viewport", func(inv *gateway.Invocation, a viewportArgs) (FrameViewportResult, error) {
		return frameForwardingOf(inv).Viewport(a.Rx, a.Viewport)
	}, gateway.WithService(ServiceName)),
	gateway.Stream(ServiceName, "events", func(inv *gateway.Invocation, _ struct{}, yield func(FrameForwardingEvent) error) error {
		return frameForwardingOf(inv).Events(inv.Signal, yield)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, frameForwardingMethods...) }
