// Port of DSH packages/core/agent/src/dispatch.ts.
//
// Agent-scoped dispatch and prompt assembly helpers. The fused dispatcher
// AgentEvents couples the agent subject to its scope carrier, so the scope
// key and the payload's agent cannot diverge; repeat dispatchers (the loop
// driver) build it once and reuse it.
//
// Go has no dispatch receiver (`this`): the carrier travels as the first
// event argument and the On* helpers filter on the listener side (see
// packages/core/scope dispatch.go and PARITY.md).

package agent

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
)

// AgentCarrier builds the fused scope carrier for one agent subject. The
// carrier is a stateless routing object; callers dispatching repeatedly for
// the same agent build it once.
func AgentCarrier(agent Agent) *scope.Scoped {
	return scope.ScopeTarget(agent, agent)
}

// AgentEventDispatch dispatches agent-subject events with the agent's scope
// carrier as receiver and the agent injected into the payload.
type AgentEventDispatch struct {
	ctx     cordis.Context
	agent   Agent
	carrier *scope.Scoped
}

// AgentEvents builds a dispatcher that couples the agent subject to its scope
// carrier. carrier nil builds AgentCarrier(agent); pass a prebuilt carrier to
// avoid rebuilding it for every dispatch.
func AgentEvents(ctx cordis.Context, agent Agent, carrier *scope.Scoped) *AgentEventDispatch {
	if carrier == nil {
		carrier = AgentCarrier(agent)
	}
	return &AgentEventDispatch{ctx: ctx, agent: agent, carrier: carrier}
}

// emitReport is the dispatcher-side containment of one emit: listener
// failures are logged through the dispatching context and never veto
// progress or starve a later listener.
type emitReport struct {
	warn func(verb string, failure any)
}

// Emit is a fire-and-forget notification in the agent's scope. Every
// listener is invoked; panics ("threw") and returned errors ("rejected") are
// logged and contained per listener.
func (d *AgentEventDispatch) Emit(name string, payload AgentSubjectPayload) {
	report := &emitReport{warn: func(verb string, failure any) {
		d.ctx.Logger().Warn(fmt.Sprintf(`agent event "%s" listener %s: %s`, name, verb, failureText(failure)), nil)
	}}
	d.ctx.Emit(name, d.carrier, payload.WithAgent(d.agent), report)
}

// Serial is awaited in-order dispatch (Cordis `serial`) in the agent's
// scope; the first listener error stops the chain and is returned.
func (d *AgentEventDispatch) Serial(c context.Context, name string, payload AgentSubjectPayload) error {
	if c == nil {
		c = context.Background()
	}
	value, bailed := d.ctx.SerialAsyncContext(c, name, d.carrier, payload.WithAgent(d.agent))
	if !bailed {
		return nil
	}
	if err, ok := value.(error); ok {
		return err
	}
	return fmt.Errorf("agent event %q listener bailed: %v", name, value)
}

// waterfallResult is the value one waterfall step hands to the previous one.
type waterfallResult[R any] struct {
	value R
	err   error
}

// Waterfall is around-middleware dispatch (Cordis `waterfall`) in the
// agent's scope. next is the innermost default the listener chain wraps; c
// is the dispatch signal every listener receives.
func Waterfall[R any](d *AgentEventDispatch, c context.Context, name string, payload AgentSubjectPayload, next func(c context.Context) (R, error)) (R, error) {
	if c == nil {
		c = context.Background()
	}
	raw := d.ctx.WaterfallAsync(c, name, []cordis.Value{d.carrier, payload.WithAgent(d.agent)}, func(c context.Context, _ []cordis.Value) cordis.Value {
		value, err := next(c)
		return waterfallResult[R]{value: value, err: err}
	})
	result, ok := raw.(waterfallResult[R])
	if !ok {
		var zero R
		return zero, fmt.Errorf("agent event %q: waterfall listener returned %T", name, raw)
	}
	return result.value, result.err
}

// EmitAgentEvent emits one contained agent notification without retaining a
// dispatcher.
func EmitAgentEvent(ctx cordis.Context, agent Agent, name string, payload AgentSubjectPayload) {
	AgentEvents(ctx, agent, nil).Emit(name, payload)
}

// Assembly Extra keys this package declares on systemprompt.AssembleContext
// (DSH augments AssembleContext with `agent` and `modelSelection`).
const (
	// ExtraAgent is the Agent for this assembly; absent on diagnostics.
	ExtraAgent = "agent"
	// ExtraModelSelection is the captured step selection (a ModelSelection),
	// retained across retries; absent outside agent steps.
	ExtraModelSelection = "modelSelection"
)

// AssembleContextFor builds the prompt assembly context with agent, Session,
// scope and the requesting turn's signal set together, so agent-scoped prompt
// and tool contributions cannot be silently omitted and providers can honor
// cancellation (DSH `assembleContextFor(agent, signal)`).
func AssembleContextFor(agent Agent, signal ...context.Context) *systemprompt.AssembleContext {
	actx := &systemprompt.AssembleContext{
		Session: agent.Session(),
		Scope:   agent,
		Extra:   map[string]any{ExtraAgent: agent},
	}
	for _, candidate := range signal {
		actx.Signal = candidate
	}
	return actx
}

// AssemblyAgent reads the Agent of one assembly context.
func AssemblyAgent(actx *systemprompt.AssembleContext) (Agent, bool) {
	if actx == nil {
		return nil, false
	}
	agent, ok := actx.Extra[ExtraAgent].(Agent)
	return agent, ok && agent != nil
}

// AssemblyModelSelection reads the captured step selection of one assembly
// context.
func AssemblyModelSelection(actx *systemprompt.AssembleContext) (ModelSelection, bool) {
	if actx == nil {
		return ModelSelection{}, false
	}
	selection, ok := actx.Extra[ExtraModelSelection].(ModelSelection)
	return selection, ok
}

// --- listener side ---

// admit filters one dispatch for a listener owned by ctx: the scope carrier
// (when present) must admit ctx, and the payload must be a P.
func admit[P any](ctx cordis.Context, args []cordis.Value) (payload P, report *emitReport, ok bool) {
	if len(args) > 0 {
		if carrier, isCarrier := args[0].(*scope.Scoped); isCarrier {
			if carrier != nil && !carrier.Filter(ctx) {
				return payload, nil, false
			}
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return payload, nil, false
	}
	payload, ok = args[0].(P)
	if len(args) > 1 {
		report, _ = args[1].(*emitReport)
	}
	return payload, report, ok
}

// contained runs fn, turning a panic into an error.
func contained(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", r)
			}
		}
	}()
	return fn()
}

func failureText(failure any) string {
	if err, ok := failure.(error); ok {
		return err.Error()
	}
	return fmt.Sprint(failure)
}

// OnEmit registers a scope-filtered listener for an emit-mode agent event
// whose payload is a P. A panic or returned error is contained and logged
// by the dispatcher.
func OnEmit[P AgentSubjectPayload](ctx cordis.Context, name string, listener func(payload P) error) (*cordis.Disposer, error) {
	return ctx.OnWithOptions(name, scope.BridgeOptions(cordis.EventOptions{}), func(args []cordis.Value) cordis.EventResult {
		payload, report, ok := admit[P](ctx, args)
		if !ok {
			return cordis.Continue()
		}
		warn := func(verb string, failure any) {
			ctx.Logger().Warn(fmt.Sprintf(`agent event "%s" listener %s: %s`, name, verb, failureText(failure)), nil)
		}
		if report != nil {
			warn = report.warn
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					warn("threw", r)
				}
			}()
			if err := listener(payload); err != nil {
				warn("rejected", err)
			}
		}()
		return cordis.Continue()
	})
}

// OnSerial registers a scope-filtered listener for a serial-mode agent
// event; an error (or panic) stops the chain and fails the dispatch.
func OnSerial[P AgentSubjectPayload](ctx cordis.Context, name string, listener func(c context.Context, payload P) error) (*cordis.Disposer, error) {
	return ctx.OnAsyncWith(name, false, true, func(c context.Context, args []cordis.Value) cordis.EventResult {
		payload, _, ok := admit[P](ctx, args)
		if !ok {
			return cordis.Continue()
		}
		if err := contained(func() error { return listener(c, payload) }); err != nil {
			return cordis.Bail(err)
		}
		return cordis.Continue()
	})
}

// OnWaterfall registers a scope-filtered middleware for a waterfall-mode
// agent event with result R. Listeners of other scopes are skipped (the
// chain continues). A panic becomes the chain's error.
func OnWaterfall[P AgentSubjectPayload, R any](ctx cordis.Context, name string, listener func(c context.Context, payload P, next func() (R, error)) (R, error)) (*cordis.Disposer, error) {
	return OnWaterfallWithOptions(ctx, name, cordis.EventOptions{}, listener)
}

// OnWaterfallWithOptions is OnWaterfall with Cordis listener options
// (`{ prepend: true }` places the middleware before existing ones).
func OnWaterfallWithOptions[P AgentSubjectPayload, R any](ctx cordis.Context, name string, options cordis.EventOptions, listener func(c context.Context, payload P, next func() (R, error)) (R, error)) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsyncWithOptions(name, scope.BridgeOptions(options), func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		payload, _, ok := admit[P](ctx, args)
		if !ok {
			return next.Next()
		}
		proceed := func() (R, error) {
			result, ok := next.Next().(waterfallResult[R])
			if !ok {
				var zero R
				return zero, fmt.Errorf("agent event %q: waterfall chain returned an unexpected value", name)
			}
			return result.value, result.err
		}
		var out waterfallResult[R]
		out.err = contained(func() (err error) {
			out.value, err = listener(c, payload, proceed)
			return err
		})
		return out
	})
}
