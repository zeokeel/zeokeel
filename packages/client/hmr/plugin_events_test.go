// Port of DSH packages/client/hmr/tests/plugin-events.host.spec.ts.

package hmr

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	modules "github.com/zeokeel/zeokeel/packages/client/modules"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func graph(rev string, config ...string) modules.WebBootGraph {
	value := "configured"
	if len(config) > 0 {
		value = config[0]
	}
	return modules.WebBootGraph{Rev: rev, Entries: []modules.WebBootEntry{{ID: "a", URL: "a.js", Rev: rev, Config: modules.SyncedConfigValues{{Key: "value", Value: value}}}}, Batches: []modules.WebBootBatch{}}
}

// fakeSource is the structural fake: the service reads only these members.
type fakeSource struct {
	mu       sync.Mutex
	current  modules.WebBootGraph
	graphs   map[int]func()
	rebuilts map[int]func(string, string)
	seq      int
}

func newFakeSource() *fakeSource {
	return &fakeSource{current: graph("g1"), graphs: map[int]func(){}, rebuilts: map[int]func(string, string){}}
}

func (f *fakeSource) GraphFor(principal *webserver.Principal) modules.WebBootGraph {
	f.mu.Lock()
	defer f.mu.Unlock()
	if principal == nil || principal.Kind == webserver.PrincipalOwner {
		return f.current
	}
	return graph(f.current.Rev, "default")
}

func (f *fakeSource) OnGraphChanged(listener func()) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	key := f.seq
	f.graphs[key] = listener
	return func() { f.mu.Lock(); delete(f.graphs, key); f.mu.Unlock() }
}

func (f *fakeSource) OnRebuilt(listener func(string, string)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	key := f.seq
	f.rebuilts[key] = listener
	return func() { f.mu.Lock(); delete(f.rebuilts, key); f.mu.Unlock() }
}

func (f *fakeSource) setGraph(next modules.WebBootGraph) {
	f.mu.Lock()
	f.current = next
	var listeners []func()
	for _, l := range f.graphs {
		listeners = append(listeners, l)
	}
	f.mu.Unlock()
	for _, l := range listeners {
		l()
	}
}

func (f *fakeSource) rebuilt(id, rev string) {
	f.mu.Lock()
	var listeners []func(string, string)
	for _, l := range f.rebuilts {
		listeners = append(listeners, l)
	}
	f.mu.Unlock()
	for _, l := range listeners {
		l(id, rev)
	}
}

func (f *fakeSource) listeners() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.graphs) + len(f.rebuilts)
}

type harness struct {
	root    cordis.Context
	fiber   *cordis.Fiber
	source  *fakeSource
	service *PluginEvents
}

func setup(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(registry.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	source := newFakeSource()
	fiber, err := root.Plugin(&pluginEventsPlugin{source: source}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, ok := root.Get(PluginEventsKey)
	if !ok {
		t.Fatal("pluginEvents is not provided")
	}
	return &harness{root: root, fiber: fiber, source: source, service: service}
}

// stream runs Follow on a goroutine and exposes its frames on a channel.
type stream struct {
	frames chan PluginsEventFrame
	done   chan error
}

func (h *harness) follow(ctx context.Context, principal *webserver.Principal) *stream {
	s := &stream{frames: make(chan PluginsEventFrame), done: make(chan error, 1)}
	go func() {
		s.done <- h.service.Follow(ctx, principal, func(frame PluginsEventFrame) error {
			select {
			case s.frames <- frame:
				return nil
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		})
	}()
	return s
}

func (s *stream) take(t *testing.T, count int) []PluginsEventFrame {
	t.Helper()
	var frames []PluginsEventFrame
	for range count {
		select {
		case frame := <-s.frames:
			frames = append(frames, frame)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out after %d frames", len(frames))
		}
	}
	return frames
}

func (s *stream) ended(t *testing.T) error {
	t.Helper()
	select {
	case err := <-s.done:
		return err
	case frame := <-s.frames:
		t.Fatalf("unexpected frame %+v", frame)
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end")
	}
	return nil
}

func wire(t *testing.T, frames []PluginsEventFrame) string {
	t.Helper()
	data, err := json.Marshal(frames)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func expectFrames(t *testing.T, got []PluginsEventFrame, want ...PluginsEventFrame) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frames\n got %s\nwant %s", wire(t, got), wire(t, want))
	}
}

func TestBaselineThenGraphAndRebuiltIncrementsInOrder(t *testing.T) {
	h := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := h.follow(ctx, nil)
	expectFrames(t, s.take(t, 1), PluginsEventFrame{Type: FrameBaseline, Graph: graph("g1")})
	h.source.setGraph(graph("g2"))
	h.source.rebuilt("a", "r2")
	expectFrames(t, s.take(t, 2),
		PluginsEventFrame{Type: FrameGraph, Graph: graph("g2")},
		PluginsEventFrame{Type: FrameRebuilt, ID: "a", Rev: "r2"})
	cancel()
	if err := s.ended(t); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestEndsOpenStreamsAndReleasesListenersWhenUnloaded(t *testing.T) {
	h := setup(t)
	s := h.follow(context.Background(), nil)
	s.take(t, 1)
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := s.ended(t); err != nil {
		t.Fatalf("ended with %v", err)
	}
	if n := h.source.listeners(); n != 0 {
		t.Fatalf("%d listeners remain", n)
	}
}

func TestRejectsAFollowWhoseSignalIsAlreadyAborted(t *testing.T) {
	h := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := h.service.Follow(ctx, nil, func(PluginsEventFrame) error { t.Fatal("yielded"); return nil })
	if err == nil {
		t.Fatal("an aborted follow must fail")
	}
}

func TestNonOwnerReceivesSchemaDefaultsWhileOwnerReceivesConfiguredValues(t *testing.T) {
	h := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := h.follow(ctx, nil)
	viewer := h.follow(ctx, &webserver.Principal{Kind: "viewer"})
	expectFrames(t, owner.take(t, 1), PluginsEventFrame{Type: FrameBaseline, Graph: graph("g1")})
	expectFrames(t, viewer.take(t, 1), PluginsEventFrame{Type: FrameBaseline, Graph: graph("g1", "default")})
	h.source.setGraph(graph("g2"))
	h.source.rebuilt("a", "r2")
	expectFrames(t, owner.take(t, 2), PluginsEventFrame{Type: FrameGraph, Graph: graph("g2")}, PluginsEventFrame{Type: FrameRebuilt, ID: "a", Rev: "r2"})
	expectFrames(t, viewer.take(t, 2), PluginsEventFrame{Type: FrameGraph, Graph: graph("g2", "default")}, PluginsEventFrame{Type: FrameRebuilt, ID: "a", Rev: "r2"})
}

func TestFrameWireShape(t *testing.T) {
	got := wire(t, []PluginsEventFrame{
		{Type: FrameBaseline, Graph: graph("g1")},
		{Type: FrameRebuilt, ID: "a", Rev: "r2"},
	})
	want := `[{"type":"baseline","graph":{"rev":"g1","entries":[{"id":"a","url":"a.js","rev":"g1","config":{"value":"configured"}}],"batches":[]}},{"type":"rebuilt","id":"a","rev":"r2"}]`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func TestConfigSchemaShape(t *testing.T) {
	expectSchemaJSON(t, Config, configJSON)
	if _, err := Config.Validate(map[string]any{"pollIntervalMs": 0.5}); err == nil {
		t.Fatal("a fractional interval must be rejected")
	}
	for _, invalid := range []any{0, -1, 0.25} {
		if _, err := Config.Validate(map[string]any{"pollIntervalMs": invalid}); err == nil {
			t.Fatalf("%v: a non-positive or fractional interval must be rejected", invalid)
		}
	}
	// `.default(500)` fills an omitted field, as DSH's schema does; Go models
	// the field with the same step/min/default so the Loader resolves it.
	defaulted, err := Config.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var options Options
	if err := schemastery.Decode(defaulted, &options); err != nil || options.PollIntervalMs != 500 {
		t.Fatalf("%+v %v", options, err)
	}
}

// configJSON is DSH `Config.toJSON()` from the published schemastery build.
const configJSON = `{"uid":4,"refs":{"3":{"type":"number","meta":{"step":1,"min":1,"default":500}},"4":{"type":"object","meta":{"default":{}},"dict":{"pollIntervalMs":3}}}}`
