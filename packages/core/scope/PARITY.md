status: done

# PARITY — packages/core/scope

DSH: `packages/core/scope` (`@deepseek-ai/dsh-scope` v0.2.3-alpha.3). Library package (no Loader row,
no profile names it). Host/shared code: it has no browser half.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (keys, parent chain, `CreateScope`, `ScopeOf`, `ScopeTarget`, carriers) |
| `src/store.ts` | `store.go` (`NamedEntries`, `AnonymousEntries`, `ScopedLayers`, `Merge`) |
| — | `dispatch.go` (Go-only scope-filtered `Emit`/`On`, see 2) |
| `tests/scope.spec.ts` | `scope_test.go` |
| `tests/store.spec.ts` | `store_test.go` |

## Deviations

1. **Keys.** `ScopeKey = any` compared with `==` (use pointers for DSH object identity); `nil` is
   `undefined`. The parent relation is a process-wide map, not a WeakMap: links live as long as the
   process (Go has no generic weak map over `any`).
2. **Scoped dispatch.** The Go kernel has no dispatch receiver (`ctx.emit(this, …)`) and no
   `Context.filter`. A carrier (`*Scoped`) exposes `Filter(ctx)` with DSH's admission rule (base
   filter, untagged admitted, ancestor tags admitted, descendants excluded). Dispatch goes through
   `scope.Emit(ctx, carrier, name, args…)`, which passes the carrier as the first argument, and
   listeners registered with `scope.On`/`OnWithOptions` filter on their own context and receive the
   remaining arguments. `Global` listeners are admitted unconditionally. Plain `ctx.On` listeners see
   the carrier as `args[0]`. A base subject keeps its filter by implementing `Filterer`.
   **Isolation bridge (`BridgeOptions`).** The Go kernel admits an event listener only when its
   isolation map equals the dispatching context's map; Cordis has no such filter (a listener is
   admitted whenever the emitter's filter admits its context). Without a bridge, every plugin mounted
   in a Loader `isolate` realm — i.e. every row of the shipped Agent presets — would never receive
   host events (`agent/*`, `session/event`, `tools/*`). `OnWithOptions` therefore registers the
   kernel listener with Kernel `Global` and applies DSH's admission rule (carrier filter, or DSH's
   own `Global`) in the callback. `BridgeOptions(options)` is the same conversion exported for the
   typed helpers in `core/agent`, `core/session` and `core/tools`. Scope keys therefore still decide
   *which* listener hears an event (DSH semantics); only the kernel's isolation-map comparison is
   bypassed.
3. **Errors** instead of throws: `BindScopeParent`/`Rebind`/`CreateScope` return
   `ErrScopeCycle`/`ErrScopeAlreadyBound` (DSH texts); layer factories, actions and `onChange` return
   errors; `ScopedLayers.Effect` rolls back exactly like DSH's generator effect (a notification
   failure runs the undo and the disposal notification) and returns the error.
4. **Disposal.** `Scope.RawDispose` is the fiber's `Dispose`; `Scope.Dispose` is a shared-once
   `DisposeAsync` (awaits async cleanups).
5. **Ordered maps.** Tables keep JavaScript `Map` iteration semantics (insertion order, live within a
   generation, removed entries skipped, a drained table starts a new generation). `Merge` returns
   `Merged{Names, Values}` instead of a `Map`. Tables are mutex-guarded.
6. `effect(..., { notify: false })` is `EffectOptions{NoNotify: true}`.
7. The DSH spec's final `values()` expectation in the NamedEntries case (`[2]` after `b` was undone)
   contradicts its own `entries()` assertion; the Go test asserts the consistent behaviour.
