status: done

# PARITY — packages/llm/token-meter

DSH: `packages/llm/token-meter` (`@deepseek-ai/dsh-token-meter` v0.2.3-alpha.3). Loader row →
`Plugin{}` (name `token-meter`, inject `sessionProjections`). Service key `tokenMeter`
(`Key`, `*TokenMeter`) with `Measure(session, *EpochHeader)` and `ContextPressure(session)`.
Registers four projection units on its own fiber: `tokenUsage` (v2, summary-included),
`contextPressure` (v6, summary-excluded), `contextBreakdown` (v7, summary-excluded),
`tokenMeasurement` (v2, host-only).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`TokenMeter`, `Plugin`, replay `_sync`/`_foldEvent`/`measure`) |
| `src/types.ts` | `types.go` |
| `src/estimate.ts` | `estimate.go` |
| `src/surface-fold.ts` | `surface_fold.go` |
| `src/route-pricing.ts` | `route_pricing.go` |
| `src/projection.ts` | `projection.go` |
| `src/measurement-projection.ts` | `measurement_projection.go` |
| `src/usage-projection.ts` | `usage_projection.go` |
| `src/surface-projection.ts` | `surface_projection.go` |
| `src/breakdown-projection.ts` | `breakdown_projection.go` |
| `src/turn-usage.ts` | `turn_usage.go` |
| `src/client.ts` | `client.go` (pure re-export: the declarations live in `projection.go` / `turn_usage.go`) |
| `tests/token-meter.spec.ts` | `token_meter_test.go` |
| `tests/token-usage-projection.spec.ts` | `usage_projection_test.go` |
| `tests/context-breakdown-projection.spec.ts` | `breakdown_projection_test.go` (projection suite) + `estimate_test.go` (shared-estimator suite) |
| `tests/route-pricing.spec.ts` | `route_pricing_test.go` |
| `tests/measurement-projection.spec.ts` | `measurement_projection_test.go` |
| `tests/turn-usage.spec.ts` | `turn_usage_test.go` |

`json_helpers.go` and `harness_test.go` are Go-only glue (payload member access; shared
fixtures). `Json` shapes of the persisted unit states follow the DSH zod schemas
(`stateVersion` 2/6/7/2, exact member sets, strict decoding).

## Deviations

1. `TokenMeasurement` / `TokenMeasurementBaseline` are Go values; DSH's `deepFreeze` +
   `structuredClone` become fresh slices/baselines per call (no shared mutable state), and
   `baseline.usage` keeps the recorded provider object verbatim as `json.RawMessage`
   (provider extra fields survive; the DSH type is `Readonly<TokenUsage>`).
2. State identity gating (`Object.is`) is preserved: every unit returns the same state
   pointer for events it does not consume, so the registry's change feed publishes the same
   set of updates as DSH.
3. The per-session replay cache is a `weak.Pointer[session.Session]` map with
   `runtime.AddCleanup` (DSH `WeakMap`).
4. JS `string.length` is UTF-16 code units; `utf16Len` reproduces it. `String.trim` is the
   ECMAScript WhiteSpace set (Go's `TrimSpace` differs only on U+FEFF).
5. The measurement unit's ASSISTANT branch decodes only the attempt coordinates and the raw
   usage, then assembles the stream through `assembleLenient`, because Go's record decoder
   rejects an unknown record earlier than the assembler. Both report the assembler's
   `unreachable variant in assembleAssistantStream: "<type>"` error.
6. `Plugin.Activate` validates the config before registering anything and provides
   `ctx.tokenMeter` only after the four units are registered (DSH provides in the
   constructor and registers in `[Service.init]`); no consumer can observe a half-initialized
   meter.
7. `step/start`/`step/end` coordinates are kept as `float64` in the measurement state
   (DSH keeps whatever numbers the event carried).
8. **Shadow-price contradictions throw, as in DSH.** A surface `replace` that arrives with an
   armed claim for another range (or that puts a system message where a metered range was priced)
   fails loud instead of drifting: `ShadowPriceContradiction` is raised from
   `FoldSurfaceProjection` / `placeSurfaceEvent` and the `contextPressure` / `contextBreakdown`
   units panic with it, which is the Go form of DSH's synchronous throw out of `apply`. The two
   surfaces DSH exposes are both reproduced — the committing append still succeeds (the session
   contains and logs `session/event` observer failures, exactly as DSH does) while every later
   `snapshot()` / `checkpoint()` read reports the error, and the refused event is left unconsumed
   so the reader re-reports it. This needed one minimal cross-package addition:
   `packages/session/session-projection` now runs unit folds through `foldUnit`, so a unit panic
   becomes the error returned by `Snapshot` / `CachedSnapshot` / `Checkpoint` / `Restore` /
   `Hydrate` (exported signatures unchanged; the host-state reads without an error return keep
   the panic). See that package's PARITY deviation 4. Tests:
   `TestBreakdownRejectsShadowPriceContradictions`,
   `TestContextPressureRejectsAShadowClaimWithAMismatchedEndpoint`,
   `TestContradictionIsContainedOnAppendAndReportedOnRead`.

## 未移植

None.

## 未移植（非宿主行为）

- `tests/*.spec.ts` cases that only assert TS types (`expectTypeOf`), JS object freezing
  (`Object.isFrozen`, write-to-frozen throws), `structuredClone` detachment, or spy on
  internals (`vi.spyOn(definition, 'apply')`, `vi.spyOn(session, 'eventAt')`) — the
  observable Go behaviours they guard (detached snapshots, rebuild-on-mismatch, suffix-only
  folding) are asserted directly instead.
- `src/client.ts` is a browser subpath export; Go has no subpath exports, so `client.go`
  records the mapping and the declarations stay in their own files.