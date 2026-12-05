// Port of DSH packages/experimental/browser-use-runtime/src/index.ts:
// browser resource ownership for the experimental providers. Resources belong
// to an exact live Agent activation and never transfer to a resumed Session.
//
// Go translation notes (also in PARITY.md):
//   - DSH's per-owner `Promise` chain (`tail`) is a channel chain: an entry
//     keeps the channel of its latest queued task, and a new task waits for it
//     before it starts.
//   - `AbortSignal` is `context.Context`; `signal.reason` is
//     `context.Cause(ctx)`.
//   - A Go method cannot carry its own type parameter, so `Run` hands the
//     caller the operation's value untyped.

package browseruseruntime

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
)

// OwnedSessionResource is one provider-owned browser or connection and its
// quiescent cleanup.
type OwnedSessionResource[T any] struct {
	// Value is the provider-private handle exposed to operations.
	Value T
	// Close stops admission, interrupts pending operations, and awaits
	// resource shutdown.
	Close func(ctx context.Context) error
}

// SessionResourceOptions is the resource creation and attachment ownership
// selected by one provider.
type SessionResourceOptions[T any] struct {
	// Label is the provider name included in lifecycle diagnostics.
	Label string
	// Exclusive reserves one existing browser for at most one live Session.
	Exclusive bool
	// Open acquires one resource and rejects only after rolling back partial
	// acquisition. c aborts when the owning Agent or the provider is disposed;
	// a is the exact live owner of this acquisition.
	Open func(c context.Context, a agent.Agent) (*OwnedSessionResource[T], error)
}

// resourceFuture is the settled result of one acquisition (DSH `entry.ready`).
type resourceFuture[T any] struct {
	done     chan struct{}
	resource *OwnedSessionResource[T]
	err      error
}

// entry is one live owner's acquisition state.
type entry[T any] struct {
	abort    context.CancelCauseFunc
	signal   context.Context
	ready    *resourceFuture[T]
	tail     chan struct{}
	closing  chan struct{}
	closeErr error
}

// abortError is the failure of a wait whose cancellation carried no explicit
// cause (DSH `operationCanceled(reason)`: name `AbortError`, message `browser
// operation canceled`, the reason as cause).
type abortError struct{ cause error }

func (e *abortError) Error() string { return "browser operation canceled" }

// Unwrap exposes the cancellation cause.
func (e *abortError) Unwrap() error { return e.cause }

// ErrorName reports DSH's `error.name`.
func (e *abortError) ErrorName() string { return "AbortError" }

// SessionResources lazily acquires one resource per live Session and
// serializes its operations. Provider disposal closes connections before
// awaiting operations, allowing transport closure to interrupt work whose
// upstream API has no abort support.
type SessionResources[T any] struct {
	ctx     cordis.Context
	options SessionResourceOptions[T]

	mu             sync.Mutex
	entries        map[agent.Agent]*entry[T]
	ownerCleanups  map[agent.Agent]*cordis.AsyncDisposer
	disposedOwners map[agent.Agent]bool
	disposing      bool
	disposalDone   chan struct{}
	disposalErr    error
}

// NewSessionResources builds the resource layer for one provider. ctx is the
// provider context with the live Agent registry.
func NewSessionResources[T any](ctx cordis.Context, options SessionResourceOptions[T]) *SessionResources[T] {
	return &SessionResources[T]{
		ctx:            ctx,
		options:        options,
		entries:        map[agent.Agent]*entry[T]{},
		ownerCleanups:  map[agent.Agent]*cordis.AsyncDisposer{},
		disposedOwners: map[agent.Agent]bool{},
	}
}

// Label is the provider label this layer reports.
func (r *SessionResources[T]) Label() string { return r.options.Label }

// registry returns the `agents` service.
func (r *SessionResources[T]) registry() (*agent.AgentRegistry, bool) {
	return cordis.Get(r.ctx, agent.Key)
}

// isLive reports whether a is still the registry's Agent for its id.
func (r *SessionResources[T]) isLive(a agent.Agent) bool {
	registry, ok := r.registry()
	if !ok {
		return false
	}
	current, found := registry.Get(a.ID())
	return found && current == a
}

// Available checks admission without reserving or acquiring a browser.
func (r *SessionResources[T]) Available(a agent.Agent) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.availableLocked(a)
}

func (r *SessionResources[T]) availableLocked(a agent.Agent) bool {
	if r.disposing || r.disposedOwners[a] || !r.isLive(a) {
		return false
	}
	if _, held := r.entries[a]; held {
		return true
	}
	return !r.options.Exclusive || len(r.entries) == 0
}

// Get obtains the current activation's resource, acquiring it once when
// absent. c is the optional cancellation of this wait; acquisition remains
// Session-owned.
func (r *SessionResources[T]) Get(c context.Context, a agent.Agent) (T, error) {
	var zero T
	if err := waitError(c); err != nil {
		return zero, err
	}
	acquisition, err := r.entry(c, a)
	if err != nil {
		return zero, err
	}
	resource, err := awaitOperation(fusedWatch{done: c, cause: func() error { return context.Cause(c) }}, acquisition.ready)
	if err != nil {
		return zero, err
	}
	if err := waitError(c); err != nil {
		return zero, err
	}
	if cause := context.Cause(acquisition.signal); cause != nil {
		return zero, cancellationError(cause)
	}
	r.mu.Lock()
	closing := acquisition.closing != nil
	r.mu.Unlock()
	if closing {
		return zero, NewBrowserSessionError(r.options.Label+": Session browser is closing", CodeBrowserClosed, nil)
	}
	return resource.Value, nil
}

// Run runs operation after earlier operations on this Session settle; other
// Sessions proceed independently. Cancellation stops this caller's acquisition
// wait without canceling Session-owned initialization, reaches an active
// provider operation, and prevents queued work from starting.
func (r *SessionResources[T]) Run(c context.Context, a agent.Agent, operation func(resource T, signal context.Context) (any, error)) (any, error) {
	if err := waitError(c); err != nil {
		return nil, err
	}
	acquisition, err := r.entry(c, a)
	if err != nil {
		return nil, err
	}
	// DSH fuses the caller's signal with the entry's in `AbortSignal.any`; Go
	// closes a derived Done on either parent (asynchronously), so the *cause* is
	// always read from the parents themselves, which closeEntry aborts
	// synchronously.
	combined, cancelCombined := context.WithCancelCause(context.Background())
	stopFusing := context.AfterFunc(c, func() { cancelCombined(context.Cause(c)) })
	stopOwned := context.AfterFunc(acquisition.signal, func() { cancelCombined(context.Cause(acquisition.signal)) })
	watch := fusedWatch{
		done: combined,
		cause: func() error {
			if cause := context.Cause(c); cause != nil {
				return cause
			}
			return context.Cause(acquisition.signal)
		},
	}
	defer func() {
		stopFusing()
		stopOwned()
		cancelCombined(context.Canceled)
	}()

	// A disposed Agent's cleanup runs only after its work settles, so the
	// browser must be closed here, before that wait: close interrupts the owned
	// operation first.
	stopDisposed := context.AfterFunc(c, func() {
		if causeKind(context.Cause(c)) != "disposed" {
			return
		}
		r.mu.Lock()
		r.disposedOwners[a] = true
		r.mu.Unlock()
		if closeErr := r.closeEntry(a, acquisition); closeErr != nil {
			r.ctx.Logger().Warn(fmt.Sprintf("%s: browser cleanup during Session cancellation failed: %s", r.options.Label, closeErr), nil)
		}
	})
	defer stopDisposed()

	// Install this task as the queue tail; the queue tracks settlement
	// independently of a caller observing its error.
	previous := acquisition.tail
	taskDone := make(chan struct{})
	r.mu.Lock()
	acquisition.tail = taskDone
	r.mu.Unlock()
	defer close(taskDone)

	<-previous
	if cause := watch.cause(); cause != nil {
		return nil, cancellationError(cause)
	}
	resource, err := awaitOperation(watch, acquisition.ready)
	if err != nil {
		return nil, err
	}
	if cause := watch.cause(); cause != nil {
		return nil, cancellationError(cause)
	}
	value, err := operation(resource.Value, watch.done)
	if err != nil {
		return nil, err
	}
	if cause := watch.cause(); cause != nil {
		return nil, cancellationError(cause)
	}
	return value, nil
}

// Dispose stops new acquisitions and awaits every acquired resource and owned
// operation. A failed close retains its entry and rejects disposal, preserving
// exclusive ownership.
func (r *SessionResources[T]) Dispose(c context.Context) error {
	r.mu.Lock()
	if r.disposing {
		done := r.disposalDone
		r.mu.Unlock()
		<-done
		return r.disposalResult()
	}
	r.disposing = true
	r.disposalDone = make(chan struct{})
	owners := make([]agent.Agent, 0, len(r.entries))
	for a := range r.entries {
		owners = append(owners, a)
	}
	r.mu.Unlock()
	done := r.disposalDone

	var failures []error
	for _, a := range owners {
		r.mu.Lock()
		acquisition := r.entries[a]
		r.mu.Unlock()
		if acquisition == nil {
			continue
		}
		if err := r.closeEntry(a, acquisition); err != nil {
			failures = append(failures, err)
		}
	}
	var err error
	if len(failures) > 0 {
		err = NewBrowserSessionError(r.options.Label+": browser cleanup failed", CodeBrowserCleanupFailed, errors.Join(failures...))
	} else {
		r.mu.Lock()
		cleanups := make([]*cordis.AsyncDisposer, 0, len(r.ownerCleanups))
		for _, cleanup := range r.ownerCleanups {
			cleanups = append(cleanups, cleanup)
		}
		r.mu.Unlock()
		for _, cleanup := range cleanups {
			if cleanupErr := cleanup.DisposeAsync(c); cleanupErr != nil && err == nil {
				err = cleanupErr
			}
		}
	}
	r.mu.Lock()
	r.disposalErr = err
	r.mu.Unlock()
	close(done)
	return err
}

// disposalResult reads the settled disposal outcome.
func (r *SessionResources[T]) disposalResult() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.disposalErr
}

// entry returns the live owner's acquisition, creating it once. The creation
// runs under the lock, like DSH's single-threaded `entry()`.
func (r *SessionResources[T]) entry(c context.Context, a agent.Agent) (*entry[T], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.disposing || r.disposedOwners[a] || !r.isLive(a) {
		return nil, NewBrowserSessionError(r.options.Label+": Session is not a live browser owner", CodeBrowserOwnerNotLive, nil)
	}
	if current, ok := r.entries[a]; ok {
		return current, nil
	}
	if r.options.Exclusive && len(r.entries) > 0 {
		return nil, NewBrowserSessionError(r.options.Label+": attached browser is already reserved by another Session", CodeBrowserLocked, nil)
	}
	if _, ok := r.ownerCleanups[a]; !ok {
		disposer, err := r.installOwnerCleanup(a)
		if err != nil {
			return nil, err
		}
		r.ownerCleanups[a] = disposer
	}
	acquisition := &entry[T]{}
	acquisition.signal, acquisition.abort = context.WithCancelCause(context.Background())
	acquisition.tail = closedChannel()
	acquisition.ready = &resourceFuture[T]{done: make(chan struct{})}
	r.entries[a] = acquisition
	go r.acquire(acquisition, a)
	return acquisition, nil
}

// acquire runs one acquisition after entry() published it.
func (r *SessionResources[T]) acquire(acquisition *entry[T], a agent.Agent) {
	defer close(acquisition.ready.done)
	if cause := context.Cause(acquisition.signal); cause != nil {
		acquisition.ready.err = cancellationError(cause)
		return
	}
	resource, err := r.options.Open(acquisition.signal, a)
	if err != nil {
		// Open owns rollback; a failed acquisition has no remaining resource.
		r.mu.Lock()
		if r.entries[a] == acquisition {
			delete(r.entries, a)
		}
		r.mu.Unlock()
		acquisition.ready.err = err
		return
	}
	acquisition.ready.resource = resource
}

// installOwnerCleanup registers the Agent-scope cleanup that releases this
// owner's browser, once per owner.
func (r *SessionResources[T]) installOwnerCleanup(a agent.Agent) (*cordis.AsyncDisposer, error) {
	disposer, err := a.Ctx().EffectAsyncLabeled(r.options.Label+".session", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			r.mu.Lock()
			r.disposedOwners[a] = true
			owned := r.entries[a]
			r.mu.Unlock()
			if owned != nil {
				if closeErr := r.closeEntry(a, owned); closeErr != nil {
					return closeErr
				}
			}
			r.mu.Lock()
			delete(r.ownerCleanups, a)
			r.mu.Unlock()
			return nil
		}}
	})
	if err != nil {
		return nil, NewBrowserSessionError(fmt.Sprintf("%s: Session browser ownership cannot be registered (%s)", r.options.Label, err), CodeBrowserOwnerNotLive, err)
	}
	return disposer, nil
}

// closeEntry stops admission, interrupts pending operations, awaits the
// resource shutdown and then the queued operations.
func (r *SessionResources[T]) closeEntry(a agent.Agent, acquisition *entry[T]) error {
	r.mu.Lock()
	if acquisition.closing != nil {
		closing := acquisition.closing
		r.mu.Unlock()
		<-closing
		return acquisition.closeErr
	}
	acquisition.closing = make(chan struct{})
	closing := acquisition.closing
	r.mu.Unlock()

	acquisition.abort(NewBrowserSessionError(r.options.Label+": Session browser is closing", CodeBrowserClosed, nil))
	<-acquisition.ready.done
	resource := acquisition.ready.resource
	var err error
	if resource != nil && resource.Close != nil {
		err = resource.Close(context.Background())
	}
	<-acquisition.tail
	r.mu.Lock()
	if err == nil && r.entries[a] == acquisition {
		// A failed close retains its entry, preserving exclusive ownership
		// (DSH deletes the entry only after `close()` resolved).
		delete(r.entries, a)
	}
	acquisition.closeErr = err
	r.mu.Unlock()
	close(closing)
	return err
}

// fusedWatch is one wait's cancellation: Done closes when any parent aborts,
// cause reports the DSH `signal.reason` without waiting for that goroutine.
type fusedWatch struct {
	done  context.Context
	cause func() error
}

// awaitOperation stops a caller's wait while retaining the acquisition.
func awaitOperation[T any](watch fusedWatch, future *resourceFuture[T]) (*OwnedSessionResource[T], error) {
	if watch.done == nil {
		watch.done = context.Background()
	}
	select {
	case <-future.done:
		if future.err != nil {
			return nil, future.err
		}
		return future.resource, nil
	case <-watch.done.Done():
		return nil, cancellationError(watch.cause())
	}
}

// cancellationError renders one abort cause the way DSH's `throwIfAborted`
// and `awaitOperation` do: an explicit error cause is rethrown verbatim, a
// bare cancellation becomes `browser operation canceled`.
func cancellationError(cause error) error {
	if cause == nil || errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return &abortError{cause: cause}
	}
	return cause
}

// waitError is DSH `signal.throwIfAborted()`.
func waitError(c context.Context) error {
	if c == nil {
		return nil
	}
	cause := context.Cause(c)
	if cause == nil {
		return nil
	}
	return cancellationError(cause)
}

// causeKind reads DSH's `signal.reason.kind` from a Go cancellation cause: the
// agent loop aborts with `*agentloop.CancelError` carrying the
// `session.AgentCancelCause`.
func causeKind(cause error) string {
	var cancelled *agentloop.CancelError
	if errors.As(cause, &cancelled) && cancelled != nil {
		return cancelled.Cause.Kind
	}
	return ""
}

// closedChannel is a channel that is already closed.
func closedChannel() chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
