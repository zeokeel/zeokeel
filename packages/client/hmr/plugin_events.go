// Port of DSH packages/client/hmr/src/plugin-events.ts.
//
// Host `pluginEvents` Remote service: an authenticated baseline-and-increment
// stream of graph and rebuild changes.

package hmr

import (
	"context"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	modules "github.com/zeokeel/zeokeel/packages/client/modules"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/util/deque"
)

// PluginEventsServiceName is the Cordis service and Remote namespace.
const PluginEventsServiceName = "pluginEvents"

// PluginEventsKey is the `pluginEvents` service key.
var PluginEventsKey = cordis.NewServiceKey[*PluginEvents](PluginEventsServiceName)

// GraphSource is the slice of `clientModules` the service reads
// (*modules.ClientModuleRegistry implements it).
type GraphSource interface {
	GraphFor(principal *webserver.Principal) modules.WebBootGraph
	OnGraphChanged(listener func()) func()
	OnRebuilt(listener func(id, rev string)) func()
}

var _ GraphSource = (*modules.ClientModuleRegistry)(nil)

// follower holds the ordered increments of one stream generation; closing
// wakes the waiting reader.
type follower struct {
	principal *webserver.Principal

	mu     sync.Mutex
	frames *deque.Deque[PluginsEventFrame]
	wake   chan struct{}
	closed bool
}

func newFollower(principal *webserver.Principal) *follower {
	return &follower{principal: principal, frames: deque.New[PluginsEventFrame](), wake: make(chan struct{}, 1)}
}

func (f *follower) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *follower) push(frame PluginsEventFrame) {
	f.mu.Lock()
	f.frames.PushBack(frame)
	f.mu.Unlock()
	f.signal()
}

func (f *follower) close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.signal()
}

// take returns the oldest queued increment, if any, and whether the follower is closed.
func (f *follower) take() (PluginsEventFrame, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	frame, ok := f.frames.PopFront()
	return frame, ok, f.closed
}

// PluginEvents streams start from the current graph; listeners attach before
// the baseline is read. Every Peer the Remote access policies admit may
// follow; each frame carries the graph as that Peer may see it, so only the
// owner receives configured synced values and every other Peer receives
// schema defaults.
type PluginEvents struct {
	source GraphSource

	mu        sync.Mutex
	followers map[*follower]struct{}
}

// pluginEventsPlugin mounts the service (DSH `ctx.plugin(PluginEvents)`).
type pluginEventsPlugin struct{ source GraphSource }

func (*pluginEventsPlugin) Name() string { return "PluginEvents" }

// Activate provides `pluginEvents`, subscribes to the graph, and registers the Remote method.
func (p *pluginEventsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := mountPluginEvents(ctx, p.source)
	return err
}

func mountPluginEvents(ctx cordis.Context, source GraphSource) (*PluginEvents, error) {
	service := &PluginEvents{source: source, followers: map[*follower]struct{}{}}
	if _, err := ctx.EffectLabeled("client-hmr: plugin event followers", func() cordis.Effect {
		offGraph := source.OnGraphChanged(service.publishGraph)
		offRebuilt := source.OnRebuilt(func(id, rev string) {
			service.publish(PluginsEventFrame{Type: FrameRebuilt, ID: id, Rev: rev})
		})
		return cordis.Effect{cordis.CleanupOf(func() {
			offGraph()
			offRebuilt()
			service.mu.Lock()
			followers := service.followers
			service.followers = map[*follower]struct{}{}
			service.mu.Unlock()
			for f := range followers {
				f.close()
			}
		})}
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Provide(PluginEventsKey, service); err != nil {
		return nil, err
	}
	if _, err := gateway.Register(ctx, pluginEventsMethods...); err != nil {
		return nil, err
	}
	return service, nil
}

// principalOf is DSH `principalOf(ctx.invocation)`: the calling Peer's principal.
func principalOf(inv *gateway.Invocation) *webserver.Principal {
	if inv == nil || inv.Peer == nil {
		return nil
	}
	principal := inv.Peer.Principal()
	return &principal
}

// Follow follows Web client graph and rebuild changes; every generation
// starts with a complete baseline. It yields the baseline followed by
// ordered increments; the stream ends when the service unloads. A nil
// principal is the owner.
func (s *PluginEvents) Follow(signal context.Context, principal *webserver.Principal, yield func(PluginsEventFrame) error) error {
	if err := signal.Err(); err != nil {
		return context.Cause(signal)
	}
	f := newFollower(principal)
	s.mu.Lock()
	s.followers[f] = struct{}{}
	s.mu.Unlock()
	stop := context.AfterFunc(signal, f.close)
	defer func() {
		stop()
		s.mu.Lock()
		delete(s.followers, f)
		s.mu.Unlock()
		f.close()
	}()
	if err := yield(PluginsEventFrame{Type: FrameBaseline, Graph: s.source.GraphFor(principal)}); err != nil {
		return err
	}
	for {
		frame, ok, closed := f.take()
		if ok {
			if err := yield(frame); err != nil {
				return err
			}
			continue
		}
		if closed {
			return nil
		}
		<-f.wake
	}
}

func (s *PluginEvents) snapshot() []*follower {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*follower, 0, len(s.followers))
	for f := range s.followers {
		list = append(list, f)
	}
	return list
}

func (s *PluginEvents) publish(frame PluginsEventFrame) {
	for _, f := range s.snapshot() {
		f.push(frame)
	}
}

func (s *PluginEvents) publishGraph() {
	for _, f := range s.snapshot() {
		f.push(PluginsEventFrame{Type: FrameGraph, Graph: s.source.GraphFor(f.principal)})
	}
}

// pluginEventsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func pluginEventsOf(inv *gateway.Invocation) *PluginEvents {
	return gateway.MustReceiver[*PluginEvents](inv)
}

// pluginEventsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var pluginEventsMethods = []gateway.Method{
	gateway.Stream(PluginEventsServiceName, "follow", func(inv *gateway.Invocation, _ struct{}, yield func(PluginsEventFrame) error) error {
		return pluginEventsOf(inv).Follow(inv.Signal, principalOf(inv), yield)
	}, gateway.WithService(PluginEventsServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, pluginEventsMethods...) }
