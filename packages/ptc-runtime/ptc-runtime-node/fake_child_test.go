// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/fake-child.ts and
// tests/raw-peer.ts: a scripted Node child whose control and output traffic
// tests read and forge without starting a process.
//
// DSH replaces `ctx.subprocess.resolveExecutable`/`spawn` with an in-memory
// child (a Duplex control pair, two PassThrough output streams and a
// controllable exit promise) because the host-failure, retained-host,
// deadline and inspectable-output specs inject faults at the handle level
// (a rejected terminate, a stream that never ends, a forged result frame).
// Go does the same at the same seam: a fake `ctx.subprocess` returns a
// programmable handle, so no process is started and every fault is exact.

package ptcruntimenode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// errPeerClosed is Node's `new Error('peer closed')` write failure.
var errPeerClosed = errors.New("peer closed")

// errStreamDestroyed is a read of a destroyed or host-closed endpoint.
var errStreamDestroyed = errors.New("stream destroyed")

// initialFrame is the child frame `start` emits once the run has begun;
// noInitialFrame starts a run without sending readiness.
type initialFrame struct {
	frame any
	send  bool
}

// noInitialFrame is DSH's NO_INITIAL_FRAME.
var noInitialFrame = initialFrame{}

// readyFrame is DSH's default `{ t: 'q', m: 'ready', a: [PROGRAM_PROTOCOL_VERSION] }`.
func readyFrame() initialFrame {
	return initialFrame{frame: map[string]any{"t": "q", "m": "ready", "a": []any{PROGRAM_PROTOCOL_VERSION}}, send: true}
}

// pipeBuffer is one direction of an in-memory stream: the owning endpoint
// appends bytes, the reader consumes them, and either side can end, fail or
// destroy it.
type pipeBuffer struct {
	mu   sync.Mutex
	cond *sync.Cond
	buf  []byte
	// ended is a clean EOF from the writing endpoint.
	ended bool
	// err is a transport error delivered to the reader.
	err error
	// destroyed is the writing endpoint tearing the stream down.
	destroyed bool
	// closed is the reading endpoint closing.
	closed bool
	// reads counts Read entries so a writer can wait for delivery.
	reads int
}

const pipeLimit = 8 << 20

func newPipeBuffer() *pipeBuffer {
	buffer := &pipeBuffer{}
	buffer.cond = sync.NewCond(&buffer.mu)
	return buffer
}

// write appends data; it is non-blocking (a buffered stream, like a pipe with
// free space).
func (b *pipeBuffer) write(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed || b.closed {
		return errPeerClosed
	}
	if b.ended {
		return errors.New("write after end")
	}
	if len(b.buf)+len(data) > pipeLimit {
		return errors.New("stream buffer overflow")
	}
	b.buf = append(b.buf, data...)
	b.cond.Broadcast()
	return nil
}

// writeSync appends data and returns once the reader consumed it and asked
// for more — Node's synchronous `stream.write` whose 'data' listener has
// already run in the same event-loop turn.
func (b *pipeBuffer) writeSync(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed || b.closed {
		return errPeerClosed
	}
	if b.ended {
		return errors.New("write after end")
	}
	start := b.reads
	b.buf = append(b.buf, data...)
	b.cond.Broadcast()
	for len(b.buf) > 0 || (b.reads == start && !b.closed && !b.destroyed && b.err == nil) {
		if b.destroyed || b.closed {
			return errPeerClosed
		}
		if b.err != nil && len(b.buf) == 0 {
			return b.err
		}
		b.cond.Wait()
	}
	return nil
}

// finish delivers a clean EOF, optionally after data.
func (b *pipeBuffer) finish(data []byte) error {
	b.mu.Lock()
	if b.destroyed || b.closed {
		b.mu.Unlock()
		return errPeerClosed
	}
	if b.ended {
		b.mu.Unlock()
		return errors.New("write after end")
	}
	b.buf = append(b.buf, data...)
	b.ended = true
	b.cond.Broadcast()
	b.mu.Unlock()
	return nil
}

// fail delivers a transport error to the reader.
func (b *pipeBuffer) fail(err error) {
	b.mu.Lock()
	b.err = err
	b.cond.Broadcast()
	b.mu.Unlock()
}

// destroy tears the stream down from the writing endpoint.
func (b *pipeBuffer) destroy() {
	b.mu.Lock()
	b.destroyed = true
	b.buf = nil
	b.cond.Broadcast()
	b.mu.Unlock()
}

// Destroyed reports that either endpoint tore the stream down.
func (b *pipeBuffer) Destroyed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.destroyed || b.closed
}

func (b *pipeBuffer) Ended() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ended
}

// Read consumes buffered bytes, blocking while the stream is open.
func (b *pipeBuffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reads++
	b.cond.Broadcast()
	for {
		if len(b.buf) > 0 {
			n := copy(p, b.buf)
			b.buf = b.buf[n:]
			b.cond.Broadcast()
			return n, nil
		}
		if b.err != nil {
			return 0, b.err
		}
		if b.destroyed || b.closed {
			return 0, errStreamDestroyed
		}
		if b.ended {
			return 0, io.EOF
		}
		b.cond.Wait()
	}
}

// Close closes the reading endpoint (DSH `stream.destroy()` on the host side).
func (b *pipeBuffer) Close() error {
	b.mu.Lock()
	b.closed = true
	b.cond.Broadcast()
	b.mu.Unlock()
	return nil
}

// fakeDuplex is the control channel pair: the host endpoint the runtime uses
// and the child endpoint the peer reads and writes.
type fakeDuplex struct {
	// inbound carries child writes to the host reader.
	inbound *pipeBuffer
	// outbound carries host writes to the child peer.
	outbound *pipeBuffer

	mu     sync.Mutex
	closed bool
	// writeHook injects a transport failure for one host write.
	writeHook func([]byte) error
}

func newFakeDuplex() *fakeDuplex {
	return &fakeDuplex{inbound: newPipeBuffer(), outbound: newPipeBuffer()}
}

func (d *fakeDuplex) Read(p []byte) (int, error) { return d.inbound.Read(p) }

func (d *fakeDuplex) Write(p []byte) (int, error) {
	d.mu.Lock()
	closed, hook := d.closed, d.writeHook
	d.mu.Unlock()
	if hook != nil {
		if err := hook(p); err != nil {
			return 0, err
		}
	}
	if closed {
		return 0, errPeerClosed
	}
	if err := d.outbound.write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (d *fakeDuplex) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.mu.Unlock()
	d.inbound.destroy()
	d.outbound.destroy()
	return nil
}

func (d *fakeDuplex) Closed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// fakePeer is rawPeer: it decodes the host's newline-JSON traffic, records
// it, and forges child frames the other way.
type fakePeer struct {
	// reader carries host writes; writer carries child frames to the host.
	reader *pipeBuffer
	writer *pipeBuffer

	mu       sync.Mutex
	messages []any
	runID    string
	receive  func(any)
	closed   bool
}

func newFakePeer(reader, writer *pipeBuffer, _ *fakeHandle) *fakePeer {
	peer := &fakePeer{reader: reader, writer: writer}
	go peer.loop()
	return peer
}

func (p *fakePeer) loop() {
	reader := bufio.NewReader(p.reader)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		var message any
		if json.Unmarshal(line, &message) != nil {
			continue
		}
		p.mu.Lock()
		p.messages = append(p.messages, message)
		if object, ok := message.(map[string]any); ok {
			if method, _ := object["m"].(string); method == "run" {
				if id, ok := object["i"].(string); ok {
					p.runID = id
				}
			}
		}
		hook := p.receive
		p.mu.Unlock()
		if hook != nil {
			hook(message)
		}
	}
}

// send writes one child frame to the host.
func (p *fakePeer) send(message any) error {
	line, err := json.Marshal(message)
	if err != nil {
		return err
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return errPeerClosed
	}
	return p.writer.write(append(line, '\n'))
}

func (p *fakePeer) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	p.reader.destroy()
	p.writer.destroy()
}

func (p *fakePeer) Messages() []any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]any{}, p.messages...)
}

func (p *fakePeer) RunID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.runID
}

func (p *fakePeer) Receive(hook func(any)) {
	p.mu.Lock()
	p.receive = hook
	p.mu.Unlock()
}

// fakeHandle is the programmable SubprocessHandle.
type fakeHandle struct {
	StdoutStream  *pipeBuffer
	StderrStream  *pipeBuffer
	ControlDuplex *fakeDuplex

	done chan struct{}
	mu   sync.Mutex
	// outcome and doneErr settle Done exactly once.
	outcome subprocess.Outcome
	doneErr error
	settled bool

	// terminateFunc and waitFunc are the test-programmable hooks.
	terminateFunc func()
	waitFunc      func() (bool, error)
	// withoutControl replaces the control endpoint with nil.
	withoutControl bool

	terminateCalls atomic.Int32
	waitCalls      atomic.Int32
}

func newFakeHandle(duplex *fakeDuplex) *fakeHandle {
	h := &fakeHandle{StdoutStream: newPipeBuffer(), StderrStream: newPipeBuffer(), ControlDuplex: duplex, done: make(chan struct{})}
	h.terminateFunc = func() {
		_ = h.StdoutStream.finish(nil)
		_ = h.StderrStream.finish(nil)
		h.resolveExit(0, "")
	}
	h.waitFunc = func() (bool, error) { return true, nil }
	return h
}

func (h *fakeHandle) Stdin() io.WriteCloser { return nil }
func (h *fakeHandle) Stdout() io.ReadCloser { return h.StdoutStream }
func (h *fakeHandle) Stderr() io.ReadCloser { return h.StderrStream }

func (h *fakeHandle) Control() io.ReadWriteCloser {
	h.mu.Lock()
	missing := h.withoutControl
	h.mu.Unlock()
	if missing {
		return nil
	}
	return h.ControlDuplex
}

func (h *fakeHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{}
}

func (h *fakeHandle) Done() (subprocess.Outcome, error) {
	<-h.done
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.outcome, h.doneErr
}

func (h *fakeHandle) Settled() <-chan struct{} { return h.done }

func (h *fakeHandle) Terminate() {
	h.mu.Lock()
	hook := h.terminateFunc
	h.mu.Unlock()
	h.terminateCalls.Add(1)
	hook()
}

// setTerminateFunc replaces the terminate behavior (hook mutex guarded).
func (h *fakeHandle) setTerminateFunc(fn func()) {
	h.mu.Lock()
	h.terminateFunc = fn
	h.mu.Unlock()
}

// setWaitFunc replaces the process observation.
func (h *fakeHandle) setWaitFunc(fn func() (bool, error)) {
	h.mu.Lock()
	h.waitFunc = fn
	h.mu.Unlock()
}

func (h *fakeHandle) WaitForExit(context.Context) (bool, error) {
	h.mu.Lock()
	hook := h.waitFunc
	h.mu.Unlock()
	h.waitCalls.Add(1)
	return hook()
}

// settle records the process exit facts (first settlement wins).
func (h *fakeHandle) settle(outcome subprocess.Outcome, err error) {
	h.mu.Lock()
	if h.settled {
		h.mu.Unlock()
		return
	}
	h.settled = true
	h.outcome, h.doneErr = outcome, err
	h.mu.Unlock()
	close(h.done)
}

func (h *fakeHandle) resolveExit(code int, signal string) {
	var exitCode *int
	if code >= 0 {
		value := code
		exitCode = &value
	}
	h.settle(subprocess.Outcome{ExitCode: exitCode, Signal: signal}, nil)
}

func (h *fakeHandle) rejectExit(err error) { h.settle(subprocess.Outcome{}, err) }

// fakeSubprocessRuntime is the in-memory `ctx.subprocess` (DSH
// vi.spyOn(ctx.subprocess, 'resolveExecutable'/'spawn')).
type fakeSubprocessRuntime struct {
	mu           sync.Mutex
	resolveFunc  func(context.Context) (string, error)
	spawnFunc    func(subprocess.SpawnSpec) (subprocess.Handle, error)
	specs        []subprocess.SpawnSpec
	resolveCalls int
}

func (r *fakeSubprocessRuntime) ResolveExecutable(ctx context.Context, command string, _ map[string]string) (string, error) {
	r.mu.Lock()
	r.resolveCalls++
	resolve := r.resolveFunc
	r.mu.Unlock()
	if resolve != nil {
		return resolve(ctx)
	}
	if command == "" {
		return "", errors.New("Node executable missing")
	}
	return command, nil
}

func (r *fakeSubprocessRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	spawn := r.spawnFunc
	r.mu.Unlock()
	if spawn != nil {
		return spawn(spec)
	}
	return nil, errors.New("no fake spawn configured")
}

func (r *fakeSubprocessRuntime) TerminalEnvironment(context.Context) (subprocess.TerminalEnvironment, error) {
	return subprocess.TerminalEnvironment{Platform: "posix"}, nil
}

func (r *fakeSubprocessRuntime) SpawnTerminal(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	return nil, errors.New("terminal spawning is unsupported by this test provider")
}

func (r *fakeSubprocessRuntime) SpawnCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.specs)
}

func (r *fakeSubprocessRuntime) SpawnSpecs() []subprocess.SpawnSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]subprocess.SpawnSpec{}, r.specs...)
}

func (r *fakeSubprocessRuntime) ResolveCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resolveCalls
}

func (r *fakeSubprocessRuntime) OnResolve(fn func(context.Context) (string, error)) {
	r.mu.Lock()
	r.resolveFunc = fn
	r.mu.Unlock()
}

func (r *fakeSubprocessRuntime) OnSpawn(fn func(subprocess.SpawnSpec) (subprocess.Handle, error)) {
	r.mu.Lock()
	r.spawnFunc = fn
	r.mu.Unlock()
}

// spyFiles is DSH vi.spyOn(ctx.fs, 'processPathFromHostPath').
type spyFiles struct {
	fs.FileSystem
	mu      sync.Mutex
	mapFunc func(string) (string, bool)
}

func (f *spyFiles) ProcessPathFromHostPath(hostPath string) (string, bool) {
	f.mu.Lock()
	mapper := f.mapFunc
	f.mu.Unlock()
	if mapper != nil {
		return mapper(hostPath)
	}
	return f.FileSystem.ProcessPathFromHostPath(hostPath)
}

func (f *spyFiles) OnMapPath(fn func(string) (string, bool)) {
	f.mu.Lock()
	f.mapFunc = fn
	f.mu.Unlock()
}

// spySandbox is DSH vi.spyOn(ctx.sandbox, 'confine').
type spySandbox struct {
	mu      sync.Mutex
	confine func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error)
	calls   int
}

func (s *spySandbox) Confine(ctx context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	s.mu.Lock()
	s.calls++
	confine := s.confine
	s.mu.Unlock()
	if confine != nil {
		return confine(ctx, argv, policy)
	}
	return sandbox.ConfinedArgv{Argv: append([]string{}, argv...), Enforcement: "full"}, nil
}

func (s *spySandbox) OnConfine(fn func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error)) {
	s.mu.Lock()
	s.confine = fn
	s.mu.Unlock()
}

// provideService provides one service value from the test.
type provideService[T any] struct {
	name  string
	key   cordis.ServiceKey[T]
	value T
}

func (p provideService[T]) Name() string { return p.name }
func (p provideService[T]) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(p.key, p.value)
	return err
}

// runOutcome is one resolved run: Run's result or its contract error.
type runOutcome struct {
	result ptcruntime.PtcRunResult
	err    error
}

// fakeChild is the scripted-child fixture (DSH `fakeChild`).
type fakeChild struct {
	t       *testing.T
	root    cordis.Context
	runtime *NodePtcRuntime
	fiber   *cordis.Fiber
	proc    *fakeSubprocessRuntime
	files   *spyFiles
	sandbox *spySandbox
	handle  *fakeHandle
	control *fakeDuplex
	peer    *fakePeer
	logs    *logCapture
	// workspace is the resolved policy's absolute workspace root.
	workspace string
}

// logCapture records warning and error messages.
type logCapture struct {
	mu       sync.Mutex
	warnings []string
	errors   []string
}

func (c *logCapture) Export(record cordis.LogRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch record.Level {
	case cordis.LogWarn:
		c.warnings = append(c.warnings, record.Message)
	case cordis.LogError:
		c.errors = append(c.errors, record.Message)
	}
}

func (c *logCapture) Warnings() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.warnings...)
}

func (c *logCapture) Errors() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.errors...)
}

// mountFakeChild mounts the provider over an in-memory subprocess provider
// (DSH setup.ts + fakeChild).
func mountFakeChild(t *testing.T, config map[string]any, policy policyConfig) *fakeChild {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	capture := &logCapture{}
	if _, err := root.LogExporter(capture); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, session.Plugin{}, nil)
	mustPlugin(t, root, sessionprojection.Plugin{}, nil)
	mode := policy.mode
	if mode == "" {
		mode = sandbox.ModeDangerFullAccess
	}
	policyOptions := map[string]any{"mode": mode}
	if policy.workspaceRoot != "" {
		policyOptions["workspaceRoot"] = policy.workspaceRoot
	}
	mustPlugin(t, root, &sandboxpolicy.Plugin{}, policyOptions)

	// The filesystem is real (only its host-path mapping is a spy); it lives
	// in its own context so this context can provide the wrapper.
	fsContext := cordis.Root()
	t.Cleanup(func() { _ = fsContext.DisposeAll() })
	mustPlugin(t, fsContext, fslocal.Plugin{}, map[string]any{})
	realFiles, ok := cordis.Get(fsContext, fs.Key)
	if !ok {
		t.Fatal("fs service did not activate")
	}
	files := &spyFiles{FileSystem: realFiles}
	mustPlugin(t, root, provideService[fs.FileSystem]{name: "SpyFiles", key: fs.Key, value: files}, nil)
	provider := &spySandbox{}
	mustPlugin(t, root, provideService[sandbox.SandboxProvider]{name: "SpySandbox", key: sandbox.Key, value: provider}, nil)
	proc := &fakeSubprocessRuntime{}
	mustPlugin(t, root, provideService[subprocess.Runtime]{name: "FakeSubprocess", key: subprocess.Key, value: proc}, nil)

	duplex := newFakeDuplex()
	handle := newFakeHandle(duplex)
	peer := newFakePeer(duplex.outbound, duplex.inbound, handle)
	workspace := policy.workspaceRoot
	if workspace == "" {
		workspace, _ = os.Getwd()
	}
	child := &fakeChild{
		t: t, root: root, proc: proc, files: files, sandbox: provider, handle: handle, control: duplex, peer: peer, logs: capture,
		workspace: workspace,
	}
	proc.OnSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) { return handle, nil })
	t.Cleanup(func() {
		peer.close()
		_ = duplex.Close()
		_ = handle.StdoutStream.Close()
		_ = handle.StderrStream.Close()
		handle.resolveExit(0, "")
	})

	merged := map[string]any{"executionMode": ExecutionPerCall}
	for key, value := range config {
		merged[key] = value
	}
	plugin := &Plugin{}
	child.fiber = mustPlugin(t, root, plugin, merged)
	child.runtime = plugin.Runtime
	return child
}

// replacement installs a fresh scripted process on the same provider and
// context (DSH `fakeChild(h.ctx, h.runtime, request)` for a second process).
func (h *fakeChild) replacement() *fakeChild {
	h.t.Helper()
	duplex := newFakeDuplex()
	handle := newFakeHandle(duplex)
	peer := newFakePeer(duplex.outbound, duplex.inbound, handle)
	next := *h
	next.handle, next.control, next.peer = handle, duplex, peer
	h.proc.OnSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) { return handle, nil })
	h.t.Cleanup(func() {
		peer.close()
		_ = duplex.Close()
		_ = handle.StdoutStream.Close()
		_ = handle.StderrStream.Close()
		handle.resolveExit(0, "")
	})
	return &next
}

// childRun starts one run: `start`'s argument list is DSH's
// `(request, first)`; omitted means readiness.
func (h *fakeChild) begin(request ptcruntime.PtcRunRequest, first ...initialFrame) <-chan runOutcome {
	frame := readyFrame()
	if len(first) > 0 {
		frame = first[0]
	}
	channel := make(chan runOutcome, 1)
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		channel <- runOutcome{err: err}
		return channel
	}
	if frame.send {
		message := frame.frame
		go func() { _ = h.peer.send(message) }()
	}
	go func() {
		result, err := h.runtime.Run(spec)
		channel <- runOutcome{result: result, err: err}
	}()
	return channel
}

// wait waits for one run outcome (with a hang guard so a regression fails
// instead of stalling the suite).
func (h *fakeChild) wait(channel <-chan runOutcome) runOutcome {
	h.t.Helper()
	select {
	case outcome := <-channel:
		return outcome
	case <-time.After(60 * time.Second):
		h.t.Fatal("run did not settle")
		return runOutcome{}
	}
}

// start runs to completion.
func (h *fakeChild) start(request ptcruntime.PtcRunRequest, first ...initialFrame) ptcruntime.PtcRunResult {
	h.t.Helper()
	outcome := h.wait(h.begin(request, first...))
	if outcome.err != nil {
		h.t.Fatalf("run: %v", outcome.err)
	}
	return outcome.result
}

// emit forges one child frame.
func (h *fakeChild) emit(message any) {
	h.t.Helper()
	if err := h.peer.send(message); err != nil {
		h.t.Fatalf("emit: %v", err)
	}
}

// complete forges the run result for the current run request.
func (h *fakeChild) complete(result any) {
	h.t.Helper()
	h.emit(map[string]any{"t": "s", "i": h.peer.RunID(), "r": result})
}

// pushControl writes raw bytes as the child would (DSH `control.push`).
func (h *fakeChild) pushControl(data []byte) {
	h.t.Helper()
	if err := h.control.inbound.write(data); err != nil {
		h.t.Fatalf("push: %v", err)
	}
}

// failControl delivers a control read error (DSH `control.emit('error')`).
func (h *fakeChild) failControl(err error) { h.control.inbound.fail(err) }

// endControl ends the control stream cleanly (DSH `control.push(null)`).
func (h *fakeChild) endControl() {
	h.t.Helper()
	if err := h.control.inbound.finish(nil); err != nil {
		h.t.Fatalf("end: %v", err)
	}
}

// onControlWrite installs a transport-failure hook for host writes.
func (h *fakeChild) onControlWrite(fn func([]byte) error) {
	h.control.mu.Lock()
	h.control.writeHook = fn
	h.control.mu.Unlock()
}

// failStdout and failStderr deliver raw-pipe errors.
func (h *fakeChild) failStdout(err error) { h.stdout().fail(err) }
func (h *fakeChild) failStderr(err error) { h.stderr().fail(err) }

// writeStdoutBytes writes raw bytes as the child's stdout.
func (h *fakeChild) writeStdoutBytes(data []byte) {
	h.t.Helper()
	if err := h.stdout().writeSync(data); err != nil {
		h.t.Fatalf("stdout write: %v", err)
	}
}

// writeStderrBytes writes raw bytes as the child's stderr.
func (h *fakeChild) writeStderrBytes(data []byte) {
	h.t.Helper()
	if err := h.stderr().writeSync(data); err != nil {
		h.t.Fatalf("stderr write: %v", err)
	}
}

// controlDestroyed reports whether the runtime closed the host endpoint.
func (h *fakeChild) controlDestroyed() bool { return h.control.Closed() }

// receive installs the child-side message hook.
func (h *fakeChild) receive(hook func(any)) { h.peer.Receive(hook) }

// onBoot runs callback when the host dispatches a program.
func (h *fakeChild) onBoot(callback func()) {
	h.peer.Receive(func(message any) {
		if object, ok := message.(map[string]any); ok {
			if method, _ := object["m"].(string); method == "run" {
				callback()
			}
		}
	})
}

// stdout and stderr expose the output streams for test writes.
func (h *fakeChild) stdout() *pipeBuffer { return h.handle.StdoutStream }
func (h *fakeChild) stderr() *pipeBuffer { return h.handle.StderrStream }

func (h *fakeChild) writeStdout(text string) {
	h.t.Helper()
	if err := h.stdout().writeSync([]byte(text)); err != nil {
		h.t.Fatalf("stdout write: %v", err)
	}
}

func (h *fakeChild) writeStderr(text string) {
	h.t.Helper()
	if err := h.stderr().writeSync([]byte(text)); err != nil {
		h.t.Fatalf("stderr write: %v", err)
	}
}

func (h *fakeChild) endStdout(text string) {
	h.t.Helper()
	if err := h.stdout().finish([]byte(text)); err != nil {
		h.t.Fatalf("stdout end: %v", err)
	}
}

func (h *fakeChild) endStderr(text string) {
	h.t.Helper()
	if err := h.stderr().finish([]byte(text)); err != nil {
		h.t.Fatalf("stderr end: %v", err)
	}
}

// resolveExit settles the process exit facts (DSH `direct.resolve`).
func (h *fakeChild) resolveExit(code int, signal string) { h.handle.resolveExit(code, signal) }

// rejectExit rejects the process outcome (DSH `direct.reject`).
func (h *fakeChild) rejectExit(err error) { h.handle.rejectExit(err) }

// warmStripper erases one program so the Go-only type-stripping helper is
// already running. DSH strips in-process; the short deadlines in the timeout
// suite must not race a cold Node helper start.
func (h *fakeChild) warmStripper() {
	h.t.Helper()
	if _, err := h.runtime.strip("1"); err != nil {
		h.t.Fatal(err)
	}
}

// newSession creates one Session the provider's policy service can resolve.
func (h *fakeChild) newSession(id string) *session.Session {
	h.t.Helper()
	store, ok := cordis.Get(h.root, session.Key)
	if !ok {
		h.t.Fatal("session store did not activate")
	}
	created, err := store.Create(h.root, session.SessionID(id), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return created
}

// policyFor resolves the Session's policy with this fixture's workspace root.
func (h *fakeChild) policyFor(sess *session.Session) sandbox.SandboxExecutionPolicy {
	h.t.Helper()
	service, ok := cordis.Get(h.root, sandboxpolicy.Key)
	if !ok {
		h.t.Fatal("sandbox policy service did not activate")
	}
	policy, err := service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess})
	if err != nil {
		h.t.Fatal(err)
	}
	policy.WorkspaceRoot = h.workspace
	return policy
}

// setSandboxMode commits a Session file-policy change.
func (h *fakeChild) setSandboxMode(sess *session.Session, mode sandbox.SandboxMode) {
	h.t.Helper()
	if err := sandboxpolicy.SetSandboxMode(sess, mode); err != nil {
		h.t.Fatal(err)
	}
}

// sessionMode reads the Session's committed mode.
func (h *fakeChild) sessionMode(sess *session.Session) sandbox.SandboxMode {
	h.t.Helper()
	service, ok := cordis.Get(h.root, sandboxpolicy.Key)
	if !ok {
		h.t.Fatal("sandbox policy service did not activate")
	}
	policy, err := service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess})
	if err != nil {
		h.t.Fatal(err)
	}
	return policy.Mode
}

func (h *fakeChild) terminateCalls() int { return int(h.handle.terminateCalls.Load()) }
func (h *fakeChild) waitCalls() int      { return int(h.handle.waitCalls.Load()) }

// onTerminate replaces the terminate behavior. The default is restored at
// test end so a hook that waits on a test-owned channel cannot stall the
// fixture teardown.
func (h *fakeChild) onTerminate(fn func()) {
	h.handle.setTerminateFunc(fn)
	h.t.Cleanup(func() {
		handle := h.handle
		handle.setTerminateFunc(func() {
			_ = handle.StdoutStream.finish(nil)
			_ = handle.StderrStream.finish(nil)
			handle.resolveExit(0, "")
		})
	})
}

// onWaitForExit replaces the process observation (restored at test end).
func (h *fakeChild) onWaitForExit(fn func() (bool, error)) {
	h.handle.setWaitFunc(fn)
	h.t.Cleanup(func() { h.handle.setWaitFunc(func() (bool, error) { return true, nil }) })
}

// mockSpawn replaces the subprocess spawn (DSH `h.spawn.mock...`).
func (h *fakeChild) mockSpawn(fn func(subprocess.SpawnSpec) (subprocess.Handle, error)) {
	h.proc.OnSpawn(fn)
}

// mockResolveExecutable replaces executable lookup.
func (h *fakeChild) mockResolveExecutable(fn func(context.Context) (string, error)) {
	h.proc.OnResolve(fn)
}

// spawnCalls counts spawns.
func (h *fakeChild) spawnCalls() int { return h.proc.SpawnCount() }

// spawnSpecs returns the spawn requests.
func (h *fakeChild) spawnSpecs() []subprocess.SpawnSpec { return h.proc.SpawnSpecs() }

// handleWithoutControl is DSH `{ ...h.handle, control: undefined }`: the same
// process, streams and counters, without a control endpoint.
type controlLessHandle struct{ *fakeHandle }

func (controlLessHandle) Control() io.ReadWriteCloser { return nil }

func (h *fakeChild) handleWithoutControl() subprocess.Handle { return controlLessHandle{h.handle} }

// messages are the host-to-child frames the peer decoded.
func (h *fakeChild) messages() []any { return h.peer.Messages() }

// hasMessage reports whether any host-to-child frame has field == value.
func (h *fakeChild) hasMessage(field string, value any) bool {
	for _, message := range h.messages() {
		if object, ok := message.(map[string]any); ok && object[field] == value {
			return true
		}
	}
	return false
}

// requestID is the latest request identifier for one method.
func (h *fakeChild) requestID(method string) string {
	messages := h.messages()
	for index := len(messages) - 1; index >= 0; index-- {
		object, ok := messages[index].(map[string]any)
		if !ok || object["m"] != method {
			continue
		}
		if id, ok := object["i"].(string); ok {
			return id
		}
	}
	h.t.Fatalf("missing %s request", method)
	return ""
}

// countMessages counts frames whose method field equals method.
func (h *fakeChild) countMessages(method string) int {
	count := 0
	for _, message := range h.messages() {
		if object, ok := message.(map[string]any); ok && object["m"] == method {
			count++
		}
	}
	return count
}

// jsonMarshal serializes a forged frame.
func jsonMarshal(value any) ([]byte, error) { return json.Marshal(value) }

// wireValue encodes one JSON value as the child's flat wire (Go ints and
// maps are snapped to the JSON shapes the encoder accepts).
func wireValue(value any) []any {
	snapshot, ok := SnapshotPtcJsonValue(value, nil)
	if !ok {
		panic(fmt.Sprintf("wireValue: %T is not lossless JSON", value))
	}
	wire, err := EncodePtcJsonWire(snapshot, nil)
	if err != nil {
		panic(err)
	}
	return wire
}

// invokeFrame is one child binding call (DSH `call(id, value)`).
func invokeFrame(id int, value any) map[string]any {
	return map[string]any{"t": "q", "i": fmt.Sprint(id), "m": "invoke", "a": []any{"tools", "test", wireValue(value)}}
}

// failureOf extracts the result failure or nil.
func failureOf(result ptcruntime.PtcRunResult) *ptcruntime.PtcRunFailure { return result.Error }

// requireFailure fails unless the result carries a failure of the given kind.
func requireFailure(t *testing.T, result ptcruntime.PtcRunResult, kind string) *ptcruntime.PtcRunFailure {
	t.Helper()
	if result.Error == nil || result.Error.Kind != kind {
		t.Fatalf("failure: got %+v want kind %s", result.Error, kind)
	}
	return result.Error
}

// requireFailureContaining fails unless the failure message contains each part.
func requireFailureContaining(t *testing.T, result ptcruntime.PtcRunResult, kind string, parts ...string) *ptcruntime.PtcRunFailure {
	t.Helper()
	failure := requireFailure(t, result, kind)
	for _, part := range parts {
		if !strings.Contains(failure.Message, part) {
			t.Fatalf("message %q missing %q", failure.Message, part)
		}
	}
	return failure
}

// requireContains fails unless text contains every part.
func requireContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("%q missing %q", text, part)
		}
	}
}

// waitBooted waits for a fake child to boot. The wait is bounded: a wedged
// child (a node process that never replies under heavy load) must fail the
// case with a diagnostic instead of hanging the whole package, which is what an
// unguarded `<-booted` does — one abandoned subtest then holds the shared fake
// child and every later case blocks behind it.
func waitBooted(t *testing.T, booted <-chan struct{}) {
	t.Helper()
	select {
	case <-booted:
	case <-time.After(20 * time.Second):
		t.Fatal("the child did not boot")
	}
}

// waitUntil polls condition (a hang guard for asynchronous cleanup).
func waitUntil(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// policyRegistrationCount reports how many policy processes are tracked
// (DSH has no hook; the specs rely on synchronous register-before-change).
func (h *fakeChild) policyRegistrationCount() int {
	processes := h.runtime.processes
	processes.mu.Lock()
	defer processes.mu.Unlock()
	return len(processes.processes)
}
