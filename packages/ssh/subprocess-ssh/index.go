// Port of DSH packages/ssh/subprocess-ssh/src/index.ts.
//
// Remote subprocess and PTY handles with independent SSH streams and
// helper-owned process lifetimes. The SSH provider is paired with the SSH
// filesystem; the remote helper selects POSIX process ownership.

package subprocessssh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// Name is the Cordis plugin name (DSH: the SshSubprocessRuntime class).
const Name = "SshSubprocessRuntime"

// Connection is the `ctx.ssh` surface this provider uses; *ssh.SshConnection
// implements it (Go seam for DSH's test doubles of the `ssh` service).
type Connection interface {
	Request(ctx context.Context, method string, params any, wait bool) (json.RawMessage, error)
	ConnectStream(ctx context.Context, endpoint ssh.SshStreamEndpoint) (net.Conn, error)
	Dispose() error
}

// Host standard streams for `inherit` output (test seam).
var (
	hostStdout io.Writer = os.Stdout
	hostStderr io.Writer = os.Stderr
)

// RemoteCleanupError is DSH's `RemoteCleanupError extends AggregateError`:
// an allocation failure whose remote cleanup could not be confirmed.
type RemoteCleanupError struct {
	ssh.AggregateError
}

func (e *RemoteCleanupError) Unwrap() []error { return e.Errors }

func invalid(format string, args ...any) error {
	return &ssh.ValidationError{Message: fmt.Sprintf(format, args...)}
}

func request[T any](ctx context.Context, connection Connection, method string, params any, schema ssh.Schema[T], wait bool) (T, error) {
	var zero T
	raw, err := connection.Request(ctx, method, params, wait)
	if err != nil {
		return zero, err
	}
	return schema(raw)
}

func strictObject(raw json.RawMessage, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalid("Invalid input: expected object")
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			return nil, invalid("Unrecognized key: %q", key)
		}
	}
	return fields, nil
}

// emptyObject is `z.object({}).strict()`.
func emptyObject(raw json.RawMessage) (struct{}, error) {
	_, err := strictObject(raw)
	return struct{}{}, err
}

func positiveInt(raw json.RawMessage) (int, error) {
	var value float64
	if json.Unmarshal(raw, &value) != nil || value != float64(int64(value)) || value <= 0 || string(raw) == "null" {
		return 0, invalid("Invalid input: expected positive int")
	}
	return int(value), nil
}

// startedSchema is `z.object({ pid: z.number().int().positive() }).strict()`.
func startedSchema(raw json.RawMessage) (int, error) {
	fields, err := strictObject(raw, "pid")
	if err != nil {
		return 0, err
	}
	pid, ok := fields["pid"]
	if !ok {
		return 0, invalid("Invalid input: expected number at pid")
	}
	return positiveInt(pid)
}

// remotePath is DSH `remotePath`.
func remotePath(raw json.RawMessage) (string, error) {
	value, err := ssh.String(raw)
	if err != nil {
		return "", err
	}
	if !ssh.IsRemotePath(value) {
		return "", invalid("expected an absolute POSIX path")
	}
	return value, nil
}

// environmentSchema is the inline terminal-environment schema.
func environmentSchema(raw json.RawMessage) (subprocess.TerminalEnvironment, error) {
	fields, err := strictObject(raw, "platform", "defaultShell")
	if err != nil {
		return subprocess.TerminalEnvironment{}, err
	}
	var facts subprocess.TerminalEnvironment
	if json.Unmarshal(fields["platform"], &facts.Platform) != nil || (facts.Platform != "posix" && facts.Platform != "windows") {
		return facts, invalid("Invalid option at platform")
	}
	if shell, ok := fields["defaultShell"]; ok {
		if facts.DefaultShell, err = ssh.String(shell); err != nil {
			return facts, err
		}
	}
	return facts, nil
}

func outcomeOf(result ssh.Completion) subprocess.Outcome {
	outcome := subprocess.Outcome{ExitCode: result.Outcome.ExitCode}
	if result.Outcome.Signal != nil {
		outcome.Signal = *result.Outcome.Signal
	}
	return outcome
}

func wireOutput(mode subprocess.OutputMode) any {
	if mode.IsCollect() {
		collect := map[string]any{"maxBytes": mode.Collect.MaxBytes}
		if mode.Collect.Spill != nil {
			collect["spill"] = map[string]any{"maxBytes": mode.Collect.Spill.MaxBytes}
		}
		return collect
	}
	return string(mode.Kind)
}

// wireSpec is `{ ...spec, signal: undefined, env: environment(spec.env) }`.
func wireSpec(spec subprocess.SpawnSpec) map[string]any {
	stdio := map[string]any{"stdout": wireOutput(spec.Stdio.Stdout), "stderr": wireOutput(spec.Stdio.Stderr)}
	switch spec.Stdio.Stdin.Kind {
	case subprocess.StdinData:
		stdio["stdin"] = map[string]any{"data": spec.Stdio.Stdin.Data}
	default:
		stdio["stdin"] = string(spec.Stdio.Stdin.Kind)
	}
	if spec.Stdio.Control != "" {
		stdio["control"] = spec.Stdio.Control
	}
	params := map[string]any{"argv": spec.Argv, "cwd": spec.Cwd, "stdio": stdio, "graceMs": spec.GraceMs}
	if spec.Env != nil {
		params["env"] = spec.Env
	}
	return params
}

// future is one settle-once result.
type future[T any] struct {
	done  chan struct{}
	value T
	err   error
}

func newFuture[T any]() *future[T] { return &future[T]{done: make(chan struct{})} }

func (f *future[T]) resolve(value T, err error) {
	f.value, f.err = value, err
	close(f.done)
}

func (f *future[T]) wait() (T, error) {
	<-f.done
	return f.value, f.err
}

// collectedOutput is one collect-mode stream reconstructed from helper
// snapshots in whole-stream byte coordinates.
type collectedOutput struct {
	owner     *remoteProcess
	name      string
	maxBytes  int64
	mu        sync.Mutex
	collector *subprocesslocal.OutputCollector
	base      int64
	total     int64
	finalized bool
}

func (c *collectedOutput) update(snapshot ssh.OutputSnapshot, final bool) error {
	data, err := base64.StdEncoding.DecodeString(snapshot.Tail)
	if err != nil {
		return err
	}
	if int64(len(data)) > c.maxBytes || snapshot.TotalBytes < int64(len(data)) {
		return errors.New("SSH helper returned invalid collected output coordinates")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finalized {
		return nil
	}
	if snapshot.TotalBytes < c.total {
		return errors.New("SSH helper rewound collected output")
	}
	c.finalized = final
	c.collector = subprocesslocal.NewOutputCollector(c.maxBytes, c.name, nil)
	c.collector.Push(data)
	c.base = snapshot.TotalBytes - int64(len(data))
	c.total = snapshot.TotalBytes
	return nil
}

// ReadFromByte reads in whole-stream coordinates; the spill path appears
// once the helper reported it.
func (c *collectedOutput) ReadFromByte(offset int64) subprocess.OutputRead {
	c.mu.Lock()
	collector, base := c.collector, c.base
	c.mu.Unlock()
	read := collector.ReadFromByte(offset - base)
	read.NextOffset += base
	read.SpillPath = c.owner.spill(c.name)
	return read
}

// remoteProcess is one remote ordinary process; stdin and control remain
// usable during asynchronous SSH allocation.
type remoteProcess struct {
	ssh  Connection
	spec subprocess.SpawnSpec

	inbound, out, err, toControl, fromControl *passThrough
	control                                   *controlChannel
	collected                                 subprocess.CollectedOutputs
	collections                               map[string]*collectedOutput
	drains                                    map[string]chan struct{}

	controller context.Context
	abort      context.CancelCauseFunc

	started  chan struct{}
	startErr error
	result   *future[subprocess.Outcome]
	settled  chan struct{}
	// streamsClosed closes once every allocated socket closed.
	streamsClosed chan struct{}

	mu          sync.Mutex
	id          ssh.SshProcessId
	sockets     []*trackedSocket
	quiescent   bool
	committed   bool
	termination *future[struct{}]
	detachAbort func() bool
	spills      map[string]string
}

func newRemoteProcess(connection Connection, spec subprocess.SpawnSpec) *remoteProcess {
	r := &remoteProcess{
		ssh: connection, spec: spec,
		inbound: newPassThrough(), out: newPassThrough(), err: newPassThrough(),
		toControl: newPassThrough(), fromControl: newPassThrough(),
		collections: map[string]*collectedOutput{}, drains: map[string]chan struct{}{},
		started: make(chan struct{}), result: newFuture[subprocess.Outcome](), settled: make(chan struct{}),
		streamsClosed: make(chan struct{}), detachAbort: func() bool { return false },
	}
	r.controller, r.abort = context.WithCancelCause(context.Background())
	if spec.Stdio.Control != "" {
		r.control = &controlChannel{outgoing: r.toControl, incoming: r.fromControl}
	}
	for _, name := range []string{"stdout", "stderr"} {
		mode := spec.Stdio.Stdout
		if name == "stderr" {
			mode = spec.Stdio.Stderr
		}
		if !mode.IsCollect() {
			continue
		}
		c := &collectedOutput{owner: r, name: name, maxBytes: mode.Collect.MaxBytes,
			collector: subprocesslocal.NewOutputCollector(mode.Collect.MaxBytes, name, nil)}
		r.collections[name] = c
		if name == "stdout" {
			r.collected.Stdout = c
		} else {
			r.collected.Stderr = c
		}
	}
	if spec.Signal != nil {
		r.detachAbort = context.AfterFunc(spec.Signal, r.Terminate)
	}
	go r.run()
	return r
}

func (r *remoteProcess) spill(name string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.spills[name]
}

func (r *remoteProcess) Stdin() io.WriteCloser {
	if r.spec.Stdio.Stdin.Kind != subprocess.StdinPipe {
		return nil
	}
	return writeCloser{r.inbound}
}

// writeCloser exposes a pass-through's writable side; Close is `end()`.
type writeCloser struct{ p *passThrough }

func (w writeCloser) Write(data []byte) (int, error) { return w.p.Write(data) }
func (w writeCloser) Close() error                   { w.p.End(); return nil }

func (r *remoteProcess) Stdout() io.ReadCloser {
	if r.spec.Stdio.Stdout.Kind != subprocess.OutputPipe {
		return nil
	}
	return r.out
}

func (r *remoteProcess) Stderr() io.ReadCloser {
	if r.spec.Stdio.Stderr.Kind != subprocess.OutputPipe {
		return nil
	}
	return r.err
}

func (r *remoteProcess) Control() io.ReadWriteCloser {
	if r.control == nil {
		return nil
	}
	return r.control
}

func (r *remoteProcess) Collected() subprocess.CollectedOutputs { return r.collected }

func (r *remoteProcess) Done() (subprocess.Outcome, error) { return r.result.wait() }

func (r *remoteProcess) Settled() <-chan struct{} { return r.result.done }

func (r *remoteProcess) run() {
	r.startErr = r.start()
	close(r.started)
	go func() {
		if r.startErr == nil {
			r.mu.Lock()
			sockets := append([]*trackedSocket{}, r.sockets...)
			r.mu.Unlock()
			for _, socket := range sockets {
				<-socket.closed
			}
		}
		close(r.streamsClosed)
	}()
	outcome, err := r.finish()
	if err != nil {
		r.Terminate()
		r.mu.Lock()
		sockets := append([]*trackedSocket{}, r.sockets...)
		r.mu.Unlock()
		for _, socket := range sockets {
			_ = socket.Close()
		}
		for _, stream := range []*passThrough{r.inbound, r.out, r.err, r.toControl, r.fromControl} {
			stream.destroy(err)
		}
	}
	r.result.resolve(outcome, err)
}

func (r *remoteProcess) finish() (subprocess.Outcome, error) {
	if r.startErr != nil {
		return subprocess.Outcome{}, r.startErr
	}
	r.mu.Lock()
	id := r.id
	r.mu.Unlock()
	result, err := request(context.Background(), r.ssh, "process.done", map[string]any{"id": id}, ssh.ParseCompletion, true)
	if err != nil {
		return subprocess.Outcome{}, err
	}
	r.drainOutput()
	r.mu.Lock()
	r.spills = result.Spills
	r.mu.Unlock()
	for _, name := range []string{"stdout", "stderr"} {
		snapshot, ok := result.Collected[name]
		collection := r.collections[name]
		if ok != (collection != nil) {
			return subprocess.Outcome{}, errors.New("SSH helper returned mismatched output collection modes")
		}
		if ok {
			if err := collection.update(snapshot, true); err != nil {
				return subprocess.Outcome{}, err
			}
		}
	}
	return outcomeOf(result), nil
}

func (r *remoteProcess) mode(name string) subprocess.OutputMode {
	if name == "stdout" {
		return r.spec.Stdio.Stdout
	}
	return r.spec.Stdio.Stderr
}

func (r *remoteProcess) start() (err error) {
	if r.spec.Signal != nil && r.spec.Signal.Err() != nil {
		return context.Cause(r.spec.Signal)
	}
	prepared, err := request(r.controller, r.ssh, "process.prepare", wireSpec(r.spec), ssh.ParsePrepared, false)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.id = prepared.ID
	r.mu.Unlock()
	defer func() {
		if err == nil {
			return
		}
		r.Terminate()
		r.mu.Lock()
		termination, sockets := r.termination, append([]*trackedSocket{}, r.sockets...)
		r.mu.Unlock()
		if termination != nil {
			_, _ = termination.wait()
		}
		for _, socket := range sockets {
			_ = socket.Close()
		}
	}()
	names := make([]string, 0, len(prepared.Streams))
	for _, name := range ssh.StreamChannels {
		if _, ok := prepared.Streams[name]; ok {
			names = append(names, name)
		}
	}
	connected := make([]net.Conn, len(names))
	failures := make([]error, len(names))
	var group sync.WaitGroup
	for i, name := range names {
		group.Add(1)
		go func() {
			defer group.Done()
			connected[i], failures[i] = r.ssh.ConnectStream(r.controller, prepared.Streams[name])
		}()
	}
	group.Wait()
	if failure := errors.Join(failures...); failure != nil {
		for _, conn := range connected {
			if conn != nil {
				_ = conn.Close()
			}
		}
		for _, failure := range failures {
			if failure != nil {
				return failure
			}
		}
	}
	sockets := make([]*trackedSocket, len(connected))
	for i, conn := range connected {
		sockets[i] = track(conn)
	}
	r.mu.Lock()
	r.sockets = sockets
	r.mu.Unlock()
	for i, name := range names {
		r.wire(name, sockets[i])
	}
	if r.controller.Err() != nil {
		return context.Cause(r.controller)
	}
	r.mu.Lock()
	id := r.id
	r.mu.Unlock()
	if _, err := request(r.controller, r.ssh, "process.start", map[string]any{"id": id}, emptyObject, false); err != nil {
		return err
	}
	r.mu.Lock()
	r.committed = true
	r.mu.Unlock()
	return nil
}

// wire connects one authenticated socket to its public stream.
func (r *remoteProcess) wire(name string, socket *trackedSocket) {
	switch name {
	case "stdout", "stderr":
		mode := r.mode(name)
		if collection := r.collections[name]; collection != nil {
			peer := ssh.NewSshRpcPeer(socket, socket, ssh.OutputSnapshotFrameLimit(int(mode.Collect.MaxBytes)), 1,
				func(_ context.Context, method string, raw json.RawMessage) (any, error) {
					if method != "snapshot" {
						return nil, errors.New("Unexpected SSH output-stream operation")
					}
					snapshot, err := ssh.ParseOutputSnapshot(raw)
					if err != nil {
						return nil, err
					}
					return nil, collection.update(snapshot, false)
				})
			go func() {
				<-peer.Done()
				_ = socket.Close()
			}()
			return
		}
		endSocket(socket)
		drained := make(chan struct{})
		r.drains[name] = drained
		if mode.Kind == subprocess.OutputInherit {
			host := hostStdout
			if name == "stderr" {
				host = hostStderr
			}
			go func() {
				_, _ = io.Copy(host, socket)
				_ = socket.Close()
				close(drained)
			}()
			return
		}
		output := r.out
		if name == "stderr" {
			output = r.err
		}
		output.attach(func() { _ = socket.Close() })
		go func() {
			_, _ = io.Copy(output, socket)
			output.End()
			_ = socket.Close()
			close(drained)
		}()
	case "stdin":
		go func() {
			if _, err := io.Copy(socket, r.inbound); err == nil {
				endSocket(socket)
			}
			_, _ = io.Copy(io.Discard, socket)
			_ = socket.Close()
		}()
	case "control":
		var group sync.WaitGroup
		group.Add(2)
		go func() {
			defer group.Done()
			if _, err := io.Copy(socket, r.toControl); err == nil {
				endSocket(socket)
			}
		}()
		go func() {
			defer group.Done()
			_, _ = io.Copy(r.fromControl, socket)
			r.fromControl.End()
		}()
		go func() {
			group.Wait()
			_ = socket.Close()
		}()
	default:
		_ = socket.Close()
	}
}

// Terminate starts remote termination once; an unconfirmed termination
// releases the helper lease by disposing the connection.
func (r *remoteProcess) Terminate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.quiescent || r.termination != nil {
		return
	}
	if !r.committed {
		r.abort(errors.New("SSH process terminated before launch acknowledgement"))
	}
	if r.id == "" {
		return
	}
	id := r.id
	termination := newFuture[struct{}]()
	r.termination = termination
	go func() {
		_, err := request(context.Background(), r.ssh, "process.terminate", map[string]any{"id": id}, ssh.Null, false)
		if err == nil {
			r.mu.Lock()
			r.quiescent = true
			r.mu.Unlock()
			r.detachAbort()
		} else {
			// A connection unable to confirm termination must release its helper lease.
			go func() { _ = r.ssh.Dispose() }()
		}
		termination.resolve(struct{}{}, err)
	}()
}

func (r *remoteProcess) closeStreams() {
	r.mu.Lock()
	sockets := append([]*trackedSocket{}, r.sockets...)
	r.mu.Unlock()
	for _, socket := range sockets {
		_ = socket.Close()
	}
	for _, stream := range []*passThrough{r.inbound, r.out, r.err, r.toControl, r.fromControl} {
		stream.destroy(nil)
	}
}

// WaitForExit is bounded by ctx: a cancelled observation reports false
// without terminating anything.
func (r *remoteProcess) WaitForExit(ctx context.Context) (bool, error) {
	r.mu.Lock()
	quiescent := r.quiescent
	r.mu.Unlock()
	if quiescent {
		return true, nil
	}
	if ctx == nil {
		return r.observeExit(nil)
	}
	if ctx.Err() != nil {
		return false, nil
	}
	type observation struct {
		value bool
		err   error
	}
	observed := make(chan observation, 1)
	go func() {
		value, err := r.observeExit(ctx)
		observed <- observation{value, err}
	}()
	select {
	case result := <-observed:
		if ctx.Err() != nil && result.err != nil {
			return false, nil
		}
		return result.value, result.err
	case <-ctx.Done():
		return false, nil
	}
}

func (r *remoteProcess) observeExit(ctx context.Context) (bool, error) {
	<-r.started
	r.mu.Lock()
	termination, id := r.termination, r.id
	r.mu.Unlock()
	if r.startErr != nil {
		// Startup errors remain on done; a prepared process must first finish termination.
		if termination != nil {
			if _, err := termination.wait(); err != nil {
				return false, err
			}
		}
		r.markQuiescent()
		return true, nil
	}
	if termination != nil {
		_, err := termination.wait()
		return err == nil, err
	}
	result, err := request(ctx, r.ssh, "process.wait", map[string]any{"id": id}, ssh.Bool, true)
	if err != nil {
		return false, err
	}
	if result {
		r.markQuiescent()
	}
	return result, nil
}

func (r *remoteProcess) markQuiescent() {
	r.mu.Lock()
	r.quiescent = true
	r.mu.Unlock()
	r.detachAbort()
}

// drainOutput waits for piped and inherited output to finish arriving,
// bounded by the grace period.
func (r *remoteProcess) drainOutput() {
	timer := time.NewTimer(time.Duration(r.spec.GraceMs * float64(time.Millisecond)))
	defer timer.Stop()
	for _, name := range []string{"stdout", "stderr"} {
		drained, ok := r.drains[name]
		if !ok {
			continue
		}
		output := r.out
		if name == "stderr" {
			output = r.err
		}
		select {
		case <-drained:
		case <-output.endedCh:
		case <-timer.C:
			return
		}
	}
}

// SshSubprocessRuntime is the SSH `ctx.subprocess` provider.
type SshSubprocessRuntime struct {
	ssh Connection

	lifetime context.Context
	cancel   context.CancelCauseFunc

	mu          sync.Mutex
	live        map[*remoteProcess]struct{}
	terminals   map[*terminalHandle]struct{}
	allocations map[*future[*terminalHandle]]struct{}
}

var _ subprocess.Runtime = (*SshSubprocessRuntime)(nil)

// NewSshSubprocessRuntime builds the provider over a connection; Dispose is
// its effect cleanup.
func NewSshSubprocessRuntime(connection Connection) *SshSubprocessRuntime {
	r := &SshSubprocessRuntime{
		ssh: connection, live: map[*remoteProcess]struct{}{}, terminals: map[*terminalHandle]struct{}{},
		allocations: map[*future[*terminalHandle]]struct{}{},
	}
	r.lifetime, r.cancel = context.WithCancelCause(context.Background())
	return r
}

// Dispose refuses new work, terminates live processes and terminals, and
// joins pending terminal allocations; unconfirmed cleanups are aggregated.
func (r *SshSubprocessRuntime) Dispose() error {
	r.cancel(errors.New("SSH subprocess provider disposed"))
	r.mu.Lock()
	live := make([]*remoteProcess, 0, len(r.live))
	for handle := range r.live {
		live = append(live, handle)
	}
	allocations := make([]*future[*terminalHandle], 0, len(r.allocations))
	for allocation := range r.allocations {
		allocations = append(allocations, allocation)
	}
	terminals := make([]*terminalHandle, 0, len(r.terminals))
	for handle := range r.terminals {
		terminals = append(terminals, handle)
	}
	r.mu.Unlock()
	for _, handle := range live {
		handle.Terminate()
	}
	var mu sync.Mutex
	var failures []error
	fail := func(err error) {
		mu.Lock()
		failures = append(failures, err)
		mu.Unlock()
	}
	var group sync.WaitGroup
	for _, handle := range live {
		group.Go(func() {
			defer handle.closeStreams()
			if _, err := handle.WaitForExit(nil); err != nil {
				fail(err)
			}
		})
	}
	for _, allocation := range allocations {
		group.Go(func() {
			var cleanup *RemoteCleanupError
			if _, err := allocation.wait(); errors.As(err, &cleanup) {
				fail(err)
			}
		})
	}
	for _, handle := range terminals {
		group.Go(func() {
			if err := handle.Terminate(); err != nil {
				fail(err)
			}
		})
	}
	group.Wait()
	if len(failures) > 0 {
		return &ssh.AggregateError{Message: "SSH process cleanup could not be confirmed", Errors: failures}
	}
	return nil
}

// ResolveExecutable resolves remotely; a remote lookup miss is
// SUBPROCESS_EXECUTABLE_NOT_FOUND, other failures pass through.
func (r *SshSubprocessRuntime) ResolveExecutable(ctx context.Context, command string, env map[string]string) (string, error) {
	params := map[string]any{"command": command}
	if env != nil {
		params["env"] = env
	}
	resolved, err := request(ctx, r.ssh, "executable", params, remotePath, false)
	var remote *ssh.RemoteOperationError
	if errors.As(err, &remote) && remote.Code == "SUBPROCESS_EXECUTABLE_NOT_FOUND" {
		return "", subprocess.NewExecutableNotFoundError(remote.Message, err)
	}
	return resolved, err
}

// TerminalEnvironment validates remote shell facts.
func (r *SshSubprocessRuntime) TerminalEnvironment(ctx context.Context) (subprocess.TerminalEnvironment, error) {
	return request(ctx, r.ssh, "terminal.environment", map[string]any{}, environmentSchema, false)
}

// Spawn admits one remote process; allocation continues asynchronously.
func (r *SshSubprocessRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	if r.lifetime.Err() != nil {
		return nil, context.Cause(r.lifetime)
	}
	if spec.Signal != nil && spec.Signal.Err() != nil {
		return nil, context.Cause(spec.Signal)
	}
	handle := newRemoteProcess(r.ssh, spec)
	r.mu.Lock()
	r.live[handle] = struct{}{}
	r.mu.Unlock()
	go func() {
		if _, err := handle.Done(); err != nil {
			return
		}
		if _, err := handle.WaitForExit(nil); err != nil {
			return
		}
		<-handle.streamsClosed
		r.mu.Lock()
		delete(r.live, handle)
		r.mu.Unlock()
	}()
	return handle, nil
}

// SpawnTerminal allocates one remote PTY session; disposal joins a pending
// allocation.
func (r *SshSubprocessRuntime) SpawnTerminal(spec subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	if r.lifetime.Err() != nil {
		return nil, context.Cause(r.lifetime)
	}
	signal, releaseSignal := mergeTerminalSignal(spec.Signal, r.lifetime)
	if signal.Err() != nil {
		releaseSignal()
		return nil, context.Cause(signal)
	}
	allocation := newFuture[*terminalHandle]()
	r.mu.Lock()
	r.allocations[allocation] = struct{}{}
	r.mu.Unlock()
	handle, err := r.createTerminal(spec, signal, releaseSignal)
	allocation.resolve(handle, err)
	r.mu.Lock()
	delete(r.allocations, allocation)
	r.mu.Unlock()
	if err != nil {
		// The merged signal only watched the allocation; nothing publishes it.
		releaseSignal()
		return nil, err
	}
	return handle, nil
}

// mergeTerminalSignal is DSH's `AbortSignal.any([spec.signal, lifetime])`.
//
// The composite is watched from both sources and must be released once the
// terminal it guards ends: Node detaches the `abort` listener on terminate, and
// Go's `context.AfterFunc`/`WithCancelCause` otherwise keep the composite (and
// its watcher on the lifetime) alive for every terminal ever spawned
// (AUDIT-2026-12-03 #16).
func mergeTerminalSignal(specSignal, lifetime context.Context) (context.Context, func()) {
	if specSignal == nil {
		return lifetime, func() {}
	}
	merged, cancel := context.WithCancelCause(specSignal)
	stop := context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
	var once sync.Once
	return merged, func() {
		once.Do(func() {
			stop()
			cancel(nil)
		})
	}
}

func (r *SshSubprocessRuntime) createTerminal(spec subprocess.TerminalSpawnSpec, signal context.Context, releaseSignal func()) (handle *terminalHandle, err error) {
	connection := r.ssh
	terminal := map[string]any{"rows": spec.Rows, "cols": spec.Cols, "terminalType": spec.TerminalType}
	if spec.ShellActivity {
		terminal["shellActivity"] = true
	}
	params := map[string]any{"argv": spec.Argv, "cwd": spec.Cwd, "graceMs": spec.GraceMs, "terminal": terminal}
	if spec.Env != nil {
		params["env"] = spec.Env
	}
	prepared, err := request(signal, connection, "process.prepare", params, ssh.ParsePrepared, false)
	if err != nil {
		return nil, err
	}
	id := prepared.ID
	var socket net.Conn
	defer func() {
		if err == nil {
			return
		}
		if socket != nil {
			_ = socket.Close()
		}
		if _, cleanupErr := request(context.Background(), connection, "process.terminate", map[string]any{"id": id}, ssh.Null, false); cleanupErr != nil {
			go func() { _ = connection.Dispose() }()
			handle, err = nil, &RemoteCleanupError{ssh.AggregateError{
				Message: "SSH terminal allocation failed and remote cleanup is unknown", Errors: []error{err, cleanupErr},
			}}
		}
	}()
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	endpoint, ok := prepared.Streams["terminal"]
	if !ok {
		return nil, invalid("Invalid input: expected object, received undefined")
	}
	if socket, err = connection.ConnectStream(signal, endpoint); err != nil {
		socket = nil
		return nil, err
	}
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	endSocket(socket)
	output := newPassThrough()
	attached := socket
	output.attach(func() { _ = attached.Close() })
	go func() {
		_, _ = io.Copy(output, attached)
		output.End()
	}()
	pid, err := request(signal, connection, "process.start", map[string]any{"id": id}, startedSchema, false)
	if err != nil {
		return nil, err
	}
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	done := newFuture[subprocess.Outcome]()
	go func() {
		result, err := request(context.Background(), connection, "process.done", map[string]any{"id": id}, ssh.ParseCompletion, true)
		done.resolve(outcomeOf(result), err)
	}()
	// releaseSignal is installed before the handle is published, so a concurrent
	// disposal cannot observe the handle without its abort release.
	handle = &terminalHandle{runtime: r, ssh: connection, id: id, pid: pid, socket: socket, output: output, done: done, releaseSignal: releaseSignal}
	handle.stopAbort = context.AfterFunc(signal, func() {
		if err := handle.Terminate(); err != nil {
			go func() { _ = connection.Dispose() }()
		}
	})
	r.mu.Lock()
	r.terminals[handle] = struct{}{}
	r.mu.Unlock()
	return handle, nil
}

// terminalHandle is one published remote terminal.
type terminalHandle struct {
	runtime   *SshSubprocessRuntime
	ssh       Connection
	id        ssh.SshProcessId
	pid       int
	socket    net.Conn
	output    *passThrough
	done      *future[subprocess.Outcome]
	stopAbort func() bool
	// releaseSignal detaches the merged abort signal; set by SpawnTerminal.
	releaseSignal func()

	mu      sync.Mutex
	closing *future[struct{}]
}

var _ subprocess.TerminalHandle = (*terminalHandle)(nil)

func (t *terminalHandle) Pid() int                          { return t.pid }
func (t *terminalHandle) Output() io.Reader                 { return t.output }
func (t *terminalHandle) Done() (subprocess.Outcome, error) { return t.done.wait() }
func (t *terminalHandle) Settled() <-chan struct{}          { return t.done.done }

func (t *terminalHandle) Write(data string) error {
	_, err := request(nil, t.ssh, "terminal.write", map[string]any{"id": t.id, "value": data}, ssh.Null, false)
	return err
}

func (t *terminalHandle) Resize(cols, rows int) error {
	_, err := request(nil, t.ssh, "terminal.resize", map[string]any{"id": t.id, "cols": cols, "rows": rows}, ssh.Null, false)
	return err
}

func (t *terminalHandle) InspectForeground() (*subprocess.TerminalForeground, error) {
	foreground, err := request(nil, t.ssh, "terminal.inspect", map[string]any{"id": t.id}, ssh.ParseForeground, false)
	if err != nil || foreground == nil {
		return nil, err
	}
	return &subprocess.TerminalForeground{ProcessGroupID: foreground.ProcessGroupID, InputWaiting: foreground.InputWaiting}, nil
}

func (t *terminalHandle) InspectActivity() (subprocess.TerminalActivity, error) {
	activity, err := request(nil, t.ssh, "terminal.activity", map[string]any{"id": t.id}, ssh.ParseTerminalActivity, false)
	return subprocess.TerminalActivity{State: activity.State, Revision: int(activity.Revision)}, err
}

func (t *terminalHandle) SignalForeground(signal subprocess.TerminalSignal) (int, error) {
	return request(nil, t.ssh, "terminal.signal", map[string]any{"id": t.id, "value": string(signal)}, positiveInt, false)
}

// Terminate confirms remote termination once; a failure leaves the handle
// live so termination can be retried.
func (t *terminalHandle) Terminate() error {
	t.mu.Lock()
	if t.closing != nil {
		closing := t.closing
		t.mu.Unlock()
		_, err := closing.wait()
		return err
	}
	closing := newFuture[struct{}]()
	t.closing = closing
	t.mu.Unlock()
	_, err := request(context.Background(), t.ssh, "process.terminate", map[string]any{"id": t.id}, ssh.Null, true)
	if err == nil {
		_ = t.socket.Close()
		t.output.destroy(nil)
		t.stopAbort()
		t.detachSignal()
		t.runtime.mu.Lock()
		delete(t.runtime.terminals, t)
		t.runtime.mu.Unlock()
	} else {
		t.mu.Lock()
		t.closing = nil
		t.mu.Unlock()
	}
	closing.resolve(struct{}{}, err)
	return err
}

// detachSignal releases the merged abort signal once; a terminal that was never
// terminated keeps it until the provider is disposed and the lifetime aborts it.
func (t *terminalHandle) detachSignal() {
	t.mu.Lock()
	release := t.releaseSignal
	t.releaseSignal = nil
	t.mu.Unlock()
	if release != nil {
		release()
	}
}

// Plugin is the Loader row `@deepseek-ai/dsh-subprocess-ssh`: it provides
// `ctx.subprocess`.
type Plugin struct {
	// Runtime is the mounted provider after Activate (Go-only test access).
	Runtime *SshSubprocessRuntime
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `static inject = ['ssh']`.
func (*Plugin) Inject() []string { return []string{ssh.ServiceName} }

// Activate provides `ctx.subprocess`; disposal joins remote cleanup and
// logs unconfirmed cleanups.
func (p *Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	connection, err := ctx.Require(ssh.Key)
	if err != nil {
		return err
	}
	runtime, err := Apply(ctx, connection)
	p.Runtime = runtime
	return err
}

// Apply mounts a runtime over connection on ctx and returns it.
func Apply(ctx cordis.Context, connection Connection) (*SshSubprocessRuntime, error) {
	runtime := NewSshSubprocessRuntime(connection)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			if err := runtime.Dispose(); err != nil {
				ctx.Logger().Error(err.Error(), map[string]any{"error": describe(err)})
			}
		})}
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Provide(subprocess.Key, subprocess.Runtime(runtime)); err != nil {
		return nil, err
	}
	return runtime, nil
}

func describe(err error) string {
	var aggregate *ssh.AggregateError
	if !errors.As(err, &aggregate) {
		return err.Error()
	}
	parts := make([]string, 0, len(aggregate.Errors))
	for _, inner := range aggregate.Errors {
		parts = append(parts, describe(inner))
	}
	return aggregate.Message + ": " + strings.Join(parts, "; ")
}
