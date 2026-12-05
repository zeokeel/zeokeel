//go:build unix

// Ports the service-level cases of DSH
// packages/subprocess/subprocess-local/tests/local.spec.ts that do not need
// node-pty: executable resolution errors and cancellation, disposal joining
// the whole managed range, and control-channel closure.

package subprocesslocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func TestResolveExecutableReportsTheDSHErrorForEveryMiss(t *testing.T) {
	runtime := mountRuntime(t)
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	if _, err := runtime.ResolveExecutable(context.Background(), "definitely-not-a-command-zeokeel", env); err == nil ||
		err.Error() != `subprocess-local: command "definitely-not-a-command-zeokeel" was not found on PATH` {
		t.Fatalf("%v", err)
	}
	file := filepath.Join(t.TempDir(), "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.ResolveExecutable(context.Background(), file, env); err == nil ||
		!strings.Contains(err.Error(), "is not an executable file") {
		t.Fatalf("%v", err)
	}
	if _, err := runtime.ResolveExecutable(context.Background(), "./relative/tool", env); err == nil ||
		!strings.Contains(err.Error(), "is a relative path; use an absolute path or a bare PATH name") {
		t.Fatalf("%v", err)
	}
	if _, err := runtime.ResolveExecutable(context.Background(), "", env); err == nil ||
		err.Error() != "subprocess-local: executable must be non-empty" {
		t.Fatalf("%v", err)
	}
	if _, err := runtime.ResolveExecutable(context.Background(), "absent-cmd", env); !subprocess.IsSubprocessError(err, subprocess.CodeExecutableNotFound) {
		t.Fatalf("not a SubprocessExecutableNotFoundError: %v", err)
	}
}

func TestResolveExecutableHonorsCancellation(t *testing.T) {
	runtime := mountRuntime(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled by caller"))
	if _, err := runtime.ResolveExecutable(ctx, "sh", map[string]string{"PATH": "/usr/bin:/bin"}); err == nil ||
		err.Error() != "cancelled by caller" {
		t.Fatalf("%v", err)
	}
}

func TestResolveExecutableAcceptsAnAbsoluteExecutable(t *testing.T) {
	runtime := mountRuntime(t)
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh is unavailable")
	}
	resolved, err := runtime.ResolveExecutable(context.Background(), "/bin/sh", nil)
	if err != nil || resolved != "/bin/sh" {
		t.Fatalf("%q %v", resolved, err)
	}
}

func TestServiceDisposalJoinsTheWholeManagedRange(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "survivor-svc.pid")
	spec := collectSpec("/bin/sh", "-c", `sh -c 'trap "" TERM; echo $$ > `+pidFile+`; sleep 60' >/dev/null 2>&1 & exit 0`)
	spec.GraceMs = 100
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	helper := waitForPidFile(t, pidFile)
	waitDone(t, handle) // the leader exits; the helper keeps the group alive
	if err := runtime.DisposeManagedProcesses(); err != nil {
		t.Fatal(err)
	}
	waitGone(t, helper)
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if len(runtime.live) != 0 {
		t.Fatalf("%d handles retained", len(runtime.live))
	}
}

func TestServiceDisposalClosesTheControlChannel(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "sleep 30")
	spec.Stdio.Control = "pipe"
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	if handle.Control() == nil {
		t.Fatal("no control channel")
	}
	if err := runtime.DisposeManagedProcesses(); err != nil {
		t.Fatal(err)
	}
	// The caller endpoint is closed, so a read returns an error (EOF on a
	// socket pair after the write side is gone).
	if _, err := handle.Control().Read(make([]byte, 1)); err == nil {
		t.Fatal("control channel still readable after disposal")
	}
}

func TestDisposalToleratesAHandleWhoseSpawnAlreadyFailed(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "true")
	spec.Cwd = filepath.Join(t.TempDir(), "missing")
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	<-handle.Settled()
	if err := runtime.DisposeManagedProcesses(); err != nil {
		t.Fatal(err)
	}
}

func TestHostExitTerminationIsIdempotentAndSilent(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "exec sleep 30"))
	if err != nil {
		t.Fatal(err)
	}
	runtime.TerminateForHostExit()
	runtime.TerminateForHostExit()
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("host-exit termination did not reclaim the child")
	}
	if err := runtime.DisposeManagedProcesses(); err != nil {
		t.Fatal(err)
	}
}

// failingTerminal builds one owned terminal whose process table is unreadable,
// so its teardown fails the way a real inspector does.
func failingTerminal(t *testing.T, pid int, failure error) *LocalTerminalHandle {
	t.Helper()
	pty := newFakePty(pid)
	inspector := &fakeInspector{snapshotErr: failure}
	handle := newLocalTerminalHandle(pty, inspector, 40, "linux", nil, nil, nil, nil, false, nil)
	t.Cleanup(func() {
		pty.finish(subprocess.Outcome{})
		pty.Close()
	})
	return handle
}

func TestDisposalReportsOneTerminalCleanupFailureWithoutWrapping(t *testing.T) {
	runtime := mountRuntime(t)
	failure := errors.New("/proc directory is unreadable")
	terminal := failingTerminal(t, 4100, failure)
	runtime.mu.Lock()
	runtime.terminals[terminal] = struct{}{}
	runtime.mu.Unlock()

	err := runtime.DisposeManagedProcesses()
	if err == nil || !errors.Is(err, failure) || err.Error() != failure.Error() {
		t.Fatalf("%v", err)
	}
	// The failed target stays owned for host exit.
	runtime.mu.Lock()
	retained := len(runtime.terminals)
	runtime.mu.Unlock()
	if retained != 1 {
		t.Fatalf("%d terminals retained", retained)
	}
}

func TestDisposalAggregatesEveryTerminalCleanupFailure(t *testing.T) {
	runtime := mountRuntime(t)
	first := errors.New("first scope unreadable")
	second := errors.New("second scope unreadable")
	for index, failure := range []error{first, second} {
		terminal := failingTerminal(t, 4101+index, failure)
		runtime.mu.Lock()
		runtime.terminals[terminal] = struct{}{}
		runtime.mu.Unlock()
	}

	err := runtime.DisposeManagedProcesses()
	if err == nil || !strings.Contains(err.Error(), "local subprocess teardown failed") ||
		!errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("%v", err)
	}
	runtime.mu.Lock()
	retained := len(runtime.terminals)
	runtime.mu.Unlock()
	if retained != 2 {
		t.Fatalf("%d terminals retained", retained)
	}
}

func TestASettledProcessLeavesTheLiveSet(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "true"))
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	waitUntil(t, func() bool {
		runtime.mu.Lock()
		defer runtime.mu.Unlock()
		return len(runtime.live) == 0
	})
	if err := runtime.DisposeManagedProcesses(); err != nil {
		t.Fatal(err)
	}
}

func TestDisposalContainsASpawnFailureThatRacesTeardown(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "true")
	spec.Cwd = filepath.Join(t.TempDir(), "missing")
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	// Teardown starts before the failed spawn's rejection is observed.
	if err := runtime.DisposeManagedProcesses(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("failed spawn never settled")
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if len(runtime.live) != 0 {
		t.Fatalf("%d handles retained", len(runtime.live))
	}
}
