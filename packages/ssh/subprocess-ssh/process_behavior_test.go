//go:build linux || darwin

// Ports DSH packages/ssh/subprocess-ssh/tests/process-behavior.spec.ts and
// stream-wait-lifecycle.spec.ts: remote process transport, output
// observations, caller-owned stream closure, bounded observations and
// managed cleanup through the public provider.

package subprocessssh

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

const processID = "fd897b7b-1b7e-4cd0-9b8d-06b354062d91"

func baseSpec() subprocess.SpawnSpec {
	return subprocess.SpawnSpec{
		Argv: []string{"/usr/bin/node", "-e", ""}, Cwd: "/workspace", GraceMs: 5,
		Stdio: subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Pipe(), Stderr: subprocess.Pipe()},
	}
}

func emptyResult() map[string]any {
	return map[string]any{"outcome": map[string]any{"exitCode": 0, "signal": nil}, "spills": map[string]any{}, "collected": map[string]any{}}
}

type procOptions struct {
	pause         string
	respectSignal bool
	failPrepare   error
	failStart     error
	failWait      error
	failTerminate error
	wait          *bool
}

type procTest struct {
	t        *testing.T
	runtime  *SshSubprocessRuntime
	ssh      *fakeSSH
	finished *settle
	gate     *gate
	started  chan struct{}
	mu       sync.Mutex
	peers    map[string][2]*probeConn
	closed   sync.Once
	disposal error
	options  *procOptions
}

func setupProcess(t *testing.T, options procOptions) *procTest {
	test := &procTest{t: t, finished: newSettle(), gate: newGate(), started: make(chan struct{}), peers: map[string][2]*probeConn{}, options: &options}
	var startedOnce sync.Once
	stage := func(name string, ctx context.Context) error {
		if name != options.pause {
			if options.respectSignal && ctx.Err() != nil {
				return errors.New("SSH operation cancelled")
			}
			return nil
		}
		if options.respectSignal {
			return test.gate.pass(ctx)
		}
		return test.gate.pass(nil)
	}
	test.ssh = &fakeSSH{}
	test.ssh.handler = func(ctx context.Context, method string, params map[string]any) (any, error) {
		switch method {
		case "process.prepare":
			if options.failPrepare != nil {
				return nil, options.failPrepare
			}
			if err := stage("prepare", ctx); err != nil {
				return nil, err
			}
			stdio, _ := params["stdio"].(map[string]any)
			names := []string{"stdout", "stderr"}
			if stdio["stdin"] == "pipe" {
				names = append(names, "stdin")
			}
			if stdio["control"] == "pipe" {
				names = append(names, "control")
			}
			streams := map[string]any{}
			for _, name := range names {
				streams[name] = map[string]any{"path": "/tmp/test-" + name, "capability": strings.Repeat("a", 64)}
			}
			return map[string]any{"id": processID, "streams": streams}, nil
		case "process.start":
			if err := stage("start", ctx); err != nil {
				return nil, err
			}
			if options.failStart != nil {
				return nil, options.failStart
			}
			startedOnce.Do(func() { close(test.started) })
			return map[string]any{}, nil
		case "process.done":
			return test.finished.wait()
		case "process.wait":
			if err := stage("wait", ctx); err != nil {
				return nil, err
			}
			if options.failWait != nil {
				return nil, options.failWait
			}
			if options.wait != nil {
				return *options.wait, nil
			}
			return true, nil
		case "process.terminate":
			if err := stage("terminate", ctx); err != nil {
				return nil, err
			}
			if test.options.failTerminate != nil {
				return nil, test.options.failTerminate
			}
			return nil, nil
		case "executable":
			return "/remote/bin/node", nil
		}
		return nil, errors.New("Unexpected SSH operation " + method)
	}
	test.ssh.connect = func(ctx context.Context, endpoint ssh.SshStreamEndpoint) (net.Conn, error) {
		if err := stage("connect", ctx); err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		host, remote := socketPair(t)
		test.mu.Lock()
		test.peers[strings.TrimPrefix(endpoint.Path, "/tmp/test-")] = [2]*probeConn{host, remote}
		test.mu.Unlock()
		return host, nil
	}
	test.runtime = NewSshSubprocessRuntime(test.ssh)
	t.Cleanup(func() {
		test.close()
		if options.failTerminate == nil && test.disposal != nil {
			t.Errorf("disposal error: %v", test.disposal)
		}
	})
	return test
}

func (p *procTest) close() {
	p.closed.Do(func() {
		p.gate.open()
		p.finished.resolve(emptyResult())
		p.mu.Lock()
		for _, peer := range p.peers {
			_ = peer[0].Close()
			_ = peer[1].Close()
		}
		p.mu.Unlock()
		p.disposal = p.runtime.Dispose()
	})
}

func (p *procTest) peer(name string) [2]*probeConn {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	peer, ok := p.peers[name]
	if !ok {
		p.t.Fatalf("stream %s has not been connected", name)
	}
	return peer
}

func (p *procTest) remote(name string) *probeConn { return p.peer(name)[1] }

func (p *procTest) spawn(spec subprocess.SpawnSpec) subprocess.Handle {
	p.t.Helper()
	handle, err := p.runtime.Spawn(spec)
	if err != nil {
		p.t.Fatal(err)
	}
	return handle
}

func (p *procTest) snapshots(name string, maxBytes int) func(tail string, total int64, method string) error {
	socket := p.remote(name)
	peer := ssh.NewSshRpcPeer(socket, socket, ssh.OutputSnapshotFrameLimit(maxBytes), 1, nil)
	p.t.Cleanup(func() { peer.Close(nil) })
	return func(tail string, total int64, method string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := ssh.Call(ctx, peer, method, map[string]any{"tail": base64.StdEncoding.EncodeToString([]byte(tail)), "totalBytes": total}, ssh.Null)
		return err
	}
}

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func endRemote(conn *probeConn, text string) {
	_, _ = conn.Write([]byte(text))
	_ = conn.CloseWrite()
}

func expectDone(t *testing.T, handle subprocess.Handle) {
	t.Helper()
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 || outcome.Signal != "" {
		t.Fatal(outcome, err)
	}
}

func expectExit(t *testing.T, handle subprocess.Handle, want bool) {
	t.Helper()
	if quiescent, err := handle.WaitForExit(nil); err != nil || quiescent != want {
		t.Fatal(quiescent, err)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestForwardsInheritedOutputWithoutEndingHostStreams(t *testing.T) {
	test := setupProcess(t, procOptions{})
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	previousOut, previousErr := hostStdout, hostStderr
	hostStdout, hostStderr = stdout, stderr
	t.Cleanup(func() { hostStdout, hostStderr = previousOut, previousErr })
	spec := baseSpec()
	spec.Stdio.Stdout, spec.Stdio.Stderr = subprocess.Inherit(), subprocess.Inherit()
	handle := test.spawn(spec)
	waitFor(t, test.started, "start")
	endRemote(test.remote("stdout"), "inherited output")
	endRemote(test.remote("stderr"), "inherited diagnostics")
	test.finished.resolve(emptyResult())
	expectDone(t, handle)
	eventually(t, func() bool {
		return strings.Contains(stdout.String(), "inherited output") && strings.Contains(stderr.String(), "inherited diagnostics")
	}, "inherited output")
	if handle.Stdout() != nil || handle.Collected().Stdout != nil || handle.Collected().Stderr != nil {
		t.Fatal("inherit exposed a stream")
	}
}

func TestBoundsOutputDrainingWhenOutputPeerRemainsOpen(t *testing.T) {
	test := setupProcess(t, procOptions{})
	handle := test.spawn(baseSpec())
	waitFor(t, test.started, "start")
	test.finished.resolve(emptyResult())
	expectDone(t, handle)
	if test.remote("stdout").destroyed() {
		t.Fatal("output peer destroyed")
	}
	expectExit(t, handle, true)
}

func TestObservesOutputTransportsClosedBeforeStartAcknowledgement(t *testing.T) {
	test := setupProcess(t, procOptions{pause: "start"})
	handle := test.spawn(baseSpec())
	waitFor(t, test.gate.entered, "start stage")
	for _, name := range []string{"stdout", "stderr"} {
		peer := test.peer(name)
		_ = peer[0].Close()
		_ = peer[1].Close()
	}
	test.gate.open()
	test.finished.resolve(emptyResult())
	expectDone(t, handle)
	expectExit(t, handle, true)
	test.close()
	if test.disposal != nil {
		t.Fatal(test.disposal)
	}
}

func TestKeepsStreamsIndependentAndForwardsEnvironmentRemovals(t *testing.T) {
	test := setupProcess(t, procOptions{})
	if resolved, err := test.runtime.ResolveExecutable(nil, "node", map[string]string{"PATH": "/remote/bin"}); err != nil || resolved != "/remote/bin/node" {
		t.Fatal(resolved, err)
	}
	spec := baseSpec()
	spec.Env = map[string]*string{"REMOVE": nil, "KEEP": subprocess.Str("value")}
	spec.Stdio.Stdin = subprocess.StdinMode{Kind: subprocess.StdinPipe}
	spec.Stdio.Control = "pipe"
	handle := test.spawn(spec)
	results := make([]string, 3)
	var group sync.WaitGroup
	for i, stream := range []io.Reader{handle.Stdout(), handle.Stderr(), handle.Control()} {
		group.Go(func() { results[i] = readAll(t, stream) })
	}
	_, _ = handle.Stdin().Write([]byte("ordinary input"))
	_ = handle.Stdin().Close()
	_, _ = handle.Control().Write([]byte("private input"))
	_ = handle.Control().(interface{ CloseWrite() error }).CloseWrite()
	waitFor(t, test.started, "start")
	if got := readAll(t, test.remote("stdin")); got != "ordinary input" {
		t.Fatal(got)
	}
	if got := readAll(t, test.remote("control")); got != "private input" {
		t.Fatal(got)
	}
	if test.remote("control").destroyed() {
		t.Fatal("control destroyed")
	}
	endRemote(test.remote("stdout"), "ordinary output")
	endRemote(test.remote("stderr"), "diagnostic output")
	endRemote(test.remote("control"), "private output")
	group.Wait()
	if !reflect.DeepEqual(results, []string{"ordinary output", "diagnostic output", "private output"}) {
		t.Fatal(results)
	}
	test.finished.resolve(emptyResult())
	expectDone(t, handle)
	expectExit(t, handle, true)
	expectExit(t, handle, true)
	prepare := test.ssh.find("process.prepare")
	if !reflect.DeepEqual(prepare.params["env"], map[string]any{"REMOVE": nil, "KEEP": "value"}) {
		t.Fatal(prepare.params)
	}
	handle.Terminate()
	if test.ssh.count("process.terminate") != 0 {
		t.Fatal("terminated a quiescent range")
	}
}

func collectSpec() subprocess.SpawnSpec {
	spec := baseSpec()
	spec.Stdio.Stdout = subprocess.Collected(subprocess.Collect{MaxBytes: 4})
	spec.Stdio.Stderr = subprocess.Collected(subprocess.Collect{MaxBytes: 4})
	return spec
}

func TestRetainsAuthoritativeCollectedOffsetsAfterLateSnapshots(t *testing.T) {
	test := setupProcess(t, procOptions{})
	handle := test.spawn(collectSpec())
	waitFor(t, test.started, "start")
	snapshot := test.snapshots("stdout", 4)
	if err := snapshot("cdef", 6, "snapshot"); err != nil {
		t.Fatal(err)
	}
	if got := handle.Collected().Stdout.ReadFromByte(0); !reflect.DeepEqual(got, subprocess.OutputRead{Text: "cdef", NextOffset: 6, Lossy: true}) {
		t.Fatal(got)
	}
	result := emptyResult()
	result["spills"] = map[string]any{"stdout": "/remote/spill"}
	result["collected"] = map[string]any{"stdout": map[string]any{"tail": base64.StdEncoding.EncodeToString([]byte("ghij")), "totalBytes": 10}, "stderr": map[string]any{"tail": "", "totalBytes": 0}}
	test.finished.resolve(result)
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
	_ = snapshot("x", 1, "snapshot")
	if got := handle.Collected().Stdout.ReadFromByte(8); !reflect.DeepEqual(got, subprocess.OutputRead{Text: "ij", NextOffset: 10, SpillPath: "/remote/spill"}) {
		t.Fatal(got)
	}
}

func TestRejectsInvalidRemoteSnapshots(t *testing.T) {
	for _, c := range []struct {
		tail  string
		total int64
		error string
	}{
		{"12345", 5, "invalid collected output coordinates"},
		{"abcd", 3, "invalid collected output coordinates"},
		{"a", 1, "rewound collected output"},
	} {
		t.Run(c.error, func(t *testing.T) {
			test := setupProcess(t, procOptions{})
			handle := test.spawn(collectSpec())
			waitFor(t, test.started, "start")
			snapshot := test.snapshots("stdout", 4)
			if err := snapshot("abcd", 4, "snapshot"); err != nil {
				t.Fatal(err)
			}
			if err := snapshot(c.tail, c.total, "snapshot"); err == nil || !strings.Contains(err.Error(), c.error) {
				t.Fatal(err)
			}
			if err := snapshot("a", 1, "unexpected"); err == nil || !strings.Contains(err.Error(), "Unexpected SSH output-stream operation") {
				t.Fatal(err)
			}
			if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "abcd" {
				t.Fatal(got)
			}
			result := emptyResult()
			result["collected"] = map[string]any{"stdout": map[string]any{"tail": "YWJjZA==", "totalBytes": 4}, "stderr": map[string]any{"tail": "", "totalBytes": 0}}
			test.finished.resolve(result)
			if _, err := handle.Done(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRejectsFinalOutputModeMismatchAndTerminates(t *testing.T) {
	test := setupProcess(t, procOptions{})
	handle := test.spawn(collectSpec())
	waitFor(t, test.started, "start")
	test.finished.resolve(emptyResult())
	if _, err := handle.Done(); err == nil || !strings.Contains(err.Error(), "mismatched output collection modes") {
		t.Fatal(err)
	}
	expectExit(t, handle, true)
	if test.ssh.count("process.terminate") != 1 {
		t.Fatal(test.ssh.methods())
	}
}

func TestJoinsCancellationDuringAllocationWithOneTermination(t *testing.T) {
	for _, pause := range []string{"prepare", "connect", "start"} {
		t.Run(pause, func(t *testing.T) {
			test := setupProcess(t, procOptions{pause: pause})
			ctx, cancel := context.WithCancelCause(context.Background())
			spec := baseSpec()
			spec.Signal = ctx
			handle := test.spawn(spec)
			waitFor(t, test.gate.entered, pause)
			cancel(errors.New("caller stopped"))
			handle.Terminate()
			quiescent := make(chan bool, 1)
			go func() { value, _ := handle.WaitForExit(nil); quiescent <- value }()
			test.gate.open()
			if pause == "start" {
				test.finished.resolve(emptyResult())
			}
			_, _ = handle.Done()
			if !<-quiescent {
				t.Fatal("not quiescent")
			}
			handle.Terminate()
			if test.ssh.count("process.terminate") != 1 {
				t.Fatal(test.ssh.methods())
			}
			if pause != "start" && test.ssh.count("process.start") != 0 {
				t.Fatal(test.ssh.methods())
			}
		})
	}
}

func TestReportsRangeCompletionWhenPreparationFails(t *testing.T) {
	test := setupProcess(t, procOptions{failPrepare: errors.New("prepare refused")})
	handle := test.spawn(baseSpec())
	if _, err := handle.Done(); err == nil || err.Error() != "prepare refused" {
		t.Fatal(err)
	}
	expectExit(t, handle, true)
	if test.ssh.count("process.start")+test.ssh.count("process.terminate") != 0 {
		t.Fatal(test.ssh.methods())
	}
}

func TestReportsUnconfirmedCleanupAndClosesConnection(t *testing.T) {
	test := setupProcess(t, procOptions{failStart: errors.New("start lost"), failTerminate: errors.New("cleanup lost")})
	test.ssh.disposeFn = func() error { return errors.New("connection cleanup failed") }
	handle := test.spawn(baseSpec())
	if _, err := handle.Done(); err == nil || err.Error() != "start lost" {
		t.Fatal(err)
	}
	if _, err := handle.WaitForExit(nil); err == nil || err.Error() != "cleanup lost" {
		t.Fatal(err)
	}
	test.close()
	var aggregate *ssh.AggregateError
	if !errors.As(test.disposal, &aggregate) || aggregate.Message != "SSH process cleanup could not be confirmed" {
		t.Fatal(test.disposal)
	}
	eventually(t, func() bool { return test.ssh.disposeCount() > 0 }, "connection disposal")
}

func TestPropagatesTransportRejectionToStreamConsumers(t *testing.T) {
	test := setupProcess(t, procOptions{})
	handle := test.spawn(baseSpec())
	waitFor(t, test.started, "start")
	test.finished.reject(errors.New("connection lost"))
	if _, err := handle.Done(); err == nil || err.Error() != "connection lost" {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(handle.Stdout()); err == nil || err.Error() != "connection lost" {
		t.Fatal(err)
	}
	expectExit(t, handle, true)
}

func TestReportsLiveRangeUntilTerminationAndRejectsAfterDisposal(t *testing.T) {
	live := false
	test := setupProcess(t, procOptions{wait: &live})
	handle := test.spawn(baseSpec())
	waitFor(t, test.started, "start")
	expectExit(t, handle, false)
	handle.Terminate()
	expectExit(t, handle, true)
	test.close()
	if _, err := test.runtime.Spawn(baseSpec()); err == nil || !strings.Contains(err.Error(), "disposed") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	spec := baseSpec()
	spec.Signal = ctx
	if _, err := test.runtime.Spawn(spec); err == nil {
		t.Fatal("spawned after disposal")
	}
}

// stream-wait-lifecycle.spec.ts

func TestClosesOnlyTheMatchingTransportWhenOutputIsDestroyed(t *testing.T) {
	for _, name := range []string{"stdout", "stderr"} {
		t.Run(name, func(t *testing.T) {
			test := setupProcess(t, procOptions{respectSignal: true})
			handle := test.spawn(baseSpec())
			waitFor(t, test.started, "start")
			output, other := handle.Stdout(), "stderr"
			if name == "stderr" {
				output, other = handle.Stderr(), "stdout"
			}
			_ = output.Close()
			eventually(t, func() bool { return test.peer(name)[0].destroyed() }, "transport closure")
			if test.peer(other)[0].destroyed() || test.ssh.count("process.terminate") != 0 {
				t.Fatal("closed more than the matching transport")
			}
		})
	}
}

func TestRemembersOutputClosureBeforeRemoteAllocation(t *testing.T) {
	for _, name := range []string{"stdout", "stderr"} {
		t.Run(name, func(t *testing.T) {
			test := setupProcess(t, procOptions{pause: "prepare", respectSignal: true})
			handle := test.spawn(baseSpec())
			waitFor(t, test.gate.entered, "prepare")
			output, other := handle.Stdout(), "stderr"
			if name == "stderr" {
				output, other = handle.Stderr(), "stdout"
			}
			_ = output.Close()
			test.gate.open()
			waitFor(t, test.started, "start")
			if !test.peer(name)[0].destroyed() || test.peer(other)[0].destroyed() {
				t.Fatal("closure not remembered")
			}
		})
	}
}

func TestBoundsTheWholeObservationWhileAStageIsPending(t *testing.T) {
	for _, pause := range []string{"prepare", "connect", "start", "wait", "terminate"} {
		t.Run(pause, func(t *testing.T) {
			test := setupProcess(t, procOptions{pause: pause, respectSignal: true})
			handle := test.spawn(baseSpec())
			if pause == "terminate" {
				waitFor(t, test.started, "start")
				handle.Terminate()
			}
			ctx, cancel := context.WithCancelCause(context.Background())
			observed := make(chan [2]any, 1)
			go func() { value, err := handle.WaitForExit(ctx); observed <- [2]any{value, err} }()
			waitFor(t, test.gate.entered, pause)
			cancel(errors.New("wait deadline"))
			select {
			case got := <-observed:
				if got[0] != false || got[1] != nil {
					t.Fatal(got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("observation not bounded")
			}
			if pause != "terminate" && test.ssh.count("process.terminate") != 0 {
				t.Fatal(test.ssh.methods())
			}
			test.gate.open()
			expectExit(t, handle, true)
		})
	}
}

func TestBoundsTerminationAfterFailedStartupAndRetainsFailure(t *testing.T) {
	cleanup := errors.New("range owner unavailable")
	test := setupProcess(t, procOptions{pause: "terminate", respectSignal: true, failStart: errors.New("start refused"), failTerminate: cleanup})
	handle := test.spawn(baseSpec())
	ctx, cancel := context.WithCancel(context.Background())
	observed := make(chan bool, 1)
	go func() { value, _ := handle.WaitForExit(ctx); observed <- value }()
	waitFor(t, test.gate.entered, "terminate")
	cancel()
	if <-observed {
		t.Fatal("bounded observation reported quiescence")
	}
	test.gate.open()
	if _, err := handle.WaitForExit(nil); err != cleanup {
		t.Fatal(err)
	}
}

func TestPreAbortedObservationReportsFalseThenTrue(t *testing.T) {
	test := setupProcess(t, procOptions{pause: "prepare", respectSignal: true})
	handle := test.spawn(baseSpec())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if value, err := handle.WaitForExit(ctx); value || err != nil {
		t.Fatal(value, err)
	}
	test.gate.open()
	expectExit(t, handle, true)
	if value, err := handle.WaitForExit(ctx); !value || err != nil {
		t.Fatal(value, err)
	}
}

func TestPreservesRealObservationFailure(t *testing.T) {
	failure := errors.New("remote range observation failed")
	test := setupProcess(t, procOptions{respectSignal: true, failWait: failure})
	handle := test.spawn(baseSpec())
	waitFor(t, test.started, "start")
	if _, err := handle.WaitForExit(context.Background()); err != failure {
		t.Fatal(err)
	}
}

func TestUncancelledBoundedObservationCompletes(t *testing.T) {
	test := setupProcess(t, procOptions{respectSignal: true})
	handle := test.spawn(baseSpec())
	if value, err := handle.WaitForExit(context.Background()); !value || err != nil {
		t.Fatal(value, err)
	}
}
