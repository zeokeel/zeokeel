// Port of DSH packages/subprocess/subprocess-local/src/managed-owner.ts.
//
// Minimal managed-range ownership bound to one ordinary subprocess handle.

package subprocesslocal

import (
	"context"
	"io"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// BoundProcessOwner is the platform owner used by termination and whole-range settlement.
type BoundProcessOwner interface {
	// Signal signals the managed range; cancellationReason is used only before
	// a Windows target commit.
	Signal(signal subprocess.TerminalSignal, cancellationReason error)
	// WaitForExit waits for the same managed range to become empty; an error
	// means it cannot be observed.
	WaitForExit() error
	// TerminateForHostExit synchronously forces final termination.
	TerminateForHostExit()
}

// taskCounter is the optional `inspectTaskCount` member.
type taskCounter interface {
	// InspectTaskCount counts tasks in the native range; ok false when unavailable.
	InspectTaskCount() (count int, ok bool)
}

// ownerCleanup is the optional `cleanup` member.
type ownerCleanup interface {
	// Cleanup releases provider-private artifacts after settlement.
	Cleanup()
}

// ManagedProcessLaunch holds the platform launch facts consumed by the common
// stdio and result lifecycle.
type ManagedProcessLaunch struct {
	Stdin   io.WriteCloser
	Stdout  io.ReadCloser
	Stderr  io.ReadCloser
	Control io.ReadWriteCloser
	// Direct settles with the direct child's result.
	Direct *promise[subprocess.Outcome]
	Owner  BoundProcessOwner
}

// waitWithAbort applies an optional abort bound to one shared wait: true
// when the range wait completed before cancellation.
func waitWithAbort(pending *promise[struct{}], ctx context.Context) (bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, nil
	}
	if ctx == nil {
		_, err := pending.wait()
		return true, err
	}
	select {
	case <-pending.done:
		return true, pending.err
	case <-ctx.Done():
		return false, nil
	}
}
