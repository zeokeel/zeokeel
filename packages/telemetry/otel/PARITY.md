status: done

# PARITY — packages/telemetry/otel

DSH: `packages/telemetry/otel` (`@deepseek-ai/dsh-otel` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-otel` (base bundle, id `otel`) → `Plugin{}`; service `otel` (`Key`, `*OTel`).
Mounting creates no queue, identity, or connection and sends nothing; only a consumer-created
channel with an explicit collector URL sends (PORTING §7).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`OTel`, `Plugin`, `CreateEventReporter`, `CreateSessionLogReporter`) |
| `src/event-log.ts` | `event_log.go` (`EventLogReporter`, SDK `BatchLogRecordProcessor` port) |
| `src/event-transport.ts` | `event_transport.go` |
| `src/session-log.ts` | `session_log.go` (`SessionLogReporter`, `SessionLogProcessor`, `ResolveSessionLogLimits`) |
| `src/session-log-batch.ts` | `session_log_batch.go` |
| `src/transport.ts` | `transport.go` (+ Go-only exporter core: OTLPExporterBase + HTTP delegate), `shared_env.go` (SDK shared env configuration) |
| — | `otlp_json.go` (Go-only: log record model, severity names, OTLP JSON serializer) |
| `tests/event-log.spec.ts` | `event_log_test.go` |
| `tests/session-log.spec.ts` | `session_log_test.go` |
| `tests/session-log-batch.spec.ts` | `session_log_batch_test.go` |

## Deviations

1. **No OTel SDK.** `@opentelemetry/sdk-logs`, `otlp-exporter-base`, `otlp-transformer` and `got`
   are replaced by hand-written equivalents (no new go.mod dependency): the JSON serializer follows
   `JsonLogsSerializer` (hrTimes as nanosecond strings, integral numbers → `intValue`, others →
   `doubleValue`, nested maps → `kvlistValue`, undefined fields omitted; scope carries name/version
   only; resource `droppedAttributesCount: 0`). `serializeRequest` and `createLogExporter` are
   package-level test seams (DSH tests spy on the same functions).
2. **Ambient OTEL_* configuration = DSH's.** DSH reads the environment only through
   `getSharedConfigurationFromEnvironment('LOGS')` in `logTransportOptions` (sdk-logs 0.222.0
   reads none; `resourceFromAttributes` runs no detectors). `shared_env.go` ports it at exporter
   creation: `OTEL_EXPORTER_OTLP_LOGS_TIMEOUT` → `OTEL_EXPORTER_OTLP_TIMEOUT` (JS `Number`, finite
   and > 0) and `OTEL_EXPORTER_OTLP_LOGS_COMPRESSION` → `OTEL_EXPORTER_OTLP_COMPRESSION` (trimmed
   `none`|`gzip`); explicit option > environment > default (10000 ms, `none`); invalid values are
   ignored (the SDK's `diag.warn` goes to its default no-op logger). Endpoint, headers and
   certificates are never read from the environment, as in DSH. SDK attribute limits are not applied.
3. **Options.** `headers` (record | async function) → `Headers` + `HeadersFunc(ctx)`;
   `httpAgentOptions` (factory) → `HTTPAgent(protocol) (http.RoundTripper, error)`; the default
   transport has no proxy (Node agents ignore `HTTP_PROXY`). "Destroying the agent" is
   `CloseIdleConnections`. Session processor options are `*int` (nil = default) so an explicit 0
   is rejected as in DSH; ordinary-event processor options use 0 = default.
4. **Cancellation.** `EventLogReporter.Shutdown(ctx)`: ctx done = DSH abort signal (cancels
   in-flight requests, retry waits, and later sends). `SessionLogReporter.Shutdown()` takes none.
5. **Retry/backoff.** Event exporter: Got semantics (5 retries on 429/502/503/504, ≤5000 ms
   backoff, `followRedirect: false`, 3xx → `OTLP collector returned HTTP <n>`, other non-2xx →
   `Response code <n> (<text>)`). Session exporter: SDK HTTP transport (5 attempts, 1.5×
   jittered backoff ≤5000 ms within the export timeout, Retry-After honored, non-2xx failure with
   the status text). Responses over 4 MiB fail. The SDK `User-Agent` token is
   `OTel-OTLP-Exporter-JavaScript/0.222.0`, prefixed by `userAgent`.
6. **Events and records.** Session events are any JSON-marshalable value (e.g.
   `session.SessionEvent`, `json.RawMessage`); the record timestamp is read from the event's
   `time` member. Serialization is `JSON.stringify`-like (no HTML escaping); Go still escapes
   U+2028/U+2029. `ReportSessionLog`/`ReportSessionLogBatch` return errors (marshal failure,
   empty batch) instead of throwing. Records reported after `Shutdown` are dropped.
7. **Concurrency.** Exports run on goroutines; the event batch processor waits at most
   `exportTimeoutMillis` per batch (SDK `callWithTimeout`), the Session processor keeps one request
   in flight and warns once per request on the watchdog, as in DSH.
