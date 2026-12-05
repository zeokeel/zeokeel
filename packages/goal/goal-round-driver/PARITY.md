status: done

# PARITY — packages/goal/goal-round-driver

DSH: `packages/goal/goal-round-driver` (`@deepseek-ai/dsh-goal-round-driver` v0.2.3-alpha.3). Loader
row → `&Plugin{}` (name `goal-round-driver`, inject `agents`, `goals`, `sessions`; `subagents`
read opportunistically as DSH's `ctx.get('subagents')`). No service, no Remote, no configuration.
It drives automatic same-session goal rounds and fences every reserved round against stale
revisions, competing prompts, aborts, and teardown.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `driver`, listeners, `drive`, `requestDrive`, `validReservation`, `preStep`, `close`) |
| `src/prompt.ts` | `prompt.go` (`RenderGoalRoundPrompt`) |
| `tests/goal-round-driver.spec.ts` | `index_test.go` |

## Deviations

1. **Initiator detection** (the one substantive deviation). DSH decides "host-initiated pause"
   with `ctx.agents.currentInitiator() !== agent` (AsyncLocalStorage). Go has no ambient
   context, and `goal/changed` is an emit with no listener context, so the driver cannot read
   the pausing goroutine's initiator. The Go driver instead treats a pause as model-initiated
   when it arrives inside a `tools/execute` wrapper for that exact Agent (registered here): an
   `update_goal` pause always runs inside the tool dispatch, while a host pause from the gateway
   never does. Consequence: a host pause that arrives *during* one of the Agent's own tool
   executions is treated as model-initiated and does not abort the turn (the durable pause still
   applies). Everything else matches DSH: a model-initiated pause finishes its own turn.
2. `agent.inbox.nextStep` / `nextTurn` (properties) are `Inbox().NextStep()` / `NextTurn()`;
   `inbox.remove(id)` returns `(bool, error)` and a `false` result is ignored as DSH ignores the
   return value.
3. `isDeepStrictEqual(content, attempt.content)` is canonical-JSON equality over
   `[]llm.ContentBlock` (`contentEqual`).
4. `ctx.fiber.state === ACTIVE` is `ctx.Fiber().State() == cordis.Active`; the driver's coalescing
   promise is a goroutine guarded by `requested`/`running` under one mutex, and teardown waits on
   a `sync.WaitGroup` instead of joining promises.
5. `agent.cancel({kind}, {keepInbox})` is `Cancel(session.AgentCancelCause{Kind}, *CancelOptions)`;
   cancellation causes are the session package's `AgentCancelCause` (DSH's shape).
6. The goal-round message source is `llm.MessageSource{Kind: "goal", Raw: <goal.GoalMessageSource>}`
   because `llm` keeps producer-owned source kinds in `Raw`; the wire object
   (`{kind, goalId, revision, round}`) and the `round > 0` predicate match DSH.
7. `subagents.waitForTreeWork(agent)` races the plugin's unload channel exactly as DSH races
   `unloading.promise`.

## 未移植

（空）

## 未移植（非宿主行为）

- `tests/goal-round-driver.spec.ts` 中用 `vi.waitFor`/`AbortController` 精确切断某个 await 的
  4 个交错用例（"disposes while awaiting the checkpoint"、"cancels a claimed round" 等）：Go 侧
  对应语义由 `drive` 的 checkpoint 重检、`validReservation` 的 claimed 校验、`close()` 的
  cancel+whenIdle 覆盖，并有 host pause / max-tokens / load-over-live-agent 用例。
- `request/header` 的 `initial|series` 断言属于 agent-loop 的 model-request 记账，不在本包范围。
- `test-support/llm-mock-server` 级别的请求序列化断言：本包不接触适配器。