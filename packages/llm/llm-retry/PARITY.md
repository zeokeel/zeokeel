status: done

# PARITY — packages/llm/llm-retry

DSH: `packages/llm/llm-retry` (`@deepseek-ai/dsh-llm-retry` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-llm-retry` → `Plugin{}` (inject `agents`, `sessionProjections`). No service, no
Remote methods. Session events `llm/retry`, `llm/retry-started`; projection unit `llmRetry`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Apply`, `Plugin`, `RetryProjectionDefinition`) + `package.go` |
| `src/types.ts` | `types.go` |
| `src/brand.ts` | `brand.go` |
| `tests/retry.spec.ts` — projection and waterfall-level cases (recorded delay, bounded/unbounded jitter, zero-delay bound, Retry-After handling, delegation, provider selection, per-provider budget, disposal, turn cancellation, executor config) | `retry_test.go` |
| `tests/retry.spec.ts` — loop-observable cases (partial failed step, context isolation, delegated drain and ordering, plugin-disposal drain, cancellation from a listener / from the `llm/retry` event, captured callback after disposal) | `loop_test.go` |
| `tests/transport-recovery.spec.ts` | `wire_test.go` (real `llm-deepseek-api-key` row, real HTTP/SSE through `packages/test-support/llm-mock-server`, real loop) |
| `tests/loader-composition.spec.ts` | `loop_test.go` `TestLoaderComposition` (the same patch list through `third_party/loader`) |
| `tests/initialization.spec.ts`, `tests/persistence.spec.ts` | `retry_test.go` |

All spec cases are ported. `tests/retry.spec.ts` runs some cases at the `agent/request-error`
waterfall seam (`retry_test.go`) and the rest through the real loop (`loop_test.go`); DSH runs all of
them through the loop, so the seam cases assert the same decisions one level lower.

## Deviations

- `apply(ctx, config, internals)` → `Apply(ctx, config, internals) error`; the module plugin is
  `Plugin{Internals}`. Projection registration is synchronous, so "recovery admitted during
  activation awaits projection registration" has nothing to wait for.
- `RetryInternals` adds `After` (the backoff timer) next to `Random`, replacing `vi.useFakeTimers`.
- `Object.keys(config)[0]`: a Go map has no order, so `retryPolicy` is reported first when present,
  otherwise the alphabetically first unknown key.
- Signals are `context.Context`: the waterfall's turn context fused with the plugin lifetime.
  Disposal disposes the listener, cancels the lifetime and waits (WaitGroup) for active recovery.
- A downstream listener panic is treated like a rejection in `always` mode (logged, fallback).
- Policy key / state key strings are `encoding/json` encodings, identical to `JSON.stringify` for
  the strings and finite numbers they hold.
- `tests/loader-composition.spec.ts` loads `cordis.yml` through Node's Loader (including
  `cordis:include`); the Go port composes the same patch list through `third_party/loader` entry
  options, because `third_party/loader` has no YAML document loader. `TestLoaderComposition` composes
  this package's row the way the shipping loader does and then runs the same recovery through the
  real loop.

## 未移植

None.