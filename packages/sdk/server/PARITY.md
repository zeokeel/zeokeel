status: done

# PARITY — packages/sdk/server

DSH: `packages/sdk/server` (`@deepseek-ai/dsh-sdk-jsonrpc-server` v0.2.3-alpha.3). Loader row:
`@deepseek-ai/dsh-sdk-jsonrpc-server` (DSH plugin `name = 'sdk-jsonrpc-server'`), `inject =
['agents', 'workingDirectory']`, config schema `{maxTokensAsSuccess, startupWaitMs}` with the DSH
defaults.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `package.go` for the row) |
| `src/server.ts` | `server.go` + `support.go` (Go-only glue) |
| `src/query-input.ts` | `query-input.go` |
| `src/query-content.ts` | `query-content.go` |
| `src/query-activity.ts` | `query-activity.go` |
| `src/user-questions.ts` | `user-questions.go` |
| `src/process-events.ts` | `process-events.go` |
| `tests/query-input.spec.ts` | `query_input_test.go` (all cases, including the Unicode separators) |
| `tests/user-questions.spec.ts` | `user_questions_test.go` (forwarding, native fallback, 17 invalid answers, dismissal, host failure, cancellation) |
| — | `server_test.go` (end-to-end create → prompt → event stream → wait → shutdown over an in-memory transport, working-directory round trip, validation, status mapping) |
| `tests/commands.spec.ts` | `commands_specs_test.go` (25 of 25 cases, 67 instances) |
| `tests/query-activity.spec.ts` | `query_activity_specs_test.go` (21 of 21 cases, 26 instances) |
| `tests/server.spec.ts`, `approval.spec.ts`, `resume.spec.ts`, `wait.spec.ts`, `shutdown.spec.ts`, `disposal-context.spec.ts`, `plugin-apply.spec.ts`, `plugin-shape.spec.ts`, `process-events.spec.ts`, `time-zone.spec.ts`, `compact-parity.spec.ts`, `permission-parity.spec.ts`, `plan-parity.spec.ts`, `goal-parity.spec.ts`, `built-scope-carrier.e2e.ts`, `command-model-input.ts`, `messages-response.ts` | the ported subsets are listed per spec below; the remaining cases are itemised in 未移植用例（非宿主行为 / 环境与测试机制） |

## Exported surface

`Plugin` (row), `Config`/`ConfigSchema`/`Hooks`, `Activation`/`ActivationKey`,
`Server` with `Initialize`, `Prompt`, `Query`, `Resume`, `Wait`, `GetWorkingDirectory`,
`SetWorkingDirectory`, `Shutdown`, `HandleRequest`; `NewServer(ctx, transport, Options)`;
`QueryCommand`, `QueryContent`, `QueryCommandImages`, `QueryActivity`, `SdkUserQuestionBridge`,
`ObserveRuntime`, `RuntimeObservation`, `RuntimeProcessEvent`, `Options`.

## True defects found while porting

- `initialize` accepted an explicitly empty `reasoningEffort` ("" is indistinguishable from absent
  after the typed decode) and `session/prompt` reported a JSON type error for a numeric `timeZone`
  instead of DSH's `session/prompt timeZone must be a string`; both are now validated on the raw
  members before decoding. `canonicalTimeZone` also trimmed whitespace, accepting `" UTC"` where
  DSH rejects a padded name.

## Deviations

1. **`AsyncLocalStorage<QueryActivity>` → a per-Session invocation slot.** DSH answers
   `ownsInvocation` from the async context of the call that appended the event. Go has no async-local
   scope, so the server keeps one slot per Session: `current` is true from before `commands.Execute`
   until it returns, and a newer native invocation for the same Session clears it. That is exact for
   the sequential case and for a nested `commands.Execute` started inside a handler (no new slot, so
   the outer completion identity survives via the `commandId ??=` rule). The parallel-sibling case the
   spec's `keeps another command's model input out of a suspended state-only invocation` exercises
   also matches, because the newer slot wins. Remaining difference: when two `commands.Execute` calls
   for one Session overlap, events appended by the *older* handler after the newer slot took over are
   credited to the newer invocation; DSH's async context would credit the older one. Not reachable
   through `session/query`, which awaits each command before replying.
2. **`initialize`'s `await ctx.get('loader')?.await()`.** The Go Loader mounts entries synchronously
   (`Plugin.Activate` returns before the row is active) and has no async settlement step, so there is
   nothing to join; `TestEndToEndCreatePromptEventsWaitShutdown` exercises the same ordering
   through a real context tree.
3. **`schedule/resolve-agent` listener is registered (2026-12-03).** `schedule` is ported and
   wired, so the handler is back: it waits for the handshake, rejects after shutdown, shares an
   in-flight open, and otherwise restores the persisted Session and marks it in
   `scheduledSessions` so `session/resume` adopts it instead of composing a second Agent.
   `schedule.AgentResolution`/`NewAgentResolution` were exported for the waterfall value (DSH's
   listener returns the Agent directly). Tests: `schedule_resolve_test.go` (restore + adopt, shutdown
   rejection, wait for initialization).
4. **`observeRuntime` covers what a Go launcher owns.** Node's SIGTERM/SIGINT/unhandledRejection
   listeners exist so the server can name the last event before teardown; Go's launcher (apps/cli /
   the SDK app bin) owns those signals, so the observer tracks the plugin fiber's
   unloading/disposed state and records `stdin closed` from the input stream. `uncaughtException` has
   no Go equivalent (a panic in a goroutine ends the process).
5. **DeepSeek fallback mount** uses `ctx.Plugin(&deepseekauth.Plugin{}, nil)` /
   `ctx.Plugin(&llmdeepseek.Plugin{}, nil)` instead of DSH's dynamic import; the failure path
   disposes the authentication service it mounted (same order: route first, then auth).
6. **`timeZone` canonicalization.** `util-time`'s `canonicalClientTimeZone` is not ported yet (not in
   this stage's scope), so `promptTimeZone` validates `UTC`/`Etc/UTC` and IANA `Area/Location` names
   with `time.LoadLocation` and rejects everything else with DSH's exact message. Sampling the process
   zone uses `time.Local`, which reports `Local`; an unset/unusable zone therefore records `Local`
   rather than DSH's `undefined`. Follow-up: switch to `util/time` once it lands.
7. **`AbortSignal.any` → `combinedSignal`** (lifetime + asker signal) in `support.go`, with an
   explicit stop function so approval questions leave no watcher behind.
8. **Config test hooks are Go fields, not config.** DSH's `JsonRpcConfig` carries `input`/`output`/
   `exit`/`processEvents` for tests; `Hooks` holds them in Go so the published schema stays exactly
   the two documented fields.
9. **`subagent/end` subscription** uses `scope.OnWithOptions(..., {Global: true})` because the event
   is dispatched with the subagent tree-root carrier; the payload type assertion matches
   `subagent.RunEndInfo` (DSH's `SubagentRunEndInfo`).

10. **Cancellation-notification ordering.** DSH awaits the waterfall listener's promise, so
    `user-question.cancelled` is delivered before `userQuestions.ask` rejects. The Go kernel's
    waterfall returns to the caller as soon as the dispatch signal is cancelled, so the bridge's
    abort listener may write the notification a moment after the rejection. Both orders are
    observable; `TestUserQuestionCancelsAnOutstandingHostRequest` waits for the notification instead
    of assuming the order.

## 未移植用例（非宿主行为 / 环境与测试机制，逐条）

本包的**宿主行为全部移植**；下表是 DSH spec 里没有逐条翻译的**用例**及原因（不是"宿主行为未移植"）。
`commands.spec.ts` 与 `query-activity.spec.ts` 已全量移植（见下方 2026-12-04 表），其余行的可观察结果
由本包或别的包的 Go 测试固定。

| DSH spec | 类别 | 原因 |
| --- | --- | --- |
| `tests/server.spec.ts` 中组合 compaction / plan / goal / permission 行的用例，`compact-parity.spec.ts`、`permission-parity.spec.ts`、`plan-parity.spec.ts`、`goal-parity.spec.ts` | 后续波次 | 这些用例断言的是**被组合的行**（`command-compact`、`plan-mode`、`command-goal`、`permission-presets`）的既有行为，各自包内有 Go 对照测试；`session/query` 一侧的转发已由 `commands_specs_test.go` 全量覆盖。 |
| `tests/built-scope-carrier.e2e.ts` | 环境（D13） | 需要已构建的 runtime 二进制；由 bundle/headless 的冒烟测试承担。 |
| `plugin-apply.spec.ts` 的 `waits for Loader-owned adapter registration before initialize` | 不可表达 | Go Loader 同步挂载条目（偏离 2），没有 settlement 后可等待的工作。 |
| `plugin-apply.spec.ts` 的 `reports the signal that preceded runtime shutdown to a pending session/wait` | 不可表达 | 需要跨越一个被中断回合仍驻留的子激活（见下方待定问题）；存活性文案本身由 `plugin_apply_test.go` 的 teardown 断言与 `Wait` 的活体检查覆盖。 |
| `plugin-apply.spec.ts` 的 `still disposes and exits once when the flush callback fails` | 偏离 10 | Go 的 `Flush` 把失败返回给调用方（插件丢弃），不发输出 `error` 事件；可观察契约（单次 root 释放、单次 exit 0）已断言。 |
| `plugin-apply.spec.ts` 的"第二次 shutdown 的竞态响应" | 不可表达 | Go 在第一次 shutdown 的完成内释放 root，第二帧来不及写出。 |
| `wait.spec.ts` 的 `finishes after interrupting a child ... with unclaimed steering`、`approval.spec.ts` 的两个 `bindSubagentActivation` 用例 | 不可表达（manager 内部） | 需要 DSH 放在 `tests/manager-internals.ts` 的夹具状态（idle 预绑定 Activation、中断回合后仍驻留的子 Agent）；Go 侧同一行为以真实 in-process 激活覆盖（见待定问题）。 |
| `shutdown.spec.ts` 的 `releases parked descendants at depth %s` 的 depth-2 形状与 `disposes roots after descendant drain fails` | 不可表达（manager 内部） | 需要 parked steering 与 `vi.spyOn(agents,'create')` / `vi.spyOn(subagents,'drainDescendants')`；depth-1 顺序在 `spec_more_test.go`，drain 失败的退出由 `plugin_apply_test.go` 覆盖。 |
| `query-activity.spec.ts` 的 `waits for goal reference input queued behind maintenance after clear` 的**一种时序** | 已知交替（B 类，属 `packages/goal/goal-round-driver`） | 若 goal-round-driver 在 clear 与 maintenance 释放之间做了一次 drive 并对已清空的 goal 预留/作废了轮次，排队的 objective 会被撤下（pre-step reject → 无 step 的 turn），DSH 夹具则会保留它。该交替下 `query_activity_specs_test.go` 跳过参考输入的轮次断言，只钉住 SDK 侧合同（clear 恰好一次 `completed`）；正常时序下按 DSH 全量断言（`aborted` + 图片进入请求）。修在 goal-round-driver 包，不在本包。 |

## Ported on 2026-12-04 (`commands_specs_test.go`, `query_activity_specs_test.go`)

| Spec file | Cases | Notes |
| --- | --- | --- |
| `commands.spec.ts` | 25 of 25 (67 instances) | wire-level whitespace, logged native success/error without a model turn, 24 malformed-content shapes rejected before Session creation, attachment refusal per raster type, named-image admission in both orders, 5 unsupported-content shapes, shutdown during image admission, EN/ZH aliases with lifecycle-before-resolution, renamed definitions through name+aliases, unrelated/renamed-permission fallbacks, unavailable execution, explicit permission input, plan delegation, 6 Unicode-separator rows, handler failure propagation, disposed-Agent rejection, in-flight cancellation on shutdown, session-creation gate for command and prompt, invalid query fields, no-registry fallback, exact prompt text preservation, mixed-block ordering, unimplemented-input fallback |
| `query-activity.spec.ts` | 21 of 21 (26 instances) | state-only results, command-admitted input, plan input during a paused-goal cancellation, a sibling command's input kept out of a suspended invocation, goal rounds and the round limit, completion-then-final-reply, 4 goal-end shapes, clear-vs-final-reply, persistence failure, observer release on shutdown, clear while the run waits, reference input behind maintenance, paused-then-resumed runs, other Sessions and failing operations, agent failure + disarm, host-cleared aborted goal, goal provider unload (goal query and unrelated plan activity), provider loss before the command response, loop disposal inside the handler (disposal and shutdown), disposal before the command identity |

**True defects found by these ports (2026-12-04):**

- **`QueryActivity` self-deadlock.** `NewQueryActivity`'s `ownsInvocation` closed over the observer's
  own mutex, but `onEvent` calls it with that mutex held, so the first `command/run` of any
  `session/query` deadlocked the command goroutine. No test reached the observer before this port.
  The callback is now a lock-free invocation slot (deviation 1).
- **Goal-service unload was never observed.** The optional-provider hook watched the *server's* context
  effect, which only unwinds at server teardown, so DSH's `ctx.inject(['goals'], …)` semantics were
  lost: a goal query whose provider unloaded waited forever. `subscribeOptionalGoalUnload` now uses
  `ctx.Inject` on the goals service and reports `goalUnavailable` when that fiber unloads
  (`TestQueryActivityEndsAGoalQueryWhenItsProviderUnloads`,
  `TestQueryActivityCorrelatesProviderLossBeforeTheCommandResponse`).
- **Nil goal service panic during unload.** The `goal/activation-changed` listener dereferenced the
  goals service while it was being torn down (kernel-isolated panic, event dropped). Guarded; DSH's
  `ctx.get('goals')?.get(agent)` shape.
- **A shutdown-released query could still report a completion.** Go's lifetime abort is asynchronous
  (`context.AfterFunc`), so an `agent/disposed` finish that lost the race emitted
  `session.query.completed` after shutdown. `finish` now closes silently when the lifetime is
  aborted, matching DSH's synchronous abort listener.

## Ported on 2026-12-04 (`spec_more_test.go`)

| Spec file | Cases | Notes |
| --- | --- | --- |
| `plugin-shape.spec.ts` | 2 of 2 | row name/inject/config schema, `startupWaitMs` default 0 and the three out-of-range rejections |
| `process-events.spec.ts` | 4 of 6 | empty record, `stdin closed` through the wrapped reader, the pre-teardown event kept while unloading, record survives disposal; the SIGTERM/`unhandledRejection`/`uncaughtExceptionMonitor` listeners are deviation 4 (Go's launcher owns them) |
| `shutdown.spec.ts` | 1 of 4 | depth-1 disposal order (root last) with an unrelated agent left live |

**True defect found by the process-events port:** the observer wrapped the input in its own
`endSniffer` but the plugin built the transport over the *original* reader, so nothing ever read
the wrapper and `stdin closed` was never recorded (DSH records it before teardown). `ObserveRuntime`
now exposes `Input()` and `packages/sdk/server/index.go` passes the wrapped reader to the transport
(`observedInput`); `TestProcessEventsRecordStdinCloseAndKeepThePreTeardownEvent` fails without it.

## Ported on 2026-12-03 (`resume_specs_test.go`, `wait_specs_test.go`, `approval_specs_test.go`, `plugin_apply_test.go`)

| Spec file | Cases | Notes |
| --- | --- | --- |
| `resume.spec.ts` | 17 of 18 | the persisted/explicit permissions pair, retry ordering, wire validation, subagent refusal, route/effort, the three reminder cases, non-main identity, interrupted-turn repair, goal-round rejection, missing history, pending-restoration sharing, shutdown join, no-persistence rejection |
| `wait.spec.ts` | 5 of 6 | unowned-descendant failure, later turn/start|turn/end failures (before/during), represented turn error, failed-turn prompt re-delivery, terminal-publication error |
| `approval.spec.ts` | 12 of 13 | audit pairs, capability delegation, invalid responses, client error/disconnect, correlation, settlement + late grant, unrelated agents (4 shapes), runtime descendants, creator-leaves routing, other-owner child, unauthorized- lookup field mapping, failed-lookup containment, disposed replacement, wire flag |
| `plugin-apply.spec.ts` | 7 of 11 | initialize over injected stdio, startup wait (hold/name/skip), prompt turn + notification framing, shutdown-before-exit-once, flush-failure teardown, bare-fiber dispose |

## Go-only test seams (replace vitest `vi.spyOn`)

All nil in production; tests in this package set them directly.

| Seam | Stands in for |
| --- | --- |
| `Server.snapshotOpenHook` | `vi.spyOn(ctx.sessionPersistence, 'open')` (count/gate the restore) |
| `Server.resumeAgentHook` | `vi.spyOn(ctx.agents, 'resume')` |
| `Server.waitForTreeWorkHook` | `vi.spyOn(ctx.subagents, 'waitForTreeWork')` |
| `Server.rootOfHook` | `vi.spyOn(ctx.subagents, 'rootOf')` |
| `Server.reminderEnteredHook` | the spec's ordering fact that `schedule/resolve-agent` already entered the listener |
| `setMcpSettlement` | DSH's duck-typed `{whenSettled}` MCP stub (Go's key is a concrete manager) |
| `Server.commandExecuteHook` | `vi.spyOn(ctx.commands, 'execute')` (catalog entry vanished after resolution; dispose before the identity is assigned) |
| `Server.sessionCreateHook` | the `vi.spyOn(ctx.agents, 'create')` wrapper that holds the creation window open across a shutdown |
| `Session.AddAppendVeto` (production API) | `vi.spyOn(session, 'append')` throwing for one event type |
| `runtimeObserver.Input()` (production API) | nothing in DSH — the observation's wrapped stream is what the transport consumes (the Go defect fixed on 2026-12-04) |

## True defects found while porting (2026-12-03)

- **Fail-open approval ownership.** `ownsAgent` reported every `rootOf` failure as "not owned", so the
  approval listener fell through to the next answerer; DSH rethrows anything but an explicit
  `UNAUTHORIZED` refusal, which fails closed. `ownsAgent` now returns the failure and the listener
  returns it before delegating (`TestApprovalDoesNotPassAFailedOwnershipLookup`).
- **Panic while holding the session map lock.** A lookup that reported no root made `ownsAgent`
  dereference a nil Agent with `s.mu` held (deadlock). Guarded.
- **`initialize` capability validation happened after the typed decode,** so `approvalRequests: "true"`
  surfaced as a JSON type error instead of DSH's `approvalRequests must be a boolean`
  (`TestApprovalRejectsAnInvalidWireCapabilityFlag`).

## Open question for the subagent owner

A local caller-delivery activation closes as soon as its (interrupted) turn ends, disposing the child
Agent; DSH keeps the interrupted child resident with its steering still queued. Until that matches,
DSH's `finishes after interrupting a child ... with unclaimed steering` state and the
`bindSubagentActivation` fixtures cannot be reproduced exactly.
