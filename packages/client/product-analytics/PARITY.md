status: done

# PARITY — packages/client/product-analytics

DSH: `packages/client/product-analytics` (`@deepseek-ai/dsh-client-product-analytics`
v0.2.3-alpha.3). Host half only; the browser half (`src/client/**`) ships as the embedded DSH build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`productAnalytics` plugin/service, Config, Remote methods, compaction collection) |
| `src/events.ts` | `events.go` (`ProductEvent` + strict validation table equal to the published wire codec) |
| `src/environment.ts` | `environment.go` |
| `src/environment-query.ts` | `environment_query.go` |
| — (`node:os`) | `sysinfo_{unix,linux,darwin,windows,other}.go` (`os.release/totalmem/cpus`) |
| `tests/collection.host.spec.ts` | `index_test.go` (every case; the real OTLP exporter path is the composition test below) |
| `tests/environment.host.spec.ts` | `environment_test.go` |
| `tests/environment-query.host.spec.ts` | `environment_query_test.go` (the test binary is the command stand-in) |
| — | `e2e_test.go` (real Gateway: `enabled`, `report`, invalid event, `watchPolicy`) |
| `tests/environment-composition.host.e2e.ts` + `tests/fixtures/**` | `environment_composition_test.go` (`otel` + `product-telemetry-otel` + this package on one kernel root, a real `httptest` OTLP receiver, one `desktop_app_launch` record with real `memory_total_bytes`/`cpu_logical_count` compared against independent readings, `app_version`, and no `device_id`/`user_id`/host/device identifiers) |

## 未移植（非宿主行为）

- `src/client/**` 与 `tests/collection.client.spec.ts`（浏览器半边：事件采集、可见性、页面生命周期）
  由已发布的 DSH 前端产物提供，按 CONVENTIONS §3 不移植。

## Public API

Loader row `@deepseek-ai/dsh-client-product-analytics` → `Plugin` (name `productAnalytics`, inject
`deepseekAccount`, `productTelemetry`; `Config` JSON equal to DSH). Service `productAnalytics`
(`Key`, `*ProductAnalytics`: `Enabled`, `Report`, `WatchPolicy`). Remote: `productAnalytics/enabled`
(unary → boolean), `productAnalytics/report` (`event`, unary → void), `productAnalytics/watchPolicy`
(stream → boolean, cancellation). `CollectEnvironment`, `QueryEnvironment`.

Profile row (base bundle): `disabled: !!js "ctx.get('profileContext')?.name !== 'desktop'"` and
`appVersion: !!js process.env.DSH_CLIENT_VERSION` are evaluated by third_party/loader (both
expressions are in its evaluator test); an unset variable drops `appVersion`.

## Deviations

1. **Unported dependencies are seams.** `deepseekAccount` and `productTelemetry` are read
   by service name through `DeviceIdentityProvider` (`GetDeviceIdentity(ctx) (map[string]any,
   error)`, JSON-shaped identity) and `ProductTelemetryEmitter` (`Emit(record map[string]any) error`,
   record `{eventName, attributes, timestamp, body}`); the hidden Settings presentation goes through
   `settings.ConfigurePresentation` of `packages/settings/settings`. Their owners must implement these
   (or this package adapts when they land). The plugin injects the first two, so without the
   exporter it never activates and no data leaves the Host; endpoint handling belongs to the exporter.
2. **`session/event` payloads** are read structurally (map keys or struct fields/json tags `type`,
   `data.turn`, session `ID()`/`id`) until the Session port fixes the Go types.
3. **Event validation.** `ProductEvent.UnmarshalJSON` enforces the strict codec (unknown events,
   unknown/missing/mistyped attributes, extra top-level keys → `gateway/input-invalid`); the error
   text is Go's, not zod's.
4. **Environment.** `os.cpus()` is `/proc/cpuinfo` (Linux), `machdep.cpu.brand_string` ×
   `hw.logicalcpu` (macOS), `ProcessorNameString` × active processor count (Windows);
   `os.totalmem()` is `sysinfo`/`hw.memsize`/`GlobalMemoryStatusEx`; `process.arch` maps GOARCH to
   Node names. Queries use `os/exec` with the same timeout, output-limit (stdout and stderr), abort
   and wait-for-exit semantics.
5. **Volatile updates.** The Go Loader has no volatile config; `loader/volatile-update` is still
   observed, so a future emitter (or a direct `cosmokit.UpdateVolatile`) wakes `watchPolicy`.
6. Compaction reports run on a goroutine (DSH `void this.report(...)`).
