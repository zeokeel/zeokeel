status: done

# PARITY — packages/compaction/compaction-basic

DSH: `packages/compaction/compaction-basic` (`@deepseek-ai/dsh-compaction-basic`
v0.2.3-alpha.3). Loader row → `&Plugin{}` (name `compaction-basic`, inject `llm`, `tokenMeter`,
`sessions`, `sessionProjections`). Provides `ctx.compaction` (`compaction.Key`) with the DSH
engine surface: `CompactIfNeeded`, `CompactRegion`, `CompactNow`. Registers the host-only
`compactionAnsweredRoute` projection (v1) on its own fiber.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`BasicCompactionEngine`, `Plugin`, automatic listeners, `switchedHeader`) |
| `src/config.ts` | `config.go` (`ResolveConfig`, `ResolveTargetPolicy`, `ResolveCompactSpec`, `TargetPressureConfigError`) |
| `src/types.ts` | `types.go` |
| `src/region.ts` | `region.go` (`SelectCompactableRange`, `CompactSurfaceRegion`, `AssertNoActiveCompaction`, `SurfaceChangedError`) |
| `src/summarizer.ts` | `summarizer.go` (`SummarizeWithLlm`, `FrameSummary`, `CompactionInstruction`) |
| `src/answered-route.ts` | `answered_route.go` |
| `tests/compaction-basic.spec.ts` (config suite) | `config_test.go` |
| `tests/compaction-basic.spec.ts` (region transaction suite) | `region_test.go` |
| `tests/compaction-basic.spec.ts` (summarizer suite) | `summarizer_test.go` |
| `tests/compaction-basic.spec.ts` (plugin registration) | `plugin_test.go` |
| `tests/compaction-basic.spec.ts` (pressure measurement + pruning) | `pressure_test.go` |
| `tests/compaction-basic.spec.ts` (model switch + automatic listeners) | `automatic_test.go` |
| `tests/manual-compaction.spec.ts` | `compact_now_test.go` |
| `tests/compaction-basic.spec.ts` (remaining pressure/meter, model-switch and route-priced cases) | `remaining_cases_test.go` |
| — (Go-only composite signal) | `merged_signal_test.go` |
| `tests/loader-composition.spec.ts` | not ported (see 未移植（非宿主行为）) |

## Deviations

1. DSH's `BasicCompactionEngine` is subclassed by tests to override the sole `summarize()`
   hook. The Go engine is a concrete type; `RegionDependencies.Summarize` is the hook, so a
   custom summarizer is supplied by building the dependencies directly (the region tests do
   exactly what the DSH `TestCompactionEngine` subclass does).
2. DSH types resolve through a zod/schemastery schema whose optional fields are `undefined`;
   Go carries them as pointers (`*float64`, `*int`, `*string`) so "unset" stays
   distinguishable from zero.
3. `AbortSignal` → `context.Context`; `signal.throwIfAborted()` → `contextAbort`, and
   `AbortSignal.any` → `mergeSignals`. A manual cancellation keeps its own error.
4. `randomUUID()` → `packages/util/crypto.RandomUUID`.
5. `isDeepStrictEqual` on measurement nodes → `reflect.DeepEqual` over `[]TokenSurfaceNode`.
6. `summarizeWithLlm` reads the tool history from the session (`Session.ToolHistory()`) and
   the options from `AgentOptions`; the DSH `Agent` object itself is not carried into the
   region transaction (the Go `CompactionEngine` contract passes `CompactionAgentContext`).
7. `sessions.flush(session)` (manual durability checkpoint) is `SessionStore.Flush`.
8. **`AbortSignal.any`.** `CompactNow` merges the agent's maintenance signal with the caller's into a
   Go-only `mergedSignal` value: `Err`/`Deadline`/`Value` combine both parents and `AbortReason()` reports
   the first aborted parent's reason synchronously, because Go's `context.Cause` only reads a cancelCtx's
   own cause and cannot answer for a composite. `Done` still closes from a helper goroutine, so a
   `<-signal.Done()` wait observes the cancellation one goroutine later than a JavaScript composite
   signal; every abort *check* (`throwIfAborted`, an adapter's per-chunk check) is synchronous.
9. **`CompactNow`'s admission refusal.** DSH's outer `catch` wraps only the synchronous
   `runMaintenance` throw, so a settled task error keeps its own classification. Go runs the task
   synchronously and records whether it was entered (`ran`), so a task error is returned as-is (already a
   `ManualCompactionError` from the transaction, or the exact cancellation reason) while an admission
   refusal is classified `busy`. Losing the caller's abort reason here was a real defect fixed with this
   change (`contextAbort` now returns `context.Cause`, not `Err`).

10. **The switch boundary keeps the caller's abort reason.** DSH's `agent/pre-step` catch runs
   `signal.throwIfAborted()`, which throws `signal.reason`; the Go listener returned `c.Err()`, i.e.
   `context canceled`, and lost a `context.WithCancelCause` reason. It now returns `contextAbort(c)`
   (`context.Cause`), so a cancel that lands inside the destination capacity lookup or during the second
   summary attempt propagates its own reason. Losing it was a real defect fixed with this change
   (`TestPreservesCancellationWhileResolvingTheDestinationCapacity`,
   `TestKeepsTheFirstCheckpointAndPermitsRetryAfterASecondAttemptFailure/cancellation`).

## Test seams

The remaining cases need the three substitution points DSH's specs reach with `vi.spyOn`; each is an
unexported hook on `BasicCompactionEngine` (`engineHooks`) or on the test adapter, nil in production,
and nothing outside the package can set it:

| DSH spy | Go seam |
| --- | --- |
| `vi.spyOn(compact, 'compactIfNeeded')` | `engineHooks.compactIfNeeded` (the automatic listeners dispatch through it) |
| `vi.spyOn(compact, 'compactRegion')` | `engineHooks.compactRegion` (the pressure gate dispatches through it) |
| `vi.spyOn(ctx.tokenMeter, 'measure')` | `engineHooks.measure` (counts the engine's own measurements; DSH counts service-wide calls) |
| `vi.spyOn(ctx.llm, 'resolveModelInfo')` | the routed adapter's `beforeResolve` in `automatic_test.go` |
| aborting the controller from inside the second `stream()` | an `agentlooptestkit.ComputeEntry` that cancels the request signal |

## Tests

`tests/compaction-basic.spec.ts` is ported at two layers:

| DSH spec suite | Go |
| --- | --- |
| `compact configuration and defaults` | `config_test.go` |
| `compaction region transaction` | `region_test.go` |
| `default one-shot summarizer` | `summarizer_test.go` |
| plugin registration / projection lifecycle | `plugin_test.go` |
| `pressure measurement and retention` | `pressure_test.go` |
| `optional model-free tool-result pruning` | `pressure_test.go` |
| `model-switch pressure` | `automatic_test.go` |
| `automatic listener and loader composition` | `automatic_test.go` (the `agent/pre-step` and `agent/request-error` waterfalls are dispatched through the real loop dispatcher) |
| `route-priced image pressure` (1 of 3) | `pressure_test.go` |
| `tests/manual-compaction.spec.ts` (`compactNow through the real loop` + the classification cases a real Agent can express) | `compact_now_test.go` |

Only the model is scripted (`packages/test-support/agent-loop-testkit`'s `MockAdapter`, extended in the
spec's own `ContextAdapter`/`RoutedContextAdapter` shape with per-provider context windows, a
`PrepareCall` override so that metadata survives the prepared-call path, and a `PricedContextAdapter`
image-pricing table); the plugin, the loop, the agents, the session store, the projections, the token
meter, the tool-result pruner and the compaction transaction are real. `merged_signal_test.go` covers the
Go-only composite cancellation signal `CompactNow` builds.

`remaining_cases_test.go` closes the eight named cases that previously had no Go counterpart; it runs on
the same real stack and adds only the seams listed above (the fixture `imageConversation(turns)` used by
the route-priced cases is rebuilt there because the region suite's session owns no agent):

| DSH case | Go test |
| --- | --- |
| `uses one unified measurement for each pressure-and-retention decision` | `TestUsesOneUnifiedMeasurementForEachPressureDecision` |
| `does not retry when a backend reports success without replacing the surface` | `TestDoesNotRetryWhenABackendReportsSuccessWithoutReplacingTheSurface` |
| `carries a caller-set output reservation into the destination window with its retention policy` | `TestCarriesACallerSetOutputReservationIntoTheDestinationWindow` |
| `repeatedly summarizes on the previous route until destination pressure is below threshold` | `TestRepeatedlySummarizesUntilDestinationPressureIsBelowThreshold` |
| `keeps the first checkpoint and permits retry after a second-attempt <failure>` (summary error / non-shrinking summary / cancellation) | `TestKeepsTheFirstCheckpointAndPermitsRetryAfterASecondAttemptFailure` (3 subtests) |
| `preserves cancellation while resolving the destination capacity` | `TestPreservesCancellationWhileResolvingTheDestinationCapacity` |
| `accepts a summary larger than the span heuristic when the route price shrinks` | `TestAcceptsASummaryLargerThanTheSpanHeuristicWhenTheRoutePriceShrinks` |
| `triggers pressure compaction from routed visual tokens and logs heuristic shadow prices` | `TestTriggersPressureCompactionFromRoutedVisualTokens` |
| `preserves the newest whole tool-call/result pair during forced overflow compaction` | `TestPreservesTheNewestWholeToolCallPairDuringForcedOverflow` |

Numeric fixtures are chosen from the meter rather than copied: the two-attempt case asserts the
destination stays above the threshold after the 1,600-character checkpoint and clears it after the second
one, and the route-priced cases assert `heuristic < framed < route` for the same node before exercising
the transaction.

## 未移植

无。原先列在这里的八条具名用例全部移植，见 `remaining_cases_test.go` 与上文 Tests 一节的对照表。

## 未移植（非宿主行为）

- `tests/loader-composition.spec.ts` (Loader ESM row shape) — `registry.Register`,
  `Inject()` and `ConfigSchema()` provide the same facts in Go.
- Spec cases that only assert TypeScript types (`expectTypeOf`) or spy on `ctx.logger`
  internals; the observable outcomes (durable markers, error classification, framed
  checkpoint) are asserted instead.
