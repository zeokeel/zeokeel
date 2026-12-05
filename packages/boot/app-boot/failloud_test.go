// Tests for the fail-loud guard (DSH packages/boot/app-boot/tests/
// app-boot.spec.ts `installFailLoud` cases), expressed at the two places a Go
// process fails unhandled: a recovered panic and a goroutine panic.

package appboot

import (
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

const failLoudBinName = "zeokeel-test-bin"

// fakeFailLoudProcess records what the guard wrote and exited with.
type fakeFailLoudProcess struct {
	mu      sync.Mutex
	written []string
	exits   []int
}

func (p *fakeFailLoudProcess) Stderr() io.Writer { return p }

func (p *fakeFailLoudProcess) Write(text []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.written = append(p.written, string(text))
	return len(text), nil
}

func (p *fakeFailLoudProcess) Exit(code int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exits = append(p.exits, code)
}

func (p *fakeFailLoudProcess) texts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.written...)
}

func (p *fakeFailLoudProcess) codes() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int(nil), p.exits...)
}

func waitForExit(t *testing.T, guard *FailLoud) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		guard.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(FailLoudReleaseTimeout + 2*time.Second):
		t.Fatal("the guard never exited")
	}
}

func TestFailLoudWritesOneLabelledLineAndExitsOne(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, nil)
	guard.LoadFailure(errors.New("boom"))
	waitForExit(t, guard)
	written := proc.texts()
	if len(written) != 1 || !strings.HasPrefix(written[0], failLoudBinName+": "+FailLoudLoadLabel+": ") {
		t.Fatalf("written: %v", written)
	}
	if !strings.Contains(written[0], "boom") {
		t.Fatalf("line lost the reason: %q", written[0])
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudStringifiesNonErrorValues(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, nil)
	guard.UncaughtException("plain failure")
	waitForExit(t, guard)
	if written := proc.texts(); len(written) != 1 || !strings.Contains(written[0], "plain failure") {
		t.Fatalf("written: %v", written)
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudReportsOneFailureOnly(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, nil)
	guard.LoadFailure(errors.New("first"))
	guard.LoadFailure(errors.New("second"))
	waitForExit(t, guard)
	written := proc.texts()
	if len(written) != 1 || !strings.Contains(written[0], "first") {
		t.Fatalf("written: %v", written)
	}
	if codes := proc.codes(); len(codes) != 1 {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudAwaitsTheReleaseHookBeforeExiting(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	var mu sync.Mutex
	var order []string
	guard := InstallFailLoud(failLoudBinName, proc, func() {
		mu.Lock()
		order = append(order, "released")
		mu.Unlock()
	})
	guard.LoadFailure(errors.New("sibling row panicked"))
	if written := proc.texts(); len(written) != 1 || !strings.HasPrefix(written[0], failLoudBinName+": "+FailLoudLoadLabel+": ") {
		t.Fatalf("the diagnostic must precede the release: %v", written)
	}
	waitForExit(t, guard)
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 1 || order[0] != "released" {
		t.Fatalf("release order: %v", order)
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudStillExitsWhenTheReleaseHookPanics(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, func() { panic("terminal stop failed") })
	guard.LoadFailure(errors.New("boom"))
	waitForExit(t, guard)
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudExitsWithoutWaitingForAWedgedRelease(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	blocked := make(chan struct{})
	t.Cleanup(func() { close(blocked) })
	guard := InstallFailLoud(failLoudBinName, proc, func() { <-blocked })
	guard.LoadFailure(errors.New("boom"))
	start := time.Now()
	waitForExit(t, guard)
	if elapsed := time.Since(start); elapsed < FailLoudReleaseTimeout {
		t.Fatalf("exited after %v, before the release timeout", elapsed)
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudRecoverReportsAPanicAsAnUncaughtException(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, nil)
	func() {
		defer guard.Recover()
		panic(errors.New("tree row panicked"))
	}()
	waitForExit(t, guard)
	written := proc.texts()
	if len(written) != 1 || !strings.HasPrefix(written[0], failLoudBinName+": "+FailLoudExceptionLabel+": ") {
		t.Fatalf("written: %v", written)
	}
	if !strings.Contains(written[0], "tree row panicked") || !strings.Contains(written[0], "TestFailLoudRecoverReportsAPanic") {
		t.Fatalf("the line must carry the panic value and its stack: %q", written[0])
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudGoReportsAGoroutinePanic(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, nil)
	done := make(chan struct{})
	guard.Go(func() { panic("goroutine boom") })
	go func() {
		guard.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(FailLoudReleaseTimeout + 2*time.Second):
		t.Fatal("the goroutine panic was not reported")
	}
	if written := proc.texts(); len(written) != 1 || !strings.Contains(written[0], "goroutine boom") {
		t.Fatalf("written: %v", written)
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != FailLoudExitCode {
		t.Fatalf("exits: %v", codes)
	}
}

func TestFailLoudUninstallDisarmsTheGuard(t *testing.T) {
	proc := &fakeFailLoudProcess{}
	guard := InstallFailLoud(failLoudBinName, proc, nil)
	guard.Uninstall()
	if !guard.Exiting() {
		t.Fatal("Exiting() is false after Uninstall")
	}
	guard.LoadFailure(errors.New("late failure"))
	if written := proc.texts(); len(written) != 0 {
		t.Fatalf("written after uninstall: %v", written)
	}
	if codes := proc.codes(); len(codes) != 0 {
		t.Fatalf("exits after uninstall: %v", codes)
	}
}
