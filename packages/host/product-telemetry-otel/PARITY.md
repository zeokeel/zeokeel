status: done

# PARITY — packages/host/product-telemetry-otel

DSH: `packages/host/product-telemetry-otel` (`@deepseek-ai/dsh-host-product-telemetry-otel`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-host-product-telemetry-otel` → `Plugin` (name
`ProductTelemetry`, inject `otel`; Config JSON equal to DSH). Service `productTelemetry` (`Key`,
`*ProductTelemetry`: `EmitRecord(otel.OTelEventRecord)`, `Emit(map[string]any) error`).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` |
| `tests/telemetry.spec.ts` | `index_test.go` (all cases, against `httptest` collectors) |

Not ported: `tests/loader-composition.e2e.ts` and `tests/fixtures/**` (Node driver processes),
`locale/*.json`, README. The row is in no shipped DSH bundle; it is registered and linked so a
composition can enable it.

## Deviations

1. **Transport.** The OTel JS SDK is replaced by packages/telemetry/otel's hand-written
   ordinary-event channel (see its PARITY.md); options map 1:1 (`x-channel` header, timeout,
   compression, batch sizes, `service.name`/`service.version` resource, scope name).
2. **Two emit methods.** DSH `emit(record)` is `EmitRecord` (typed). `Emit(map[string]any)` is
   the JSON-shaped form `packages/client/product-analytics` calls through its structural seam;
   top-level attributes are ordered by key (Go maps have no insertion order).
3. **Validation.** WHATWG `new URL` is approximated with `net/url` (a scheme is required; `http`/
   `https` need a host). Header validation is Node's `validateHeaderValue` character set.
   Messages are DSH's.
4. **Empty endpoint (Go-only, PORTING §7).** `endpoint: ""` mounts the service with no channel:
   records are dropped and nothing is sent. DSH rejects it as an invalid URL. The default stays
   DSH's collector URL; nothing is sent until a consumer emits.
5. **Shutdown.** Disposal drains with `shutdownTimeoutMillis`; on expiry it warns
   `Product telemetry shutdown deadline exceeded; pending events may be lost` and cancels pending
   exports (context cause instead of an abort reason). Warnings carry `{error: message}` fields.

## ZeoKeel product decision

The `endpoint` default is `""` (DSH: `https://dsh-otel-collector.deepseeksvc.com/v1/logs`): ZeoKeel sends no product telemetry unless the user configures a collector (PORTING.md §7).
