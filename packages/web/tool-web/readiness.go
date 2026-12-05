// Port of DSH packages/web/tool-web/src/readiness.ts.
//
// Web tools that each Agent sees only while its model route can use them.

package toolweb

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	web "github.com/zeokeel/zeokeel/packages/web/web"
)

// sessionSelectedEvent is the `agent-preset/selected` session event type (DSH
// types the import only; the value is the session event's `type`).
const sessionSelectedEvent = "agent-preset/selected"

// credentialedEvents re-check every Agent after a credential or provider change.
const (
	credentialReferenceUpdated = "credentials/reference-updated"
	credentialRecordUpdated    = "credentials/record-updated"
)

// checkEntry records the newest readiness check started for one Agent: its
// identity (which supersedes older answers) and the provider it asked about
// (DSH's `checks` WeakMap value).
type checkEntry struct {
	asked providerKey
}

// providerKey identifies the provider one check asked about: `""` with
// hasProvider false is DSH's `undefined`.
type providerKey struct {
	provider    string
	hasProvider bool
}

// routeReadiness registers a Web tool that each Agent sees only while the route
// of its next step is ready. The check asks about the provider
// `agent.Model().Current()` names and runs when the Agent is created; when its
// Session records a model selection, a request on another route, or a preset
// change; when a credential or the set of Web providers changes; and for Agents
// that exist when the plugin loads.
type routeReadiness struct {
	ctx      cordis.Context
	registry *tools.AgentToolRegistry
	toolName string
	ready    func(provider string) (bool, error)

	closed atomic.Bool

	mu      sync.Mutex
	checks  map[agent.Agent]*checkEntry
	failing map[providerKey]bool
}

// addWhenRouteReady registers one Web tool and its readiness tracking.
func addWhenRouteReady(ctx cordis.Context, tool *tools.ToolDefinition, ready func(provider string) (bool, error)) (*tools.AgentToolRegistry, error) {
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return nil, fmt.Errorf("tool-web: the tools service is unavailable")
	}
	r := &routeReadiness{
		ctx:      ctx,
		registry: tools.NewAgentToolRegistry(),
		toolName: tool.Name,
		ready:    ready,
		checks:   map[agent.Agent]*checkEntry{},
		failing:  map[providerKey]bool{},
	}
	dispose, err := r.registry.Register(tool)
	if err != nil {
		return nil, err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { dispose() })}
	}); err != nil {
		return nil, err
	}
	// Including after registration lets a name conflict fail this plugin at load.
	if _, err := service.Include(ctx, r.registry); err != nil {
		return nil, err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { r.closed.Store(true) })}
	}); err != nil {
		return nil, err
	}
	if err := r.listen(); err != nil {
		return nil, err
	}
	r.checkAll()
	return r.registry, nil
}

// listen registers the change listeners that re-run the readiness checks.
func (r *routeReadiness) listen() error {
	if _, err := agent.OnSerial(r.ctx, agent.EventCreated, func(_ context.Context, payload agent.CreatedPayload) error {
		// An answer that fails before asking the provider is reported, not
		// propagated: Go's readiness check is synchronous and cannot reject the
		// announcement the way DSH's async listener would.
		r.reportCheckFailure(payload.Agent, r.check(payload.Agent))
		return nil
	}); err != nil {
		return err
	}
	// `session.OnEvent` and `agent.OnDisposed` unwrap the scope carrier their
	// emits carry, so these listeners see the real loop's feed; a plain
	// `ctx.On` reading args[0] would only see hand-emitted payloads.
	if _, err := session.OnEvent(r.ctx, func(target *session.Session, event session.SessionEvent) {
		switch event.Type {
		case agent.EventModelSelection, session.EventRequestHeader, sessionSelectedEvent:
		default:
			return
		}
		agents, ok := cordis.Get(r.ctx, agent.Key)
		if !ok || agents == nil {
			return
		}
		live, found := agents.Get(target.ID())
		if !found || live == nil {
			return
		}
		// A recorded selection or request changes the route only when it names
		// another provider.
		if event.Type != sessionSelectedEvent {
			last, hasLast := r.lastProvider(live)
			currentProvider, hasCurrent := providerOf(live)
			if hasLast == hasCurrent && (!hasCurrent || last.provider == currentProvider) {
				return
			}
		}
		r.checkInBackground(live)
	}); err != nil {
		return err
	}
	for _, event := range []string{credentialReferenceUpdated, credentialRecordUpdated, web.EventProvidersChanged} {
		if _, err := r.ctx.On(event, func([]cordis.Value) cordis.EventResult {
			r.checkAll()
			return cordis.Continue()
		}); err != nil {
			return err
		}
	}
	// Go-only: DSH's per-Agent entries live in a WeakMap and vanish with the
	// Agent; the map here drops them explicitly.
	if _, err := agent.OnDisposed(r.ctx, func(payload agent.DisposedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		r.mu.Lock()
		delete(r.checks, payload.Agent)
		r.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// checkAll re-checks every live Agent.
func (r *routeReadiness) checkAll() {
	agents, ok := cordis.Get(r.ctx, agent.Key)
	if !ok || agents == nil {
		return
	}
	for _, live := range agents.List() {
		r.checkInBackground(live)
	}
}

// checkInBackground runs one check, reporting a failure that precedes the
// provider question.
func (r *routeReadiness) checkInBackground(subject agent.Agent) {
	r.reportCheckFailure(subject, r.check(subject))
}

// reportCheckFailure logs one check that failed before asking the provider.
func (r *routeReadiness) reportCheckFailure(subject agent.Agent, err error) {
	if err == nil || r.closed.Load() {
		return
	}
	r.ctx.Logger().Error(fmt.Sprintf("tool-web: cannot update %s for Session %s: %s", r.toolName, subject.ID(), err.Error()), nil)
}

// check asks the provider its readiness for the Agent's route and records the
// answer for that Agent.
func (r *routeReadiness) check(subject agent.Agent) error {
	provider, hasProvider := providerOf(subject)
	latest := &checkEntry{asked: providerKey{provider: provider, hasProvider: hasProvider}}
	r.mu.Lock()
	r.checks[subject] = latest
	r.mu.Unlock()
	available := false
	answer, err := r.ready(provider)
	if err != nil {
		if r.markFailing(providerKey{provider: provider, hasProvider: hasProvider}) {
			r.report(fmt.Sprintf(
				"tool-web: cannot check whether %s is available on provider %s (Session %s); Agents on that provider do not see it until a later check succeeds. Check that provider's Web credentials and settings: %s",
				r.toolName, jsonProvider(provider, hasProvider), subject.ID(), err.Error()))
		}
	} else {
		available = answer
		r.clearFailing(providerKey{provider: provider, hasProvider: hasProvider})
	}
	if r.closed.Load() {
		return nil
	}
	r.mu.Lock()
	isLatest := r.checks[subject] == latest
	r.mu.Unlock()
	if !isLatest {
		return nil
	}
	names := []string{}
	if available {
		names = []string{r.toolName}
	}
	if err := r.registry.Set(subject, names); err != nil {
		return err
	}
	return nil
}

// report logs one readiness warning unless the plugin has unloaded.
func (r *routeReadiness) report(message string) {
	if r.closed.Load() {
		return
	}
	r.ctx.Logger().Warn(message, nil)
}

// markFailing records one provider's failed check, answering whether this is the
// first failure since its last success.
func (r *routeReadiness) markFailing(key providerKey) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failing[key] {
		return false
	}
	r.failing[key] = true
	return true
}

// clearFailing re-arms the warning for one provider after a successful check.
func (r *routeReadiness) clearFailing(key providerKey) {
	r.mu.Lock()
	delete(r.failing, key)
	r.mu.Unlock()
}

// lastProvider is `checks.get(agent)?.provider` for the newest check.
func (r *routeReadiness) lastProvider(subject agent.Agent) (providerKey, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.checks[subject]
	if !ok || entry == nil {
		return providerKey{}, false
	}
	return entry.asked, true
}

// providerOf is `agent.model.current()?.provider`.
func providerOf(subject agent.Agent) (string, bool) {
	if subject == nil || subject.Model() == nil {
		return "", false
	}
	selection := subject.Model().Current()
	if selection == nil {
		return "", false
	}
	return selection.Provider, true
}

// jsonProvider is `JSON.stringify(provider)`: `undefined` for an absent route.
func jsonProvider(provider string, hasProvider bool) string {
	if !hasProvider {
		return "undefined"
	}
	encoded, err := json.Marshal(provider)
	if err != nil {
		return `"` + provider + `"`
	}
	return string(encoded)
}
