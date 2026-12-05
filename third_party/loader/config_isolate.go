// Port of vendor/loader/src/config/isolate.ts (@deepseek-ai/cordis-plugin-loader).
//
// DSH swaps per-entry isolate/intercept maps on a live context and migrates
// running service implementations between realms. The Go kernel exposes
// isolation as context derivation (Isolate / IsolateLabeled / Intercept), so
// an entry's context is derived once per start and a change of `isolate` or
// `intercept` restarts the entry instead (see PARITY.md).
package loader

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
)

// patchContext derives the context an entry's fiber runs in from its parent
// group context and the entry's `isolate` and `intercept` options:
//
//   - `isolate: { name: true }` gives the entry its own realm for `name`
//     (DSH LocalRealm, `name#id`);
//   - `isolate: { name: label }` joins the realm shared by every entry using
//     the same label (DSH GlobalRealm, `name@label`);
//   - `intercept: { name: config }` adds service intercept config.
func patchContext(parent cordis.Context, options EntryOptions) cordis.Context {
	ctx := parent.Extend()
	if isolate, ok := asMap(options["isolate"]); ok {
		for _, name := range sortedKeys(isolate) {
			switch label := isolate[name].(type) {
			case bool:
				if label {
					ctx = ctx.Isolate(name)
				}
			case string:
				ctx = ctx.IsolateLabeled(name, label)
			}
		}
	}
	if intercept, ok := asMap(options["intercept"]); ok {
		for _, name := range sortedKeys(intercept) {
			ctx = ctx.Intercept(name, intercept[name])
		}
	}
	return ctx
}

// EventPatchContext is the waterfall Cordis runs around every context patch
// (DSH `loader/patch-context`, arg: the entry). Its terminal derives the
// context the entry's fiber runs in; a listener may wrap it (for example to
// reserve a realm before the entry starts) or veto it by not calling next.
const EventPatchContext = "loader/patch-context"

// waterfallContext runs the `loader/patch-context` waterfall and returns the
// context the terminal (or the last listener) produced. A listener that
// replaces the context with something other than a cordis.Context is ignored.
func waterfallContext(base cordis.Context, entry *Entry, terminal func() cordis.Context) cordis.Context {
	derived := terminal()
	value := base.Waterfall(EventPatchContext, []cordis.Value{entry},
		func([]cordis.Value) cordis.Value { return derived })
	if ctx, ok := value.(cordis.Context); ok {
		return ctx
	}
	return derived
}
