// Port of DSH packages/experimental/webhook/src/index.ts.
//
// Fire-and-forget webhook rule registry and Workspace-backed Session runtime.

package webhook

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/packages/util/values"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `name`).
const Name = "webhook"

// ServiceName is the Cordis service name (`ctx.webhookRuntime`).
const ServiceName = "webhookRuntime"

// Key is the typed handle of the `webhookRuntime` service.
var Key = cordis.NewServiceKey[*WebhookRuntime](ServiceName)

// Inject is DSH's `WebhookRuntime.inject`.
var Inject = []string{
	agent.ServiceName,
	agentdefaultmodel.ServiceName,
	agentpresetregistry.ServiceName,
	permissionpresets.ServiceName,
	sessiontitle.ServiceName,
	workspace.ServiceName,
}

// ConfigSchema is the runtime schema: the constructor takes no config (DSH
// declares none).
var ConfigSchema = schemastery.Object()

// ruleRegistration is one effect-owned rule registration and the invocations
// that currently use it.
type ruleRegistration struct {
	rule     WebhookRule
	lifetime context.Context
	cancel   context.CancelCauseFunc

	mu       sync.Mutex
	active   int
	settled  chan struct{}
	closing  bool
	disposal chan struct{}
	once     sync.Once
}

// track registers one invocation until it settles.
func (r *ruleRegistration) track(run func()) {
	r.mu.Lock()
	if r.active == 0 {
		r.settled = make(chan struct{})
	}
	r.active++
	r.mu.Unlock()
	go func() {
		run()
		r.mu.Lock()
		r.active--
		if r.active == 0 {
			close(r.settled)
		}
		r.mu.Unlock()
	}()
}

// drain waits until every tracked invocation settled (including invocations
// tracked while the drain is in progress).
func (r *ruleRegistration) drain() {
	for {
		r.mu.Lock()
		wait := r.settled
		r.mu.Unlock()
		<-wait
		r.mu.Lock()
		empty := r.active == 0
		r.mu.Unlock()
		if empty {
			return
		}
	}
}

// WebhookRuntime is the fire-and-forget rule runtime. Session creation is the
// only built-in action.
type WebhookRuntime struct {
	ctx  cordis.Context
	deps Deps

	mu      sync.Mutex
	rules   map[WebhookRuleID]*ruleRegistration
	order   []WebhookRuleID
	closing bool
}

// NewWebhookRuntime builds the runtime over deps (see RuntimeDeps) and owns its
// teardown: unloading the context closes the runtime (aborting and draining
// every registration). A context that is already inactive cannot own that
// effect; the runtime is then unusable and every call reports "closing".
func NewWebhookRuntime(ctx cordis.Context, deps Deps) *WebhookRuntime {
	runtime := &WebhookRuntime{ctx: ctx, deps: deps, rules: map[WebhookRuleID]*ruleRegistration{}}
	if _, err := ctx.EffectAsync(func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			runtime.close()
			return nil
		}}
	}); err != nil {
		runtime.mu.Lock()
		runtime.closing = true
		runtime.mu.Unlock()
	}
	return runtime
}

// Name implements cordis.ServiceValue naming.
func (r *WebhookRuntime) Name() string { return ServiceName }

// Register registers one trusted programmatic rule. It returns an awaitable
// effect disposer that aborts and drains this rule's active callbacks.
func (r *WebhookRuntime) Register(rule WebhookRule) (func() error, error) {
	if r.isClosing() {
		return nil, errors.New("webhook runtime is closing")
	}
	if strings.TrimSpace(string(rule.ID)) == "" {
		return nil, typeErrorf("webhook rule id must be a non-empty string")
	}
	if strings.TrimSpace(rule.Kind) == "" {
		return nil, typeErrorf("webhook rule %q kind must be a non-empty string", string(rule.ID))
	}
	if rule.Run == nil {
		return nil, typeErrorf("webhook rule %q requires run()", string(rule.ID))
	}

	var registration *ruleRegistration
	commit := func() error {
		if r.isClosing() {
			return errors.New("webhook runtime is closing")
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, exists := r.rules[rule.ID]; exists {
			return fmt.Errorf("webhook rule %q is already registered", string(rule.ID))
		}
		lifetime, cancel := context.WithCancelCause(context.Background())
		registration = &ruleRegistration{
			rule: rule, lifetime: lifetime, cancel: cancel,
			settled: closedChannel(), disposal: make(chan struct{}),
		}
		r.rules[rule.ID] = registration
		r.order = append(r.order, rule.ID)
		return nil
	}
	if err := commit(); err != nil {
		return nil, err
	}
	// The registration is effect-owned: unload disposes it after aborting and
	// draining its active callbacks.
	if _, err := r.ctx.EffectAsync(func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			return r.disposeRegistration(registration)
		}}
	}); err != nil {
		_ = r.disposeRegistration(registration)
		return nil, err
	}
	return func() error { return r.disposeRegistration(registration) }, nil
}

// Dispatch starts every currently matching rule and returns before any
// callback settles. delivery is authenticated provider data; it is snapshotted
// before dispatch. A malformed delivery is refused synchronously.
func (r *WebhookRuntime) Dispatch(delivery VerifiedWebhookDelivery) error {
	if r.isClosing() {
		return errors.New("webhook runtime is closing")
	}
	snapshot, err := snapshotDelivery(delivery)
	if err != nil {
		return err
	}
	r.mu.Lock()
	registrations := make([]*ruleRegistration, 0, len(r.order))
	for _, id := range r.order {
		registration, ok := r.rules[id]
		if !ok {
			continue
		}
		registration.mu.Lock()
		closing := registration.closing
		registration.mu.Unlock()
		if closing || registration.rule.Kind != snapshot.Kind {
			continue
		}
		registrations = append(registrations, registration)
	}
	r.mu.Unlock()
	for _, registration := range registrations {
		r.startInvocation(registration, snapshot)
	}
	return nil
}

// startInvocation starts one contained invocation and attaches it to
// registration teardown.
func (r *WebhookRuntime) startInvocation(registration *ruleRegistration, delivery VerifiedWebhookDelivery) {
	invocation := fmt.Sprintf("webhook: provider=%s source=%s delivery=%s rule=%s",
		jsonQuote(delivery.Kind), jsonQuote(string(delivery.Source)),
		jsonQuote(string(delivery.DeliveryID)), jsonQuote(string(registration.rule.ID)))
	registration.track(func() {
		err := func() error {
			if cause := context.Cause(registration.lifetime); cause != nil {
				return cause
			}
			request, runErr := registration.rule.Run(registration.lifetime, delivery)
			if runErr != nil {
				return runErr
			}
			if cause := context.Cause(registration.lifetime); cause != nil {
				return cause
			}
			if request == nil {
				return nil
			}
			return CreateWebhookSession(r.ctx, r.deps, delivery, registration.rule.ID, request, registration.lifetime)
		}()
		if err == nil {
			return
		}
		if registration.lifetime.Err() != nil {
			r.ctx.Logger().Debug(invocation+" stopped after disposal: "+llm.ErrorChain(err), nil)
			return
		}
		r.ctx.Logger().Warn(invocation+" failed: "+llm.ErrorChain(err), nil)
	})
}

// disposeRegistration is the memoized registration teardown: hide, abort, then
// drain.
func (r *WebhookRuntime) disposeRegistration(registration *ruleRegistration) error {
	var drained bool
	registration.once.Do(func() {
		registration.mu.Lock()
		registration.closing = true
		registration.mu.Unlock()
		r.mu.Lock()
		delete(r.rules, registration.rule.ID)
		kept := r.order[:0]
		for _, id := range r.order {
			if id != registration.rule.ID {
				kept = append(kept, id)
			}
		}
		r.order = kept
		r.mu.Unlock()
		registration.cancel(fmt.Errorf("webhook rule %q was disposed", string(registration.rule.ID)))
		registration.drain()
		drained = true
		close(registration.disposal)
	})
	if !drained {
		<-registration.disposal
	}
	return nil
}

func (r *WebhookRuntime) isClosing() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closing
}

// close aborts and drains every remaining registration (provider-first unload).
func (r *WebhookRuntime) close() {
	r.mu.Lock()
	r.closing = true
	registrations := make([]*ruleRegistration, 0, len(r.rules))
	for _, id := range r.order {
		if registration, ok := r.rules[id]; ok {
			registrations = append(registrations, registration)
		}
	}
	r.mu.Unlock()
	for _, registration := range registrations {
		_ = r.disposeRegistration(registration)
	}
}

// snapshotDelivery validates and detaches one delivery before sharing it across
// arbitrary rules.
func snapshotDelivery(delivery VerifiedWebhookDelivery) (VerifiedWebhookDelivery, error) {
	if strings.TrimSpace(delivery.Kind) == "" {
		return VerifiedWebhookDelivery{}, typeErrorf("webhook delivery kind must be a non-empty string")
	}
	if strings.TrimSpace(string(delivery.Source)) == "" {
		return VerifiedWebhookDelivery{}, typeErrorf("webhook delivery source must be a non-empty string")
	}
	if strings.TrimSpace(string(delivery.DeliveryID)) == "" {
		return VerifiedWebhookDelivery{}, typeErrorf("webhook delivery id must be a non-empty string")
	}
	if math.IsNaN(delivery.ReceivedAt) || math.IsInf(delivery.ReceivedAt, 0) ||
		math.Trunc(delivery.ReceivedAt) != delivery.ReceivedAt ||
		math.Abs(delivery.ReceivedAt) > 1<<53-1 || delivery.ReceivedAt < 0 {
		return VerifiedWebhookDelivery{}, typeErrorf("webhook delivery receivedAt must be a non-negative safe integer")
	}
	snapshot, ok := values.SnapshotJsonValue(delivery.Event)
	if !ok {
		return VerifiedWebhookDelivery{}, typeErrorf("webhook delivery must be lossless JSON")
	}
	return VerifiedWebhookDelivery{
		Kind:       delivery.Kind,
		Source:     delivery.Source,
		DeliveryID: delivery.DeliveryID,
		Event:      snapshot,
		ReceivedAt: delivery.ReceivedAt,
	}, nil
}

func closedChannel() chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// Plugin is the Loader row `@deepseek-ai/dsh-webhook` (DSH default export
// WebhookRuntime).
//
// Deps is a Go-only test seam: DSH's composition spec stubs the six host
// services through `ctx.provide`, which Go cannot do for concrete service keys.
// A non-nil Deps stands in for RuntimeDeps; production rows leave it nil.
type Plugin struct {
	Deps *Deps
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides `ctx.webhookRuntime` and owns its teardown.
func (p *Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	deps := p.Deps
	if deps == nil {
		bound, err := RuntimeDeps(ctx)
		if err != nil {
			return err
		}
		deps = &bound
	}
	runtime := NewWebhookRuntime(ctx, *deps)
	_, err := ctx.Provide(Key, runtime)
	return err
}
