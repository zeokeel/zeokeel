status: done

# PARITY — @deepseek-ai/cordis-plugin-timer (DSH `vendor/timer`)

Loader row: `@deepseek-ai/cordis-plugin-timer` (base bundle `timer`). Service: `timer` (`timer.Key`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`TimerService`, `Plugin`), `package.go` |
| `locale/*.json` | — (browser metadata, served from the npm artifact) |

DSH has no spec for this package; `timer_test.go` covers firing, explicit cancellation and
cancellation by fiber unload for every helper.

## Deviations

1. **No mixins.** DSH mixes `timeout/interval/throttle/debounce/setTimeout/setInterval` into every
   Context. Go methods take the owning `cordis.Context` explicitly:
   `Timeout(ctx, cb, d)`, `Interval(ctx, cb, d)`, `Throttle(ctx, cb, d, noTrailing)`,
   `Debounce(ctx, cb, d)`, deprecated `SetTimeout`/`SetInterval`. Effects use DSH's labels
   (`ctx.timeout()`, …).
2. **Overloads split.** `ctx.timeout(delay)` (promise) is `Sleep(ctx, d) error`, rejecting with
   `Context has been disposed`; `ctx.interval(delay)` (async iterator) is `Ticks(ctx, d)` with
   `Next() (bool, error)`, `Return()`, `Throw(err)`.
3. **Delays are `time.Duration`**; callbacks run on timer goroutines, not one event loop.
   A throttled/debounced function is a `*Scheduled` (`Call(args...)`, `Dispose()`).
