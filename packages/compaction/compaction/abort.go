// Go-only helper: DSH reads `signal.reason` (`AbortSignal.reason`) everywhere a
// cancellation is classified, but Go's `context.Cause` only answers for a
// cancelCtx it created — a composite context (DSH `AbortSignal.any`) has to
// report its own reason.

package compaction

import "context"

// AbortReasoner is implemented by composite cancellation signals to report the
// reason of whichever parent aborted (DSH `signal.reason`).
type AbortReasoner interface {
	// AbortReason is nil while no parent is aborted.
	AbortReason() error
}

// SignalReason is DSH `signal.reason` / `signal.throwIfAborted()`'s error for
// one signal: nil when not aborted.
func SignalReason(signal context.Context) error {
	if signal == nil {
		return nil
	}
	if composite, ok := signal.(AbortReasoner); ok {
		return composite.AbortReason()
	}
	return context.Cause(signal)
}
