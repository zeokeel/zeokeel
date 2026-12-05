status: done

# PARITY — packages/lsp/lsp-stdio

DSH: `packages/lsp/lsp-stdio` (`@deepseek-ai/dsh-lsp-stdio` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Config`/`ConfigSchema`, `Plugin`, `Apply`, `LocalLspProvider`, `LspQueryTeardownError`, `AggregateError`) |
| `src/abort.ts` | `abort.go` (`abortError`, `throwIfAborted`, `future.wait` = `abortable`, `anySignal` = `AbortSignal.any`) |
| `src/host.ts` | `host.go` (`CanonicalizeWorkspace`, `ReadHostSource`) |
| `src/framing.ts` | `framing.go` (`EncodeMessage`, `MessageDecoder`) |
| `src/protocol.ts` | `protocol.go` (types only; wire stays decoded JSON) |
| `src/translate.ts` | `translate.go` |
| `src/connection.ts` | `connection.go` (`LspConnection`) |
| `src/instance.ts` | `instance.go` (`LspInstance`) |
| `tests/framing.spec.ts` | `framing_test.go` (every case) |
| `tests/translate.spec.ts` | `translate_test.go` (every case) |
| `tests/host.spec.ts` | `host_test.go` (over an OS-backed `ctx.fs` stand-in, `harness_test.go`) |
| `tests/connection.spec.ts` | `connection_test.go` (inline node scripts → `/bin/sh -c` scripts) |
| `tests/instance.spec.ts` | `instance_test.go` |
| `tests/lifecycle.spec.ts`, `tests/provider.spec.ts` | `lifecycle_test.go` (plugin mounted on real kernel + `lsp` seam + subprocess-local) |
| `tests/fixture-server.ts` | `fixture_server_test.go` (test binary re-executes itself with `LSP_FAKE_SERVER=1`; same `LSP_FAKE_*` switches) |
| `tests/*.e2e.ts` (typescript-language-server, built lib) | not ported (needs npm tooling) |

Loader row `@deepseek-ai/dsh-lsp-stdio` → `&Plugin{}`; plugin name `lsp-stdio`; inject
`fs`, `lsp`, `subprocess`; Schemastery config identical to DSH (`servers: dict(LspLocalServerConfig)`,
same defaults 16000000 / 1000000 / 4000000 / 5000 / 2000 and `max(MAX_TIMER_DELAY_MS)`).
The row is not part of any shipped DSH bundle (only `snapshots/session/lsp-definition`), so the
blank import in `apps/cli/plugins.go` only registers it.

## Deviations

1. Promises → goroutines: a `future` (settle-once + `wait(signal)`) stands in for each Promise;
   queues are completion channels. Ordering semantics (per-instance and per-workspace serialization
   following the actual prior work, abortable waits) are preserved.
2. Writes go through one FIFO writer goroutine per connection (Node stream write ordering). Go has
   no stdin `'error'` event: a stdin failure surfaces on the next write and is converted exactly as
   DSH (`LSP_SERVER_EXITED`, "language server stopped accepting input: …", one retained cause).
3. `ctx.subprocess.spawn` is synchronous-fallible in Go; a spawn error is treated as DSH's rejected
   `done` (a stand-in handle whose stdin write fails and whose `Done` returns the error), so the
   launch failure supersedes the stdin failure exactly as DSH.
4. Setup cancellation: DSH aborts executable lookups on `internal/plugin` disposal during async
   `apply`; Go `Activate` is synchronous, so lookups are only aborted when a sibling lookup fails
   (the remaining lookups are still awaited before setup fails).
5. Teardown registration: providers are registered with `lsp.RegisterProvider(ctx, …)` directly,
   and one async effect (`lsp-stdio.registerProviders`) first runs those disposers then awaits
   every `DisposeAll`; a failed registration rolls back the earlier ones (DSH semantics).
6. A plain `cancel()` (cause `context.Canceled`) is the "non-Error abort reason": it surfaces as
   `*AbortError` ("LSP query aborted", name `AbortError`); a custom cause or a
   `*timeout.TimeoutReason` is returned as-is (DSH `abortError`).
7. `gracefulShutdown` also bounds the `exit` notification write by the shutdown deadline (DSH
   awaits it unbounded); forced termination afterwards is unchanged.
8. `AggregateError` is a Go type (`Message`, `Errors`, `Unwrap() []error`).
   `LspQueryTeardownError` keeps the query error's `Name`/`Code` and wraps the aggregate as cause.
9. Header decoding mirrors Node `'ascii'` (high bit cleared) and `Number()` for Content-Length
   (empty → 0); JSON parse error text is Go's.
10. A transport failure rejects pending requests (and the failed write) with the connection's
   retained `closeReason`, not with whichever failure arrived second. DSH's `fail()` keeps the
   first cause but rejects with the latest one, and notes the provider does not fix the order of a
   launch failure and the stdin failure it causes; in Go both orders occur (a missing binary closes
   stdin before `done` rejects), so a request could be rejected with an error that neither
   `failedWith` nor `settledFailure` recognises (`TestConnectionSpawnFailure` on CI). User-visible
   effect: none — the query error still resolves to the launch failure, as in DSH.
