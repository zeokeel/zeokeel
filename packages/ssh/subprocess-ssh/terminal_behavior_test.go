//go:build linux || darwin

// Ports DSH packages/ssh/subprocess-ssh/tests/terminal-behavior.spec.ts,
// lifecycle.spec.ts and the scripted half of shell-discovery.spec.ts:
// published terminal operations, cleanup failures, joined allocations, and
// shell facts over the remote provider seam.

package subprocessssh

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

const terminalID = "aa910b47-e7d7-467b-8421-3331569dd02b"

func terminalSpec() subprocess.TerminalSpawnSpec {
	return subprocess.TerminalSpawnSpec{Argv: []string{"bash"}, Cwd: "/remote/workspace", TerminalType: "dumb", Rows: 24, Cols: 80, GraceMs: 100}
}

type termOptions struct {
	connectFailure   error
	terminateFailure error
	pauseConnect     bool
	missingEndpoint  bool
}

type termTest struct {
	runtime    *SshSubprocessRuntime
	ssh        *fakeSSH
	host       *probeConn
	remote     *probeConn
	finished   *settle
	entered    chan struct{}
	aborted    chan struct{}
	release    chan struct{}
	connects   int
	mu         sync.Mutex
	options    *termOptions
	foreground any
	closeOnce  sync.Once
	disposal   error
}

func setupTerminal(t *testing.T, options termOptions) *termTest {
	test := &termTest{finished: newSettle(), entered: make(chan struct{}), aborted: make(chan struct{}), release: make(chan struct{}), options: &options}
	test.host, test.remote = socketPair(t)
	var enterOnce, abortOnce sync.Once
	test.ssh = &fakeSSH{}
	test.ssh.disposeFn = func() error { _ = test.host.Close(); _ = test.remote.Close(); return nil }
	test.ssh.handler = func(_ context.Context, method string, _ map[string]any) (any, error) {
		switch method {
		case "process.prepare":
			streams := map[string]any{}
			if !options.missingEndpoint {
				streams["terminal"] = map[string]any{"path": "/tmp/terminal", "capability": strings.Repeat("a", 64)}
			}
			return map[string]any{"id": terminalID, "streams": streams}, nil
		case "process.start":
			return map[string]any{"pid": 321}, nil
		case "process.done":
			return test.finished.wait()
		case "process.terminate":
			test.mu.Lock()
			failure := test.options.terminateFailure
			test.mu.Unlock()
			if failure != nil {
				return nil, failure
			}
			test.finished.resolve(emptyResult())
			return nil, nil
		case "terminal.write", "terminal.resize":
			return nil, nil
		case "terminal.inspect":
			test.mu.Lock()
			defer test.mu.Unlock()
			return test.foreground, nil
		case "terminal.signal":
			return 321, nil
		}
		return nil, errors.New("Unexpected terminal request " + method)
	}
	test.ssh.connect = func(ctx context.Context, _ ssh.SshStreamEndpoint) (net.Conn, error) {
		test.mu.Lock()
		test.connects++
		test.mu.Unlock()
		enterOnce.Do(func() { close(test.entered) })
		context.AfterFunc(ctx, func() { abortOnce.Do(func() { close(test.aborted) }) })
		if options.pauseConnect {
			<-test.release
		}
		if options.connectFailure != nil {
			return nil, options.connectFailure
		}
		return test.host, nil
	}
	test.runtime = NewSshSubprocessRuntime(test.ssh)
	t.Cleanup(test.close)
	return test
}

func (s *termTest) setTerminateFailure(err error) {
	s.mu.Lock()
	s.options.terminateFailure = err
	s.mu.Unlock()
}

func (s *termTest) dispose() error {
	s.closeOnce.Do(func() { s.disposal = s.runtime.Dispose() })
	return s.disposal
}

func (s *termTest) close() {
	select {
	case <-s.release:
	default:
		close(s.release)
	}
	s.finished.resolve(emptyResult())
	_ = s.host.Close()
	_ = s.remote.Close()
	_ = s.dispose()
}

func spawnTerminal(t *testing.T, test *termTest, spec subprocess.TerminalSpawnSpec) *terminalHandle {
	t.Helper()
	handle, err := test.runtime.SpawnTerminal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return handle.(*terminalHandle)
}

func expectTerminalDone(t *testing.T, handle subprocess.TerminalHandle) {
	t.Helper()
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 || outcome.Signal != "" {
		t.Fatal(outcome, err)
	}
}

func TestPublishesOutputAndForwardsTerminalOperations(t *testing.T) {
	test := setupTerminal(t, termOptions{})
	spec := terminalSpec()
	spec.Env = map[string]string{"KEEP": "value"}
	handle := spawnTerminal(t, test, spec)
	if handle.Pid() != 321 {
		t.Fatal(handle.Pid())
	}
	_, _ = test.remote.Write([]byte("terminal output"))
	buffer := make([]byte, 64)
	if n, err := handle.Output().Read(buffer); err != nil || string(buffer[:n]) != "terminal output" {
		t.Fatal(string(buffer[:n]), err)
	}
	if err := handle.Write("input\n"); err != nil {
		t.Fatal(err)
	}
	if err := handle.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if got := test.ssh.find("terminal.resize").params; !reflect.DeepEqual(got, jsonValue(map[string]any{"id": terminalID, "cols": 120, "rows": 40})) {
		t.Fatal(got)
	}
	if foreground, err := handle.InspectForeground(); err != nil || foreground != nil {
		t.Fatal(foreground, err)
	}
	test.mu.Lock()
	test.foreground = map[string]any{"processGroupId": 321, "inputWaiting": true}
	test.mu.Unlock()
	if foreground, err := handle.InspectForeground(); err != nil || *foreground != (subprocess.TerminalForeground{ProcessGroupID: 321, InputWaiting: true}) {
		t.Fatal(foreground, err)
	}
	if group, err := handle.SignalForeground(subprocess.SIGINT); err != nil || group != 321 {
		t.Fatal(group, err)
	}
	if got := test.ssh.find("process.prepare").params; !reflect.DeepEqual(got, jsonValue(map[string]any{
		"argv": []string{"bash"}, "cwd": spec.Cwd, "env": map[string]any{"KEEP": "value"}, "graceMs": 100,
		"terminal": map[string]any{"terminalType": "dumb", "rows": 24, "cols": 80},
	})) {
		t.Fatal(got)
	}
	if got := test.ssh.find("terminal.write").params; !reflect.DeepEqual(got, jsonValue(map[string]any{"id": terminalID, "value": "input\n"})) {
		t.Fatal(got)
	}
	if got := test.ssh.find("terminal.signal").params; !reflect.DeepEqual(got, jsonValue(map[string]any{"id": terminalID, "value": "SIGINT"})) {
		t.Fatal(got)
	}
	test.finished.resolve(emptyResult())
	expectTerminalDone(t, handle)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if err := handle.Terminate(); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	terminate := test.ssh.find("process.terminate")
	if test.ssh.count("process.terminate") != 1 || !terminate.wait {
		t.Fatal(test.ssh.methods())
	}
	if !test.host.destroyed() || !handle.output.isDestroyed() {
		t.Fatal("terminal streams survived termination")
	}
	test.close()
	if test.ssh.count("process.terminate") != 1 {
		t.Fatal(test.ssh.methods())
	}
}

func TestRetriesTerminationAfterRemoteCleanupFailure(t *testing.T) {
	failure := errors.New("range observation failed")
	test := setupTerminal(t, termOptions{terminateFailure: failure})
	handle := spawnTerminal(t, test, terminalSpec())
	if err := handle.Terminate(); err != failure {
		t.Fatal(err)
	}
	if handle.output.isDestroyed() || test.ssh.disposeCount() != 0 {
		t.Fatal("failed termination discarded the handle")
	}
	test.setTerminateFailure(nil)
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	expectTerminalDone(t, handle)
	if test.ssh.count("process.terminate") != 2 || !handle.output.isDestroyed() {
		t.Fatal(test.ssh.methods())
	}
}

func TestKeepsTerminationAvailableAfterDirectResultFails(t *testing.T) {
	test := setupTerminal(t, termOptions{})
	handle := spawnTerminal(t, test, terminalSpec())
	failure := errors.New("direct result channel closed")
	test.finished.reject(failure)
	if _, err := handle.Done(); err != failure {
		t.Fatal(err)
	}
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if test.ssh.count("process.terminate") != 1 || !handle.output.isDestroyed() {
		t.Fatal(test.ssh.methods())
	}
}

func TestTerminatesPublishedTerminalWhenCallerAborts(t *testing.T) {
	test := setupTerminal(t, termOptions{})
	ctx, cancel := context.WithCancelCause(context.Background())
	spec := terminalSpec()
	spec.Signal = ctx
	handle := spawnTerminal(t, test, spec)
	cancel(errors.New("caller stopped"))
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if test.ssh.count("process.terminate") != 1 || !handle.output.isDestroyed() {
		t.Fatal(test.ssh.methods())
	}
	expectTerminalDone(t, handle)
}

// DSH detaches the `abort` listener when the terminal terminates; the Go port
// must also release the merged signal it built from spec.signal and the
// provider lifetime, or every terminal leaks a cancelled-child context and a
// lifetime watcher (AUDIT-2026-12-03 #16).
func TestMergedTerminalSignalWatchesBothSourcesThenReleases(t *testing.T) {
	lifetime, cancelLifetime := context.WithCancel(context.Background())
	caller, cancelCaller := context.WithCancel(context.Background())
	merged, release := mergeTerminalSignal(caller, lifetime)
	if merged.Err() != nil {
		t.Fatal("merged signal aborted before either source")
	}
	cancelCaller()
	if context.Cause(merged) == nil {
		t.Fatal("caller abort did not reach the merged signal")
	}
	release()

	other, cancelOther := context.WithCancel(context.Background())
	released, releaseReleased := mergeTerminalSignal(other, lifetime)
	releaseReleased()
	if released.Err() == nil {
		t.Fatal("a released composite must settle so its handle stops observing it")
	}
	cancelOther()

	live, releaseLive := mergeTerminalSignal(nil, lifetime)
	cancelLifetime()
	if context.Cause(live) == nil {
		t.Fatal("lifetime abort did not reach the merged signal")
	}
	releaseLive()
}

func TestTerminationReleasesTheMergedTerminalSignal(t *testing.T) {
	test := setupTerminal(t, termOptions{})
	caller, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := terminalSpec()
	spec.Signal = caller
	handle := spawnTerminal(t, test, spec)
	if handle.releaseSignal == nil {
		t.Fatal("a terminal with a caller signal installed no abort release")
	}
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	handle.mu.Lock()
	released := handle.releaseSignal == nil
	handle.mu.Unlock()
	if !released {
		t.Fatal("termination left the merged abort signal attached")
	}
	// Aborting the caller after termination must stay harmless.
	cancel()
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	expectTerminalDone(t, handle)
}

func TestTerminalWithoutCallerSignalSharesTheProviderLifetime(t *testing.T) {
	lifetime, cancel := context.WithCancel(context.Background())
	signal, release := mergeTerminalSignal(nil, lifetime)
	if signal != lifetime {
		t.Fatal("without a caller signal the provider lifetime is used directly")
	}
	release() // nothing was merged, so releasing is a no-op
	cancel()
	if signal.Err() == nil {
		t.Fatal("provider lifetime no longer reaches the terminal signal")
	}
}

func TestReleasesConnectionWhenAbortCannotConfirmTermination(t *testing.T) {
	test := setupTerminal(t, termOptions{terminateFailure: errors.New("termination lost")})
	test.ssh.disposeFn = func() error { return errors.New("transport already lost") }
	ctx, cancel := context.WithCancel(context.Background())
	spec := terminalSpec()
	spec.Signal = ctx
	handle := spawnTerminal(t, test, spec)
	cancel()
	eventually(t, func() bool { return test.ssh.disposeCount() == 1 }, "connection release")
	test.setTerminateFailure(nil)
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if !handle.output.isDestroyed() {
		t.Fatal("output survived")
	}
}

func TestRejectsReservationWithoutTerminalStreamAndConfirmsCleanup(t *testing.T) {
	test := setupTerminal(t, termOptions{missingEndpoint: true})
	_, err := test.runtime.SpawnTerminal(terminalSpec())
	var validation *ssh.ValidationError
	if !errors.As(err, &validation) {
		t.Fatal(err)
	}
	if test.connects != 0 || !reflect.DeepEqual(test.ssh.methods(), []string{"process.prepare", "process.terminate"}) {
		t.Fatal(test.ssh.methods())
	}
}

func TestReportsUnpublishedAllocationAndCleanupFailuresDuringDisposal(t *testing.T) {
	connectFailure, terminateFailure := errors.New("stream connection failed"), errors.New("remote cleanup failed")
	test := setupTerminal(t, termOptions{connectFailure: connectFailure, terminateFailure: terminateFailure, pauseConnect: true})
	test.ssh.disposeFn = func() error { return errors.New("transport already lost") }
	allocation := make(chan error, 1)
	go func() { _, err := test.runtime.SpawnTerminal(terminalSpec()); allocation <- err }()
	waitFor(t, test.entered, "connect")
	disposal := make(chan error, 1)
	go func() { disposal <- test.dispose() }()
	waitFor(t, test.aborted, "allocation abort")
	close(test.release)
	err := <-allocation
	var cleanup *RemoteCleanupError
	if !errors.As(err, &cleanup) || !reflect.DeepEqual(cleanup.Errors, []error{connectFailure, terminateFailure}) {
		t.Fatal(err)
	}
	var aggregate *ssh.AggregateError
	if failure := <-disposal; !errors.As(failure, &aggregate) || aggregate.Message != "SSH process cleanup could not be confirmed" ||
		len(aggregate.Errors) != 1 || aggregate.Errors[0] != error(cleanup) {
		t.Fatal(failure)
	}
	eventually(t, func() bool { return test.ssh.disposeCount() == 1 }, "connection release")
	if test.ssh.count("process.start") != 0 {
		t.Fatal(test.ssh.methods())
	}
}

func TestRefusesAdmissionAfterCancellationOrDisposal(t *testing.T) {
	test := setupTerminal(t, termOptions{})
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled before admission"))
	spec := terminalSpec()
	spec.Signal = ctx
	if _, err := test.runtime.SpawnTerminal(spec); err == nil || err.Error() != "cancelled before admission" {
		t.Fatal(err)
	}
	if len(test.ssh.snapshot()) != 0 {
		t.Fatal(test.ssh.methods())
	}
	test.close()
	if _, err := test.runtime.SpawnTerminal(terminalSpec()); err == nil || !strings.Contains(err.Error(), "disposed") {
		t.Fatal(err)
	}
	if len(test.ssh.snapshot()) != 0 {
		t.Fatal(test.ssh.methods())
	}
}

func TestTerminatesPublishedTerminalWhenProviderIsDisposed(t *testing.T) {
	test := setupTerminal(t, termOptions{})
	handle := spawnTerminal(t, test, terminalSpec())
	test.close()
	if test.ssh.count("process.terminate") != 1 || !handle.output.isDestroyed() {
		t.Fatal(test.ssh.methods())
	}
	expectTerminalDone(t, handle)
}

// lifecycle.spec.ts

func TestJoinsPendingTerminalAllocationBeforeDisposalCompletes(t *testing.T) {
	for _, stage := range []string{"prepare", "connect", "start"} {
		t.Run(stage, func(t *testing.T) {
			g := newGate()
			finished := newSettle()
			host, _ := socketPair(t)
			fake := &fakeSSH{}
			fake.handler = func(_ context.Context, method string, _ map[string]any) (any, error) {
				switch method {
				case "process.prepare":
					if stage == "prepare" {
						_ = g.pass(nil)
					}
					return map[string]any{"id": "a7b17d9c-5ebf-40d8-9e82-3d1ddae8517b", "streams": map[string]any{"terminal": map[string]any{"path": "/tmp/terminal", "capability": strings.Repeat("0", 64)}}}, nil
				case "process.start":
					if stage == "start" {
						_ = g.pass(nil)
					}
					return map[string]any{"pid": 123}, nil
				case "process.done":
					return finished.wait()
				case "process.terminate":
					finished.resolve(map[string]any{"outcome": map[string]any{"exitCode": 0, "signal": nil}, "spills": map[string]any{}, "collected": map[string]any{}})
					return nil, nil
				}
				return nil, errors.New("Unexpected request " + method)
			}
			fake.connect = func(context.Context, ssh.SshStreamEndpoint) (net.Conn, error) {
				if stage == "connect" {
					_ = g.pass(nil)
				}
				return host, nil
			}
			runtime := NewSshSubprocessRuntime(fake)
			spec := subprocess.TerminalSpawnSpec{TerminalType: "dumb", Argv: []string{"bash"}, Cwd: "/workspace", Rows: 24, Cols: 80, GraceMs: 100}
			allocation := make(chan error, 1)
			go func() { _, err := runtime.SpawnTerminal(spec); allocation <- err }()
			waitFor(t, g.entered, stage)
			disposed := make(chan error, 1)
			go func() { disposed <- runtime.Dispose() }()
			eventually(t, func() bool { return runtime.lifetime.Err() != nil }, "disposal start")
			select {
			case <-disposed:
				t.Fatal("disposal completed before the allocation settled")
			default:
			}
			g.open()
			if err := <-allocation; err == nil || !strings.Contains(err.Error(), "disposed") {
				t.Fatal(err)
			}
			if err := <-disposed; err != nil {
				t.Fatal(err)
			}
			if fake.count("process.terminate") == 0 || (stage != "start" && fake.count("process.start") != 0) {
				t.Fatal(fake.methods())
			}
			if stage != "prepare" && !host.destroyed() {
				t.Fatal("terminal socket survived")
			}
			if _, err := runtime.SpawnTerminal(spec); err == nil || !strings.Contains(err.Error(), "disposed") {
				t.Fatal(err)
			}
		})
	}
}

// shell-discovery.spec.ts (scripted half)

func TestValidatesRemoteShellFactsAndDistinguishesLookupMiss(t *testing.T) {
	var mu sync.Mutex
	facts := any(map[string]any{"platform": "posix", "defaultShell": "/remote/bin/zsh"})
	var failure error
	fake := &fakeSSH{}
	var seen context.Context
	fake.handler = func(ctx context.Context, method string, _ map[string]any) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if failure != nil {
			return nil, failure
		}
		if method == "terminal.environment" {
			seen = ctx
			return facts, nil
		}
		return "/remote/bin/bash", nil
	}
	runtime := NewSshSubprocessRuntime(fake)
	defer func() { _ = runtime.Dispose() }()
	ctx := context.Background()
	if got, err := runtime.TerminalEnvironment(ctx); err != nil || got != (subprocess.TerminalEnvironment{Platform: "posix", DefaultShell: "/remote/bin/zsh"}) || seen != ctx {
		t.Fatal(got, err)
	}
	if call := fake.find("terminal.environment"); !reflect.DeepEqual(call.params, map[string]any{}) {
		t.Fatal(call.params)
	}
	mu.Lock()
	facts = map[string]any{"platform": "posix"}
	mu.Unlock()
	if got, err := runtime.TerminalEnvironment(nil); err != nil || got != (subprocess.TerminalEnvironment{Platform: "posix"}) {
		t.Fatal(got, err)
	}
	mu.Lock()
	facts = map[string]any{"platform": "untrusted"}
	mu.Unlock()
	var validation *ssh.ValidationError
	if _, err := runtime.TerminalEnvironment(nil); !errors.As(err, &validation) {
		t.Fatal(err)
	}
	if got, err := runtime.ResolveExecutable(ctx, "bash", nil); err != nil || got != "/remote/bin/bash" {
		t.Fatal(got, err)
	}
	mu.Lock()
	failure = ssh.NewRemoteOperationError("not installed", "SUBPROCESS_EXECUTABLE_NOT_FOUND")
	mu.Unlock()
	if _, err := runtime.ResolveExecutable(nil, "absent", nil); !subprocess.IsSubprocessError(err, "SUBPROCESS_EXECUTABLE_NOT_FOUND") {
		t.Fatal(err)
	}
	for _, other := range []error{ssh.NewRemoteOperationError("permission", "EACCES"), errors.New("SSH disconnected")} {
		mu.Lock()
		failure = other
		mu.Unlock()
		if _, err := runtime.ResolveExecutable(nil, "bash", nil); err != other {
			t.Fatal(err)
		}
	}
}
