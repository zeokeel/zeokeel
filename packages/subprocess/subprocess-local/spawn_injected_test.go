//go:build unix

// Ports the injected-platform and injected-owner cases of DSH
// packages/subprocess/subprocess-local/tests/spawn.spec.ts (coverage seams,
// windows tree semantics, environment and spill-file hardening) plus the
// target-environment validation from tests/control.spec.ts. Everything here
// runs on any POSIX host: platform decisions, taskkill, and the /proc
// live-member probe arrive through SpawnInternals, exactly like DSH's test
// hooks.

package subprocesslocal

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func inheritSpec() subprocess.SpawnSpec {
	return subprocess.SpawnSpec{
		Argv:    []string{"/bin/true"},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Inherit(), Stderr: subprocess.Inherit()},
		GraceMs: 100,
	}
}

func TestRejectsAnInvalidGraceBeforeSpawning(t *testing.T) {
	for _, grace := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1), timeout.MaxTimerDelayMs + 1} {
		spec := inheritSpec()
		spec.GraceMs = grace
		err := ValidateSubprocessSpec(spec)
		if err == nil || err.Error() != "subprocess graceMs must be a positive finite number no greater than 2147483647" {
			t.Fatalf("grace %v: %v", grace, err)
		}
	}
	if err := ValidateSubprocessSpec(inheritSpec()); err != nil {
		t.Fatal(err)
	}
}

func TestReportsAPreAbortedSpawnAsAbortError(t *testing.T) {
	reasoned, cancelReasoned := context.WithCancelCause(context.Background())
	cancelReasoned(errors.New("too late"))
	cases := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"reason", reasoned, "aborted before spawn: too late"},
		{"bare cancel", cancelledContext(), "aborted before spawn: aborted"},
		{"deadline", expiredContext(t), "aborted before spawn: context deadline exceeded"},
	}
	for _, c := range cases {
		spec := inheritSpec()
		spec.Signal = c.ctx
		err := ValidateSubprocessSpec(spec)
		var abort *AbortError
		if !errors.As(err, &abort) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if abort.Error() != c.want || abort.ErrorName() != "AbortError" {
			t.Fatalf("%s: %q", c.name, abort.Error())
		}
	}
}

func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func expiredContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	t.Cleanup(cancel)
	<-ctx.Done()
	return ctx
}

func TestChildEnvMergesExplicitEntriesOntoTheScrubbedBase(t *testing.T) {
	base := map[string]string{"PATH": "/bin", "KEEP": "ambient", "DSH_SECRET": "x", "SOME_PASSWORD": "y", "ZEOKEEL_HOME": "/h"}
	env := childEnvFor("linux", base, map[string]*string{
		"KEEP":  subprocess.Str("explicit"),
		"EXTRA": subprocess.Str("alpha"),
		"GONE":  nil,
	})
	if env["KEEP"] != "explicit" || env["EXTRA"] != "alpha" || env["PATH"] != "/bin" {
		t.Fatalf("%#v", env)
	}
	if _, ok := env["GONE"]; ok {
		t.Fatal("tombstone did not remove the ambient entry")
	}
}

func TestChildEnvUsesWindowsCaseInsensitiveOverrideSemantics(t *testing.T) {
	base := map[string]string{"Path": `C:\bin`, "PROBE": "ambient"}
	env := childEnvFor("win32", base, map[string]*string{
		"PATH":  subprocess.Str(`C:\other`),
		"probe": nil,
	})
	if len(env) != 1 || env["PATH"] != `C:\other` {
		t.Fatalf("%#v", env)
	}
}

func TestTargetEnvironmentRejectsNulBytesAndReservedControlMarkers(t *testing.T) {
	cases := []struct {
		name    string
		argv    []string
		cwd     string
		env     map[string]*string
		control string
		want    string
	}{
		{"argv0", []string{"pro" + "\x00" + "g"}, "", nil, "", "The argument 'file' must be a string without null bytes"},
		{"argv1", []string{"prog", "a\x00b"}, "", nil, "", "The argument 'args[0]' must be a string without null bytes"},
		{"cwd", []string{"prog"}, "a\x00b", nil, "", "The property 'options.cwd' must be a string without null bytes"},
		{"env value", []string{"prog"}, "", map[string]*string{"A": subprocess.Str("x\x00")}, "", "options.env['A']"},
		{"reserved", []string{"prog"}, "", map[string]*string{"dsh_subprocess_control": subprocess.Str("mine")}, "", "DSH_SUBPROCESS_CONTROL is reserved"},
	}
	for _, c := range cases {
		_, err := TargetEnvironment(c.argv, c.cwd, c.env, c.control)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	env, err := TargetEnvironment([]string{"prog"}, "", nil, "pipe")
	if err != nil || env[subprocess.SubprocessControlEnv] != "pipe" {
		t.Fatalf("%v %#v", err, env)
	}
	if _, err := TargetEnvironment([]string{"prog"}, "", nil, ""); err != nil {
		t.Fatal(err)
	}
}

// fakeOwner is a scripted BoundProcessOwner.
type fakeOwner struct {
	mu        sync.Mutex
	signals   []subprocess.TerminalSignal
	reasons   []error
	waitErrs  []error
	waitErr   error
	waitCalls int
	waitGate  chan struct{}
	cleaned   int
	hostExits int
}

func (o *fakeOwner) Signal(signal subprocess.TerminalSignal, reason error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.signals = append(o.signals, signal)
	o.reasons = append(o.reasons, reason)
}

func (o *fakeOwner) WaitForExit() error {
	o.mu.Lock()
	o.waitCalls++
	err := o.waitErr
	if len(o.waitErrs) > 0 {
		err = o.waitErrs[0]
		o.waitErrs = o.waitErrs[1:]
	}
	gate := o.waitGate
	o.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return err
}

func (o *fakeOwner) TerminateForHostExit() {
	o.mu.Lock()
	o.hostExits++
	o.mu.Unlock()
}

func (o *fakeOwner) Cleanup() {
	o.mu.Lock()
	o.cleaned++
	o.mu.Unlock()
}

func (o *fakeOwner) snapshot() (signals []subprocess.TerminalSignal, reasons []error, cleaned, waitCalls int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]subprocess.TerminalSignal(nil), o.signals...), append([]error(nil), o.reasons...), o.cleaned, o.waitCalls
}

func boundHandle(spec subprocess.SpawnSpec, owner BoundProcessOwner) (*localHandle, *promise[subprocess.Outcome]) {
	spec.Stdio = subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Inherit(), Stderr: subprocess.Inherit()}
	direct := newPromise[subprocess.Outcome]()
	binding, err := PrepareManagedProcessBinding("", func(error, string) {})
	if err != nil {
		panic(err)
	}
	handle := bindManagedProcess(spec, ManagedProcessLaunch{Direct: direct, Owner: owner}, binding, nil)
	return handle, direct
}

func TestManagedOwnerCleanupRunsOnceAfterSettlement(t *testing.T) {
	owner := &fakeOwner{}
	handle, direct := boundHandle(inheritSpec(), owner)
	// The managed-range observation owns the cleanup hook, exactly like DSH:
	// start it, then confirm nothing was released before settlement.
	exited, err := handle.WaitForExit(nil)
	if err != nil || !exited {
		t.Fatalf("%v %v", exited, err)
	}
	if _, _, cleaned, _ := owner.snapshot(); cleaned != 0 {
		t.Fatal("cleanup ran before settlement")
	}
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v %v", outcome, err)
	}
	waitUntil(t, func() bool { _, _, cleaned, _ := owner.snapshot(); return cleaned == 1 })
	if _, _, cleaned, _ := owner.snapshot(); cleaned != 1 {
		t.Fatalf("cleanup ran %d times", cleaned)
	}
	// The range wait itself is the settlement's business: cleanup never repeats.
	if _, _, cleaned, _ := owner.snapshot(); cleaned != 1 {
		t.Fatalf("cleanup ran %d times", cleaned)
	}
}

func TestRangeObservationRetriesAnEarlyFailureAndRetainsATerminalOne(t *testing.T) {
	early := errors.New("temporary range read failure")
	terminal := errors.New("scope ended before launch request consumption")
	owner := &fakeOwner{waitErrs: []error{early, terminal}}
	handle, direct := boundHandle(inheritSpec(), owner)

	if _, err := handle.WaitForExit(nil); !errors.Is(err, early) {
		t.Fatalf("%v", err)
	}
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.WaitForExit(nil); !errors.Is(err, terminal) {
		t.Fatalf("%v", err)
	}
	waitUntil(t, func() bool { _, _, cleaned, _ := owner.snapshot(); return cleaned == 1 })
	// A retained terminal failure is not re-read.
	if _, err := handle.WaitForExit(nil); !errors.Is(err, terminal) {
		t.Fatalf("%v", err)
	}
	if _, _, _, calls := owner.snapshot(); calls != 2 {
		t.Fatalf("range wait called %d times", calls)
	}
}

func TestNoStaleEscalationAfterRangeExitWinsTheTimerRace(t *testing.T) {
	owner := &fakeOwner{waitGate: make(chan struct{})}
	handle, direct := boundHandle(inheritSpec(), owner)
	handle.Terminate()
	close(owner.waitGate)
	exited, err := handle.WaitForExit(nil)
	if err != nil || !exited {
		t.Fatalf("%v %v", exited, err)
	}
	time.Sleep(200 * time.Millisecond) // longer than the 100 ms grace
	signals, reasons, _, _ := owner.snapshot()
	if len(signals) != 1 || signals[0] != subprocess.SIGTERM || reasons[0] == nil {
		t.Fatalf("%v %v", signals, reasons)
	}
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
}

func TestManagedTerminationEscalatesOnceAndNeverRestarts(t *testing.T) {
	owner := &fakeOwner{waitGate: make(chan struct{})}
	spec := inheritSpec()
	spec.GraceMs = 40
	handle, direct := boundHandle(spec, owner)
	handle.Terminate()
	time.Sleep(150 * time.Millisecond) // let the escalation timer fire
	handle.Terminate()
	close(owner.waitGate)
	signals, reasons, _, _ := owner.snapshot()
	if len(signals) != 2 || signals[0] != subprocess.SIGTERM || signals[1] != subprocess.SIGKILL {
		t.Fatalf("%v", signals)
	}
	if reasons[0] == nil || reasons[0].Error() != "subprocess terminated before target start" || reasons[1] != nil {
		t.Fatalf("%v", reasons)
	}
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
}

func TestAPreCancelledSpecEscalatesThroughTheOwner(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	owner := &fakeOwner{waitGate: make(chan struct{})}
	spec := inheritSpec()
	spec.GraceMs = 40
	spec.Signal = ctx
	handle, direct := boundHandle(spec, owner)
	cancel(errors.New("deadline"))
	waitUntil(t, func() bool { signals, _, _, _ := owner.snapshot(); return len(signals) >= 1 })
	signals, reasons, _, _ := owner.snapshot()
	if signals[0] != subprocess.SIGTERM || reasons[0] == nil || reasons[0].Error() != "deadline" {
		t.Fatalf("%v %v", signals, reasons)
	}
	waitUntil(t, func() bool {
		signals, _, _, _ := owner.snapshot()
		return len(signals) == 2 && signals[1] == subprocess.SIGKILL
	})
	close(owner.waitGate)
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
}

func TestFailedSpawnRejectsDoneAndReportsTheRangeGone(t *testing.T) {
	handle, err := SpawnSubprocess(subprocess.SpawnSpec{
		Argv:    []string{"/bin/true"},
		Cwd:     t.TempDir() + "/missing",
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 64}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 64})},
		GraceMs: 100,
	}, SpawnInternals{SpillDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-handle.Settled():
	case <-time.After(5 * time.Second):
		t.Fatal("failed spawn never settled")
	}
	if _, err := handle.Done(); err == nil {
		t.Fatal("expected the spawn failure")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if exited, err := handle.WaitForExit(ctx); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
}

func TestSpawnFailurePreservesTheRequestedArgvEntry(t *testing.T) {
	handle, err := SpawnSubprocess(subprocess.SpawnSpec{
		Argv:    []string{"definitely-not-on-the-path-zeokeel", "--flag"},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Inherit(), Stderr: subprocess.Inherit()},
		GraceMs: 100,
	}, SpawnInternals{SpillDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	<-handle.Settled()
	_, doneErr := handle.Done()
	if doneErr == nil || !strings.Contains(doneErr.Error(), "definitely-not-on-the-path-zeokeel") {
		t.Fatalf("%v", doneErr)
	}
}

func TestTaskkillPlatformTerminationAndHostExitAreContained(t *testing.T) {
	var mu sync.Mutex
	var killed []int
	kill := func(pid int) {
		mu.Lock()
		killed = append(killed, pid)
		mu.Unlock()
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	handle, err := SpawnSubprocess(subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", "exec sleep 30"},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Inherit(), Stderr: subprocess.Inherit()},
		GraceMs: 100,
	}, SpawnInternals{SpillDir: t.TempDir(), Platform: "win32", Taskkill: kill})
	if err != nil {
		t.Fatal(err)
	}
	handle.Terminate()
	if _, err := waitOutcome(t, handle); !errors.Is(err, nil) {
		t.Fatal(err)
	}
	mu.Lock()
	first := len(killed)
	firstPid := 0
	if first > 0 {
		firstPid = killed[0]
	}
	mu.Unlock()
	if first != 1 || firstPid <= 0 {
		t.Fatalf("%v", killed)
	}
	// Wait for the range observation to confirm absence, then host exit must
	// stay inert (no probe and no second taskkill).
	if exited, err := handle.WaitForExit(nil); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	handle.TerminateForHostExit()
	mu.Lock()
	defer mu.Unlock()
	if len(killed) != 1 {
		t.Fatalf("%v", killed)
	}
}

func TestTaskkillOwnerWaitsOnDirectLiveness(t *testing.T) {
	handle, err := SpawnSubprocess(subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", "exec sleep 30"},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Inherit(), Stderr: subprocess.Inherit()},
		GraceMs: 100,
	}, SpawnInternals{SpillDir: t.TempDir(), Platform: "win32", Taskkill: func(int) {}})
	if err != nil {
		t.Fatal(err)
	}
	pid := handle.(*localHandle).launch.Owner.(*fallbackOwner).pid
	defer func() {
		if pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}()
	bounded, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if exited, err := handle.WaitForExit(bounded); exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	// An inert taskkill leaves the tree alive; the bounded wait above reports
	// that, and the real cleanup below is the test's own.
	handle.TerminateForHostExit()
	if pid <= 0 {
		t.Fatal("spawn published no pid")
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	select {
	case <-handle.Settled():
	case <-time.After(5 * time.Second):
		t.Fatal("terminated child never settled")
	}
}

func TestOffPlatformTaskkillProcessTreeIsContained(t *testing.T) {
	TaskkillProcessTree(0)
	TaskkillProcessTree(-1)
	TaskkillProcessTree(1 << 30)
	KillGroup(0, subprocess.SIGTERM)
	KillGroup(1<<30, subprocess.SIGTERM)
}

func waitOutcome(t *testing.T, handle subprocess.Handle) (subprocess.Outcome, error) {
	t.Helper()
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("handle never settled")
	}
	return handle.Done()
}

// panickingOwner reports a failing release hook (DSH's cleanup rejection).
type panickingOwner struct {
	fakeOwner
}

func (o *panickingOwner) Cleanup() {
	o.fakeOwner.Cleanup()
	panic("release hook down")
}

func TestContainsAManagedOwnerCleanupFailureAfterSettlement(t *testing.T) {
	owner := &panickingOwner{}
	handle, direct := boundHandle(inheritSpec(), owner)
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
	if exited, err := handle.WaitForExit(nil); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	// The release hook is contained; settlement stays published and the
	// package keeps running (a panic here would abort the test process).
	time.Sleep(50 * time.Millisecond)
	if _, _, cleaned, _ := owner.snapshot(); cleaned != 1 {
		t.Fatalf("cleanup ran %d times", cleaned)
	}
}

func TestContainsALateWaitRejectionAfterAnAbortedObservation(t *testing.T) {
	owner := &fakeOwner{waitErr: errors.New("scope became unreadable"), waitGate: make(chan struct{})}
	handle, direct := boundHandle(inheritSpec(), owner)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if exited, err := handle.WaitForExit(ctx); exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	// The observation rejects after the caller stopped waiting; the rejection
	// is retained for the next waiter instead of surfacing as a stray failure.
	close(owner.waitGate)
	if exited, err := handle.WaitForExit(nil); !exited || err == nil ||
		!strings.Contains(err.Error(), "scope became unreadable") {
		t.Fatalf("%v %v", exited, err)
	}
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
}

func TestCancelsEscalationWhenTheRangeVanishesBeforeCollectedPipesDrain(t *testing.T) {
	owner := &fakeOwner{}
	spec := inheritSpec()
	spec.GraceMs = 60
	spec.Stdio.Stdout = subprocess.Collected(subprocess.Collect{MaxBytes: 64})
	direct := newPromise[subprocess.Outcome]()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	binding, err := PrepareManagedProcessBinding(t.TempDir(), func(error, string) {})
	if err != nil {
		t.Fatal(err)
	}
	// The range exits at once while a descendant keeps the collected pipe
	// open: settlement waits out the drain bound, and the escalation timer
	// armed for the TERM must be cancelled by the observed range exit.
	handle := bindManagedProcess(spec, ManagedProcessLaunch{Direct: direct, Owner: owner, Stdout: reader}, binding, nil)
	started := time.Now()
	handle.Terminate()
	if exited, err := handle.WaitForExit(nil); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	// The range is gone, but the collected pipe stays open, so settlement
	// waits out the drain bound instead of the escalation ladder.
	direct.resolve(subprocess.Outcome{ExitCode: intPtr(0)})
	if _, err := handle.Done(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < 40*time.Millisecond {
		t.Fatalf("settlement ignored the open collected pipe: %v", elapsed)
	}
	time.Sleep(120 * time.Millisecond) // longer than the grace
	signals, _, _, _ := owner.snapshot()
	if len(signals) != 1 || signals[0] != subprocess.SIGTERM {
		t.Fatalf("%v", signals)
	}
}
