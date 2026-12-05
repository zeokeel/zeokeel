// Port of DSH packages/subagent/subagent/tests/out-of-process.spec.ts.
//
// The seam's out-of-process provider vocabulary: cwd resolution against the
// real filesystem, and the settlement/handle helpers under their
// never-reject and idempotence contracts. Each test names the DSH case it
// translates.
package subagent

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TestNoStartCapabilitiesAdvertiseNothing translates
// "NO_START_CAPABILITIES > advertises nothing and is frozen (shared by every
// out-of-process backend)". Go values are copied at use sites, so there is no
// `Object.isFrozen` counterpart; the assertion is the four false fields every
// out-of-process backend shares.
func TestNoStartCapabilitiesAdvertiseNothing(t *testing.T) {
	want := Capabilities{AgentOptions: false, AgentPreset: false, OutputSchema: false, DepthLimit: false}
	if NO_START_CAPABILITIES != want {
		t.Fatalf("NO_START_CAPABILITIES = %+v", NO_START_CAPABILITIES)
	}
}

// TestAssertPositiveFiniteAcceptsOnlyPositiveFiniteBounds translates
// "assertPositiveFinite > accepts positive finite bounds and rejects zero,
// negatives, and NaN".
func TestAssertPositiveFiniteAcceptsOnlyPositiveFiniteBounds(t *testing.T) {
	if err := AssertPositiveFinite("p", "graceMs", 1); err != nil {
		t.Fatalf("a positive bound must pass: %v", err)
	}
	for _, value := range []float64{0, -5, -1e-9} {
		err := AssertPositiveFinite("p", "graceMs", value)
		if err == nil {
			t.Fatalf("bound %v must be refused", value)
		}
		if !strings.Contains(err.Error(), "p: graceMs must be a positive finite number") {
			t.Fatalf("bound %v message = %q", value, err.Error())
		}
	}
	// NaN and both infinities are refused by the same predicate.
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := AssertPositiveFinite("p", "graceMs", value); err == nil {
			t.Fatalf("bound %v must be refused", value)
		} else if !strings.Contains(err.Error(), "positive finite") {
			t.Fatalf("bound %v message = %q", value, err.Error())
		}
	}
}

// TestChildCwdResolutionAcceptsAnAbsoluteEnterableDirectory translates
// "child cwd resolution > accepts an absolute enterable directory and rejects
// relative or missing paths".
func TestChildCwdResolutionAcceptsAnAbsoluteEnterableDirectory(t *testing.T) {
	dir := t.TempDir()
	if got, err := AssertUsableCwd("p", "config cwd", dir); err != nil || got != dir {
		t.Fatalf("usable cwd = %q, %v", got, err)
	}
	if _, err := AssertUsableCwd("p", "config cwd", "relative/path"); err == nil {
		t.Fatal("a relative cwd must be refused")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeInvalidCwd ||
		!strings.Contains(typed.Message, "must be an absolute path") {
		t.Fatalf("relative cwd error = %v", err)
	}
	if _, err := AssertUsableCwd("p", "config cwd", filepath.Join(dir, "dsh-no-such-dir-xyz")); err == nil {
		t.Fatal("a missing cwd must be refused")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeInvalidCwd ||
		!strings.Contains(typed.Message, "not an accessible directory") {
		t.Fatalf("missing cwd error = %v", err)
	}
}

// TestChildCwdResolutionRejectsAnExistingFile translates "child cwd
// resolution > rejects an existing path that is a file, not a directory".
func TestChildCwdResolutionRejectsAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(file, []byte("not a dir\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AssertUsableCwd("p", "config cwd", file); err == nil {
		t.Fatal("a file cwd must be refused")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeInvalidCwd ||
		!strings.Contains(typed.Message, "not an accessible directory") {
		t.Fatalf("file cwd error = %v", err)
	}
}

// TestChildCwdResolutionRejectsADirectoryWithoutSearchPermission translates
// "child cwd resolution > rejects a directory without search permission":
// stat says directory, but a subprocess cwd needs SEARCH or spawn fails
// EACCES. Windows ACLs do not expose this POSIX state (the DSH case skips
// there too); a privileged user bypasses the permission bits entirely, so the
// check is meaningful only for an unprivileged uid.
func TestChildCwdResolutionRejectsADirectoryWithoutSearchPermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACLs do not expose the POSIX search-bit state this fixture creates")
	}
	if os.Geteuid() == 0 {
		t.Skip("a privileged user bypasses the directory search bit; run unprivileged to exercise it")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := AssertUsableCwd("p", "config cwd", dir); err == nil {
		t.Fatal("a directory without search permission must be refused")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeInvalidCwd ||
		!strings.Contains(typed.Message, "not an accessible directory") {
		t.Fatalf("search-bit cwd error = %v", err)
	}
}

// TestSettleRunResultPassesSuccessThroughAndRemovesAbortWiring translates
// "settleRunResult > passes a successful attempt through and removes the abort
// listener". DSH removes a listener registered on the AbortSignal; the Go
// equivalent is the OnAbort cleanup (an AfterFunc stop), after which aborting
// the request no longer reaches the run.
func TestSettleRunResultPassesSuccessThroughAndRemovesAbortWiring(t *testing.T) {
	signal, cancel := context.WithCancel(context.Background())
	var fired atomic.Bool
	stop := context.AfterFunc(signal, func() { fired.Store(true) })
	result := SettleRunResult(RunResultSettlement{
		Attempt: func() (Result, error) {
			return Result{Output: []llm.ContentBlock{llm.TextBlock("done")}, StopReason: StopCompleted}, nil
		},
		CollectOutput: func() []llm.ContentBlock { return nil },
		Cancelled:     func() bool { return false },
		Signal:        signal,
		OnAbort:       func() { stop() },
	})
	if result.StopReason != StopCompleted {
		t.Fatalf("stop = %q", result.StopReason)
	}
	cancel()
	// The cleanup ran at settlement, so the abort never reaches the listener.
	time.Sleep(10 * time.Millisecond)
	if fired.Load() {
		t.Fatal("the abort listener survived settlement")
	}
}

// TestSettleRunResultReadsAnInFlightRejectionAsAborted translates
// "settleRunResult > reads an in-flight rejection as aborted when cancellation
// already settled".
func TestSettleRunResultReadsAnInFlightRejectionAsAborted(t *testing.T) {
	result := SettleRunResult(RunResultSettlement{
		Attempt:       func() (Result, error) { return Result{}, errors.New("pipe torn mid-cancel") },
		CollectOutput: func() []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock("partial")} },
		Cancelled:     func() bool { return true },
		Signal:        context.Background(),
		OnAbort:       func() {},
	})
	if result.StopReason != StopAborted || len(result.Output) != 1 || result.Output[0].Text != "partial" {
		t.Fatalf("settled = %+v", result)
	}
}

// TestSettleRunResultFlattensFailureThroughAContainedOnErrorSink translates
// "settleRunResult > flattens a failure through a contained onError sink": a
// panicking sink must not escape settlement.
func TestSettleRunResultFlattensFailureThroughAContainedOnErrorSink(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	result := SettleRunResult(RunResultSettlement{
		Attempt:       func() (Result, error) { return Result{}, errors.New("transport died") },
		CollectOutput: func() []llm.ContentBlock { return nil },
		Cancelled:     func() bool { return false },
		OnError: func(err error, stop StopReason) {
			mu.Lock()
			seen = append(seen, string(stop)+":"+err.Error())
			mu.Unlock()
			panic("sink failure must be contained")
		},
		Signal:  context.Background(),
		OnAbort: func() {},
	})
	if result.StopReason != StopError {
		t.Fatalf("stop = %q", result.StopReason)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "error:transport died" {
		t.Fatalf("sink saw %v", seen)
	}
}

// TestSettleRunResultFlattensFailureWithoutASink translates "settleRunResult >
// flattens a failure without a sink".
func TestSettleRunResultFlattensFailureWithoutASink(t *testing.T) {
	result := SettleRunResult(RunResultSettlement{
		Attempt:       func() (Result, error) { return Result{}, errors.New("no sink configured") },
		CollectOutput: func() []llm.ContentBlock { return nil },
		Cancelled:     func() bool { return false },
		Signal:        context.Background(),
		OnAbort:       func() {},
	})
	if result.StopReason != StopError {
		t.Fatalf("stop = %q", result.StopReason)
	}
}

// TestSubprocessRunHandlePublishesAnIdempotentDispose translates
// "subprocessRunHandle > publishes an idempotent dispose that cancels locally
// and awaits teardown": DSH's `dispose()` returns one memoized promise; the Go
// handle memoizes the teardown instead, so the second call repeats the first
// teardown's outcome without running it again.
func TestSubprocessRunHandlePublishesAnIdempotentDispose(t *testing.T) {
	signal, cancel := context.WithCancel(context.Background())
	var fired atomic.Bool
	stop := context.AfterFunc(signal, func() { fired.Store(true) })
	var cancelCalls, teardownCalls atomic.Int32
	future := NewResultFuture()
	future.Resolve(Result{StopReason: StopCompleted})
	run := SubprocessRunHandle(SubprocessRunHandleParts{
		ID:     "run-1",
		Result: future,
		Signal: signal,
		OnAbort: func() {
			stop()
		},
		RequestCancel: func() { cancelCalls.Add(1) },
		Teardown:      func() error { teardownCalls.Add(1); return nil },
	})
	if string(run.ID) != "run-1" {
		t.Fatalf("run id = %q", run.ID)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("second dispose: %v", err)
	}
	if cancelCalls.Load() != 1 || teardownCalls.Load() != 1 {
		t.Fatalf("cancel = %d, teardown = %d", cancelCalls.Load(), teardownCalls.Load())
	}
	cancel()
	time.Sleep(10 * time.Millisecond)
	if fired.Load() {
		t.Fatal("the abort listener survived dispose")
	}
}
