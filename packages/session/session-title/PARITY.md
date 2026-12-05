status: done

# PARITY — packages/session/session-title

DSH: `packages/session/session-title` (`@deepseek-ai/dsh-session-title` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-session-title` → `&Plugin{}` (inject `sessions`, `sessionProjections`, `agents`);
service `sessionTitle` (`Key`, `*SessionTitleService`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service, `Plugin`, `ConfigSchema`, `FoldSessionTitle`, `title` / `titleInput` units) |
| `src/types.ts` | `types.go` |
| `src/normalize.ts` | `normalize.go` |
| `src/client.ts` | — (browser code) |
| `tests/session-title.spec.ts` | `session_title_test.go` |
| `tests/rename.spec.ts` | `rename_test.go` |
| `tests/provider.spec.ts` | `provider_test.go` |
| `tests/service-contracts.spec.ts` | `service_contracts_test.go` (selected cases) |
| `tests/projection.spec.ts` | `projection_test.go` |

## Deviations

1. Methods take/return Go values: `Get` → `*SessionTitleSnapshot` (nil = undefined); `Rename` / `Refresh`
   return `(snapshot, error)`; `Refresh(session, signal)` takes a `context.Context` (nil = none).
   `Register(ctx, provider)` takes the owning `cordis.Context` explicitly (DSH: the service proxy's caller)
   and returns `(dispose, error)`; `dispose()` blocks until the provider's active calls quiesce.
2. `SessionTitleProvider` is a struct with a `Generate func(request) (*result, error)`; a provider panic is
   contained as a failure. Result shape checks that only exist for untyped JS values (non-string title,
   non-number seqs) have no Go equivalent.
3. Detached work (fallback, automatic starts) runs on goroutines tracked by the service (DSH microtasks);
   disposal drains them. Go-only `Idle()` waits for in-flight work (tests use it for `setTimeout(0)`).
   Because goroutines are not microtasks, a deferred fallback can land between two synchronous appends that
   DSH would keep adjacent.
4. Concurrent `ensureFallback` callers share one fallback via a done channel (DSH: a shared promise).
5. AbortSignal → `context.Context` with cancel causes; a caller signal is folded in synchronously at every
   staleness check (AfterFunc propagation alone is asynchronous).
6. The `llm/stream` hook is registered with `{ Global, Prepend }` as in DSH (kernel v0.1.3); it only
   observes and calls `next`.
7. Activation is synchronous in Go, so the "message during pending projection registration" paths are
   reduced to waiting for the owning fiber to settle (`Fiber.AwaitSettled`).
8. `titleInput` checkpoint decode validates the count/first/lastSeq invariant but, unlike zod `.strict()`,
   ignores unknown members.
9. `SessionTitleInvalidError` is a Go error type (`errors.As`).

## Not ported (not host behavior / not expressible in Go / covered elsewhere)

- `tests/initialization.spec.ts` (3 cases: `retains the first message while title registration is
  pending`, `retains the first message while titleInput registration is pending`, `uses the fallback
  for input received before a provider registers`, plus `does not title a Session disposed before
  activation` and `reports one deferred fallback failure and still titles another Session`) —
  **not expressible in Go**: each case spies on the projection registry's asynchronous `register` to
  hold activation open, so a live message arrives while registration is pending. Go plugin
  activation is synchronous (deviation 7), so there is no pending-registration window to observe; the
  same invariant is asserted by waiting for the owning fiber (`Fiber.AwaitSettled`).
- `tests/persistence.spec.ts` — `round-trips through a remounted JSONL backend` — **covered
  elsewhere**: the title event is plain log data, and remount round trips are
  `packages/session/session-persistence-jsonl`'s subject (its restore/remount tests).
- `tests/service-contracts.spec.ts` — the JS-only cases (non-object provider registrations,
  fractional limits outside the schema, `internal/plugin` reentrancy) — **not expressible in Go**:
  they register values that Go's typed `SessionTitleProvider` struct cannot hold and exercise
  Cordis's `internal/plugin` reentrancy, which has no Go counterpart.
- README/locale files (descriptive metadata only; served from the npm build).
