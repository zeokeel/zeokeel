// Port of DSH packages/sdk/client/src/dispose.ts.
//
// Private teardown ladder for the runtime subprocess: stdin EOF (cooperative
// quiesce), then SIGTERM, then SIGKILL, resolving only after the process has
// actually exited. The SDK client runs OUTSIDE any harness context, so it cannot
// ride the runtime's subprocess service — this module is the seam's documented
// exception for SDK-managed transports.

package sdkclient

import (
	"errors"
	"fmt"
	"time"
)

// disposalChild is the process surface the teardown ladder reads. processState
// is the production implementation; the ladder tests script it directly
// (DSH's FakeChild), so each tier's timing is exercised deterministically.
type disposalChild interface {
	// hasExited reports whether the exit edge already landed.
	hasExited() bool
	// closeStdin closes the child's stdin pipe (a no-op when it has none).
	closeStdin()
	// signalGraceful sends the catchable graceful signal (POSIX SIGTERM).
	signalGraceful() error
	// forceKill terminates the child; accepted is false when the OS refused it.
	forceKill() (accepted bool, err error)
	// exitEdge delivers the exit edge.
	exitEdge() <-chan struct{}
}

// closeStdin implements disposalChild.
func (s *processState) closeStdin() {
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
}

// signalGraceful implements disposalChild.
func (s *processState) signalGraceful() error {
	if s.cmd.Process == nil {
		return errors.New("runtime process is not running")
	}
	return s.cmd.Process.Signal(terminateSignal())
}

// forceKill implements disposalChild.
func (s *processState) forceKill() (bool, error) {
	if s.cmd.Process == nil {
		return false, errors.New("runtime process is not running")
	}
	err := s.cmd.Process.Kill()
	return err == nil, err
}

// exitEdge implements disposalChild.
func (s *processState) exitEdge() <-chan struct{} { return s.exitedCh }

// waitForChildExit races the child's exit against a timer. Neither outcome
// leaves anything behind: a timeout stops waiting without touching the child.
func waitForChildExit(child disposalChild, ms int) bool {
	if child.hasExited() {
		return true
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-child.exitEdge():
		return true
	case <-timer.C:
		return false
	}
}

// forceTerminateWithin force-terminates the runtime and fails if no exit edge
// arrives within the grace.
func forceTerminateWithin(child disposalChild, ms int) error {
	if child.hasExited() {
		return nil
	}
	accepted, killErr := child.forceKill()
	if killErr != nil {
		// DSH wraps a synchronous termination exception and rejects with the
		// underlying error as its cause.
		return fmt.Errorf("SIGKILL failed: %w", killErr)
	}
	if child.hasExited() {
		return nil
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-child.exitEdge():
		return nil
	case <-timer.C:
		disposition := "accepted"
		if !accepted {
			disposition = "refused"
		}
		return fmt.Errorf("runtime process did not exit within %dms after SIGKILL was %s", ms, disposition)
	}
}

// disposeLadder tears one child down to quiescence. The platform is explicit so
// the Windows branch (which skips the graceful tier because every signal maps to
// TerminateProcess) is covered on Linux.
func disposeLadder(child disposalChild, disposeEOFGraceMs, disposeGraceMs int, windows bool) error {
	if child.hasExited() {
		return nil
	}
	child.closeStdin()
	if waitForChildExit(child, disposeEOFGraceMs) {
		return nil
	}
	if !windows {
		if err := child.signalGraceful(); err == nil && waitForChildExit(child, disposeGraceMs) {
			return nil
		}
	}
	return forceTerminateWithin(child, disposeGraceMs)
}

// DisposeRuntimeProcess tears the runtime down to quiescence, resolving only
// after exit: close stdin and allow cooperative flush, then use the host's
// graceful and forced termination semantics. POSIX sends SIGTERM before SIGKILL;
// Windows skips directly to forced termination.
func DisposeRuntimeProcess(state *processState, disposeEOFGraceMs, disposeGraceMs int) error {
	return disposeLadder(state, disposeEOFGraceMs, disposeGraceMs, isWindows())
}
