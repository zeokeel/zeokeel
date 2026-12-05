// Port of DSH packages/subagent/subagent/src/lifecycle.ts.
//
// Contained lifecycle notifications for subagents. The service owns scoped
// dispatch; the manager supplies event payloads from each activation.

package subagent

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// Lifecycle event names this package declares (DSH `interface Events`).
const (
	// EventProviderAdded: a provider became resolvable in the registry.
	EventProviderAdded = "subagent/provider-added"
	// EventProviderRemoved: a provider left the registry; accepted runs
	// remain holder-owned.
	EventProviderRemoved = "subagent/provider-removed"
	// EventStart: a provider established a published child. Scope-filtered
	// dispatch keys the carrier by the subagent tree root, so a root-scoped
	// listener observes all subagent tree activations. Paired with
	// EventEnd.
	EventStart = "subagent/start"
	// EventEnd: a published child settled, through the same tree-root carrier
	// as EventStart.
	EventEnd = "subagent/end"
)

// lifecycleEmitter publishes lifecycle edges. Run edges carry the subagent
// tree root that keys scoped dispatch; provider removal reaches all scopes.
//
// DSH builds this closure over `ctx.events.dispatch('emit', …)` for
// per-listener exception containment; the Go kernel already contains a
// panicking listener per dispatch (dispatch continues), so the emitter is a
// thin wrapper over scope.Emit.
type lifecycleEmitter func(name string, info any, root agent.Agent)

// emitLifecycle builds the emitter for one service context.
func emitLifecycle(ctx cordis.Context) lifecycleEmitter {
	return func(name string, info any, root agent.Agent) {
		scope.Emit(ctx, scope.ScopeTarget(nil, root), name, info)
	}
}

// OnProviderAdded registers a `subagent/provider-added` listener owned by ctx.
// The registry's lifecycle emit prepends a scope carrier (DSH emits the same
// edge through `ctx.emit`), so the typed helper strips it; a plain `ctx.On`
// listener reading args[0] would only see hand-emitted payloads.
func OnProviderAdded(ctx cordis.Context, listener func(provider Provider)) (*cordis.Disposer, error) {
	return scope.On(ctx, EventProviderAdded, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 1 {
			return cordis.Continue()
		}
		provider, ok := args[0].(Provider)
		if !ok || provider == nil {
			return cordis.Continue()
		}
		listener(provider)
		return cordis.Continue()
	})
}

// OnProviderRemoved registers a `subagent/provider-removed` listener owned by
// ctx (same carrier unwrapping as OnProviderAdded).
func OnProviderRemoved(ctx cordis.Context, listener func(name string)) (*cordis.Disposer, error) {
	return scope.On(ctx, EventProviderRemoved, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 1 {
			return cordis.Continue()
		}
		name, ok := args[0].(string)
		if !ok {
			return cordis.Continue()
		}
		listener(name)
		return cordis.Continue()
	})
}

// EpochStopReason is why this child's epoch ended, for the terminal lifecycle
// edge and the manager's own parent delivery. The child's own log is
// authoritative: teardown succeeding says nothing about whether the model
// errored, hit its token ceiling, or was cancelled.
//
// work is the consumed-work account of this epoch's own events.
func EpochStopReason(work agent.ConsumedWork) StopReason {
	var kind string
	if work.End != nil {
		if data, err := session.DecodeData[session.TurnEndData](*work.End); err == nil {
			kind = data.Reason.Kind
		} else {
			kind = "\x00unreadable"
		}
	}
	switch kind {
	case session.TurnEndMaxTokens:
		return StopMaxTokens
	case session.TurnEndAborted, session.TurnEndInterrupted:
		return StopAborted
	case session.TurnEndError:
		return StopError
	// A pre-step rejection — a hook deny, a policy plugin — discarded input
	// this epoch had claimed: the work was declined, not done.
	case session.TurnEndBlocked:
		return StopRefusal
	// A clean ending and no accounting turn at all share one rule: the epoch
	// finished what it was given unless a cancelled queue says otherwise.
	case "":
		if work.DroppedUnrun {
			return StopAborted
		}
		return StopCompleted
	case session.TurnEndCompleted:
		return StopAbortedOrCompleted(work.DroppedUnrun)
	default:
		// `forked` appears only in constructor seed history, while this
		// function reads an epoch-owned suffix; an unnameable reason must not
		// read as success.
		return StopError
	}
}

// StopAbortedOrCompleted is the shared rule for a completed (or absent) turn
// end: a cancelled queue makes the epoch aborted.
func StopAbortedOrCompleted(droppedUnrun bool) StopReason {
	if droppedUnrun {
		return StopAborted
	}
	return StopCompleted
}
