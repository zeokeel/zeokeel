// Port of DSH packages/lsp/lsp-stdio/src/abort.ts.
//
// Shared cancellation helpers for the local LSP provider's host-I/O, queue,
// and protocol phases. A context.Context is DSH's AbortSignal; its
// context.Cause is the abort reason.

package lspstdio

import (
	"context"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// AbortError is the generic abort for a non-Error reason (DSH an Error named
// `AbortError` with message `LSP query aborted` and the reason as `cause`).
// In Go a plain cancel() (cause context.Canceled) is the non-Error reason.
type AbortError struct {
	// Cause is the signal's reason.
	Cause error
}

func (e *AbortError) Error() string { return "LSP query aborted" }

// ErrorName reports the DSH error name.
func (e *AbortError) ErrorName() string { return "AbortError" }

// Unwrap exposes the reason.
func (e *AbortError) Unwrap() error { return e.Cause }

// abortError builds the abort error carrying the signal's reason and
// preserving timeout classification: the timeout reason if present, else the
// reason itself, else an AbortError.
func abortError(signal context.Context) error {
	if t := timeout.TimeoutOf(signal, ""); t != nil {
		return t
	}
	cause := context.Cause(signal)
	if cause != nil && cause != context.Canceled && cause != context.DeadlineExceeded {
		return cause
	}
	return &AbortError{Cause: cause}
}

// throwIfAborted returns the classified abort error when signal has fired.
func throwIfAborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return abortError(signal)
	}
	return nil
}

// future is a settle-once result (the Go stand-in for a JS Promise).
type future struct {
	once  sync.Once
	done  chan struct{}
	value any
	err   error
}

func newFuture() *future { return &future{done: make(chan struct{})} }

// resolvedFuture returns an already-settled future.
func resolvedFuture(value any, err error) *future {
	f := newFuture()
	f.settle(value, err)
	return f
}

// settle records the outcome once; later calls are ignored.
func (f *future) settle(value any, err error) {
	f.once.Do(func() {
		f.value, f.err = value, err
		close(f.done)
	})
}

// settled reports whether the outcome is available without blocking.
func (f *future) settled() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

// wait is DSH `abortable(work, signal)`: it awaits the outcome while letting
// signal (may be nil) abandon the wait; the underlying work continues.
func (f *future) wait(signal context.Context) (any, error) {
	if signal == nil {
		<-f.done
		return f.value, f.err
	}
	if signal.Err() != nil {
		return nil, abortError(signal)
	}
	select {
	case <-f.done:
		return f.value, f.err
	case <-signal.Done():
		// A settled outcome wins a simultaneous abort only when it was already there.
		if f.settled() {
			return f.value, f.err
		}
		return nil, abortError(signal)
	}
}

// waitChan is abortable over a bare completion channel (the never-rejecting
// queue tails).
func waitChan(done <-chan struct{}, signal context.Context) error {
	if signal == nil {
		<-done
		return nil
	}
	if signal.Err() != nil {
		return abortError(signal)
	}
	select {
	case <-done:
		return nil
	case <-signal.Done():
		return abortError(signal)
	}
}

// anySignal fuses two optional signals (DSH `AbortSignal.any`); the first
// source to fire decides the cause. stop releases the links.
func anySignal(a, b context.Context) (context.Context, func()) {
	if a == nil {
		return b, func() {}
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	if a.Err() != nil {
		cancel(context.Cause(a))
		return ctx, func() {}
	}
	if b.Err() != nil {
		cancel(context.Cause(b))
		return ctx, func() {}
	}
	stopA := context.AfterFunc(a, func() { cancel(context.Cause(a)) })
	stopB := context.AfterFunc(b, func() { cancel(context.Cause(b)) })
	return ctx, func() {
		stopA()
		stopB()
	}
}
