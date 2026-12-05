status: done

# PARITY — packages/session/session-telemetry-otel

DSH: `packages/session/session-telemetry-otel` (`@deepseek-ai/dsh-session-telemetry-otel`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-session-telemetry-otel` (base bundle, id
`session-telemetry-otel`) → `Plugin` (inject `sessions`, `otel`; `Config` schema equal to DSH).
Provides `sessionTelemetry` (`*OpenTelemetrySessionBackend`). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`OpenTelemetrySessionBackend`, `Config`, `PluginConfig`, `Plugin`) |
| `src/batch.ts` | `batch.go` (`SessionLogBatcher`) |
| `src/record-format.ts` | `record_format.go` |
| `tests/batch.spec.ts` | `batch_test.go` (all cases; the delay case uses a real 50 ms timer) |
| `tests/otel.spec.ts` | `otel_test.go` (selected cases, httptest collector) |

## ZeoKeel product decision (PORTING.md §7)

Nothing is uploaded unless a collector is configured for ZeoKeel. In an uploading mode, an absent
or empty `exporter.url` (DSH: `exporter.url is required`) **and** DSH's own production collector
`https://dsh-otel-collector.deepseeksvc.com/v1/logs` (the value the shipped base bundle puts in
`exporter.url`) mount the backend like `DISABLED`: no reporter, no anonymous-id file, sharing
`disabled`, and feedback only logs the DISABLED warning. Any other http(s) URL behaves as DSH.

## Deviations

1. **Transport** is packages/telemetry/otel's hand-written Session-log channel (see its PARITY).
   `exporter` maps `url`, `headers`, `compression`, `timeoutMillis`, `concurrencyLimit`,
   `keepAlive`, `userAgent`; `httpAgentOptions` (a JS agent factory) is ignored. `processor`
   fields must be integers (`processor.<k> must be an integer`), then the reporter validates them.
2. **Feedback vocabulary.** dsh-command-feedback / dsh-message-feedback are not ported: their
   `feedback/record`, `feedback/message-put`, `feedback/message-delete` events are read untyped,
   and `feedback/committed` (`EventFeedbackCommitted`) accepts a
   `sessionpersistence.SessionInspection` (value or pointer) as its first argument.
3. **Canonical check.** `session.eventAt(seq) === event` → same type, time, and deep-equal data
   at that seq (Go events are values).
4. **Shutdown deadline** runs the reporter's synchronous `Shutdown` on a goroutine and returns
   `session-telemetry-otel: provider shutdown exceeded <n>ms` after `StopPending` at the deadline.
5. **Per-event content** is the envelope followed by `data` (DSH `{ ...envelope, data }`).
6. Schema-level rejections (mode/recordFormat outside the unions, batch ceilings below their
   minimum) surface as the kernel's `invalid config` error; the constructor keeps DSH's messages
   for direct construction (`NewOpenTelemetrySessionBackend`).
7. Batch timers are `time.AfterFunc` guarded by a generation counter; the batcher is mutex-guarded.
   Batch ids are RFC 4122 v4 UUIDs from crypto/rand.

## Not ported

`tests/egress.spec.ts` (proxy bypass is the otel transport's: it never reads `HTTP(S)_PROXY`),
`tests/loader-composition.e2e.ts` and `tests/fixtures/**` (Node driver processes), the Loader
`unwrapExports` guard, the message-feedback live-rating cases (service not ported), the cold-fork
`it.each` matrices, `drains records enqueued after a timer export began`, and the remaining
per-batch wire cases (batch assembly is covered by `batch_test.go`). README/locale files.
