status: done

# PARITY — packages/jobs/jobs-local

DSH: `packages/jobs/jobs-local` (`@deepseek-ai/dsh-jobs-local` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-jobs-local` → `&Plugin{}`; provides `ctx.jobs` through `jobs.Provide` (which also
installs the archive admission).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`LocalJobRegistry`, `Config`/`ConfigSchema`, `TASK_WAIT_TIMEOUT`, `Plugin`, `New`) |
| `src/ring.ts` | `ring.go` (`OutputRing`) |
| `src/pump.ts` | `pump.go` (`StartPump`, `PumpSink`, `PumpHandle`) |
| `src/events.ts` | `events.go` (`JobEventHub`, `JobLayer`) |
| `tests/ring.spec.ts`, `tests/pump.spec.ts`, `tests/events.spec.ts` | `ring_pump_events_test.go` |
| `tests/jobs.spec.ts` (selected cases), `tests/loader-composition.spec.ts` | `jobs_test.go` |

Not ported: fake-timer cases of `pump.spec.ts` (timer-count assertions), the type probe, and the
`it.each` config matrix beyond the cases in `TestRejectsInvalidConfig`.

## Deviations

1. **Accessing context.** DSH's service proxy binds `this.ctx` to the context that reads
   `ctx.jobs`, so `events.subscribe` and `attachController` file into the caller's scope. Go has no
   proxy: the provided value is bound to the registry's own context (global layer), and
   `(*LocalJobRegistry).Bind(ctx)` (also the `ContextBinder` interface) returns a face bound to
   another context. Consumers that need scope-relative controllers/subscriptions (e.g. a future
   `tool-jobs` port) must call `Bind`.
2. **Concurrency.** Producer `Done` runs on its own goroutine; the pump is a goroutine with one
   timer (its first round runs synchronously in `Start`, as DSH's async body does before its first
   await). Registry state is under one mutex; events are emitted outside the lock, so observers on
   different goroutines may interleave, but each job's own events keep commit order. A kill keeps
   DSH's single-threaded order explicitly: while `killJob` runs (cancel → `stopping` + kill reason),
   the producer's settlement waits for it, so a producer whose cancel makes it exit at once (e.g. a
   Linux scope whose synchronous `systemctl kill` returns after the range died) still settles as
   `killed` with `…; <reason>` after `stopping`, exactly as DSH's `killJob` does.
3. **Teardown is blocking.** Service and owner-scope cleanups are synchronous Cordis effects that
   block until every cancelled producer settles (DSH awaits the same promises asynchronously). A
   cancel that returns without ever settling stalls teardown, as in DSH.
4. `wait`'s `deadline`/`timeoutOf` are a timer + `select`; abort is `*WaitAbortedError`
   (`ErrorName() == "AbortError"`, `ErrorCode() == "ABORTED"` i.e. DSH `TOOL_ABORTED`, message
   `wait aborted`). A wait already released by settlement returns the terminal projection even if
   its signal aborts afterwards. DSH builds that abort as a bare `Error` named `AbortError` and the
   tools pipeline derives `code: 'ABORTED'` from the name; Go carries the code on the error itself
   so a consumer that reads only the structured identity (the pipeline's `errorInfo`, Remote
   framing) still records the same `{name, code}` pair
   (`TestWaitAbortedErrorCarriesTheAbortedIdentity`).
5. A producer `cancel` failure is an `error` return (panics contained as errors); pull-source
   failures are panics in `Read` (the Go `JobOutputSource.Read` has no error return).
6. `job/settled` is appended between the terminal-status commit and the waiter release (two lock
   phases) so the Session append never runs under the registry lock.
