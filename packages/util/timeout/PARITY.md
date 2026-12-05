status: done

# PARITY — packages/util/timeout

DSH: `packages/util/timeout` (`@deepseek-ai/dsh-timeout` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/timeout.spec.ts` | `index_test.go` (fake timers → short real timers) |

## Deviations

1. **AbortSignal → context.Context.** A signal's `reason` is `context.Cause(ctx)`; the first source
   to fire decides the cause, exactly like `AbortSignal.any`. `TimeoutOf(x, code)` accepts a
   context (reads its cause) or an error chain (the `{ reason }` carrier); `code == ""` = unscoped.
2. `deadline(...)` → `NewDeadline(upstream, ms, code) (*Deadline, error)`; `[Symbol.dispose]` →
   `Dispose()`. Invalid delays return the DSH error text instead of throwing. The fused signal is
   linked to upstream through `context.AfterFunc` (not a child context), so `Dispose` also releases
   that link — after disposal the signal no longer follows upstream (DSH's GC-managed
   `AbortSignal.any` keeps following). Upstream cancellation propagates asynchronously (AfterFunc
   goroutine); a pre-cancelled upstream is forwarded synchronously.
3. `idleWatchdog(...)` → `NewIdleWatchdog`; `next(iterator)` → generic method
   `Next[T](next func() (T, error))`, run on a goroutine that is abandoned when the deadline wins.
4. `clampTimeout(requested?, def, max, name?)` → `ClampTimeout(*float64, def, max, name)`; times
   stay in milliseconds (`float64`) so messages and codes match DSH.
