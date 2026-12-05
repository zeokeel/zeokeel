// Go-only test doubles for tests/host-session.host.spec.ts: a scripted Kit
// document (DSH `documentMock`), the `fs`, `frameForwarding` and `officeKit`
// doubles of DSH's `fixture`, and a manual clock standing in for vitest's fake
// timers and `performance.now()`.

package officeframeforwarding

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	officekit "github.com/zeokeel/zeokeel/packages/document/office-kit"
	frameforwarding "github.com/zeokeel/zeokeel/packages/experimental/frame-forwarding"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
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

func expectError(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), contains) {
		t.Fatalf("expected an error containing %q, got %v", contains, err)
	}
}

// queue is a FIFO of one-shot behaviours (vitest `mockImplementationOnce`).
type queue[F any] struct{ items []F }

func (q *queue[F]) push(item F) { q.items = append(q.items, item) }

func (q *queue[F]) next() (F, bool) {
	var zero F
	if len(q.items) == 0 {
		return zero, false
	}
	item := q.items[0]
	q.items = q.items[1:]
	return item, true
}

// order records the global invocation order (vitest `invocationCallOrder`).
type order struct {
	mu    sync.Mutex
	calls []string
}

func (o *order) add(call string) {
	o.mu.Lock()
	o.calls = append(o.calls, call)
	o.mu.Unlock()
}

// index is the position of the nth (0-based) occurrence of call, or -1.
func (o *order) index(call string, nth int) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	for position, recorded := range o.calls {
		if recorded == call {
			if nth == 0 {
				return position
			}
			nth--
		}
	}
	return -1
}

func (o *order) last(call string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	for position := len(o.calls) - 1; position >= 0; position-- {
		if o.calls[position] == call {
			return position
		}
	}
	return -1
}

var info = OfficeDocumentInfo{DocumentType: "text", RenderBackend: "ganesh", Width: 100, Height: 100, Part: 0,
	Rectangles: "0,0,100,100", Parts: []OfficePart{{Index: 0, Name: "Page"}}}

var slideInfo = func() OfficeDocumentInfo {
	value := info
	value.DocumentType = "presentation"
	value.Parts = []OfficePart{{Index: 0, Name: "First"}, {Index: 1, Name: "Second"}}
	return value
}()

type attachCall struct {
	tx      frameforwarding.FrameTx
	options SurfaceTransportOptions
}

type renderCall struct {
	area          RenderArea
	width, height int
}

type surfaceCall struct {
	area          RenderArea
	width, height int
	request       FrameRequest
}

type dispatchCall struct {
	command   string
	arguments map[string]UnoArgument
}

// fakeDocument is DSH's `documentMock`: every engine operation is recorded
// and may be scripted once.
type fakeDocument struct {
	name  string
	order *order
	close func() error

	mu        sync.Mutex
	initial   OfficeDocumentInfo
	current   OfficeDocumentInfo
	listeners map[int]func(EditorEvent)
	nextID    int

	attaches      []attachCall
	attachOnce    queue[func() error]
	detaches      int
	getInfos      int
	getInfoOnce   queue[func() (OfficeDocumentInfo, error)]
	parts         []int
	setPartOnce   queue[func() error]
	viewports     []EditorViewport
	values        int
	renders       []renderCall
	renderOnce    queue[func() (RenderedPixels, error)]
	surfaces      []surfaceCall
	surfaceOnce   queue[func() (SharedFrame, error)]
	presentations []PresentationControl
	presentOnce   queue[func() error]
	selections    []string
	dispatches    []dispatchCall
	inputs        []EditorInput
}

func (d *fakeDocument) record(call string) { d.order.add(d.name + "." + call) }

func (d *fakeDocument) Close() error { return d.close() }

func (d *fakeDocument) InitialInfo() OfficeDocumentInfo { return d.initial }

func (d *fakeDocument) OnEvent(listener func(EditorEvent)) func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := d.nextID
	d.nextID++
	d.listeners[id] = listener
	return func() {
		d.mu.Lock()
		delete(d.listeners, id)
		d.mu.Unlock()
	}
}

func (d *fakeDocument) emit(event EditorEvent) {
	d.mu.Lock()
	ids := make([]int, 0, len(d.listeners))
	for id := range d.listeners {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	listeners := make([]func(EditorEvent), 0, len(ids))
	for _, id := range ids {
		listeners = append(listeners, d.listeners[id])
	}
	d.mu.Unlock()
	for _, listener := range listeners {
		listener(event)
	}
}

func (d *fakeDocument) AttachSurfaceTransport(tx frameforwarding.FrameTx, options SurfaceTransportOptions) error {
	d.record("attach")
	d.mu.Lock()
	d.attaches = append(d.attaches, attachCall{tx, options})
	hook, ok := d.attachOnce.next()
	d.mu.Unlock()
	if ok {
		return hook()
	}
	return nil
}

func (d *fakeDocument) DetachSurfaceTransport() error {
	d.record("detach")
	d.mu.Lock()
	d.detaches++
	d.mu.Unlock()
	return nil
}

func (d *fakeDocument) GetInfo() (OfficeDocumentInfo, error) {
	d.record("getInfo")
	d.mu.Lock()
	d.getInfos++
	hook, ok := d.getInfoOnce.next()
	current := d.current
	d.mu.Unlock()
	if ok {
		return hook()
	}
	return current, nil
}

func (d *fakeDocument) SetPart(part int) (OfficeDocumentInfo, error) {
	d.record("setPart")
	d.mu.Lock()
	d.parts = append(d.parts, part)
	hook, ok := d.setPartOnce.next()
	d.mu.Unlock()
	if ok {
		if err := hook(); err != nil {
			return OfficeDocumentInfo{}, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.current.Part = part
	return d.current, nil
}

func (d *fakeDocument) SetViewport(viewport EditorViewport) error {
	d.mu.Lock()
	d.viewports = append(d.viewports, viewport)
	d.mu.Unlock()
	return nil
}

func (d *fakeDocument) GetValues(string, EditorRect) (string, error) {
	d.mu.Lock()
	d.values++
	d.mu.Unlock()
	return "metadata", nil
}

func (d *fakeDocument) checkPaintPart(area RenderArea) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if area.Part != nil && d.current.DocumentType != "presentation" {
		return errors.New("A background part requires a presentation")
	}
	return nil
}

func (d *fakeDocument) Render(area RenderArea, width, height int) (RenderedPixels, error) {
	d.record("render")
	d.mu.Lock()
	d.renders = append(d.renders, renderCall{area, width, height})
	hook, ok := d.renderOnce.next()
	d.mu.Unlock()
	if ok {
		return hook()
	}
	if err := d.checkPaintPart(area); err != nil {
		return RenderedPixels{}, err
	}
	return RenderedPixels{Width: 1, Height: 1, Pixels: []byte{1, 2, 3, 4}}, nil
}

func (d *fakeDocument) RenderSurface(area RenderArea, width, height int, request FrameRequest) (SharedFrame, error) {
	d.record("renderSurface")
	d.mu.Lock()
	d.surfaces = append(d.surfaces, surfaceCall{area, width, height, request})
	hook, ok := d.surfaceOnce.next()
	d.mu.Unlock()
	if ok {
		return hook()
	}
	if err := d.checkPaintPart(area); err != nil {
		return SharedFrame{}, err
	}
	return SharedFrame{Width: 1, Height: 2, Shared: true, RequestID: "frame"}, nil
}

func (d *fakeDocument) Presentation(control PresentationControl) error {
	d.record("presentation")
	d.mu.Lock()
	d.presentations = append(d.presentations, control)
	hook, ok := d.presentOnce.next()
	d.mu.Unlock()
	if ok {
		return hook()
	}
	return nil
}

func (d *fakeDocument) GetSelection(mime string) (string, error) {
	d.mu.Lock()
	d.selections = append(d.selections, mime)
	d.mu.Unlock()
	return "selected", nil
}

func (d *fakeDocument) Dispatch(command string, arguments map[string]UnoArgument) error {
	d.mu.Lock()
	d.dispatches = append(d.dispatches, dispatchCall{command, arguments})
	d.mu.Unlock()
	return nil
}

func (d *fakeDocument) Input(input EditorInput) error {
	d.mu.Lock()
	d.inputs = append(d.inputs, input)
	d.mu.Unlock()
	return nil
}

// snapshot reads a recorded field under the document lock.
func snapshot[T any](d *fakeDocument, read func() T) T {
	d.mu.Lock()
	defer d.mu.Unlock()
	return read()
}

func (d *fakeDocument) attachCalls() []attachCall {
	return snapshot(d, func() []attachCall { return slices.Clone(d.attaches) })
}

func (d *fakeDocument) detachCount() int { return snapshot(d, func() int { return d.detaches }) }

func (d *fakeDocument) presentationCalls() []PresentationControl {
	return snapshot(d, func() []PresentationControl { return slices.Clone(d.presentations) })
}

func (d *fakeDocument) partCalls() []int {
	return snapshot(d, func() []int { return slices.Clone(d.parts) })
}

func (d *fakeDocument) renderCalls() []renderCall {
	return snapshot(d, func() []renderCall { return slices.Clone(d.renders) })
}

func (d *fakeDocument) surfaceCalls() []surfaceCall {
	return snapshot(d, func() []surfaceCall { return slices.Clone(d.surfaces) })
}

func connect(index int, timeoutMs int64) attachCall {
	return attachCall{frameforwarding.FrameTx(fmt.Sprintf("tx-%d", index)), SurfaceTransportOptions{TimeoutMs: timeoutMs}}
}

func rx(index int) frameforwarding.FrameRxID {
	return frameforwarding.FrameRxID(fmt.Sprintf("rx-%d", index))
}

// fakeFS is the `fs` members DSH's fixture scripts.
type fakeFS struct {
	fs.FileSystem

	mu           sync.Mutex
	resolves     []string
	hostPathOnce queue[bool]
	statOnce     queue[*fs.FsInfo]
	statMissing  queue[bool]
	reads        int
}

func (f *fakeFS) Resolve(_ context.Context, path string, options fs.ResolveOptions) (fs.FsTarget, error) {
	f.mu.Lock()
	f.resolves = append(f.resolves, path+"|"+options.Cwd)
	f.mu.Unlock()
	key := options.Cwd + "/" + path
	return fs.FsTarget{TargetKey: fs.FsTargetKey(key), DisplayPath: key}, nil
}

func (f *fakeFS) ProcessPath(target fs.FsTarget) string { return string(target.TargetKey) }

func (f *fakeFS) ProcessPathFromHostPath(path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ok, scripted := f.hostPathOnce.next(); scripted {
		return path, ok
	}
	return path, true
}

func (f *fakeFS) Stat(context.Context, fs.FsTarget) (*fs.FsInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if missing, scripted := f.statMissing.next(); scripted && missing {
		return nil, nil
	}
	if stat, scripted := f.statOnce.next(); scripted {
		return stat, nil
	}
	return &fs.FsInfo{Type: "file", Version: "v1"}, nil
}

func (f *fakeFS) ReadBytes(context.Context, fs.FsTarget, int64) ([]byte, error) {
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	return []byte{1}, nil
}

func (f *fakeFS) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// fakeFrames is DSH's `frameForwarding` double: open channels, where
// deleting one models Desktop invalidating it.
type fakeFrames struct {
	order *order
	mode  string

	mu               sync.Mutex
	channels         map[frameforwarding.FrameRxID]bool
	issued           int
	capabilityCalls  int
	capabilitiesOnce queue[frameforwarding.FrameForwardingCapabilities]
	channelCalls     int
	channelOnce      queue[error]
	closes           []frameforwarding.FrameRxID
	closeOnce        queue[error]
}

func (f *fakeFrames) Capabilities(context.Context) (frameforwarding.FrameForwardingCapabilities, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.capabilityCalls++
	if scripted, ok := f.capabilitiesOnce.next(); ok {
		return scripted, nil
	}
	switch f.mode {
	case "unavailable":
		return frameforwarding.FrameForwardingCapabilities{}, errors.New("Desktop frame forwarding is unavailable")
	case "unavailable-non-error":
		return frameforwarding.FrameForwardingCapabilities{}, errors.New("channel closed")
	case "unsupported-without-reason":
		return frameforwarding.FrameForwardingCapabilities{Supported: false}, nil
	case "unsupported":
		return frameforwarding.FrameForwardingCapabilities{Supported: false, Reason: "unsupported-platform"}, nil
	}
	return frameforwarding.FrameForwardingCapabilities{Supported: true}, nil
}

func (f *fakeFrames) Channel(context.Context, cordis.Context) (frameforwarding.FrameChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channelCalls++
	if err, ok := f.channelOnce.next(); ok && err != nil {
		return frameforwarding.FrameChannel{}, err
	}
	f.issued++
	channel := frameforwarding.FrameChannel{Tx: frameforwarding.FrameTx(fmt.Sprintf("tx-%d", f.issued)), Rx: rx(f.issued)}
	f.channels[channel.Rx] = true
	return channel, nil
}

func (f *fakeFrames) IsOpen(rx frameforwarding.FrameRxID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.channels[rx]
}

func (f *fakeFrames) Close(rx frameforwarding.FrameRxID) error {
	f.order.add("frames.close")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes = append(f.closes, rx)
	if err, ok := f.closeOnce.next(); ok && err != nil {
		return err
	}
	delete(f.channels, rx)
	return nil
}

func (f *fakeFrames) invalidate(rx frameforwarding.FrameRxID) {
	f.mu.Lock()
	delete(f.channels, rx)
	f.mu.Unlock()
}

func (f *fakeFrames) closeCalls() []frameforwarding.FrameRxID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.closes)
}

func (f *fakeFrames) channelCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.channelCalls
}

func (f *fakeFrames) capabilityCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.capabilityCalls
}

func (f *fakeFrames) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.channels)
}

// fakeKit is DSH's `officeKit` double.
type fakeKit struct {
	mu            sync.Mutex
	discoveries   int
	discover      func() (officekit.RuntimeInfo, error)
	discoverOnce  queue[func() (officekit.RuntimeInfo, error)]
	requests      []officekit.OfficeEditorRequest
	open          func(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error)
	openOnce      queue[func(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error)]
	openCallCount int
}

func (k *fakeKit) DiscoverRuntime() (officekit.RuntimeInfo, error) {
	k.mu.Lock()
	k.discoveries++
	hook, ok := k.discoverOnce.next()
	if !ok {
		hook = k.discover
	}
	k.mu.Unlock()
	return hook()
}

func (k *fakeKit) OpenDocument(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
	k.mu.Lock()
	k.requests = append(k.requests, request)
	k.openCallCount++
	hook, ok := k.openOnce.next()
	if !ok {
		hook = k.open
	}
	k.mu.Unlock()
	return hook(request)
}

func (k *fakeKit) discoveryCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.discoveries
}

func (k *fakeKit) openCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.openCallCount
}

func (k *fakeKit) request(index int) officekit.OfficeEditorRequest {
	k.mu.Lock()
	defer k.mu.Unlock()
	if index < 0 {
		index += len(k.requests)
	}
	return k.requests[index]
}

func nativeRuntime() officekit.RuntimeInfo {
	return officekit.RuntimeInfo{"backend": "native", "version": "0.2.4", "nativePreview": true, "cliPath": "/kit/cli.js", "nodeApiPath": "/kit"}
}

// manualClock stands in for vitest's fake timers and `performance.now()`.
type manualClock struct {
	mu     sync.Mutex
	now    time.Duration
	timers []*manualTimer
	settle func()
}

type manualTimer struct {
	clock   *manualClock
	at      time.Duration
	f       func()
	stopped bool
}

func (t *manualTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	active := !t.stopped
	t.stopped = true
	return active
}

func (c *manualClock) Now() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) set(now time.Duration) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *manualClock) AfterFunc(d time.Duration, f func()) timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &manualTimer{clock: c, at: c.now + d, f: f}
	c.timers = append(c.timers, t)
	return t
}

// advance runs the timers due within d in deadline order, settling the
// service's queued work after each (vitest `advanceTimersByTimeAsync`).
func (c *manualClock) advance(d time.Duration) { c.run(d, true) }

// advanceSync runs the due timers without waiting for the work they queue
// (vitest `advanceTimersByTime`).
func (c *manualClock) advanceSync(d time.Duration) { c.run(d, false) }

func (c *manualClock) run(d time.Duration, settle bool) {
	c.mu.Lock()
	target := c.now + d
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var due *manualTimer
		for _, t := range c.timers {
			if !t.stopped && t.at <= target && (due == nil || t.at < due.at) {
				due = t
			}
		}
		if due == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		due.stopped = true
		c.now = due.at
		c.mu.Unlock()
		due.f()
		if settle && c.settle != nil {
			c.settle()
		}
	}
}

type fixtureOptions struct {
	// capabilities is `unsupported`, `unsupported-without-reason`,
	// `unavailable`, `unavailable-non-error`, or `absent`.
	capabilities string
	// noKit leaves `officeKit` absent.
	noKit bool
	// runtime replaces the native runtime when set; nilRuntime reports none.
	runtime    officekit.RuntimeInfo
	nilRuntime bool
	config     map[string]any
	info       *OfficeDocumentInfo
}

type fixture struct {
	t       *testing.T
	ctx     cordis.Context
	fiber   *cordis.Fiber
	service *OfficePreview
	fs      *fakeFS
	frames  *fakeFrames
	kit     *fakeKit
	clock   *manualClock
	order   *order

	framesDisposer *cordis.Disposer
	initial        OfficeDocumentInfo

	mu        sync.Mutex
	current   officeKitService
	documents []*fakeDocument
	closed    int
	closeOnce queue[func() error]

	disposeOnce sync.Once
}

func (f *fixture) closeDocument() error {
	f.mu.Lock()
	f.closed++
	hook, ok := f.closeOnce.next()
	f.mu.Unlock()
	if ok {
		return hook()
	}
	return nil
}

func (f *fixture) closedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *fixture) onClose(hook func() error) {
	f.mu.Lock()
	f.closeOnce.push(hook)
	f.mu.Unlock()
}

func (f *fixture) newDocument(initial OfficeDocumentInfo) *fakeDocument {
	f.mu.Lock()
	defer f.mu.Unlock()
	document := &fakeDocument{name: fmt.Sprintf("doc%d", len(f.documents)), order: f.order, close: f.closeDocument,
		initial: initial, current: initial, listeners: map[int]func(EditorEvent){}}
	f.documents = append(f.documents, document)
	return document
}

func (f *fixture) document(index int) *fakeDocument {
	f.mu.Lock()
	defer f.mu.Unlock()
	if index < 0 {
		index += len(f.documents)
	}
	return f.documents[index]
}

func (f *fixture) documentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.documents)
}

func (f *fixture) setKit(kit officeKitService) {
	f.mu.Lock()
	f.current = kit
	f.mu.Unlock()
}

// next arranges the next engine the service opens before it is used.
func (f *fixture) next(arrange func(*fakeDocument)) {
	initial := f.initial
	f.kit.mu.Lock()
	f.kit.openOnce.push(func(officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
		document := f.newDocument(initial)
		arrange(document)
		return document, nil
	})
	f.kit.mu.Unlock()
}

func newFixture(t *testing.T, options fixtureOptions) *fixture {
	t.Helper()
	f := &fixture{t: t, ctx: cordis.Root(), order: &order{}, clock: &manualClock{}}
	initial := info
	if options.info != nil {
		initial = *options.info
	}
	f.initial = initial
	f.fs = &fakeFS{}
	f.frames = &fakeFrames{order: f.order, mode: options.capabilities, channels: map[frameforwarding.FrameRxID]bool{}}
	runtime := nativeRuntime()
	if options.runtime != nil {
		runtime = options.runtime
	}
	if options.nilRuntime {
		runtime = nil
	}
	f.kit = &fakeKit{
		discover: func() (officekit.RuntimeInfo, error) { return runtime, nil },
		open: func(officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
			return f.newDocument(initial), nil
		},
	}
	if !options.noKit {
		f.current = f.kit
	}
	if _, err := cordis.Provide(f.ctx, fs.Key, fs.FileSystem(f.fs)); err != nil {
		t.Fatal(err)
	}
	if _, err := cordis.Provide(f.ctx, sandboxpolicy.Key, &sandboxpolicy.SandboxPolicyService{WorkspaceRoot: "/workspace"}); err != nil {
		t.Fatal(err)
	}
	if options.capabilities != "absent" {
		disposer, err := cordis.Provide(f.ctx, frameforwarding.Key, frameforwarding.FrameForwardingService(f.frames))
		if err != nil {
			t.Fatal(err)
		}
		f.framesDisposer = disposer
	}
	config := options.config
	if config == nil {
		config = map[string]any{}
	}
	plugin := Plugin{seams: &pluginSeams{
		kit: func(cordis.Context) officeKitService {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.current
		},
		clock: f.clock,
	}}
	fiber, err := f.ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	f.fiber = fiber
	service, ok := cordis.Get(f.ctx, Key)
	if !ok {
		t.Fatal("officePreview is not provided")
	}
	f.service = service
	f.clock.settle = f.settle
	t.Cleanup(f.dispose)
	return f
}

func (f *fixture) dispose() {
	f.disposeOnce.Do(func() {
		if err := f.fiber.Dispose(); err != nil {
			f.t.Error(err)
		}
		_ = f.ctx.DisposeAll()
	})
}

// settle waits until no document view has queued work.
func (f *fixture) settle() {
	waitFor(f.t, func() bool {
		f.service.mu.Lock()
		defer f.service.mu.Unlock()
		return len(f.service.queues) == 0
	})
}

// tail is the completion of the last queued operation of view.
func (f *fixture) tail(view string) chan struct{} {
	f.service.mu.Lock()
	defer f.service.mu.Unlock()
	return f.service.queues[view]
}

// behind runs call on its own goroutine and returns once call has queued
// behind the view's earlier operations (DSH calls a method without awaiting
// it).
func behind[T any](f *fixture, view string, call func() (T, error)) <-chan result[T] {
	previous := f.tail(view)
	out := make(chan result[T], 1)
	go func() {
		value, err := call()
		out <- result[T]{value, err}
	}()
	waitFor(f.t, func() bool { current := f.tail(view); return len(out) > 0 || current != nil && current != previous })
	return out
}

type result[T any] struct {
	value T
	err   error
}

func receive[T any](t *testing.T, out <-chan result[T]) (T, error) {
	t.Helper()
	select {
	case got := <-out:
		return got.value, got.err
	case <-time.After(5 * time.Second):
		t.Fatal("call did not finish")
		var zero T
		return zero, nil
	}
}

var sourceView = viewKey(source.Address, source.Owner)

func (f *fixture) warnings() []string {
	var out []string
	for _, record := range f.ctx.LoggerService().Records() {
		if record.Level == cordis.LogWarn {
			out = append(out, record.Message)
		}
	}
	return out
}

func (f *fixture) warned(message string) bool { return slices.Contains(f.warnings(), message) }

var scope = &workspacefiles.WorkspaceFileScope{SessionID: "fixture", WorkspaceRoot: "/workspace"}

var source = OfficeOpenRequest{Address: "dsh-resource://file/session/fixture/file.docx", Owner: "tab", Revision: 1, Path: "file.docx"}

var slides = OfficeOpenRequest{Address: "dsh-resource://file/session/fixture/slides.pptx", Owner: "tab", Revision: 1, Path: "slides.pptx"}

func withOwner(request OfficeOpenRequest, owner string) OfficeOpenRequest {
	request.Owner = owner
	return request
}

type opened struct {
	stages   []string
	document *OfficeOpenedDocument
}

func (f *fixture) openIn(signal context.Context, workspace *workspacefiles.WorkspaceFileScope, request OfficeOpenRequest) (opened, error) {
	var result opened
	err := f.service.Open(signal, workspace, request, func(item OfficeOpenProgress) error {
		if item.Kind == "stage" {
			result.stages = append(result.stages, item.Stage)
		} else {
			result.document = item.Document
		}
		return nil
	})
	return result, err
}

func (f *fixture) open(request OfficeOpenRequest) (opened, error) {
	return f.openIn(context.Background(), scope, request)
}

// mustOpen opens request and returns its document.
func (f *fixture) mustOpen(request OfficeOpenRequest) *OfficeOpenedDocument {
	f.t.Helper()
	result, err := f.open(request)
	if err != nil || result.document == nil {
		f.t.Fatalf("open: %v %+v", err, result)
	}
	return result.document
}

type subscription struct {
	mu       sync.Mutex
	received []OfficeDocumentEvent
	cancel   context.CancelFunc
	done     chan struct{}
}

func subscribe(service *OfficePreview) *subscription {
	ctx, cancel := context.WithCancel(context.Background())
	s := &subscription{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		_ = service.Events(ctx, func(event OfficeDocumentEvent) error {
			s.mu.Lock()
			s.received = append(s.received, event)
			s.mu.Unlock()
			return nil
		})
	}()
	return s
}

func (s *subscription) events() []OfficeDocumentEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.received)
}

func (s *subscription) stop() {
	s.cancel()
	<-s.done
}

// lease is one `retain` stream.
type lease struct {
	frames chan OfficeRetentionFrame
	err    chan error
	cancel context.CancelFunc
	done   chan struct{}
}

// hold retains id for client and reads the acknowledgement.
func hold(service *OfficePreview, id OfficeDocumentID, client string) (*lease, OfficeRetentionFrame, error) {
	ctx, cancel := context.WithCancel(context.Background())
	l := &lease{frames: make(chan OfficeRetentionFrame, 16), err: make(chan error, 1), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(l.done)
		err := service.Retain(ctx, id, OfficeClientID(client), func(frame OfficeRetentionFrame) error {
			l.frames <- frame
			return nil
		})
		l.err <- err
	}()
	select {
	case frame := <-l.frames:
		return l, frame, nil
	case err := <-l.err:
		cancel()
		return nil, OfficeRetentionFrame{}, err
	case <-time.After(5 * time.Second):
		cancel()
		return nil, OfficeRetentionFrame{}, errors.New("retain did not acknowledge")
	}
}

// next is the next frame, or ok false once the stream ended.
func (l *lease) next() (OfficeRetentionFrame, bool) {
	select {
	case frame := <-l.frames:
		return frame, true
	case <-l.done:
		select {
		case frame := <-l.frames:
			return frame, true
		default:
			return OfficeRetentionFrame{}, false
		}
	case <-time.After(5 * time.Second):
		panic("lease stream did not advance")
	}
}

func (l *lease) stop() {
	l.cancel()
	<-l.done
}

var area = Rect{X: 0, Y: 0, Width: 15, Height: 15}

var editorArea = RenderArea{EditorRect: EditorRect{X: 0, Y: 0, Width: 15, Height: 15}}

var frame = OfficeFrameRequest{Generation: 1}

func partArea(part int) RenderArea {
	value := editorArea
	value.Part = &part
	return value
}

func paintRequest(width, height float64) OfficePaintRequest {
	return OfficePaintRequest{Rect: area, PixelWidth: width, PixelHeight: height, Frame: frame}
}

func previewRequest(width, height float64) OfficePagePreviewRequest {
	return OfficePagePreviewRequest{Rect: area, PixelWidth: width, PixelHeight: height}
}

var startShow = OfficePresentationControl{Action: "start", PixelWidth: 1, PixelHeight: 1, Part: 0}

var nativeStartShow = PresentationControl{Action: "start", PixelWidth: 1, PixelHeight: 1, Part: 0}
