status: done

# PARITY — packages/goal/tool-goal

DSH: `packages/goal/tool-goal` (`@deepseek-ai/dsh-tool-goal` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (name `tool-goal`, inject `agents`, `goals`, `tools`, `systemPrompt`): registers
`get_goal`, `create_goal`, `update_goal` and the `tool:goal` prompt section (order `TOOL_GOAL`,
retirement notice). Config `blockedAfterConsecutiveRounds` (step 1, min 1, default 3). No service,
no Remote. The web-app profile disables the top-level row (`tool-goal: disabled: true`); presets
and the base bundle enable it.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Config`, `ConfigSchema`, `Apply`, `GoalToolValue`) |
| `src/authority.ts` | `authority.go` |
| `src/wrapup.ts` | `wrapup.go` (`RenderWrapupContext`) |
| `tests/tool-goal.spec.ts` | `tool_goal_test.go` (all cases) |

## Deviations

1. `ctx.agents.currentInitiator()` (AsyncLocalStorage) is `AgentRegistry.CurrentInitiator(exec.Signal)`:
   the initiator boundary travels in the call's context.
2. The goal service takes `maxGoalRounds` as `int64`; a model value that is not a safe integer is
   passed as `0`, which the service rejects with the same `GOAL_INVALID_MAX_ROUNDS` failure.
3. Direct `apply` is `Apply(ctx, Config)`; a nil `BlockedAfterConsecutiveRounds` is the default 3.
   Its validation failure is a plain error (DSH `TypeError`) with the same message.
4. Test harness: turns are opened by appending `turn/start` + `user/message` to the Session log
   directly (DSH routes them through a stub Inbox first; the logged events are the same).
   The Loader `unwrapExports` export-shape case has no Go form.
5. Result text is `JSON.stringify`-compatible (no HTML escaping).

## Audit 2026-12-03 (parity re-check)

All 22 `tool-goal.spec.ts` cases except the Go-less Loader export-shape assertion have Go tests.
`authority.go` was re-diffed against `authority.ts`: the live-agent + running-status + current
initiator gate, the open-turn event cut, the `origin === 'subagent'` exclusion of direct-human
authority, and the exact goal-round match (`goalId` + `revision` + `roundsStarted`) are equivalent.
No divergence found; no code changed.
