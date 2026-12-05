status: done

# PARITY — packages/terminal/terminal

DSH: `packages/terminal/terminal` (`@deepseek-ai/dsh-terminal` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-terminal` → `&Plugin{}` providing service `terminals` (`Key`,
`*TerminalSessionService`). No Remote surface (the `terminal` Remote namespace belongs to
`packages/api/terminal-controller`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`TerminalSessionService`, `Plugin`, `New`) |
| `src/types.ts` | `types.go` |
| `src/error.ts` | `error.go` (`TerminalError`, `TerminalBackendCleanupError`, `AggregateError`) |
| `tests/service.spec.ts` | `terminal_test.go` (selected cases) |

Not ported: the type-only `expectTypeOf` brand assertions and the cases that poke private maps
(`internal.backends.set`) — Go reaches the same paths through `disposeOwned` / `disposeAll` in
package tests.

## Deviations

1. **Async → blocking.** `spawn`, `kill`, `signal`, `close` and the backend methods are blocking
   calls returning `error`; `TerminalSendOperation.Done()` blocks. Cancellation is a
   `context.Context` whose `context.Cause` is the DSH `signal.reason`; owner/service disposal
   aborts unpublished setup with the same `OWNER_NOT_LIVE` / `SERVICE_DISPOSING` reasons and waits
   for it to settle before the effect cleanup returns.
2. **`registerBackend(owner, backend)`** takes the registering Context explicitly (DSH uses the
   calling `this.ctx`); the returned func is the effect disposer. Backend identity is by
   registration, so backend values need not be comparable.
3. **`AggregateError`** is a Go struct (`Message`, `Errors`, `Unwrap() []error`) mirroring JS
   `AggregateError` messages (`failed to close N PTY session(s)`, `failed to clean up PTY
   lifecycle`, `failed to roll back unpublished PTY setup`, `PTY spawn and rollback both failed`).
4. `kill` returns `(closedNow bool, error)`; a joined in-flight close returns `false`.
5. `pid` is `*int` (omitted when the backend has none), names are `*string`.
6. Service-disposal failure (DSH: rejected effect cleanup) is logged at error level through the
   service Context because Cordis Go effect cleanups do not return errors.

## Pending

No concrete backend is ported yet (DSH backends live in other packages); the row is registered
and harmless without one (`NO_BACKEND`).
