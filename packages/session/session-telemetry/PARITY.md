status: done

# PARITY — packages/session/session-telemetry

DSH: `packages/session/session-telemetry` (`@deepseek-ai/dsh-session-telemetry` v0.2.3-alpha.3).
Library (DSH ships no Loader entry; a backend composes it). Service name `sessionTelemetry`
(`Key`, `SessionTelemetryBackend` interface, registered by `ProvideBackend`); waterfall
`session-telemetry/record` (`EventRecord`, `OnRecord`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (record vocabulary, sink/backend contract, `ProvideBackend`, `OnRecord`) |
| `src/coordinator.ts` | `coordinator.go` (`SessionTelemetryCoordinator`) |
| `tests/redact.spec.ts` | `redact_test.go` (all cases) |
| `tests/telemetry.spec.ts` | `telemetry_test.go` (selected cases, see below) + `helpers_test.go` |

## Deviations

1. **Types.** `SessionTelemetryRecord` is a struct pointer; `Attributes` is an ordered
   `[]Attribute` (JS insertion-ordered record; numbers are Go `int`). `SourceEvent.Envelope` is a
   detached order-preserving `*sf.Object` without `data`; `Body` is a detached lossless JSON value
   (`sf.CloneJSON`, DSH `structuredClone`). Ops bodies are ordered `sf.Object`s.
2. **Abstract Service class → interfaces.** `SessionTelemetrySink` (`Emit`, `Shutdown(ctx) error`);
   the optional `flush?()` is the separate `SessionTelemetryFlusher` interface;
   `SessionTelemetryBackend` adds `Sharing()`. Panics stand in for throws and are contained.
3. **Handoff cursor** is module-scope state keyed by `weak.Pointer[Session]` with
   `runtime.AddCleanup` (DSH `WeakMap`).
4. **Concurrency (Go-only).** Capture is serialized by one coordinator mutex; a live event whose
   seq is at or below the session's handoff cursor is skipped (it was already handed by a
   concurrent adoption replay). DSH is single-threaded and never sees that interleaving.
5. **`agent/error` name.** Go errors have no `name`: an error implementing `Name() string`
   supplies it, otherwise `"Error"`; a nil error is `{name: "Error", message: "undefined"}`.
6. A waterfall listener returning no record (nil / a non-record) withholds the record like a
   throwing rule.
7. Dispose drains through an async effect (`telemetry capture`): shutdown markers, then
   `backend.Shutdown`, whose error is logged `telemetry: backend shutdown failed: <message>`.

## Not ported (telemetry.spec.ts)

`ships every assistant stream in canonical order` (stream bodies are copied verbatim like every
body), the seeded-restore `it.each` matrix, `replays a new fork object from its constructor
boundary`, `replays a restored post-migration Session`, `adopts exactly once when created fires
after the sweep`, `emits no marker for a vetoed announcement`, and the `session/flush`
non-awaiting timing pin. `tool/result` severity is checked on constructed events (a live
`tool/result` needs a preceding tool call).
