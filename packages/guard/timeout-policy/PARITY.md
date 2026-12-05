status: done

# PARITY — packages/guard/timeout-policy

DSH: `packages/guard/timeout-policy` (`@deepseek-ai/dsh-tool-call-timeout-policy` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-call-timeout-policy` → `&Plugin{}` (name `timeout-policy`, inject
`tools`). No service, no Remote methods, no config. Listens on `tools/execute`.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`TOOL_TIMEOUT`, `Name`, `Apply`, `Plugin`) |
| `tests/timeout-policy.spec.ts` | `timeout_policy_test.go` (every case) |
| `locale/*.json` | not ported (front-end metadata only) |

## Deviations

1. Signals are `context.Context`; the deadline is `util/timeout.NewDeadline` and its cause is read with
   `timeout.TimeoutOf(d.Signal, TOOL_TIMEOUT)`. `TimeoutMs == 0` is "no declared budget"
   (DSH `timeoutMs === undefined`; core/tools deviation 3).
2. If the downstream chain returns an error, it propagates unchanged (DSH: the awaited `next()` throws
   before the timeout check), and `exec.Signal` is restored in a `defer`.

## Tests

- Fake timers (`vi.useFakeTimers`) are replaced by real 100ms budgets; the cooperative tools settle only
  on cancellation, so results are deterministic.
- The pipeline always fuses the caller signal into the body's signal, so "the tool sees the caller /
  derived signal" is observed by a `tools/execute` wrapper registered after (inside) timeout-policy,
  not by the tool body.
- "real-load-path guard" (Loader `unwrapExports` of an ESM namespace) becomes a check of the plugin's
  `Name()`/`Inject()` and a mount/execute/dispose round trip.
