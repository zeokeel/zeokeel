// Port of DSH packages/jobs/jobs-local/src/events.ts.
//
// Event routing for the local registry: subscriptions file by filter, and
// every commit dispatches once to each matching listener with containment.

package jobslocal

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
)

// subscription is one registered listener and the filter it declared.
type subscription struct {
	filter   jobs.JobEventFilter
	listener jobs.JobEventListener
}

// JobLayer is one scope's contributions: the job controllers attached from
// it and the `{ owners: 'scope' }` subscriptions registered there. Both
// tables are anonymous because a contribution is identified by its own
// disposer, never by a name a second registrant could shadow.
type JobLayer struct {
	// Controllers are the tokens of the job controllers attached from this scope.
	Controllers scope.AnonymousEntries[string]
	// Scoped are the `{ owners: 'scope' }` subscriptions registered from this scope.
	Scoped scope.AnonymousEntries[*subscription]
}

// IsEmpty implements scope.ScopeLayer.
func (l *JobLayer) IsEmpty() bool { return l.Controllers.IsEmpty() && l.Scoped.IsEmpty() }

func newJobLayer(scope.ScopeKey) (*JobLayer, error) { return &JobLayer{}, nil }

// JobEventHub routes events to subscriptions. `{ owner }` and
// `{ owners: 'all' }` subscriptions are evaluated against every event
// regardless of where they were registered; `{ owners: 'scope' }`
// subscriptions file into the registering context's scope layer and receive
// the owners composed under it — the global layer, reached from an unscoped
// context, receives every owner.
type JobEventHub struct {
	layers *scope.ScopedLayers[*JobLayer]
	warn   func(message string)

	mu       sync.Mutex
	unscoped []*subscription
}

// NewJobEventHub builds a hub over the scope-layer table shared with the
// controller handshake; warn receives a listener's contained failure.
func NewJobEventHub(layers *scope.ScopedLayers[*JobLayer], warn func(message string)) *JobEventHub {
	return &JobEventHub{layers: layers, warn: warn}
}

// Subscribe registers one listener as an effect of ctx (which owns the effect
// and, for `scope`, names the scope). It returns the disposer that
// unregisters the listener; a registration ctx refuses is warned and yields a
// no-op disposer.
func (h *JobEventHub) Subscribe(ctx cordis.Context, filter jobs.JobEventFilter, listener jobs.JobEventListener) func() {
	sub := &subscription{filter: filter, listener: listener}
	if filter.Owner == nil && filter.Owners == "scope" {
		disposer, err := h.layers.Effect(ctx, func(layer *JobLayer) (func(), error) {
			return layer.Scoped.Append(sub), nil
		}, scope.EffectOptions{Label: "jobs.events.subscribe()"})
		if err != nil {
			h.warn(fmt.Sprintf("jobs: events.subscribe() refused: %s", err))
			return func() {}
		}
		return disposer.Dispose
	}
	disposer, err := ctx.EffectLabeled("jobs.events.subscribe()", func() cordis.Effect {
		h.mu.Lock()
		h.unscoped = append(h.unscoped, sub)
		h.mu.Unlock()
		return cordis.Effect{func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			for i, candidate := range h.unscoped {
				if candidate == sub {
					h.unscoped = append(h.unscoped[:i:i], h.unscoped[i+1:]...)
					return
				}
			}
		}}
	})
	if err != nil {
		h.warn(fmt.Sprintf("jobs: events.subscribe() refused: %s", err))
		return func() {}
	}
	return disposer.Dispose
}

// Emit delivers one event to every matching subscription, containing each
// listener so an observer cannot break the commit already made. owner is the
// job's exact owner, nil for unowned work.
func (h *JobEventHub) Emit(event jobs.JobEvent, owner coreagent.Agent) {
	h.mu.Lock()
	unscoped := append([]*subscription(nil), h.unscoped...)
	h.mu.Unlock()
	for _, sub := range unscoped {
		if sub.filter.Owner != nil && owner != nil && owner.ID() != *sub.filter.Owner {
			continue
		}
		h.deliver(sub, event)
	}
	for sub := range h.layers.Global.Scoped.Values() {
		h.deliver(sub, event)
	}
	var key scope.ScopeKey
	if owner != nil {
		key = scope.ScopeOf(owner.Ctx())
	}
	for _, layer := range h.layers.ChainLayers(key) {
		for sub := range layer.Scoped.Values() {
			h.deliver(sub, event)
		}
	}
}

func (h *JobEventHub) deliver(sub *subscription, event jobs.JobEvent) {
	defer func() {
		if recovered := recover(); recovered != nil {
			h.warn(fmt.Sprintf("jobs: event listener threw on %s: %s", event.Type, panicString(recovered)))
		}
	}()
	sub.listener(event)
}

// panicString renders a recovered panic as JavaScript `String(error)`.
func panicString(recovered any) string {
	if err, ok := recovered.(error); ok {
		return jsString(err)
	}
	return fmt.Sprint(recovered)
}

// jsString is JavaScript `String(error)`: `<name>: <message>`.
func jsString(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}
