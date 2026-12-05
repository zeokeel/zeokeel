status: done

# PARITY — packages/session/session-projection

DSH: `packages/session/session-projection` (`@deepseek-ai/dsh-session-projection` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-session-projection` (base bundle) → `Plugin{}`; service
`sessionProjections` (`Key`, `*SessionProjectionRegistry`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/types.ts` | `types.go` (untyped `SessionProjectionMap`) |
| `tests/registry.spec.ts`, `summary.spec.ts`, `registration-reader.spec.ts` | `registry_test.go` (selected cases) |

## Deviations

1. **Generics.** `ProjectionDefinition[S]` with `Register[S](owner, def)` / `RegisterOn` (Go methods cannot be
   generic). zod `stateSchema` → `StateSchema func(json.RawMessage) (S, error)` (default `DecodeJSONState`);
   `viewSchema` → `Wire.ViewSchema func(any) error`; `summary: false` → `Wire.NoSummary`.
2. **Identity (`Object.is`).** `sameValue`: reference identity for pointers/maps/slices(data+len)/funcs,
   `==` for other comparables, unequal otherwise. Units should use pointer states and fresh pointers for
   fresh views.
3. **Checkpoint `val`** is detached JSON (`json.RawMessage`) instead of a structured clone; `Restore`
   returns rows the same way. Checkpoint maps are Go maps. `Keys()` exposes registration order, the DSH checkpoint member order, so
   writers can serialize in that order.
4. **Errors instead of throws**: `Snapshot`, `CachedSnapshot`, `ViewCheckpoint`, `Restore`, `Hydrate`,
   `Checkpoint` return errors; `RestoreFloor`/`CachedSnapshot`/`StateOf` return `ok=false` for `undefined`.
   A unit's `apply` throw reaches those readers as the returned error: the fold runs through
   `foldUnit`, which recovers the panic (DSH lets the exception out of `snapshot()`), and the refused
   event is not consumed, so a later read retries and reports it again. The two host-state reads with
   no error return (`ProjectionHandle.StateOf`, the deprecated `sessionProjections.stateOf(session, key)`)
   keep the throw as a panic, which is how DSH's `stateOf` fails at that call site.
5. **Legacy registration compatibility** (callable-disposer-plus-thenable, the async handoff and its
   ignored-rejection logging) has no Go equivalent: registration is synchronous and returns
   `(*ProjectionHandle, error)`; `Dispose`/`Disposer` release it. The deprecated `stateOf(session, key)`
   keeps its once-per-key warning.
6. **Concurrency.** One registry mutex guards the table and cells; listeners run outside it. In the drive,
   per-key `OnChanged` listeners run after all units were driven (still before event listeners, still in
   registration order); a unit/view failure stops the drive, event listeners receive the changes collected
   before it, then the panic propagates (the kernel contains it, matching DSH's contained `session/event`
   observers).
7. Cells are keyed by `weak.Pointer[Session]` with `runtime.AddCleanup` (DSH `WeakMap`).
8. Specs not ported case by case: `compatibility.spec.ts` (legacy JS promise/disposer shapes),
   `loader-compatibility.e2e.ts`, `*.type-test.ts`.
