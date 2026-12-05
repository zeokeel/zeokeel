status: done

# PARITY — packages/workflow/workflow-ptc

DSH: `packages/workflow/workflow-ptc` (`@deepseek-ai/dsh-workflow-ptc` v0.2.3-alpha.3). Loader row
→ `&Plugin{}` (name `workflow-ptc`, inject `subagents`, `ptcRuntime`, `sandboxPolicy`,
`workingDirectory`): provides `ctx.workflowEngine` (the `workflow` seam), validates the meta block
and the script, mints the run id, and drives one guest program inside the PTC Node runtime.
Config `provider` (`spawn`), `maxConcurrentAgents` (0 = `min(16, max(1, cores-2))`),
`maxTotalAgents` (1000), `maxItemsPerCall` (4096), `syncTimeoutMs` (5000). No service of its own,
no Remote.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Engine`, `Config`, `Start`, provider/cap resolution, program formats) |
| `src/host.ts` | `host.go` (`run`, the five `workflowHost` bindings, drive/settle/cancel, progress) |
| `src/types.ts`, `src/guest-types.ts` | `types.go` (`WorkerLimits`, `WorkerInit`, `ChildStartRequest`, `ChildResult`, `ChildHandle`, `ChildPort`, `WorkflowProgress`, `WorkflowGuestHost`) |
| `src/meta.ts` | `meta.go` (`ValidateMeta`) |
| `src/realm.ts` | `realm.go` (`RenderThrown`, `MaterializeError`, `MaterializeFromRealm`) |
| `src/guest-source.ts` | `guest-source.js` + `guest_source.go` (go:embed, byte-identical) |
| `src/runtime.ts`, `src/guest.ts` | inside `guest-source.js` (DSH's published guest module) |
| `tests/meta.spec.ts` | `meta_test.go` |
| `tests/host.spec.ts`, `tests/workflow-ptc.spec.ts` (host half) | `host_test.go` |
| `tests/workflow-ptc.e2e.ts` | `node_e2e_test.go` (real Node; environment-skipped without a host `node`) |
| `tests/workflow-ptc.spec.ts`（宿主半部分的 parse 断言） | `script_parse_test.go`（Go-only：假/真 Node 的 `SCRIPT_PARSE` 形状） |

## Deviations

1. **`assertBodyParses` compiles the body on the user's Node, not in the host process.** DSH builds
   `new vm.Script(...)` in the Host process — wrapper `(async () => {\n<body>\n})()`, `filename:
   workflow:<meta.name>`, `lineOffset: -1` — and throws
   `WorkflowError('workflow script does not parse: ' + String(error), 'SCRIPT_PARSE', { cause })`
   synchronously, so an unparseable body is rejected before a run exists. A Go host has no
   JavaScript parser and the allowed dependency set has none (PORTING §3), so the engine asks its
   PTC runtime for that same compilation through the **optional, Go-only**
   `ptcruntime.ScriptSyntaxChecker` capability (`packages/ptc-runtime/ptc-runtime/script_syntax.go`);
   the Node PTC runtime implements it by running the identical `new vm.Script` call on the user's
   `node` (D9), with the program on stdin (never argv, never a temporary file). Detection, timing,
   channel, error class, code (`SCRIPT_PARSE`) and message
   (`workflow script does not parse: <String(error)>`) are therefore DSH's. The remaining
   differences are engineering, not behavior:
   - one short-lived `node` process per start (tens of ms) instead of an in-process compile;
   - the chained cause is a Go error carrying the engine's own class name and message
     (`SyntaxError: <message>`, exposed as `WorkflowError.Cause`), not a live V8 `SyntaxError`
     object, so no JavaScript stack or code frame rides behind it — DSH's message never carries
     them either, it interpolates `String(error)`;
   - with no usable Node (missing, or outside DSH's engines range: D9) the check has no verdict:
     the body is *not* rejected synchronously and the run reports the runtime-unavailable path.
     DSH would still report `SCRIPT_PARSE`, because its host is the engine;
   - a runtime that does not implement the capability keeps the previous behavior: the guest
     compiles the same wrapper and returns a `SCRIPT_PARSE` error result.
2. The guest's own VM helpers (`runtime.ts`, `guest.ts`, `realm.materialize*`) are DSH's published
   `lib/index.js` guest source, embedded byte-identically and imported over a `data:` URL exactly
   as DSH does; they are not re-implemented in Go. The host keeps its own `RenderThrown` for host
   errors, and `MaterializeFromRealm` exists for the exported surface (PTC already transfers
   binding values as lossless JSON).
3. Binding results are plain JSON maps (`map[string]any`) because the PTC JSON wire only carries
   lossless JSON; DSH returns object literals for the same shapes
   (`{callId, childId}`, `ChildResult`, `null`).
4. `agentsStarted`/`callId`/`seq` are Go `int`s decoded from JSON numbers; the guest always sends
   integral values, and non-integral or out-of-range values are rejected with DSH's messages.
5. `agent.workingDirectory.ensure` is `Ensure(controller, parent)`; the run keeps the first
   resolution (`cwdOnce`).
6. `availableParallelism()` is `runtime.NumCPU()`.
7. Cancellation is a `context.CancelCauseFunc`; the external `signal` is watched by one goroutine
   (first cause wins), which reproduces DSH's `AbortSignal` listener plus `this.cancelReason`
   fence. Child disposal is a `sync.Once` + `chan` per record.
8. The engine's `Start` validates the typed `WorkflowMeta` by round-tripping it through JSON into
   the shape validator: Go's typed contract cannot carry unknown members, so DSH's
   "unrecognized meta field" violations can only arise for values handed in as data.
9. **An explicitly empty `subagentProvider` override cannot be expressed.** DSH's
   `provider = override ?? configured` keeps `''` as an invalid route, while a Go `string` field
   cannot distinguish "absent" from "empty" — `''` therefore falls back to the engine's configured
   provider. Whitespace-mismatched routes are still rejected with DSH's message.
10. **Request caps are typed integers.** DSH validates `Number.isSafeInteger` at start, so `1.5` and
    `NaN` are refused there; Go's `*int` cannot carry them. Zero, negative and unsafe integers, and
    a value above the engine ceiling, all keep DSH's messages.
11. **Child cancellation observes the Go subagent seam's signal.** DSH hands a provider
    `AbortSignal.any([caller, startup])` that stays live for the child's lifetime; the Go
    `subagents` seam passes a startup-scoped context (it is cancelled once `start()` publishes).
    The host behaviour DSH's spec pins — the settle-reap firing the run's request signal — is
    therefore asserted on the run controller every child startup derives from, and child teardown
    is asserted through `Activate`/`Dispose` (the `signalOnlyProvider` double still shows the
    seam's signal firing while a start is pending). The seam also reproduces DSH's synchronous
    `AbortSignal` listener with `context.AfterFunc`, so a caller cancel reaches a pending start one
    context hop later: a case must wait on `Done()`, never sample `Err()` right after `cancel()`
    (audit 5). Reported to the coordinator; fixing the seam belongs to `packages/subagent/subagent`,
    not this package.

## Audit 2026-12-03: defects found while covering the spec

1. **`args` was not snapshotted.** DSH clones `args` at start (`structuredClone`); the Go engine
   stored the caller's value by reference, so a caller mutating its object after `start()` changed
   what the script ran with. Now `values.SnapshotJsonValue` detaches it (a value outside lossless
   JSON is kept and reported by `begin`, as DSH's `json()` does).
2. **The settle-reap never fired the request signal.** DSH's `drive()` finally aborts the run
   controller with `workflow settled` before disposing children and draining pending starts; the Go
   host only disposed the published records, so a pending provider start (or a child honoring only
   the signal) was never released and a stray's provider signal stayed live. `execute`'s cleanup now
   aborts the controller the same way (the recorded cancellation cause is untouched, so a completed
   run stays completed).
3. **The final `agent-end` batch was dropped.** `execute`'s cleanup snapshotted `liveAgents`, cleared
   the map and then called `endAgent`, whose liveness fence found nothing — so a cancelled run (and a
   `worker-exit` run) never emitted `workflow/agent-end` for its live children. The cleanup now
   reports the snapshot directly.
4. **Non-JSON child results lost DSH's message.** A provider result outside lossless JSON now fails
   with `workflow binding value must be lossless JSON` (DSH `json()`), not `encoding/json`'s text.
5. **The late-publication case hung instead of failing.** `TestCancellationWaitsForALateProviderPublication`
   sampled `request.Signal.Err()` immediately after `cancel()` returned, which lost the abort: the Go
   subagent seam hands a provider the startup-scoped context the run controller derives from, and it
   reproduces DSH's `AbortSignal` listener with `context.AfterFunc`, so the abort arrives one context
   hop *after* `cancel()` (deviation 11) instead of synchronously as in Node. The case now waits on
   `request.Signal.Done()` (the promise the seam makes, bounded at 10s, still failing if the abort
   never comes) and additionally in a cleanup releases the provider it blocks — a failing assertion
   used to leave that startup pending, so the subagent manager's drain (the mount's own cleanup) waited forever
   and the real assertion surfaced only as a 2m30s timeout.
   `TestTheSettlementAwaitsTheLatePublicationAndItsDisposal` pins the same semantic causally:
   `published`/`disposed` flags the provider sets at its two seams prove the settlement came after the
   late publication and its disposal, with no timing window in the case.

## Spec audit — `tests/workflow-ptc.spec.ts` (42 `it`s, host half)

Every host-side case is now a Go test of the same name (Chinese-free title kept as the spec's).
"Covered" = an existing test already asserted it; "new" = written for this audit; "other layer"
= the behaviour is not host code (the embedded guest module, the Node PTC runtime, or a Go type
erasure) and is pinned by the test named in the last column.

| # | spec `it` | status | Go test |
| --- | --- | --- | --- |
| 1 | awaits an async workflow in a temporary persistent-provider environment | new | `TestTheRunSpecCarriesTheCallersFilePolicyAndNoDeadline` |
| 2 | captures args at start and isolates subsequent caller and script mutations | new (fix: `args` is deep-snapshotted at start, DSH `structuredClone`) | `TestCapturesArgsAtStartAndIsolatesMutations` |
| 3 | runs a script end-to-end: agent() text results, phases, log, args, return value, events | covered + new | `TestWorkflowJourneyOverTheRealServices`, `TestTheRunEmitsLifecycleEventsInOrder`, `TestRealNodeWorkflowGuest` |
| 4 | agent({schema, model}) forwards outputSchema and agentOptions | new | `TestForwardsChildOptionsToTheProvider` |
| 5 | agent({provider}) forwards provider-only agentOptions | new | `TestForwardsChildOptionsToTheProvider` |
| 6 | a start-request provider override selects every child without changing the engine default | new | `TestAStartRequestProviderOverrideRoutesEveryChild` |
| 7 | rejects invalid start-request provider routes before publishing a run | covered + new | `TestStartRejectsBeforePublishing`, `TestRejectsAnUnnormalizedProviderRoute` (empty override: see deviation 9) |
| 8 | rejects invalid per-run total-agent caps before publishing a run | covered + new | `TestStartRejectsBeforePublishing`, `TestRejectsInvalidPerRunAgentCaps` (1.5/NaN: see deviation 10) |
| 9 | enforces a per-run total-agent cap below the engine ceiling | new + new | `TestTheRunCarriesTheConfiguredLimits` (host), `TestRealNodeEnforcesThePerRunAgentCap` (guest) |
| 10 | a fatal hook error inside the guest kills the script and reports the error | covered | `TestRealNodeWorkflowGuest` (`effort` is deferred → `UNSUPPORTED_OPTION`) |
| 11 | rejects an unregistered configured provider before publishing a run | covered | `TestStartRejectsBeforePublishing` |
| 12 | waits for async provider start before announcing a result that settled early | new (Go publishes at `Start` return) | `TestASettledChildIsDeliveredOnDemand` |
| 13 | announces a published child before its early result rejection | new | `TestAChildResultRejectionCrossesBackAsAnError`, `TestRealNodeClassifiesChildFailures` |
| 14 | classifies provider start rejection as AGENT_START, drops an early result, no false lifecycle pair | new | `TestAProviderStartFailureCrossesBackAsAnError`, `TestRealNodeClassifiesChildFailures` |
| 15 | aborts a pending provider start once without publishing workflow lifecycle | new | `TestDisposeAbortsAPendingProviderStartWithoutLifecycle` |
| 16 | a child result REJECTION crosses back as a fatal AGENT_RESULT error | new | `TestAChildResultRejectionCrossesBackAsAnError`, `TestRealNodeClassifiesChildFailures` |
| 17 | maps a non-JSON ready-child result to fatal AGENT_RESULT instead of wedging the bridge | new (fix: DSH's lossless-JSON message) | `TestANonJSONChildResultReportsLosslessJSON` |
| 18 | contains a non-JSON result even if the injected subagent service violates its contract | new (provider-seam variant; a concrete Runtime cannot be monkey-patched) | `TestANonJSONChildResultReportsLosslessJSON` |
| 19 | a child whose dispose() throws synchronously cannot wedge the script | new | `TestAChildDisposeFailureCannotWedgeTheScript` |
| 20 | a child dispose() rejecting an UNRENDERABLE value still acks (containment warn is total) | other layer (Go dispose returns an `error`, and rendering is `RenderThrown`'s totality — the subagent seam renders teardown failures itself) | `TestAChildDisposeFailureCannotWedgeTheScript` (ordinary failure) + `RenderThrown` |
| 21 | start() throws synchronously for invalid meta data or an unparseable body | covered | `TestStartRejectsBeforePublishing`, `TestValidateMetaRejections`, `TestStartRejectsAnUnparseableBodyBeforeTheRuntimeStarts`, `TestRealNodeRejectsAnUnparseableBodyBeforeTheRun` |
| 22 | cancel() aborts in-flight children and settles after their cleanup | new | `TestCancelAbortsInFlightChildrenAndSettlesAfterCleanup` |
| 23 | an already-aborted request signal prevents script execution | new | `TestAnAlreadyAbortedSignalPreventsExecution` |
| 24 | cancel() right after start() …; the signal aborting mid-run cancels like cancel() | covered + new | `TestExternalCancellationSettlesCancelled`, `TestCancelWithoutAReasonUsesTheDefault` |
| 25 | removes the exact external abort callback on first settlement or teardown | new (Go watches the signal with a context watcher that ends at settlement/teardown) | `TestALateExternalAbortCannotChangeASettledRun` |
| 26 | a child-start racing the host cancel is refused | new | `TestAChildStartRacingTheCancelIsRefused` |
| 27 | post-cancel narration is suppressed host-side, and completion racing a cancel reports cancelled | new | `TestPostCancelNarrationIsSuppressed` |
| 28 | cancel() stops a script parked on a promise no hook owns | new | `TestCancelStopsAParkedScript` |
| 29 | dispose() stops a stuck script and waits for cancellation | new | `TestDisposeStopsAStuckScript` |
| 30 | dispose() is idempotent and settles cleanly after a completed run | new | `TestDisposeIsIdempotentAfterCompletion` |
| 31 | strays: children fired without await are aborted once the script settles; dispose() waits | new | `TestStraysAreAbortedWhenTheScriptSettles` |
| 32 | the settle-reap fires the request signal too (a signal-only provider winds down) | new (fix: the settle-reap aborts the run controller with `workflow settled`; observed on the run controller — see deviation 11) | `TestTheSettleReapFiresTheRequestSignal` |
| 33 | the settle-reap aborts a pending provider start before workflow/end | new (fix as #32) | `TestTheSettleReapAbortsAPendingStartBeforeEnd` |
| 34 | concurrent child cleanup and handle disposal dispose each child once | new | `TestConcurrentCleanupAndDisposalDisposeEachChildOnce` |
| 35 | cancellation emits exactly one agent-end per observed start before workflow/end | new (fix: the reap's final `agent-end` batch was dropped by its own liveness fence) | `TestCancellationEndsEveryObservedChildOnceBeforeEnd` |
| 36 | waits for a late provider publication to release its file after cancellation | new (fix: the case sampled the pending start's abort without a synchronization point — see audit 5) | `TestCancellationWaitsForALateProviderPublication`, `TestTheSettlementAwaitsTheLatePublicationAndItsDisposal` |
| 37 | a process exit closes observed child lifecycles and awaits their disposal | other layer (the `worker-exit` verdict comes from ptc-runtime-node; the host surface is tested with a scripted verdict) | `TestAWorkerFailureClosesObservedChildLifecycles` |
| 38 | reports an uncaught Node callback exception as a workflow error | other layer (as #37) | `TestAWorkerFailureClosesObservedChildLifecycles` |
| 39 | run ids are unique and lifecycle meta is the run's borrowed immutable value | new | `TestRunIDsAreUniqueAndMetaIsTheRunsOwn` |
| 40 | unregisters ctx.workflowEngine when the engine fiber is disposed (HMR safety) | new | `TestTheEngineUnregistersWhenItsFiberIsDisposed` |
| 41 | keeps a holder-owned run usable when the engine unloads before its child starts | new | `TestAHolderOwnedRunSurvivesEngineUnload` |
| 42 | has the class-plugin export shape (default = the engine service class) | other layer (Go has no module export shape; the row contract is the equivalent) | `TestThePluginRowIsTheEngineExport` |

`tests/host.spec.ts`, `tests/meta.spec.ts` and the binding-validation cases inside the
`workflow-ptc.spec.ts` journeys are covered by `host_test.go`, `meta_test.go` and the binding
cases of the new tests (`childRequest`, `progressBatch`, `workflowResult`, `begin`).

## 未移植（非宿主行为）

- `tests/guest.spec.ts`、`tests/integration.spec.ts`：驱动的是 DSH 发布的 guest 模块本体（脚本辅助
  `agent()`/`parallel()`/`pipeline()`/limits 与 realm 物化），Go 侧就是同一份字节相同的 guest 代码，
  由嵌入的 `guest-source.js` 与 `ptc-runtime-node` 覆盖；宿主侧行为见上表。
- `tests/realm.spec.ts`、`tests/egress.spec.ts`、`tests/source-runtime.compat.spec.ts`：
  进程/求值器细节（vm realm、egress 过滤、src 与打包产物一致性）属于嵌入产物与 `ptc-runtime-node`。
- `src/client/**`：无浏览器代码。
- `tests/built-runtime.e2e.ts`：构建产物检查（前端/打包流程），无 Go 对应。`tests/setup.ts` 是
  vitest 夹具。
- `tests/workflow-ptc.e2e.ts` 中依赖 Node 进程真实沙箱越权/egress 的用例：本包不实现沙箱执行，
  `ptc-runtime-node` 与 `sandbox-local` 各自覆盖（本包只把解析好的 `SandboxExecutionPolicy`
  交给运行时，并在运行时无围栏时按 DSH 报 `workflow runtime cannot enforce the <mode> file
  policy`）。