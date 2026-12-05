// Go-only coverage of the composite cancellation signal CompactionNow uses
// (DSH `AbortSignal.any`), which has no JavaScript counterpart to compare with:
// both parents' cancellation and reasons must be observable synchronously.

package compactionbasic

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMergedSignalReportsEitherParentSynchronousReason(t *testing.T) {
	agentSignal, cancelAgent := context.WithCancelCause(context.Background())
	defer cancelAgent(nil)
	callerSignal, cancelCaller := context.WithCancelCause(context.Background())
	defer cancelCaller(nil)
	merged := mergeSignals(agentSignal, callerSignal)

	if merged.Err() != nil || contextAbort(merged) != nil {
		t.Fatalf("premature abort: %v / %v", merged.Err(), contextAbort(merged))
	}
	if _, ok := merged.Deadline(); ok {
		t.Fatal("a parent without a deadline produced one")
	}

	reason := errors.New("caller reason")
	cancelCaller(reason)
	// Synchronously visible: no goroutine has to schedule first.
	if !errors.Is(contextAbort(merged), reason) {
		t.Fatalf("caller reason = %v", contextAbort(merged))
	}
	if merged.Err() == nil {
		t.Fatal("Err is not set")
	}
	// Done closing is decoupled from the parents (Go has no synchronous
	// listener), so it is awaited rather than assumed.
	select {
	case <-merged.Done():
	case <-time.After(time.Second):
		t.Fatal("Done did not close")
	}

	// The agent signal owns the values and keeps its own reason.
	if !errors.Is(contextAbort(agentSignal), context.Canceled) && contextAbort(agentSignal) != nil {
		t.Fatalf("agent signal aborted early: %v", contextAbort(agentSignal))
	}
	agentReason := errors.New("agent reason")
	cancelAgent(agentReason)
	if !errors.Is(contextAbort(agentSignal), agentReason) {
		t.Fatalf("agent reason = %v", contextAbort(agentSignal))
	}
}

func TestMergedSignalPrefersTheAgentDeadline(t *testing.T) {
	agentSignal, cancelAgent := context.WithTimeout(context.Background(), time.Minute)
	defer cancelAgent()
	callerSignal, cancelCaller := context.WithTimeout(context.Background(), time.Hour)
	defer cancelCaller()
	merged := mergeSignals(agentSignal, callerSignal)

	deadline, ok := merged.Deadline()
	if !ok {
		t.Fatal("no deadline")
	}
	agentDeadline, _ := agentSignal.Deadline()
	if !deadline.Equal(agentDeadline) {
		t.Fatalf("deadline = %v, want %v", deadline, agentDeadline)
	}
}
