// Go-only helpers for DSH AbortSignal/AbortController semantics.

package cua

import (
	"context"
	"errors"
)

// errAborted is DSH's default AbortSignal reason (an `AbortError`).
var errAborted = context.Canceled

// abortReason is `signal.reason`: the cancellation cause.
func abortReason(signal context.Context) error {
	if cause := context.Cause(signal); cause != nil {
		return cause
	}
	return errAborted
}

// throwIfAborted is `signal.throwIfAborted()`.
func throwIfAborted(signal context.Context) error {
	if signal.Err() != nil {
		return abortReason(signal)
	}
	return nil
}

// controller is an AbortController.
type controller struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
}

func newController() controller {
	ctx, cancel := context.WithCancelCause(context.Background())
	return controller{ctx, cancel}
}

// abort aborts with reason (nil = the default AbortError).
func (c controller) abort(reason error) {
	if reason == nil {
		reason = errAborted
	}
	c.cancel(reason)
}

func (c controller) aborted() bool { return c.ctx.Err() != nil }

// anySignal is `AbortSignal.any(signals)`: aborted with the reason of the
// first aborted input. Values come from the first input. stop releases the
// watchers and ends the derived signal.
func anySignal(signals ...context.Context) (context.Context, func()) {
	base := context.Background()
	if len(signals) > 0 {
		base = context.WithoutCancel(signals[0])
	}
	ctx, cancel := context.WithCancelCause(base)
	for _, signal := range signals {
		if signal.Err() != nil {
			cancel(abortReason(signal))
			return ctx, func() { cancel(errAborted) }
		}
	}
	stops := make([]func() bool, 0, len(signals))
	for _, signal := range signals {
		stops = append(stops, context.AfterFunc(signal, func() { cancel(abortReason(signal)) }))
	}
	return &anyContext{Context: ctx, sources: signals, cancel: cancel}, func() {
		for _, stop := range stops {
			stop()
		}
		cancel(errAborted)
	}
}

// anyContext observes its inputs synchronously, like DSH's AbortSignal.any:
// context.AfterFunc propagates an input's abort on another goroutine, so a
// check made right after the caller aborts (for example once a pending
// question settles) must not see the derived signal still live. Done and
// Value are the derived context's; Err first adopts an aborted input's
// reason.
type anyContext struct {
	context.Context
	sources []context.Context
	cancel  context.CancelCauseFunc
}

func (c *anyContext) Err() error {
	if err := c.Context.Err(); err != nil {
		return err
	}
	for _, source := range c.sources {
		if source.Err() != nil {
			c.cancel(abortReason(source))
			break
		}
	}
	return c.Context.Err()
}

// isAbort reports an AbortError-like failure.
func isAbort(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
