status: done

# PARITY — packages/plan/plan-mode

DSH: `packages/plan/plan-mode` (`@deepseek-ai/dsh-plan-mode`). Loader row → `&Plugin{}` (name
`planMode`, inject `tools`, `systemPrompt`, `sessionProjections`, `agents`; `commands` through a
nested `ctx.inject`; `userQuestions` is not declared — `exit_plan_mode` looks it up per call, as
DSH's `ctx.get('userQuestions')`). Provides `planMode` (`*PlanModeController`: `Get`, `Set`), the
`plan` projection (version 5, wire view `{active,pending}`), the `plan:policy` / `plan:status`
prompt sections, the `/plan` command, and the `exit_plan_mode` tool (offered per agent once it
has entered plan mode). Config `{ section }` (string, non-empty, no other keys).

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` |
| `src/error.ts` | `error.go` (`PlanModeError`, codes) |
| `src/index.ts` | `index.go` (`ResolveConfig`, `ApplyPlanEvent`, `ProjectionDefinition`, controller, `Plugin`) |
| `src/client.ts` | — (no Go client bundle) |
| `tests/plan-mode.spec.ts` | `plan_mode_test.go` |
| `tests/projection.spec.ts` | `plan_mode_test.go` |
| `tests/initialization.spec.ts` | partially (see deviation 1) |
| `tests/integration.spec.ts` | `integration_test.go` (the `plan mode through the agent loop` suite: 6 cases) and `preset_integration_test.go` (the `plan mode in agent presets` suite: 2 cases through the real creation path) |

## Deviations

1. The projection registers before the prompt sections, so the DSH "section requested before the
   projection exists" path (`PLAN_STATE_UNAVAILABLE`) cannot arise; the code is kept exported.
2. DSH has no Schemastery `Config`; `ResolveConfig` validates by hand with the DSH messages, and
   the plugin exposes no `ConfigSchema`.
3. Pending between-turn intents live in a `map[*session.Session]intent` cleared on agent dispose
   (DSH uses a `WeakMap`); `OnDisposed` also `Forget`s the agent in the exit-tool registry.
4. `agent-preset/selected` is matched by a local event-name constant: no dependency on
   `preset/agent-preset-registry`.
5. Narration / user-message sources are emitted as raw JSON to keep DSH key order.
6. **Agent presets.** The preset suite composes the shipped shape: a Loader builtin named `planMode`
   (`loader.builtins.planMode = PlanModeController`), two preset definitions whose `cordis:group` row
   carries `isolate: {planMode: true}`, and Agents created through `agents.create({setup})` where the
   setup calls `agentPresets.mount(agentCtx, preset)` — the real creation path, not an agenttest stub.
   The kernel drops a listener when its isolation map differs from the dispatching context's, which
   Cordis does not do; `packages/core/scope.BridgeOptions` registers the typed event helpers with the
   kernel's Global flag and applies DSH's carrier admission in the callback, so preset-scoped plugins
   receive host events exactly as in DSH (see `packages/core/scope/PARITY.md` 偏差 2).

## Not ported

None. The two `plan mode in agent presets` cases now run in `preset_integration_test.go`.

## Ported since the agent-loop landed

`integration.spec.ts`'s `plan mode through the agent loop` suite is ported in full to
`integration_test.go`, driven by the real `agentLoop` + `agent-loop-testkit.MockAdapter` +
`tool-testkit` fixtures: the pre-turn `Set` making the FIRST header plan-shaped (with the guidance-only
constraint and the exit tool), a between-turn flip appending the section + status and switching the
header reason `initial`→`change`, a mode flip at error settlement waiting until the step after a
same-step retry (`agent/request-error` → `retry`), a rejected `agent/pre-step` leaving a queued switch
pending, introduce-policy-once + status-only cycles, and the dismissed plan review ending the turn with
no second model request.

## Audit 2026-12-03 (parity re-check)

`index.go` was re-diffed against `index.ts` for the state machine the task calls out: the `plan`
projection fold (`command/run` → running intent, `command/done` → wanted only on success when it
differs from the committed mode, `plan/mode` → active + entered, wanted cleared), the wire view
(`pending = wanted !== active`), the between-turns immediate commit, the pre-step flush ordering,
`exit_plan_mode` admission (`loggedActive`, heading requirement, `userQuestions` looked up per call,
`ASK_CANCELLED` → conclude turn, `PLAN_REVIEW_INTERRUPTED`, approve/keep-planning outcomes and the
silent pending intent), and the per-agent exit-tool disclosure are equivalent. No divergence found;
no code changed. Remaining gaps were the ones listed under "Not ported" (agent-loop, PTC review and
preset-registry integration cases); the preset-registry pair is now ported, and the agent-loop suite
already ran.
