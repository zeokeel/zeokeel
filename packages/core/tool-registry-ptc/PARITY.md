status: done

# PARITY — packages/core/tool-registry-ptc

DSH: `packages/core/tool-registry-ptc` (`@deepseek-ai/dsh-tool-registry-ptc` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tool-registry-ptc` → `&Plugin{}` (name `ptc-tool-registry`, inject `tools`,
`systemPrompt`, `ptcRuntime`; config `{maxSubCallsPerMinute: natural ≥1 = 1024, maxParallelSubCalls:
natural ≥1 = 10}`). Session events `tool/ptc-dispatch-start`, `tool/ptc-dispatch`; waterfall
`tools/ptc-dispatch-log` (`OnPtcDispatchLog`); message source `ptc-mode`; prompt sections
`tools:ptc-only` (PTC_ONLY) and `tools:sdk` (TOOLS_SDK). No Remote methods.

Status `done`: every behavior-bearing spec area has a Go test (approval escalation — the
audit's #5 security concern — is covered case by case), including the real attachment-store
program images and the post-execute scheduling order. The remaining spec files are build
artifacts, other packages' scopes, or environment gates (see "未移植（非宿主行为）").

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`PtcToolRegistry`), `package.go` (plugin) |
| `src/ptc.ts` | `ptc.go` (`CreateRunCodeTransport`, per-run scheduler) |
| `src/ptc-calls.ts` | `ptc_calls.go` |
| `src/ts-types.ts` | `ts_types.go` |
| `src/program-images.ts` | `program_images.go` |
| `src/errors.ts` | `errors.go` |
| `src/config.ts` | `config.go` |
| `src/types.ts`, `src/client.ts` | `types.go` |
| `src/runtime-types.ts` | `runtime_types.go` |
| `tests/ts-types.spec.ts` | `ts_types_test.go` (all cases) |
| `tests/ptc-calls.spec.ts` | `ptc_calls_test.go` (all cases) |
| `tests/ptc.spec.ts` | `ptc_test.go` (config, mode contribution, direct-call refusal, bridge + events, inspectable values, error/deny rejection, lossless args, call limit incl. resolved timeouts / no deadline / failed attempts, scheduler overlap / exclusive barrier / parallel cap, abort + abandon + drain, outer abort, contexts + conclusion, missing runtime, blank description, presentCall, runtime rejection classes, controls advertisement, host reset) |
| `tests/ptc.spec.ts` — per-program execution controls | `ptc_approval_test.go` (`TestEscalationRepeatsTheCurrentModeWithoutApproval`, `TestEscalationFailsClosedWithoutAnApprovalService`, `TestEscalationDoesNotStartAProgramUnlessAllowedOnce`, `TestEscalationRejectsInvalidPairingOrMode`, `TestEscalationCancelsAnOutstandingApproval`, `TestEscalationWaitsForApprovalBeforeResolving`, `TestDeniedSandboxOutcomeReportsPriorEffectsWithoutAsking`, `TestOrderedPreExecuteNeverOverlaps`) |
| `tests/ptc.spec.ts` — caller cancellation / durable content | `ptc_approval_test.go` (`TestCallerCancellationMapsEveryReasonToTheToolAbortResult`, `TestPostPolicySpillPreviewStaysDurableWithoutAResultPresenter`, `TestCanonicalFailureContentStaysDurableWithoutAResultPresenter`, `TestLogsTheCompleteSubResultContentVerbatim`) |
| `tests/ptc.spec.ts` — images | `ptc_images_test.go` (`TestRejectsInvalidTimeoutsBeforeRuntimeExecution`, `TestSubstituteProgramImages`, `TestDeliversResultImagesTheProgramValueDoesNotReferenceAsDeferredContext`, `TestRejectsImageProducingToolsWithoutExactlyOneImage`, `TestRejectsAnImageRemovedByANestedPostExecuteDecision`, `TestLogsIndependentArgumentSnapshots`) |
| `tests/ptc.spec.ts` — log content | `ptc_log_test.go` (`TestPtcDispatchLogListenerReplacesOnlyTheDurableCopy`, `TestPtcDispatchLogThrowingListenerIsContained`, `TestPtcDispatchNeverDerivesAModelMessage`, `TestDurableDispatchEventsKeepSubmissionOrder`) |
| `tests/run-code.spec.ts` | `ptc_test.go` (included registry, unsupported languages) |
| `tests/ptc.spec.ts` — program images with a real attachment store | `ptc_e2e_test.go` (`TestProgramImageFromTheRealAttachmentStore`, `TestProgramImageRequiresAReadableStoragePath`, `TestCuaReturnsAnInspectableTextObservation`) |
| `tests/ptc.spec.ts` — post-execute scheduling (spec 1237–1375) | `ptc_e2e_test.go` (`TestExclusiveCallHoldsItsBarrierThroughPostExecute`, `TestPostExecuteAndContextsStayInSubmissionOrder`) |
| — | `node_test.go`: real `run_code` programs on the user's Node via ptc-runtime-node |

## 未移植（非宿主行为）

These are outside this package's host behavior, so `未移植` above is empty:

1. **`tests/exports.built.e2e.ts`** asserts the built npm artifact's export
   shape; Go has no artifact form. The Go package's exported surface
   (`PtcToolRegistry`, `CreateRunCodeTransport`, `SubstituteProgramImages`,
   `NewPtcImage`, ...) is exercised by the tests above.
2. **Per-agent / scoped presentation** (`ptc.spec.ts` "per-agent presentation",
   scoped transform cases 563–601): exercised in
   `packages/core/agent-tool-presentation/ptc_mode_test.go`.
3. **Real Node engines gate.** `node_test.go` runs the developer's Node and
   relaxes DSH's engines range (`^24.22.3 || >=26.13.1`); production keeps
   `ptcruntimenode.LocateNode`, so a Node outside the range is reported as
   PTC-unavailable (decision D9).
4. **Individual timing assertion** "run settlement drains a commit already in
   progress" fails a program after a fire-and-forget call whose post-execute is
   mid-flight; the ordered driver lane drains commits on return, which the
   exclusive-barrier and submission-order tests already pin.

## Deviations

1. DSH installs enumerable `description`/`parameters` getters on the entry definition. Go adds an optional
   `tools.ToolDefinition.SchemaProjection` hook (core/tools) that `ProjectToolSchema` calls; argument
   validation uses the static TypeScript-flavored spec, as in DSH.
2. The per-run scheduler is a driver goroutine with a mutex/cond instead of promises; ordering rules
   (submission-ordered starts, head-of-line commits, exclusive barrier through commit, log backpressure,
   drain before return) are the same. The settle-append chain keeps `tool/ptc-dispatch` events in commit
   order while their log-content listeners run concurrently (DSH's microtask queue gives the same order;
   without the chain two goroutines could append out of order). ptc-runtime-node invokes each binding
   message on its own goroutine,
   so calls a program submits together (Promise.all) may reach the registry in either order; awaited
   calls stay ordered.
3. Binding arguments arrive as Go JSON shapes from the runtime, so object keys are re-encoded sorted;
   a nil argument is treated as JS `undefined` (rejected as not lossless JSON).
4. Disposal effects (`PTC calls`, `PTC retained environment`) are blocking synchronous cleanups so both sync
   and async fiber disposal wait for calls and release (DSH async effects).
5. `stepBindings` uses `weak.Pointer` keys with `runtime.AddCleanup`; Agent state owners are held strongly
   until the Agent's context disposes (DSH WeakMap/WeakSet).
6. `PtcCalls.Run` is blocking and `Reset` returns a shared `*PtcReset` (DSH shared promise).
7. A `tools:sdk` render failure (no runtime) logs and renders empty because Go `TextProvider` has no error
   channel; the assembly still fails through the `run_code` schema projection.
8. `jsonSchemaToTs` recurses (Go stacks grow) instead of DSH's explicit frame stack.
9. Escalation rides `sandbox.ApproveEscalation` with `ctx.approval` when composed; an approval-less
   composition fails closed exactly like DSH, and `StateOwner` is set only when the requested mode
   equals the standing mode (DSH `policy.mode === standingPolicy.mode`).