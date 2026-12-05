// Port of DSH packages/ssh/ssh/src/helper-processes.ts.
//
// Remote process ownership and separately forwarded byte streams: each
// prepared process publishes TLS-PSK unix-socket endpoints before target code
// may execute; start runs only after every channel authenticated.

package ssh

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// streamEndpoint is one listening, not yet authenticated stream channel.
type streamEndpoint struct {
	SshStreamEndpoint
	psk      []byte
	listener net.Listener

	mu        sync.Mutex
	pending   map[net.Conn]struct{}
	socket    net.Conn
	connected chan struct{}
	connErr   error
	settled   bool
	accepting sync.WaitGroup
}

func (e *streamEndpoint) settle(socket net.Conn, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.settled {
		return
	}
	e.settled = true
	e.socket, e.connErr = socket, err
	close(e.connected)
}

// wait is DSH `endpoint.connected`.
func (e *streamEndpoint) wait() (net.Conn, error) {
	<-e.connected
	return e.socket, e.connErr
}

// closeEndpoint joins TLS, underlying socket, and listener closure before
// the directory is removed.
func closeEndpoint(e *streamEndpoint) {
	_ = e.listener.Close()
	e.mu.Lock()
	sockets := []net.Conn{}
	if e.socket != nil {
		sockets = append(sockets, e.socket)
	}
	for socket := range e.pending {
		sockets = append(sockets, socket)
	}
	e.mu.Unlock()
	for _, socket := range sockets {
		_ = socket.Close()
	}
	e.accepting.Wait()
	e.settle(nil, errors.New("SSH stream reservation closed"))
	if socket, _ := e.wait(); socket != nil {
		_ = socket.Close()
	}
}

// collectedOutputForwarder coalesces live tail updates while capture
// continues independently of network readers.
type collectedOutputForwarder struct {
	peer      *SshRpcPeer
	collector *subprocesslocal.OutputCollector

	mu      sync.Mutex
	dirty   bool
	stopped bool
	running chan struct{}
}

func newCollectedOutputForwarder(socket net.Conn, collector *subprocesslocal.OutputCollector, maxBytes int64) *collectedOutputForwarder {
	f := &collectedOutputForwarder{collector: collector}
	f.peer = NewSshRpcPeer(socket, socket, OutputSnapshotFrameLimit(int(maxBytes)), 1, nil)
	f.peer.OnClosed(func(error) {
		f.mu.Lock()
		f.stopped = true
		f.mu.Unlock()
	})
	return f
}

func (f *collectedOutputForwarder) offer() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return
	}
	f.dirty = true
	if f.running != nil {
		return
	}
	running := make(chan struct{})
	f.running = running
	go f.flush(running)
}

func (f *collectedOutputForwarder) flush(running chan struct{}) {
	defer func() {
		f.mu.Lock()
		f.running = nil
		f.mu.Unlock()
		close(running)
	}()
	for {
		f.mu.Lock()
		if !f.dirty || f.stopped {
			f.mu.Unlock()
			return
		}
		f.dirty = false
		f.mu.Unlock()
		tail, total := f.collector.Snapshot()
		if _, err := Call(context.Background(), f.peer, "snapshot", OutputSnapshot{Tail: base64.StdEncoding.EncodeToString(tail), TotalBytes: total}, Null); err != nil {
			f.mu.Lock()
			f.stopped = true
			f.mu.Unlock()
			f.peer.Close(nil)
			return
		}
	}
}

func (f *collectedOutputForwarder) finish() {
	f.offer()
	for {
		f.mu.Lock()
		running := f.running
		f.mu.Unlock()
		if running == nil {
			break
		}
		<-running
	}
	f.peer.Close(nil)
}

// completionFuture is a settled-once process completion.
type completionFuture struct {
	done  chan struct{}
	value Completion
	err   error
}

func newFuture() *completionFuture { return &completionFuture{done: make(chan struct{})} }

func failedFuture(err error) *completionFuture {
	f := newFuture()
	f.err = err
	close(f.done)
	return f
}

func (f *completionFuture) resolve(value Completion, err error) {
	f.value, f.err = value, err
	close(f.done)
}

func (f *completionFuture) wait() (Completion, error) {
	<-f.done
	return f.value, f.err
}

type processRecord struct {
	request   SpawnRequest
	directory string
	names     []string
	endpoints map[string]*streamEndpoint
	ctx       context.Context
	cancel    context.CancelCauseFunc
	expiry    *time.Timer

	mu           sync.Mutex
	preparing    chan struct{}
	releaseDone  chan struct{}
	ordinary     subprocess.Handle
	terminal     subprocess.TerminalHandle
	startCalled  bool
	startDone    chan struct{}
	startErr     error
	done         *completionFuture
	releaseStart bool
}

// StartResult is the `process.start` result: the terminal pid when the
// request owns a PTY.
type StartResult struct {
	Pid *int `json:"pid,omitempty"`
}

// RemoteProcesses owns remote launch reservations through final
// process-range quiescence.
type RemoteProcesses struct {
	ctx           cordis.Context
	root          string
	limit         int
	preparationMs float64

	// reportSpillFailure: spill failures reach the helper's logger; the
	// remote caller then receives the tail without a spill path.
	reportSpillFailure subprocesslocal.SpillFailureReporter
	// removeAll removes a completed or released process directory; it is the
	// test seam that pins finalization joining close (DSH vi.mocks fs.rm).
	removeAll func(string) error

	mu             sync.Mutex
	records        map[SshProcessId]*processRecord
	completed      map[SshProcessId]*completionFuture
	completedOrder []SshProcessId
	cleanups       int        // in-flight trackCleanup calls (guarded by mu)
	cleanupsIdle   *sync.Cond // signalled when cleanups drops to zero
	cleanupErrs    []error
	closing        bool
}

// NewRemoteProcesses builds the owner over ctx's `fs` and `subprocess`.
func NewRemoteProcesses(ctx cordis.Context, root string, limit int, preparationMs float64) *RemoteProcesses {
	r := &RemoteProcesses{
		ctx: ctx, root: root, limit: limit, preparationMs: preparationMs,
		reportSpillFailure: subprocesslocal.LogSpillFailure(func(message string, err error) {
			ctx.Logger().Warn(message, err.Error())
		}, "ssh helper"),
		records: map[SshProcessId]*processRecord{}, completed: map[SshProcessId]*completionFuture{},
		removeAll: os.RemoveAll,
	}
	r.cleanupsIdle = sync.NewCond(&r.mu)
	return r
}

// Prepare allocates private stream listeners; no target executes until Start.
func (r *RemoteProcesses) Prepare(raw []byte) (Prepared, error) {
	r.mu.Lock()
	if r.closing || len(r.records) >= r.limit {
		r.mu.Unlock()
		return Prepared{}, errors.New("SSH process capacity unavailable")
	}
	request, err := ParseSpawnRequest(raw)
	if err != nil {
		r.mu.Unlock()
		return Prepared{}, err
	}
	id := SshProcessId(crypto.RandomUUID())
	ctx, cancel := context.WithCancelCause(context.Background())
	record := &processRecord{
		request: request, directory: filepath.Join(r.root, string(id)), endpoints: map[string]*streamEndpoint{},
		ctx: ctx, cancel: cancel, preparing: make(chan struct{}),
	}
	record.expiry = time.AfterFunc(time.Duration(r.preparationMs)*time.Millisecond, func() { r.release(id) })
	r.records[id] = record
	r.mu.Unlock()

	err = func() error {
		defer close(record.preparing)
		if err := os.Mkdir(record.directory, 0o700); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		names := []string{"terminal"}
		if request.Terminal == nil {
			names = []string{"stdout", "stderr"}
			if request.Stdio.Stdin == "pipe" {
				names = append(names, "stdin")
			}
			if request.Stdio.Control {
				names = append(names, "control")
			}
		}
		for _, name := range names {
			endpoint, err := r.endpoint(filepath.Join(record.directory, name))
			if err != nil {
				return err
			}
			record.mu.Lock()
			record.names = append(record.names, name)
			record.endpoints[name] = endpoint
			record.mu.Unlock()
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
		}
		return nil
	}()
	if err != nil {
		r.release(id)
		return Prepared{}, err
	}
	prepared := Prepared{ID: id, Streams: map[string]SshStreamEndpoint{}}
	for name, endpoint := range record.endpoints {
		prepared.Streams[name] = endpoint.SshStreamEndpoint
	}
	return prepared, nil
}

func (r *RemoteProcesses) record(id SshProcessId) (*processRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record := r.records[id]
	if record == nil {
		return nil, errors.New("Unknown or expired SSH process handle")
	}
	return record, nil
}

func (r *RemoteProcesses) completedFuture(id SshProcessId) *completionFuture {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.completed[id]
}

// Start starts once all data channels are authenticated; duplicate starts refuse.
func (r *RemoteProcesses) Start(ctx context.Context, id SshProcessId) (StartResult, error) {
	record, err := r.record(id)
	if err != nil {
		return StartResult{}, err
	}
	record.mu.Lock()
	if record.startCalled {
		record.mu.Unlock()
		return StartResult{}, errors.New("SSH process launch was already requested")
	}
	if ctx != nil && ctx.Err() != nil {
		record.mu.Unlock()
		return StartResult{}, context.Cause(ctx)
	}
	record.startCalled = true
	record.startDone = make(chan struct{})
	record.mu.Unlock()
	stop := func() bool { return true }
	if ctx != nil {
		stop = context.AfterFunc(ctx, func() { record.cancel(context.Cause(ctx)) })
	}
	err = r.startOnce(id, record)
	stop()
	record.mu.Lock()
	record.startErr = err
	close(record.startDone)
	record.mu.Unlock()
	if err != nil {
		failed := failedFuture(err)
		record.mu.Lock()
		record.done = failed
		record.mu.Unlock()
		r.finishFailed(id, record, failed)
		return StartResult{}, err
	}
	record.mu.Lock()
	terminal := record.terminal
	record.mu.Unlock()
	if terminal == nil {
		return StartResult{}, nil
	}
	pid := terminal.Pid()
	return StartResult{Pid: &pid}, nil
}

func (r *RemoteProcesses) startOnce(id SshProcessId, record *processRecord) error {
	sockets := map[string]net.Conn{}
	for _, name := range record.names {
		socket, err := record.endpoints[name].wait()
		if err != nil {
			return err
		}
		sockets[name] = socket
	}
	record.expiry.Stop()
	r.mu.Lock()
	closing := r.closing
	r.mu.Unlock()
	if closing {
		return errors.New("SSH helper is closing")
	}
	if record.ctx.Err() != nil {
		return context.Cause(record.ctx)
	}
	fs, err := cordis.Require(r.ctx, dshfs.Key)
	if err != nil {
		return err
	}
	runtime, err := cordis.Require(r.ctx, subprocess.Key)
	if err != nil {
		return err
	}
	request := record.request
	target, err := fs.Resolve(record.ctx, request.Cwd, dshfs.ResolveOptions{})
	if err != nil {
		return err
	}
	cwd := fs.ProcessPath(target)
	if record.ctx.Err() != nil {
		return context.Cause(record.ctx)
	}
	if request.Terminal != nil {
		env := map[string]string{}
		for key, value := range request.Env {
			if value != nil {
				env[key] = *value
			}
		}
		terminal, err := runtime.SpawnTerminal(subprocess.TerminalSpawnSpec{
			Argv: request.Argv, Cwd: cwd, Env: env, GraceMs: request.GraceMs,
			TerminalType: request.Terminal.TerminalType, Rows: request.Terminal.Rows, Cols: request.Terminal.Cols,
			ShellActivity: request.Terminal.ShellActivity, Signal: record.ctx,
		})
		if err != nil {
			return err
		}
		record.mu.Lock()
		record.terminal = terminal
		record.mu.Unlock()
		if record.ctx.Err() != nil {
			return context.Cause(record.ctx)
		}
		socket := sockets["terminal"]
		output := make(chan struct{})
		go func() {
			defer close(output)
			_, _ = io.Copy(socket, terminal.Output())
			closeWrite(socket)
		}()
		future := newFuture()
		record.mu.Lock()
		record.done = future
		record.mu.Unlock()
		go func() {
			outcome, err := terminal.Done()
			future.resolve(Completion{Outcome: wireOutcome(outcome)}, err)
			if err != nil {
				r.finishFailed(id, record, future)
				return
			}
			if request.Terminal.ShellActivity {
				<-output
				return
			}
			_ = terminal.Terminate()
			<-output
			r.rememberCompleted(id, record, future)
		}()
		return nil
	}

	stdio := request.Stdio
	stdin := subprocess.StdinMode{Kind: subprocess.StdinKind(stdio.Stdin), Data: stdio.StdinData}
	spec := subprocess.SpawnSpec{
		Argv: request.Argv, Cwd: cwd, Env: request.Env, GraceMs: request.GraceMs, Signal: record.ctx,
		Stdio: subprocess.Stdio{Stdin: stdin, Stdout: subprocess.Pipe(), Stderr: subprocess.Pipe()},
	}
	if stdio.Control {
		spec.Stdio.Control = "pipe"
	}
	ordinary, err := runtime.Spawn(spec)
	if err != nil {
		return err
	}
	record.mu.Lock()
	record.ordinary = ordinary
	record.mu.Unlock()
	control := ordinary.Control()
	if stdio.Control && control == nil {
		return errors.New("Remote subprocess provider did not establish fd 7")
	}
	collectors := map[string]*subprocesslocal.OutputCollector{}
	stopCapture := []func(){}
	forwarders := []*collectedOutputForwarder{}
	var streams sync.WaitGroup
	for _, name := range []string{"stdout", "stderr"} {
		stream := ordinary.Stdout()
		mode := stdio.Stdout
		if name == "stderr" {
			stream, mode = ordinary.Stderr(), stdio.Stderr
		}
		socket := sockets[name]
		if mode.Kind == "collect" {
			binding, err := subprocesslocal.PrepareManagedProcessBinding("", r.reportSpillFailure)
			if err != nil {
				return err
			}
			var spill *subprocesslocal.SpillOptions
			if mode.Collect.SpillMaxBytes > 0 {
				spill = &subprocesslocal.SpillOptions{MaxBytes: mode.Collect.SpillMaxBytes, Dir: binding.SpillDir, OnFailure: binding.OnSpillFailure}
			}
			collector := subprocesslocal.NewOutputCollector(mode.Collect.MaxBytes, name, spill)
			collectors[name] = collector
			forwarder := newCollectedOutputForwarder(socket, collector, mode.Collect.MaxBytes)
			forwarders = append(forwarders, forwarder)
			pumped := make(chan struct{})
			go func() {
				defer close(pumped)
				buffer := make([]byte, 64*1024)
				for {
					n, err := stream.Read(buffer)
					if n > 0 {
						collector.Push(buffer[:n])
						forwarder.offer()
					}
					if err != nil {
						return
					}
				}
			}()
			stopCapture = append(stopCapture, func() {
				_ = stream.Close()
				<-pumped
				collector.Seal()
			})
		} else {
			streams.Add(1)
			go func() {
				defer streams.Done()
				_, _ = io.Copy(socket, stream)
				closeWrite(socket)
			}()
		}
	}
	if socket, ok := sockets["stdin"]; ok {
		closeWrite(socket)
		go func() {
			_, _ = io.Copy(ordinary.Stdin(), socket)
			_ = ordinary.Stdin().Close()
		}()
	}
	if socket, ok := sockets["control"]; ok {
		go func() {
			_, _ = io.Copy(control, socket)
			_ = control.Close()
		}()
		streams.Add(1)
		go func() {
			defer streams.Done()
			_, _ = io.Copy(socket, control)
			closeWrite(socket)
		}()
	}
	future := newFuture()
	record.mu.Lock()
	record.done = future
	record.mu.Unlock()
	go func() {
		outcome, err := ordinary.Done()
		for _, stop := range stopCapture {
			stop()
		}
		var forwarded sync.WaitGroup
		if err == nil {
			for _, forwarder := range forwarders {
				forwarded.Add(1)
				go func() { defer forwarded.Done(); forwarder.finish() }()
			}
			// A paused output reader may defer EOF, but must not retain the process-range owner.
			drained := make(chan struct{})
			go func() { streams.Wait(); close(drained) }()
			select {
			case <-drained:
			case <-time.After(time.Duration(request.GraceMs) * time.Millisecond):
			}
			completion := Completion{Outcome: wireOutcome(outcome), Spills: map[string]string{}, Collected: map[string]OutputSnapshot{}}
			for _, name := range []string{"stdout", "stderr"} {
				collector := collectors[name]
				if collector == nil {
					continue
				}
				tail, total := collector.Snapshot()
				completion.Collected[name] = OutputSnapshot{Tail: base64.StdEncoding.EncodeToString(tail), TotalBytes: total}
				if path := collector.ReadFromByte(0).SpillPath; path != "" {
					completion.Spills[name] = path
				}
			}
			future.resolve(completion, nil)
		} else {
			future.resolve(Completion{}, err)
			r.finishFailed(id, record, future)
			return
		}
		_, _ = ordinary.WaitForExit(nil)
		streams.Wait()
		forwarded.Wait()
		r.rememberCompleted(id, record, future)
	}()
	return nil
}

func closeWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
		return
	}
	_ = conn.Close()
}

func wireOutcome(outcome subprocess.Outcome) Outcome {
	out := Outcome{ExitCode: outcome.ExitCode}
	if outcome.Signal != "" {
		signal := outcome.Signal
		out.Signal = &signal
	}
	return out
}

// Done awaits the direct result without claiming all descendants have
// exited; it returns the original startup or process failure while its
// completion is retained.
func (r *RemoteProcesses) Done(id SshProcessId) (Completion, error) {
	if future := r.completedFuture(id); future != nil {
		return future.wait()
	}
	record, err := r.record(id)
	if err != nil {
		return Completion{}, err
	}
	record.mu.Lock()
	startDone := record.startDone
	record.mu.Unlock()
	if startDone == nil {
		return Completion{}, errors.New("SSH process has not started")
	}
	<-startDone
	record.mu.Lock()
	startErr, future := record.startErr, record.done
	record.mu.Unlock()
	if startErr != nil {
		return Completion{}, startErr
	}
	return future.wait()
}

// Wait observes the native managed range used for termination; ctx cancels
// this observation, leaving ownership intact.
func (r *RemoteProcesses) Wait(ctx context.Context, id SshProcessId) (bool, error) {
	if r.completedFuture(id) != nil {
		return true, nil
	}
	record, err := r.record(id)
	if err != nil {
		return false, err
	}
	record.mu.Lock()
	startDone := record.startDone
	record.mu.Unlock()
	if startDone != nil {
		<-startDone
		record.mu.Lock()
		startErr := record.startErr
		record.mu.Unlock()
		if startErr != nil {
			return false, startErr
		}
	}
	record.mu.Lock()
	ordinary, terminal := record.ordinary, record.terminal
	record.mu.Unlock()
	if ordinary != nil {
		return ordinary.WaitForExit(ctx)
	}
	if terminal != nil {
		return true, terminal.Terminate()
	}
	return false, errors.New("SSH process was not started")
}

// Terminate terminates and awaits the managed range independently of
// output readers.
func (r *RemoteProcesses) Terminate(id SshProcessId) error {
	if r.completedFuture(id) != nil {
		return nil
	}
	record, err := r.record(id)
	if err != nil {
		return err
	}
	record.cancel(errors.New("SSH process termination requested"))
	record.mu.Lock()
	ordinary, terminal, done := record.ordinary, record.terminal, record.done
	record.mu.Unlock()
	if ordinary != nil {
		ordinary.Terminate()
		if _, err := ordinary.WaitForExit(nil); err != nil {
			return err
		}
	}
	if terminal != nil {
		if err := terminal.Terminate(); err != nil {
			return err
		}
		if record.request.Terminal != nil && record.request.Terminal.ShellActivity && done != nil {
			r.rememberCompleted(id, record, done)
		}
	}
	if ordinary == nil && terminal == nil {
		r.release(id)
	}
	return nil
}

var terminalSignals = []string{"SIGINT", "SIGTERM", "SIGKILL", "SIGTSTP", "SIGHUP"}

// Terminal operates on the terminal owned by the request id: `write`,
// `inspect`, `activity`, or `signal`.
func (r *RemoteProcesses) Terminal(id SshProcessId, operation string, value *string) (any, error) {
	record, err := r.record(id)
	if err != nil {
		return nil, err
	}
	record.mu.Lock()
	terminal := record.terminal
	record.mu.Unlock()
	if terminal == nil {
		return nil, errors.New("SSH handle does not own a terminal")
	}
	switch operation {
	case "write":
		if value == nil {
			return nil, invalid("Invalid input: expected string")
		}
		return nil, terminal.Write(*value)
	case "inspect":
		foreground, err := terminal.InspectForeground()
		if err != nil || foreground == nil {
			return nil, err
		}
		return foreground, nil
	case "activity":
		return terminal.InspectActivity()
	}
	if value == nil || !containsString(terminalSignals, *value) {
		return nil, invalid("Invalid option: expected one of %v", terminalSignals)
	}
	return terminal.SignalForeground(subprocess.TerminalSignal(*value))
}

// ResizeTerminal resizes an allocated terminal without replacing its process.
func (r *RemoteProcesses) ResizeTerminal(id SshProcessId, cols, rows int) error {
	record, err := r.record(id)
	if err != nil {
		return err
	}
	record.mu.Lock()
	terminal := record.terminal
	record.mu.Unlock()
	if terminal == nil {
		return errors.New("SSH handle does not own a terminal")
	}
	return terminal.Resize(cols, rows)
}

// Close stops every owned process on lease expiry or disconnect.
func (r *RemoteProcesses) Close() error {
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return nil
	}
	r.closing = true
	ids := make([]SshProcessId, 0, len(r.records))
	for id := range r.records {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() { defer wg.Done(); r.release(id) }()
	}
	wg.Wait()
	r.mu.Lock()
	for r.cleanups > 0 {
		r.cleanupsIdle.Wait()
	}
	errs := r.cleanupErrs
	r.mu.Unlock()
	if len(errs) > 0 {
		return &AggregateError{Message: "SSH remote process cleanup failed", Errors: errs}
	}
	return nil
}

// AggregateError mirrors JS AggregateError.
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string   { return e.Message }
func (e *AggregateError) Unwrap() []error { return e.Errors }

func (r *RemoteProcesses) trackCleanup(work func() error) {
	// A counter under mu (not a WaitGroup): completions may begin cleanup
	// while Close is already waiting.
	r.mu.Lock()
	r.cleanups++
	r.mu.Unlock()
	err := work()
	r.mu.Lock()
	if err != nil {
		r.cleanupErrs = append(r.cleanupErrs, err)
	}
	r.cleanups--
	if r.cleanups == 0 {
		r.cleanupsIdle.Broadcast()
	}
	r.mu.Unlock()
}

func (r *RemoteProcesses) release(id SshProcessId) {
	r.mu.Lock()
	record := r.records[id]
	r.mu.Unlock()
	if record == nil {
		return
	}
	record.mu.Lock()
	if record.releaseDone != nil {
		done := record.releaseDone
		record.mu.Unlock()
		<-done
		return
	}
	record.releaseDone = make(chan struct{})
	record.mu.Unlock()
	defer close(record.releaseDone)
	r.trackCleanup(func() error {
		record.expiry.Stop()
		record.cancel(errors.New("SSH process reservation closed"))
		<-record.preparing
		record.mu.Lock()
		endpoints := make([]*streamEndpoint, 0, len(record.endpoints))
		for _, endpoint := range record.endpoints {
			endpoints = append(endpoints, endpoint)
		}
		startDone := record.startDone
		record.mu.Unlock()
		for _, endpoint := range endpoints {
			closeEndpoint(endpoint)
		}
		if startDone != nil {
			<-startDone
		}
		record.mu.Lock()
		ordinary, terminal := record.ordinary, record.terminal
		record.mu.Unlock()
		var failure error
		if ordinary != nil {
			ordinary.Terminate()
			if _, err := ordinary.WaitForExit(nil); err != nil {
				failure = err
			}
		}
		if terminal != nil {
			if err := terminal.Terminate(); err != nil && failure == nil {
				failure = err
			}
		}
		r.mu.Lock()
		if r.records[id] == record {
			delete(r.records, id)
		}
		r.mu.Unlock()
		if err := r.removeAll(record.directory); err != nil && failure == nil {
			failure = err
		}
		return failure
	})
}

func (r *RemoteProcesses) finishFailed(id SshProcessId, record *processRecord, result *completionFuture) {
	record.expiry.Stop()
	record.mu.Lock()
	ordinary, terminal := record.ordinary, record.terminal
	record.mu.Unlock()
	if ordinary != nil {
		ordinary.Terminate()
		_, _ = ordinary.WaitForExit(nil)
	}
	if terminal != nil {
		_ = terminal.Terminate()
	}
	r.rememberCompleted(id, record, result)
}

func (r *RemoteProcesses) rememberCompleted(id SshProcessId, record *processRecord, result *completionFuture) {
	r.mu.Lock()
	record.mu.Lock()
	releasing := record.releaseDone != nil
	record.mu.Unlock()
	if r.records[id] != record || releasing {
		r.mu.Unlock()
		return
	}
	delete(r.records, id)
	r.completed[id] = result
	r.completedOrder = append(r.completedOrder, id)
	if len(r.completed) > r.limit*4 {
		oldest := r.completedOrder[0]
		r.completedOrder = r.completedOrder[1:]
		delete(r.completed, oldest)
	}
	r.mu.Unlock()
	r.trackCleanup(func() error {
		for _, endpoint := range record.endpoints {
			closeEndpoint(endpoint)
		}
		return r.removeAll(record.directory)
	})
}

// endpoint listens on one private unix socket authenticated by a fresh
// 256-bit key; the first authenticated connection wins.
func (r *RemoteProcesses) endpoint(path string) (*streamEndpoint, error) {
	psk := make([]byte, 32)
	if _, err := rand.Read(psk); err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if unix, ok := listener.(*net.UnixListener); ok {
		unix.SetUnlinkOnClose(true)
	}
	endpoint := &streamEndpoint{
		SshStreamEndpoint: SshStreamEndpoint{Path: path, Capability: hex.EncodeToString(psk)},
		psk:               psk, listener: listener, pending: map[net.Conn]struct{}{}, connected: make(chan struct{}),
	}
	if err := os.Chmod(path, 0o600); err != nil {
		closeEndpoint(endpoint)
		return nil, err
	}
	handshakeTimeout := time.Duration(r.preparationMs) * time.Millisecond
	slots := make(chan struct{}, 8) // server.maxConnections
	endpoint.accepting.Add(1)
	go func() {
		defer endpoint.accepting.Done()
		for {
			raw, err := listener.Accept()
			if err != nil {
				endpoint.settle(nil, errors.New("SSH stream reservation closed"))
				return
			}
			select {
			case slots <- struct{}{}:
			default:
				_ = raw.Close()
				continue
			}
			endpoint.mu.Lock()
			endpoint.pending[raw] = struct{}{}
			endpoint.mu.Unlock()
			endpoint.accepting.Add(1)
			go func() {
				defer endpoint.accepting.Done()
				defer func() { <-slots }()
				secured, err := AcceptStream(raw, psk, handshakeTimeout)
				endpoint.mu.Lock()
				delete(endpoint.pending, raw)
				taken := endpoint.settled
				endpoint.mu.Unlock()
				if err != nil {
					return
				}
				if taken {
					_ = secured.Close()
					return
				}
				endpoint.settle(secured, nil)
				endpoint.mu.Lock()
				owned := endpoint.socket == secured
				endpoint.mu.Unlock()
				if !owned {
					_ = secured.Close()
					return
				}
				_ = listener.Close()
			}()
		}
	}()
	return endpoint, nil
}
