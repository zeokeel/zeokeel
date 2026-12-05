status: done

# PARITY — packages/core/agent-loop

**Status: done（A 类 0，只剩 B 与 D13）。** 本轮补完最后约 54 条 A 类用例
（Go 测试函数 290 → 342）：`loop.spec` 67/67、`tool-calls.spec` 24/24、
`tool-executors.spec` 10/10、`settings.spec` 2/2、`serial-listener-review.spec`
2/2、`agent-initiator.spec` 6/6、`fork-source.spec` 3/3、`config-session-id.spec`
18/20、`interception.spec` 23/23。余项只有 B 类（`request-cache.e2e.ts` 需真实
端点）与 D13 排除项（`scope-lifecycle.spec` 的 cordis fiber 内部效果、以及 2 条
依赖 JS 字符串强制转换 / `getEffects()` 标签的 config 用例，见 "Still out"）。
C 类 0、D 类（真实能力缺口）0；宿主行为已全部移植。

本轮同时修了 5 处 Go 侧行为缺口（每条都有对应用例）：调度器失败前排空并提交已
结算的兄弟结果、失败 attempt 的结算被拒时聚合两个错误、重复 AgentLoop 重载（工厂 /
服务槽提前释放 + 全局 prompt 变量接管）、inbox 重入死锁改为拒绝、以及 tools 侧
执行阶段替身与 sqlite 观测替身带来的可测性。

DSH: `packages/core/agent-loop` (`@deepseek-ai/dsh-agent-loop`). Loader row
`@deepseek-ai/dsh-agent-loop` → `&Plugin{}` (service `agentLoop`, `Key`, `*AgentLoop`; inject
`agents`, `sessions`, `llm`, `tools`, `systemPrompt`, `sessionProjections`; optional
`sessionPersistence` read at call time). Registers the agent factory (`AgentRegistry.SetFactory`),
the `inbox` projection (state version 3), the `provider`/`model` system-prompt variables and
`agent-loop/config-start-failed`.

The runtime is complete: a real turn runs end to end (session ← user message → `llm` stream →
`tools.Execute` → results → next step), with steering, pre-step waterfall, request-error retry,
cancel/abort causes, max-tokens, route changes, request headers and developer tool deltas,
runtime-context snapshots, configured agents, create, resume with interrupted-turn closers and
dispose. The DSH spec suite (≈470 cases) is ported; see "Not ported" for the kernel/JS-internal
exclusions.

| DSH file | Go file |
| --- | --- |
| `src/constants.ts` | `constants.go` |
| `src/assistant-stream.ts` | `assistant_stream.go` |
| `src/runtime-context.ts` | `runtime_context.go` |
| `src/inbox.ts` | `inbox.go` |
| `src/agent.ts` | `agent.go` |
| `src/index.ts` | `index.go`, `package.go` |
| `tests/mock-adapter.ts` | `harness_test.go` (fake adapter registered through `llm.RegisterAdapter`) |
| `tests/loop.spec.ts`, `cancel.spec.ts`, `interception.spec.ts`, `request-error.spec.ts`, `model.spec.ts`, `tool-calls.spec.ts`, `config-session-id.spec.ts` | `loop_test.go` (32 representative cases); `loop_replay_spec_test.go` (`loop.spec.ts` "replays a session log into an identical derived history") |
| `tests/contract-regressions.spec.ts` "abort during tool execution ends the turn" | `tool_batch_abort_test.go` (all 5 cases: post-abort context parking, later-call batch abort, empty admitted batch, disposal-cancel parking, injection deferral bound to the batch) |
| `tests/resume.spec.ts` configured-start rollback + `tests/scope-lifecycle.spec.ts` config-create helper | `configured_start_test.go` (5 cases: validation rollback for both create paths, publish-failure rollback, config-create rollback, loud non-NotFound restore, failure suppressed after teardown) |
| `tests/resume.spec.ts` teardown/timer edges | `teardown_failures_test.go` (3 cases: collected machine-teardown plus close failure, hung open settling promptly with the late handle closed, abandoned create handle) |
| `tests/properties.spec.ts` | `properties_test.go` (all 3 scheduling invariants over a deterministic corpus) |
| `tests/shutdown-drain.spec.ts` | `shutdown_drain_test.go` (root teardown drains a buffered turn, both mount orders, real jsonl backend) |
| `tests/coverage-edges.spec.ts` | `coverage_edges_test.go` (17 cases: malformed tool arguments, commit vetoes, coded/non-error failures, dispose-mid-stream, tool failure identity, retry-after-abort races, whenIdle, persistent step-close veto, presentation meta, turn-close containment, blocked next step, balanced finish-error close) |
| `tests/tool-order.spec.ts` | `tool_order_test.go` (all 4 cases) |
| `tests/tool-updates.spec.ts` | `tool_updates_test.go` (additions/removals + tool history, withdrawn declarations, registrations changing while the model responds) |
| `tests/request-reconstruction.spec.ts` | `request_reconstruction_test.go` (10 cases: prefix extension per step/turn, explicit series, series+header change, outer-wrapper series, request/context capacity records, inject joins the next step) |
| `tests/contract-regressions.spec.ts` | `contract_regressions_test.go` (14 cases: finish-error translation, boundary balance and publication order, veto recovery, containment of throwing listeners, disposal, steering from turn-stopping, model call identity, duplicate adapter); `contract_assembly_races_test.go` (5 cases: disposal/cancel during prompt assembly or the pre-step waterfall closes a balanced step-less turn and never reaches the model) |
| `tests/system-prompt-admission.spec.ts` | `system_prompt_admission_test.go` (all 22 `it` cases × `it.each` expansions: prepared-route prompt/tool admission, deferred declarations, series re-baselining, retirement across resumed history, failed-request deferral, compaction recovery, model-route changes and selection capture) |
| `tests/resume.spec.ts` (transaction cases) | `resume_transactions_test.go` (15 cases over `fake_persistence_test.go`: seed + live-turn durability, create/seed/validation rollback, handle release, write ownership, setup publication and rejection, repair suffix before publication, live-owner refusal, read failure, owner unload racing a pending open) |
| `tests/mock-adapter.ts` capability flags | `harness_test.go` (`systemPromptUpdate`, `toolUpdate`, `resolveHook`/`resolveCalls`) |
| `tests/scope-lifecycle.spec.ts` | `scope_lifecycle_test.go` (6 cases: scope tag, scoped dispatch isolation, concurrent identity, disposed context, pre-aborted create, serial creation) |
| `tests/resume.spec.ts` | `resume_test.go` (4), `resume_edges_test.go` (7: caller identity, duplicate identity, no meta, interrupted tool repair, torn tail, fork lineage/depth, no-persistence rejection) |
| `tests/inbox*.spec.ts`, `input-lifecycle.spec.ts` | `inbox_test.go` (11) |
| `tests/runtime-context.spec.ts` | `runtime_context_test.go` (all 6 cases + escaping, nil/empty case) |
| `tests/resume.spec.ts` | `resume_test.go` (4: resume after dispose, interrupted closers, no persistence, missing session) |
| `tests/cancel.spec.ts` (38) | `cancel_spec_test.go` (37 functions; the `it.each` cause and cooperative-stage variants are subtests: typed causes without a mutable abort reason, idle no-op, keepInbox return/park/latch, wake removal, slow convergence, disposal windows, step-less turn, whenIdle guards, idle-listener cancellation/replacement, mid-step and mid-stream finalization, reasoning/tool-call prefixes, error-recovery cancellation, retry/attempt retention, pre-step/step-start/stopping/running cancel windows, steering drop, abort-observer replay, first-cause precedence, five cooperative boundaries) |
| `tests/tool-calls.spec.ts` (19 of 24) | `tool_calls_spec_test.go` plus `tool_calls_quiescence_spec_test.go` for the other five (parallel-safe siblings, exclusive barrier, registration replacement, model-order results and derived pairing, rolling-pool caps incl. `it.each`, invalid per-call and per-plugin limits, pre/post-execute order, denials/errors, four abort windows) |
| `tests/interception.spec.ts` (23 of 23) | `interception_spec_test.go` (the `tools/pre-execute` deny case is asserted end-to-end by `TestToolCallsOrdersDenialsAndErrorsWithoutDispatching`; pre-step enter/rewrite/coordinates/identity, empty rewrite, reject/blocked turns, staged inject+steer, append-veto failure, throwing listener, `agent/created` startup/inject/rollback, additional-context buffering, composite `deferContext`, and the four-seam native-guard plugin incl. fiber disposal) |
| `tests/config-session-id.spec.ts` (18 of 20; the two JS-shape cases are D13) | `config_session_id_spec_test.go` (launcher identities, empty/duplicate/conflicting exact ids, reload restore, contained create/open/missing-resume failures, abandoned opens, fresh per-run ids, resumeSessionId, resume route efforts, post-disposal report suppression) |
| `tests/tool-executors.spec.ts` (6 of 10) | `tool_executors_spec_test.go` (unavailable root, root projection refresh plus `tools/change`, second-root rejection, foundation without a root, agent-scoped batches with/without a logging step, unload during an accepted batch) |
| `tests/normal-fork-integration-validation.spec.ts` (3) + `tests/fork-source.spec.ts` "continues a JSONL child" (1) | `fork_spec_test.go` (cold fork from supplied history, empty prefix, no backend, child continuation with a stable prefix) |
| `tests/loop.spec.ts` remainder (6 more) | `loop_remainder_spec_test.go` (identity/persona/guidance rendering with variables, no `cwd` variable, strict-variable failure containment, empty system head, verbatim structured injection, deferred inject during a tool body) |
| `tests/loop.spec.ts` remainder (28 cases) | `loop_extra_spec_test.go` (29 functions: the attempt-settlement boundaries incl. aggregate reporting, declarative reasoning-effort validation, the empty-then-introduced system head, eleven runtime-context integration cases, max-tokens anchors and truncated-call pruning, step/end observer containment, reentrant inbox send, independent turn sources across microtask/listener/adapter sends) |
| `tests/tool-calls.spec.ts` "failure quiescence" (4) + PTC denial | `tool_calls_quiescence_spec_test.go` (stage failures for execution-mode/prepare/complete, scheduler-error precedence over a failing recovery append, cross-agent isolation, drain-before-surface, and the PTC native-call denial over a fake runtime) |
| `tests/tool-executors.spec.ts` remainder (4) | `tool_executors_spec_test.go` (preset scope chain, root selected at dispatch with a recording root, overlapping assemblies through a blocking `system-prompt/assemble` listener, and the raw-calls/declarations/resolved-limit case through `tools.ExecutionSpec.Observe`) |
| `tests/settings.spec.ts` (2) | `settings_spec_test.go` (the loop mounted behind the Loader: `Entry.ResolveConfig` + `EntryTree.Update` commit the volatile budget in place, preserving agents and the running fiber) |
| `tests/serial-listener-review.spec.ts` (2) | `serial_listener_spec_test.go` (creation rollback with the real file-reference plugin mounted, and the due-work producer ordering against the serial creation listeners through a `sessionController` double) |
| `tests/agent-initiator.spec.ts` (6) | `agent_initiator_spec_test.go` (overlapping continuations, one explicit signal per turn seam, child setup under the parent boundary, ambient-free agentless tools, agent-service restart draining the old driver, root disposal) |
| `tests/fork-source.spec.ts` remainder (2) | `fork_source_spec_test.go` (prepared seed over sqlite/jsonl with the `sqlite.Spec` stat/open observers, and the selected-prefix flush over 0/1/2/4 durable events incl. the shared head Segment row) |
| `tests/config-session-id.spec.ts` remainder (2) | `config_session_id_spec_test.go` (overlapping reload waits for the draining identity; a reload cancelled during the drain leaves it live) |
| — (Go-only) | `concurrency_test.go` (5: wake delivered while the driver converges, wake latched for an aborted activity, abort cause atomicity, assembly signal, ...) |

## 未移植用例（非宿主行为 / 环境与测试机制）

A 类（纯测试缺口）为 0：上面每一行都能追到 `*_test.go` 的函数。以下条目是
**不可表达 / D13 / 已由别处覆盖**，不是"还没写"：它们依赖 JS 运行时或 cordis
fiber 内部结构，Go 侧没有对应的观察点（`docs/CONVENTIONS.md` §5 的豁免类别）。

Still out:

- `scope-lifecycle.spec.ts` (~33 of 39): owner/factory unload permutations that
  reach into cordis fiber internals (`fiber._disposables`, `symbols.effect`) to
  invoke the lifecycle effect on the same stack, plus reentrant teardown
  ordering across owner/scope effects. Go's kernel exposes no per-effect handle
  to invoke out of order (D13); the six portable cases are in
  `scope_lifecycle_test.go` and the lifecycle effects they exercise are covered
  by `resume_transactions_test.go` and `teardown_failures_test.go`.
- `resume.spec.ts` "a reentrant abort during scope construction waits for a
  rejecting handle close": needs a hook on the fiber-creation boundary (DSH
  listens on `internal/plugin` for the fiber named `scope`); the Go scope
  fiber is created synchronously inside `newReactLoopAgent`, so no `create`
  call can interleave an abort between "open the handle" and "construct the
  scope". The observable result (abort wins, the handle is closed, no
  registration) is asserted by `TestResumeAbortedCreateClosesTheAbandonedBackendHandle`.
- `config-session-id.spec.ts` "contains startup and observer failures whose
  string coercion throws" (2 observer cases): the failure value is an object
  whose `Symbol.toPrimitive` throws, and the assertions are the rendered
  `<unrenderable value>` strings. Go's `llm.ErrorChain` already renders a
  panicking `Error()` as `<unrenderable value>`, but a Go value cannot be
  constructed whose *string coercion* throws without a JS runtime, so the case
  has no faithful port (D13).
- `config-session-id.spec.ts` "identity-nests the deferred resume fiber under
  its labeled owner effect": asserts `loopFiber.getEffects()` labels and parent
  nesting (`agentLoop.resume(main)` → `ctx.plugin()`). The Go kernel keeps no
  labelled effect tree (D13); the resume path it guards is covered by
  `resume_transactions_test.go` and the configured-start cases.

## 平台或环境限制（B 类）

- **`request-cache.e2e.ts`（网络）。** 它要求一个真实的模型端点来做跨请求的缓存命中/失效往返；
  本构建与 CI 都不访问外网（真实模型的 live 通道只在 D13 的 `DEEPSEEK_API_KEY` 存在时开），本机没有可用的等价端点。
  **后果：无能力缺口** —— 缓存键/失效的决策面由 `runtime_context_test.go`、`harness_test.go`
  的 `resolveHook`/`resolveCalls` 与 adapter 层的等价用例断言（同一套 key 派生与失效时机），
  缺的只是"打真端点看两次请求命中同一缓存"这一条端到端证据。

## Deviations

1. No `deepFreeze` of payloads (Go values are copied where DSH relied on freezing).
2. The single-threaded driver becomes a goroutine per kick guarded by a phase mutex that is
   never held across emits or appends; a panic inside a turn is recovered into a turn error.
3. Initiator context: `agents.WithInitiator` wraps the driver; if it fails the phase returns to idle.
   Abort signals merge cancellation with the initiator context values (`signalContext`).
4. `setup` runs in a goroutine so `raceAbort` can abandon it on owner disposal / caller abort.
5. DSH's `SessionPreparation` reservation is unnecessary (Go `PrepareRestored` is synchronous).
6. `config-start-failed` is emitted through `ctx.Emit` with panic recovery.
7. Configured-agent startup waits for the plugin fiber to settle before creating agents.
8. `sameSections` treats nil and empty contributions as equal (DSH always passes arrays).
9. **Inbox mutation is a critical section.** DSH's `ReactLoopInbox.mutate` reads the live
   projection and appends in one synchronous step, so a splice always applies to the log
   position it lands on. In Go any goroutine may call the facade (`send`/`cancel` from a
   caller, `claim`/`splice` from a tool or job). `ReactLoopInbox.mu` therefore covers the
   read of the projection through the `session.Append`; live events (`agent/inbox/inserted`,
   `discarded`, `claimed`) are dispatched after it is released, so listeners may still
   re-enter the facade. A listener that mutates the same inbox from inside a *session*
   append still cannot do so (it already failed with `errReentrantAppend` before this
   change; now it would block). `Claim`, `Clear`, `ReturnClaims` and `Replace`/`Remove`
   keep their read (queue length, claim flag, identity) and their append in the same
   section, and `Append`/`Prepend`/`Claim` use `Infinity`/`all` delete counts instead of a
   length read outside it, so a stale count cannot reach the log.
10. **Commit-time splice validation.** As defence in depth — and to make "a splice the log
    cannot fold never enters the log" an invariant rather than a property of one lock —
    each agent registers a `Session.AddAppendVeto` hook that folds the candidate
    `agent/inbox/spliced` event against the live projection while appends are serialized
    and before the log changes. A refusal leaves the log, its last event and the pending
    surface untouched; `commitLocked` recomputes the mutation against the state it now has
    (up to 8 attempts) and otherwise reports the error. This depends on
    `packages/core/session/append_veto.go` (wave 3h audit item 1); without that hook a
    second writer on one Session could still corrupt the log.
11. **Wake latching covers every non-idle phase.** DSH caches its queue check and its idle
    commit in one job, so `wakeDriver` only latches maintenance and aborted activities; a
    Go caller on another goroutine can land between the driver's last `hasPending` check
    and the idle commit, where a dropped wake strands the message in an idle agent. Any
    non-idle phase (except a disposing one) now latches, and the convergence path reads
    `hasPending` under the same lock that commits idle, so a wake is either replayed or
    sees idle and starts a driver. Latching on a live driver is harmless: it is cleared at
    the next turn boundary, and the driver claims the queued input itself.
12. **Abort cause is read from the signal.** `turnAbort` no longer records a cause beside
    the signal; `cancelCause` derives it from `context.Cause`, so `Err()` and the cause are
    committed atomically by `context.CancelCauseFunc` (DSH sets both in
    `AbortController.abort(reason)`). First cause wins, as before.
13. **Teardown quiescence is bounded.** DSH awaits `machine.whenIdle()` from an async job,
    so its driver always finishes; a Go teardown can run on the driver goroutine itself (a
    listener disposing its own agent), where an unbounded wait deadlocks. Both teardown
    waits — the creation publication and the driver's idle state — are capped by
    `disposalQuiescenceTimeout` (2 min, a disposed-cancel settles far sooner) and a timeout
    is collected as a teardown failure instead of being swallowed.
14. **Factory startup join is a counted condition, not a `WaitGroup`.** `trackStartup`
    counts under the ownership mutex and is refused once teardown began, so a create that
    races disposal either lands before the settle wait or fails with
    "agent loop is not active" — DSH tracks the promises of the tasks it snapshotted.
15. **A failed turn start re-drives queued input.** DSH's `internal/dispatch`
    veto of `turn/start` strands every queued message (the spec asserts an empty
    log and both items left in `inbox.nextTurn`); Go latches the wake from any
    send that arrived while the driver was running, so the next driver run
    admits them. Both behaviours keep the log free of a refused turn.
16. **`ReplayState` errors are propagated.** An interrupted settlement whose replay state
    cannot be serialized is refused (DSH reads the getter inside the settlement try, so a
    throw there becomes the settlement error) instead of persisting a message without it.
17. **A synchronous burst may span several driver runs.** DSH's single-threaded
    driver starts only after the caller's tick, so every `followup` queued in one
    tick is drained in one `running → idle` window
    (`properties.spec.ts` asserts exactly `['running', 'idle']`). A Go driver
    starts on its own goroutine, so a later send in the same tick can arrive
    after the driver committed idle and be replayed by the wake latch
    (deviation 11): the trace is then `running, idle, running, idle, …`. The
    surviving invariants are asserted in `properties_test.go` — no repeated
    status, only `running`/`idle`, starts busy, ends idle, one FIFO turn per
    message with strictly increasing turn numbers.

18. **A keepInbox cancel retracts a latched wake.** Go latches a wake behind *every*
    non-idle phase (deviation 11) so a concurrent send cannot be stranded; DSH only
    latches for maintenance and already-aborted drivers. A `cancel({keepInbox:true})`
    on a live turn therefore clears `wakeRequested` too, so the parked work waits for
    the caller's next wake exactly as DSH leaves it. Without that, the abort's
    convergence would replay the parked input immediately and the spec's "parks queued
    work after an active turn aborts" could not hold.
19. **Plugin config is validated in `Activate`.** DSH resolves the plugin config against
    `ConfigSchema` before activation; Go's kernel hands `Activate` the raw value and
    `schemastery.Decode` bypasses the schema, so `maxParallelToolCalls` (positive,
    integral) and an explicitly empty `sessionId`/`resumeSessionId` are validated at the
    top of `Activate`. This is what makes the spec's "rejects invalid global
    maxParallelToolCalls config at plugin load" and "rejects an empty exact id" pass.
    A `Fiber.Update` is not covered: it reloads the plugin instead of updating the
    volatile field in place.
20. **An empty system head is a system-role message with empty content.** DSH omits the
    `system` field entirely when assembly yields no instructions; Go always writes the
    head as the first system message (empty content), so a client sees `system` with no
    text rather than no field. The durable `system/message` event and the model-visible
    content are identical.
21. **An overlapping AgentLoop reload is accepted.** The kernel drains a fiber's
    dependents (live agents) before its own effects, so a factory or service slot
    released as an effect would be held until the drain finished. Both slots are
    therefore released at the state change that begins teardown (an
    `internal/status` hook comparing fiber ids), exactly as DSH releases its factory
    early; the reload's configured startup then waits for the draining identity
    (`waitForDrainingConfiguredIdentity`) and resumes it. Global prompt variables are
    owned by the registering fiber, so a reload whose names are still held takes each
    one over on a bounded retry after the draining loop releases it (DSH's per-fiber
    scope shadows instead). Covered by `config_session_id_spec_test.go` and
    `TestSettingsUpdatesSchedulerBudgetsInPlace`.

22. **Inbox mutations refuse reentrancy instead of blocking.** A listener that
    mutates the inbox from inside a durable publication cannot deadlock on the inbox
    critical section: the goroutine already inside it is refused with "agent inbox
    cannot reenter while another mutation is being published" (DSH refuses the nested
    append with `errReentrantAppend`; Go's Session refuses it the same way, but the
    inbox lock is taken first). `TestLoopContainsAReentrantSendDuringInboxPublication`.

23. **A failed attempt's settlement failure aggregates.** When a provider failure's
    durable `assistant/attempt` settlement is itself refused, the turn reports an
    `AggregateError` carrying the provider failure first and the settlement failure
    second, instead of the settlement failure alone (DSH `AggregateError`). The same
    aggregation applies to a refused settlement of a failed stream.
    `TestLoopPreservesTheStreamFailureOverASettlementFailure`.

24. **A stream failure has no pre-open throw point.** DSH's spy can make
    `llm.prepareCall` throw before the attempt opens, so no frame is published. Go's
    adapter stream is lazy and a failing stream is normalized into a finish chunk, so
    the attempt opens, ends `committed` to `assistant/attempt`, and the turn errors
    (`TestLoopEmitsNoAssistantMessageWhenTheStreamFailsBeforeItsFirstChunk`); the
    frame count itself is a JS-shape assertion.

25. **Scheduling observations are polled, not synchronous.** The driver runs on its
    own goroutine (deviation 2), so an idle `Steer` opens its turn asynchronously and a
    same-tick burst may span several driver runs (deviation 17). The ported steering
    cases assert no loss, ordering, and that a later steer is absent from the earlier
    request rather than the exact synchronous status/`turn/start` snapshot.

26. **A failed turn start re-drives queued steering.** Because Go latches the wake
    from any send (deviation 15), the steering an aborted pre-step turn left behind is
    served together with the returned prompt on the next run instead of waiting for a
    later wakeup (`TestLoopStopsAfterAThrowingPreStepAndRetainsSteering`).

## Edits outside this package

`packages/core/session/index.go`: added `SessionStore.EnterFrom(ctx, session)` keyed by
`scope.ScopeOf(ctx)` (DSH `agent.ctx.sessions.enter(session)`); `Enter` delegates to it.
Without it agent-scoped `session/event` listeners never fire.

`packages/core/session/append_veto.go` (wave 3h): `Session.AddAppendVeto` is the commit-point
validation used by deviation 10; it is read-only here and unchanged by this package.

`packages/core/system-prompt/index.go`: added `AssembleContext.Signal` (DSH
`AssembleContext.signal`), so a text provider evaluating one assembly can observe the turn
that requested it. Additive field; keyed literals keep compiling.

`packages/core/tools/index.go`, `pipeline.go`, `batch.go`: `ToolsService.Spec`
(`ExecutionSpec`) is the Go-only double for DSH's `ToolsService.prototype.execute`
spy and the shared `pipelineStages` replacements — an `Observe` hook plus
`ExecutionMode`/`Prepare`/`Dispatch`/`Complete` overrides (nil = production). The
batch scheduler also now records a dispatch failure as soon as it settles (so a
prepare still in flight stops starting another body) and commits every settled
call before surfacing the first scheduler failure, as DSH does. Both are
observable through the spec cases in `tool_calls_quiescence_spec_test.go`.

`packages/session/session-persistence-sqlite/persistence.go`: `Spec`
(`SqliteSessionPersistence.Spec`) is the Go-only double for the DSH spies over the
persistence service's `create`/`stat`/`open` (nil = production), used by
`fork_source_spec_test.go` to assert a fork never reads its parent and to inspect
the sharing backend's creation options.

`packages/core/agent/dispatch.go`: `AssembleContextFor(agent, signal ...context.Context)` now
also sets that `Signal` (DSH `assembleContextFor(agent, signal)`). The variadic keeps the
single-argument call sites source-compatible; the only callers are in this package.

## Loader row

Not imported in `apps/cli/plugins.go`: importing it makes
`TestWebProfileAgentPresetListMatchesTrace` report presets as `broken` because the preset's
`skill-filesystem` config uses `createRequire(baseUrl).resolve(...)`, which
`third_party/loader` cannot evaluate (no `Resolve` hook). Add the import once that is supported.
