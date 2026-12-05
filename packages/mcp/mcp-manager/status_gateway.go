// Status event gateway: makes `mcp-manager/status` listener failures visible.
//
// DSH emits the event with `void this.ctx.parallel('mcp-manager/status', name,
// status).catch(...)` (src/index.ts `notifyStatus`): `parallel` is
// `Promise.allSettled` + `AggregateError`, so one failing listener is reported
// as
//
//	mcp-manager: a mcp-manager/status listener failed for "x"
//	<the member error>                                   (one record per member)
//
// and never reaches the lifecycle. The Go kernel cannot supply that: its
// `ParallelAsync` drops every listener result, and `cordis.EventResult` has no
// error channel, so a listener can only fail by panicking, and the panic text
// goes to slog (see docs/KERNEL-REQUESTS.md K-1). `cordis.Events` also exposes
// no listener enumeration and no callback wrapping (`internal/listener` can only
// substitute a registration, it never receives the original callback; async
// registrations bypass it), so the manager cannot drive the kernel's listener
// list itself.
//
// The repo-side replacement is this gateway: listeners subscribe to the manager
// with OnStatus (the counterpart of DSH's `ctx.on`), the manager drives them
// itself — one recover and one collected failure per listener, no
// short-circuit, failures in subscription order — and reports them the way
// DSH's logger renders an AggregateError (message first, then one record per
// member). Every in-repo status listener subscribes this way (mcp-account's
// ServerAccount.Observe included); a listener that bypasses OnStatus for
// `ctx.On` keeps the kernel's own containment, which PARITY.md records.

package mcpmanager

import (
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// StatusListener observes one `mcp-manager/status` transition. A non-nil error
// is that listener's failure, exactly as a throw or a rejected promise is in
// DSH; a panic is contained and becomes a failure too (DSH's
// `async callback => Reflect.apply(...)` turns a synchronous throw into a
// rejection, so both lanes count).
type StatusListener func(name string, status McpManagedServerStatus) error

// StatusListenerFailure is one listener that failed during one dispatch.
type StatusListenerFailure struct {
	// Server is the server name the status belonged to (`args[0]`).
	Server string
	// Index is the listener's subscription order within the dispatch.
	Index int
	// Err is the listener's failure: the returned error, or the recovered
	// panic value.
	Err error
}

// StatusListenerFailures is the AggregateError of one dispatch: the message is
// DSH's, the members are the failures in subscription order.
type StatusListenerFailures struct {
	// Event is the dispatched event name.
	Event string
	// Server is the server name the status belonged to.
	Server string
	// Failures are the failed listeners in subscription order.
	Failures []StatusListenerFailure
}

// Error returns DSH's AggregateError message
// (`one or more listeners of event "mcp-manager/status" failed`).
func (f *StatusListenerFailures) Error() string {
	return fmt.Sprintf("one or more listeners of event %q failed", f.Event)
}

// Errors returns the member failures in subscription order (DSH `.errors`).
func (f *StatusListenerFailures) Errors() []error {
	out := make([]error, 0, len(f.Failures))
	for _, failure := range f.Failures {
		out = append(out, failure.Err)
	}
	return out
}

// Unwrap exposes the members to errors.Is/errors.As.
func (f *StatusListenerFailures) Unwrap() []error { return f.Errors() }

// statusSubscription is one live subscription.
type statusSubscription struct {
	id       uint64
	listener StatusListener
}

// statusGateway holds the listeners subscribed to `mcp-manager/status` through
// this package, in subscription order.
type statusGateway struct {
	mu     sync.Mutex
	nextID uint64
	subs   []*statusSubscription
}

// add appends one subscription and returns its id.
func (g *statusGateway) add(listener StatusListener) uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextID++
	g.subs = append(g.subs, &statusSubscription{id: g.nextID, listener: listener})
	return g.nextID
}

// remove withdraws one subscription; repeated removal is a no-op.
func (g *statusGateway) remove(id uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for index, sub := range g.subs {
		if sub.id == id {
			g.subs = append(g.subs[:index], g.subs[index+1:]...)
			return
		}
	}
}

// clear drops every subscription (manager teardown).
func (g *statusGateway) clear() {
	g.mu.Lock()
	g.subs = nil
	g.mu.Unlock()
}

// snapshot returns the live subscriptions in subscription order.
func (g *statusGateway) snapshot() []*statusSubscription {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*statusSubscription(nil), g.subs...)
}

// emit drives every live subscription concurrently and returns the failures in
// subscription order, or nil when every listener succeeded (DSH's
// `Promise.allSettled` short-circuits nothing and only aggregates on failure).
func (g *statusGateway) emit(name string, status McpManagedServerStatus) *StatusListenerFailures {
	subs := g.snapshot()
	if len(subs) == 0 {
		return nil
	}
	results := make([]error, len(subs))
	var wg sync.WaitGroup
	for index, sub := range subs {
		wg.Go(func() {
			results[index] = invokeStatusListener(sub.listener, name, status)
		})
	}
	wg.Wait()
	failures := make([]StatusListenerFailure, 0, len(results))
	for index, err := range results {
		if err != nil {
			failures = append(failures, StatusListenerFailure{Server: name, Index: index, Err: err})
		}
	}
	if len(failures) == 0 {
		return nil
	}
	return &StatusListenerFailures{Event: EventStatus, Server: name, Failures: failures}
}

// invokeStatusListener runs one listener and reports its failure: the returned
// error, or the recovered panic value as an error.
func invokeStatusListener(listener StatusListener, name string, status McpManagedServerStatus) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if failure, ok := recovered.(error); ok {
				err = failure
				return
			}
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return listener(name, status)
}

// OnStatus subscribes listener to every `mcp-manager/status` transition of this
// manager (DSH: `ctx.on('mcp-manager/status', ...)`).
//
// The subscription belongs to ctx: it is withdrawn when ctx unloads, and the
// returned disposer withdraws it early.
func (m *McpServerManager) OnStatus(ctx cordis.Context, listener StatusListener) (*cordis.Disposer, error) {
	if listener == nil {
		return nil, errors.New("mcp-manager: OnStatus requires a listener")
	}
	return ctx.EffectLabeled("mcp-manager/status observer", func() cordis.Effect {
		id := m.status.add(listener)
		return cordis.Effect{cordis.CleanupOf(func() { m.status.remove(id) })}
	})
}

// dispatchStatus delivers one transition to every gateway listener and to the
// listeners registered on the kernel bus, and returns the gateway failures (nil
// when none).
//
// DSH: `void ctx.parallel('mcp-manager/status', name, status)` — every listener
// runs, a failing one stops nothing, and the failures are consumed by
// notifyStatus instead of the lifecycle.
func (m *McpServerManager) dispatchStatus(name string, status McpManagedServerStatus) *StatusListenerFailures {
	failures := m.status.emit(name, status)
	// Listeners any package registered with ctx.On/OnAsync are still driven by
	// the kernel, which contains their panics on its own lane. A zero context is
	// a no-op, so no guard is needed here.
	m.ctx.ParallelAsync(EventStatus, name, status)
	return failures
}

// logStatusListenerFailure writes the two record shapes DSH produces: the
// manager's line, then one record per member. DSH's `logger.error(aggregate)`
// flattens an AggregateError into `errors.length` records
// (vendor/cordis/src/logger.ts `_method`) and never writes the aggregate
// itself, so neither does this.
func logStatusListenerFailure(ctx cordis.Context, failures *StatusListenerFailures) {
	if failures == nil {
		return
	}
	// %q reproduces DSH's `for "${name}"` byte for byte on a plain server name; a
	// name needing escaping would be Go-escaped where DSH interpolates it raw.
	ctx.Logger().Error(fmt.Sprintf("mcp-manager: a mcp-manager/status listener failed for %q", failures.Server), nil)
	for _, member := range failures.Errors() {
		ctx.Logger().Error(DescribeError(member), nil)
	}
}
