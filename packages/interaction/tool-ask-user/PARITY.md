status: done

# PARITY — packages/interaction/tool-ask-user

DSH: `packages/interaction/tool-ask-user` (`@deepseek-ai/dsh-tool-ask-user` v0.2.3-alpha.3). Loader
row → `&Plugin{}` (name `tool-ask-user`, inject `tools`, `userQuestions`): registers
`ask_user_question`, the blocking legacy definition (`mode: legacy`, default) or the timed one
(`mode: timed`, `timeout` default 120 s, `-1` = indefinite). No service, no Remote.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Config`, `ConfigSchema`, `Apply`, legacy tool) |
| `src/timed.ts` | `timed.go` (timed tool, `SkippedAnswerGuidance`) |
| `tests/tool-ask-user.spec.ts` | `tool_ask_user_test.go` (all cases) |

## Deviations

1. `apply(ctx, config)` called directly is `Apply(ctx, Config)`; `Config.Timeout` is `*float64`
   (nil = the 120 s default) and `Mode` `""` means legacy.
2. `executeToolFixture` (dsh-tool-testkit) is a local helper driving the real
   `ToolExecutionPipeline` (Prepare → Dispatch → Complete).
3. Fake timers: the unclaimed-question case waits the real 1 s deadline.
4. The abort-signal case asserts that the request signal follows the caller's cancellation (the
   pipeline hands the body a fused context, not the caller's object, so identity is not comparable).
5. Result text is `JSON.stringify`-compatible (no HTML escaping).

## Audit 2026-12-03 (parity re-check)

Every `tool-ask-user.spec.ts` case has a Go counterpart (21 spec cases → 22 Go tests including the
extra invalid-row-config activation case). The re-check confirmed behavioral equivalence for the
question/option projection (`multiSelect`, recommended-label passthrough, custom answers), the
caller-signal propagation into the request, the timed `ASK_PENDING` path and the
`DELEGATED_CALLER` rejection; no divergence was found and no code changed.
`stringify` carries an identity replacer for U+2028/U+2029, matching `JSON.stringify`, which leaves
both characters literal.
