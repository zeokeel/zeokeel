// Port of DSH packages/jobs/jobs-local/tests/ring.spec.ts, pump.spec.ts and
// events.spec.ts.

package jobslocal

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

func deepEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestRingOffsetsAndEmptyChunks(t *testing.T) {
	ring := &OutputRing{}
	if ring.Append("", jobs.JobAppendOptions{}, 1024) {
		t.Fatal("empty append changed the ring")
	}
	ring.Append("héllo", jobs.JobAppendOptions{Channel: "stdout"}, 1024)
	ring.Append("wörld", jobs.JobAppendOptions{Channel: "stderr", GapBefore: true}, 1024)
	if ring.Total != 12 || ring.Earliest != 0 || ring.RetainedBytes != 12 {
		t.Fatalf("%+v", ring)
	}
	deepEqual(t, ring.ReadFrom(0), jobs.JobOutputRead{Chunks: []jobs.JobChunk{
		{At: 0, Text: "héllo", Channel: "stdout"},
		{At: 6, Text: "wörld", Channel: "stderr", GapBefore: true},
	}, Next: 12})
}

func TestRingForeignOffset(t *testing.T) {
	ring := &OutputRing{}
	ring.Append("abc", jobs.JobAppendOptions{}, 1024)
	ring.Append("def", jobs.JobAppendOptions{}, 1024)
	deepEqual(t, ring.ReadFrom(4).Chunks, []jobs.JobChunk{{At: 3, Text: "def"}})
	deepEqual(t, ring.ReadFrom(6), jobs.JobOutputRead{Chunks: []jobs.JobChunk{}, Next: 6})
}

func TestRingTrimsWholeHeadChunks(t *testing.T) {
	ring := &OutputRing{}
	ring.Append("aaaa", jobs.JobAppendOptions{}, 8)
	ring.Append("bbbb", jobs.JobAppendOptions{}, 8)
	ring.Append("cc", jobs.JobAppendOptions{}, 8)
	if ring.Earliest != 4 || ring.RetainedBytes != 6 {
		t.Fatalf("%+v", ring)
	}
	deepEqual(t, ring.ReadFrom(0), jobs.JobOutputRead{Chunks: []jobs.JobChunk{{At: 4, Text: "bbbb"}, {At: 8, Text: "cc"}}, Next: 10, Lossy: true})
	if ring.ReadFrom(4).Lossy {
		t.Fatal("lossy from earliest")
	}
}

func TestRingOversizedChunkKeepsUTF8SafeTail(t *testing.T) {
	ring := &OutputRing{}
	ring.Append("ééé", jobs.JobAppendOptions{}, 3)
	if ring.RetainedBytes != 2 || ring.Earliest != 4 {
		t.Fatalf("%+v", ring)
	}
	deepEqual(t, ring.ReadFrom(0), jobs.JobOutputRead{Chunks: []jobs.JobChunk{{At: 4, Text: "é", GapBefore: true}}, Next: 6, Lossy: true})
}

func TestRingRetrim(t *testing.T) {
	ring := &OutputRing{}
	ring.Append("12345678", jobs.JobAppendOptions{}, 64)
	ring.Append("abcdefgh", jobs.JobAppendOptions{}, 64)
	ring.Trim(8)
	if ring.Total != 16 || ring.Earliest != 8 {
		t.Fatalf("%+v", ring)
	}
	deepEqual(t, ring.ReadFrom(8), jobs.JobOutputRead{Chunks: []jobs.JobChunk{{At: 8, Text: "abcdefgh"}}, Next: 16})
	empty := &OutputRing{}
	empty.Trim(1)
	if empty.Earliest != 0 {
		t.Fatal(empty.Earliest)
	}
}

type appendRecord struct {
	text    string
	options jobs.JobAppendOptions
}

type spillRecord struct {
	index int
	path  string
}

type recorder struct {
	mu      sync.Mutex
	appends []appendRecord
	spills  []spillRecord
}

func (r *recorder) sink() PumpSink {
	return PumpSink{
		Append: func(text string, options jobs.JobAppendOptions) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.appends = append(r.appends, appendRecord{text, options})
		},
		Spill: func(index int, path string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.spills = append(r.spills, spillRecord{index, path})
		},
	}
}

type scriptedRead struct {
	text      string
	lossy     bool
	spillPath string
}

type scripted struct {
	mu      sync.Mutex
	reads   []scriptedRead
	offsets []int64
	offset  int64
}

func (s *scripted) source(channel jobs.JobChannel) jobs.JobOutputSource {
	return jobs.JobOutputSource{Channel: channel, Read: func(from int64) jobs.JobSourceRead {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.offsets = append(s.offsets, from)
		var next scriptedRead
		if len(s.reads) > 0 {
			next, s.reads = s.reads[0], s.reads[1:]
		}
		s.offset += int64(len(next.text))
		return jobs.JobSourceRead{Text: next.text, NextOffset: s.offset, Lossy: next.lossy, SpillPath: next.spillPath}
	}}
}

func closed() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func TestPumpCopiesDeltasAtCadence(t *testing.T) {
	rec := &recorder{}
	until := make(chan struct{})
	out := &scripted{reads: []scriptedRead{{text: "a"}, {text: "bc"}}}
	errs := &scripted{reads: []scriptedRead{{text: ""}, {text: "E"}}}
	pump, err := StartPump([]jobs.JobOutputSource{out.source("stdout"), errs.source("stderr")}, rec.sink(), 20, until)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	close(until)
	<-pump.Done
	deepEqual(t, rec.appends, []appendRecord{
		{"a", jobs.JobAppendOptions{Channel: "stdout"}},
		{"bc", jobs.JobAppendOptions{Channel: "stdout"}},
		{"E", jobs.JobAppendOptions{Channel: "stderr"}},
	})
	// Every read resumed from the previous nextOffset.
	if out.offsets[0] != 0 || out.offsets[1] != 1 || out.offsets[len(out.offsets)-1] != 3 {
		t.Fatal(out.offsets)
	}
}

func TestPumpLossyReadIsAGap(t *testing.T) {
	rec := &recorder{}
	src := &scripted{reads: []scriptedRead{{text: "tail", lossy: true}}}
	pump, _ := StartPump([]jobs.JobOutputSource{src.source("")}, rec.sink(), 1, closed())
	<-pump.Done
	deepEqual(t, rec.appends, []appendRecord{{"tail", jobs.JobAppendOptions{GapBefore: true}}})
}

func TestPumpReportsSpillOnEveryRead(t *testing.T) {
	rec := &recorder{}
	until := make(chan struct{})
	out := &scripted{reads: []scriptedRead{{text: "tail", lossy: true, spillPath: "/spill/out.log"}, {text: "more", spillPath: "/spill/out.log"}, {text: ""}}}
	errs := &scripted{reads: []scriptedRead{{text: ""}, {text: "E", spillPath: "/spill/err.log"}}}
	pump, _ := StartPump([]jobs.JobOutputSource{out.source("stdout"), errs.source("stderr")}, rec.sink(), 1000, until)
	// One round has run synchronously; the next two rounds: wake with until.
	close(until)
	<-pump.Done
	deepEqual(t, rec.spills, []spillRecord{{0, "/spill/out.log"}, {1, ""}, {0, "/spill/out.log"}, {1, "/spill/err.log"}})
	deepEqual(t, rec.appends, []appendRecord{
		{"tail", jobs.JobAppendOptions{Channel: "stdout", GapBefore: true}},
		{"more", jobs.JobAppendOptions{Channel: "stdout"}},
		{"E", jobs.JobAppendOptions{Channel: "stderr"}},
	})
}

func TestPumpDrainsAfterSettlement(t *testing.T) {
	rec := &recorder{}
	src := &scripted{reads: []scriptedRead{{text: ""}, {text: "last"}}}
	pump, _ := StartPump([]jobs.JobOutputSource{src.source("")}, rec.sink(), 1000, closed())
	<-pump.Done
	deepEqual(t, rec.appends, []appendRecord{{"last", jobs.JobAppendOptions{}}})
}

func TestPumpRejectsNonPositiveInterval(t *testing.T) {
	_, err := StartPump(nil, (&recorder{}).sink(), 0, closed())
	if err == nil || !strings.Contains(err.Error(), "invalid pump pollMs") {
		t.Fatal(err)
	}
}

type noopPlugin struct{}

func (noopPlugin) Name() string                                { return "noop" }
func (noopPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

func childCtx(t *testing.T, ctx cordis.Context) (cordis.Context, *cordis.Fiber) {
	t.Helper()
	fiber, err := ctx.Plugin(noopPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := fiber.Context()
	return child, fiber
}

// agentIn builds a stub agent whose context is parented to presetScope.
func agentIn(t *testing.T, ctx cordis.Context, id string, presetScope scope.ScopeKey) (*agenttest.Stub, *cordis.Fiber) {
	t.Helper()
	agentCtx, fiber := childCtx(t, ctx)
	if presetScope != nil {
		key := new(struct{ _ byte })
		created, err := scope.CreateScope(agentCtx, key, &scope.CreateScopeOptions{Parent: presetScope})
		if err != nil {
			t.Fatal(err)
		}
		agentCtx = created.Ctx
	}
	return agenttest.New(agentCtx, id, ""), fiber
}

func ownerView(owner coreagent.Agent) *jobs.JobView {
	view := &jobs.JobView{ID: "bash-1", Kind: "bash", Label: "x", Status: jobs.StatusRunning}
	if owner != nil {
		id := owner.ID()
		view.Owner = &id
	}
	return view
}

func ownerOf(event jobs.JobEvent) string {
	var owner *session.SessionID
	if event.Type == jobs.EventOutput {
		owner = event.Owner
	} else {
		owner = event.Job.Owner
	}
	if owner == nil {
		return "undefined"
	}
	return string(*owner)
}

func newBench(t *testing.T) (cordis.Context, *JobEventHub, *[]string) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	layers, err := scope.NewScopedLayers(newJobLayer, nil)
	if err != nil {
		t.Fatal(err)
	}
	var warnings []string
	return ctx, NewJobEventHub(layers, func(message string) { warnings = append(warnings, message) }), &warnings
}

func TestHubDeliversByOwner(t *testing.T) {
	ctx, hub, _ := newBench(t)
	alice, _ := agentIn(t, ctx, "alice", nil)
	bob, _ := agentIn(t, ctx, "bob", nil)
	var seen []string
	aliceID := alice.ID()
	hub.Subscribe(ctx, jobs.JobEventFilter{Owner: &aliceID}, func(event jobs.JobEvent) { seen = append(seen, ownerOf(event)) })
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(alice)}, alice)
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(bob)}, bob)
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(nil)}, nil)
	bobID := bob.ID()
	hub.Emit(jobs.JobEvent{Type: jobs.EventOutput, ID: "bash-1", Owner: &bobID, Total: 1}, bob)
	hub.Emit(jobs.JobEvent{Type: jobs.EventOutput, ID: "bash-1", Total: 1}, nil)
	deepEqual(t, seen, []string{"alice", "undefined", "undefined"})
}

func TestHubAllAndScope(t *testing.T) {
	ctx, hub, _ := newBench(t)
	mount, err := scope.CreateScope(ctx, new(struct{ _ byte }), nil)
	if err != nil {
		t.Fatal(err)
	}
	otherMount, _ := scope.CreateScope(ctx, new(struct{ _ byte }), nil)
	alice, _ := agentIn(t, ctx, "alice", scope.ScopeOf(mount.Ctx))
	bob, _ := agentIn(t, ctx, "bob", scope.ScopeOf(otherMount.Ctx))
	var all, scoped, unscoped []string
	hub.Subscribe(ctx, jobs.JobEventFilter{Owners: "all"}, func(e jobs.JobEvent) { all = append(all, ownerOf(e)) })
	pluginCtx, _ := childCtx(t, mount.Ctx)
	hub.Subscribe(pluginCtx, jobs.JobEventFilter{Owners: "scope"}, func(e jobs.JobEvent) { scoped = append(scoped, ownerOf(e)) })
	hub.Subscribe(ctx, jobs.JobEventFilter{Owners: "scope"}, func(e jobs.JobEvent) { unscoped = append(unscoped, ownerOf(e)) })
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(alice)}, alice)
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(bob)}, bob)
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(nil)}, nil)
	deepEqual(t, all, []string{"alice", "bob", "undefined"})
	deepEqual(t, scoped, []string{"alice"})
	deepEqual(t, unscoped, []string{"alice", "bob", "undefined"})
}

func TestHubContainsThrowingListener(t *testing.T) {
	ctx, hub, warnings := newBench(t)
	var seen int
	hub.Subscribe(ctx, jobs.JobEventFilter{Owners: "all"}, func(jobs.JobEvent) { panic(errors.New("listener boom")) })
	hub.Subscribe(ctx, jobs.JobEventFilter{Owners: "all"}, func(jobs.JobEvent) { seen++ })
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(nil)}, nil)
	if seen != 1 || len(*warnings) != 1 || !strings.Contains((*warnings)[0], "event listener threw on registered: Error: listener boom") {
		t.Fatal(seen, *warnings)
	}
}

func TestHubUnregistersThroughDisposerAndFiber(t *testing.T) {
	ctx, hub, _ := newBench(t)
	var seen []int
	detach := hub.Subscribe(ctx, jobs.JobEventFilter{Owners: "all"}, func(jobs.JobEvent) { seen = append(seen, 1) })
	pluginCtx, fiber := childCtx(t, ctx)
	hub.Subscribe(pluginCtx, jobs.JobEventFilter{Owners: "scope"}, func(jobs.JobEvent) { seen = append(seen, 2) })
	nobody := session.SessionID("nobody")
	hub.Subscribe(pluginCtx, jobs.JobEventFilter{Owner: &nobody}, func(jobs.JobEvent) { seen = append(seen, 3) })
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(nil)}, nil)
	deepEqual(t, seen, []int{1, 3, 2})
	detach()
	detach()
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(nil)}, nil)
	deepEqual(t, seen, []int{1, 3, 2, 3, 2})
	_ = fiber.Dispose()
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(nil)}, nil)
	deepEqual(t, seen, []int{1, 3, 2, 3, 2})
}

func TestHubScopedLayerLifetime(t *testing.T) {
	ctx, hub, _ := newBench(t)
	mount, _ := scope.CreateScope(ctx, new(struct{ _ byte }), nil)
	pluginCtx, fiber := childCtx(t, mount.Ctx)
	calls := 0
	hub.Subscribe(pluginCtx, jobs.JobEventFilter{Owners: "scope"}, func(jobs.JobEvent) { calls++ })
	alice, _ := agentIn(t, ctx, "alice", scope.ScopeOf(mount.Ctx))
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(alice)}, alice)
	_ = fiber.Dispose()
	hub.Emit(jobs.JobEvent{Type: jobs.EventRegistered, Job: ownerView(alice)}, alice)
	if calls != 1 || !(&JobLayer{}).IsEmpty() {
		t.Fatal(calls)
	}
	if _, ok := hub.layers.Peek(scope.ScopeOf(mount.Ctx)); ok {
		t.Fatal("empty scoped layer retained")
	}
}
