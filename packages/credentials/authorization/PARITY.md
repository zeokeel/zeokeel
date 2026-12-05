status: done

# PARITY — packages/credentials/authorization

DSH: `packages/credentials/authorization` (`@deepseek-ai/dsh-authorization` v0.2.3-alpha.3). Loader row
`authorization` → `Plugin{}` (inject `credentials`); service `authorization` (`Key`,
`*AuthorizationService`); event `authorization/settled(key, settlement)`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `Plugin` glue) |
| `src/types.ts` | `types.go` |
| `tests/memory.ts` | `memory_test.go` |
| `tests/authorization.spec.ts` | `authorization_test.go` (all cases except the async-rejection listener case) |

## Deviations

- `AuthorizationFlow.Run`, interaction `Prompt`, and session `Commit` are blocking Go calls
  returning `error`; `AbortSignal` → `context.Context` (`Session.Signal()`, cancel cause = the
  caller's signal cause, `context.Canceled` for `Cancel(key)`). Panics in a flow/prompt become
  failures (`PanicError`); a panicking `Notify` is contained like a throwing one.
- `RegisterFlow` takes the owner `cordis.Context` and returns `(dispose, error)`.
- `Describe` returns `(entry, ok)`; `AuthorizationRequest.Method` `""` = the flow's first.
- `AuthorizationDeclinedError` is detected with `errors.As` (also through wrapping).
- `authorization/settled` listener panics are contained by the kernel's `Emit` (logged through
  slog by the kernel) rather than with DSH's `authorization: an authorization/settled listener
  for "%s" failed` warning; async listener rejection has no Go analogue.
- A withdrawn attempt's orphaned run keeps its goroutine until the flow returns.

## Not ported (not host behavior)

- README/locale metadata (descriptive only; served from the npm build).
