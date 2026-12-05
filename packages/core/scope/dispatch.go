// Go-only: scope-filtered event dispatch (DSH `ctx.emit(scopeTarget(...),
// name, ...args)` with the listener filtered by its context's scope tag).
//
// The Go kernel has no dispatch receiver (`this`) and no receiver filter, so
// the carrier travels as the first event argument and the filter runs on the
// listener side: listeners registered with On see the event only when the
// carrier admits their context, and receive the arguments after the carrier.
// Global listeners (EventOptions.Global) are admitted unconditionally, as
// Cordis global listeners are. See PARITY.md.

package scope

import cordis "github.com/zeokeel/zeokeel-kernel"

// Emit dispatches name with carrier as receiver (DSH
// `ctx.emit(carrier, name, ...args)`).
func Emit(ctx cordis.Context, carrier *Scoped, name string, args ...cordis.Value) {
	ctx.Emit(name, append([]cordis.Value{carrier}, args...)...)
}

// BridgeOptions returns the kernel listener options for one DSH listener
// configuration.
//
// Go-only: the kernel admits a listener only when its isolation map equals the
// dispatching context's map (kernel `Events`, "two contexts see each other's
// events only when their maps are equal"). Cordis has no such filter — an
// event listener is admitted whenever the emitter's filter admits its context
// — so a listener inside a Loader `isolate` realm (every shipped Agent preset)
// would never receive host events. Every listener helper therefore registers
// with Kernel Global (bypassing the isolation comparison) and applies DSH's
// admission rule (the carrier filter, or DSH's own Global) in its callback.
// DSH's `Global` keeps its meaning: it bypasses the carrier filter.
func BridgeOptions(options cordis.EventOptions) cordis.EventOptions {
	options.Global = true
	return options
}

// On registers a scope-filtered listener owned by ctx (DSH `ctx.on`).
// Events emitted without a carrier (args[0] not a *Scoped) reach the listener
// unchanged.
func On(ctx cordis.Context, name string, listener cordis.ListenerFunc) (*cordis.Disposer, error) {
	return OnWithOptions(ctx, name, cordis.EventOptions{}, listener)
}

// OnWithOptions is On with Cordis listener options.
func OnWithOptions(ctx cordis.Context, name string, options cordis.EventOptions, listener cordis.ListenerFunc) (*cordis.Disposer, error) {
	return ctx.OnWithOptions(name, BridgeOptions(options), func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if carrier, ok := args[0].(*Scoped); ok {
				if !options.Global && carrier != nil && !carrier.Filter(ctx) {
					return cordis.Continue()
				}
				args = args[1:]
			}
		}
		return listener(args)
	})
}
