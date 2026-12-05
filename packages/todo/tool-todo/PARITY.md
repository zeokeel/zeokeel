status: done

# PARITY — packages/todo/tool-todo

DSH: `packages/todo/tool-todo` (`@deepseek-ai/dsh-tool-todo`). Loader row → `&Plugin{}` (name
`tool-todo`, inject `tools`, `sessionProjections`): registers `todo_write`, the `todos` projection
unit (version 2, wire view, excluded from summaries) and, when `reminder.enabled`, the host-only
`todoReminder` unit (version 1) plus the outermost `agent/pre-step` reminder listener.

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` |
| `src/index.ts` | `index.go` (`Config`, `ConfigSchema`, `Projection`, `DefineTodoWrite`, `Plugin`) |
| `src/reminder.ts` | `reminder.go` (`renderReminder`, `installTodoReminder`) |
| `src/client.ts` | — (no Go client bundle) |
| `tests/tool-todo.spec.ts` | `tool_todo_test.go` |
| `tests/projection.spec.ts` | `tool_todo_test.go` |
| `tests/loader-composition.spec.ts` | `tool_todo_test.go` (`TestLoaderComposition`, `TestLoaderRejectsInvalidConfig`: the real `third_party/loader` mounts the same row with the same configs; the description/acceptance faces, the rejection code, the absent `todo/write`, the reminder activation and the two load-time config failures are all asserted) |
| `tests/todo-reminder.spec.ts` | `tool_todo_test.go` (projection/pre-step cases) |
| `tests/integration.spec.ts` | `loop_test.go` (both cases, through the real agent loop) |

## Deviations

1. String trimming and lengths follow JS semantics (`trimJS`, UTF-16 `length` via
   `sessionformat.UTF16Length`); quoting uses `sessionformat.Stringify` (`JSON.stringify`).
2. The `todos` state is `*[]TodoItem` (nil = `null`); Apply returns the same pointer for
   irrelevant events (identity semantics).
3. The reminder source is emitted as raw JSON so its key order matches DSH byte-for-byte.
4. Config integer fields decode as float64 (Schemastery numbers) and are clamped to
   `Number.MAX_SAFE_INTEGER` before conversion.

## Not ported

无。原先两条都不属于未移植的宿主行为：`tests/loader-composition.spec.ts` 的
`cordis.yml` 文件形态，Go 用真实的 `third_party/loader`（`cordisloader.Start` +
`Mount(entries)`）挂同一行、同一配置，五个用例的断言（描述两个方向、
`ToolArgsError`/`INVALID_ARGS`、被拒后不落 `todo/write`、提醒激活、缺字段/非布尔/
零间隔的装载失败）与 DSH 一一对应（仓库里其他包同样用"按行 Mount"代替 YAML 文件，
见 `tool-bash-persistent` 等）；Loader `unwrapExports` 的命名空间形状断言是 Cordis
ESM 装载细节，Go 无对应物（`registry.Register` 直接给行名，`Inject`/`ConfigSchema`
是 Go 接口），见下节。

## Ported since the agent-loop landed

`loop_test.go` drives the real `agentLoop` (`packages/test-support/agent-loop-testkit`) with the
scripted `MockAdapter` and `tool-testkit`'s content fixtures, closing the previously unported
loop-driven cases:

- `tests/integration.spec.ts` — both cases: `todo_write` through the loop lands a `tool/call`, a
  non-error `tool/result` and the `todo/write` snapshot; a second `todo_write` replaces the list
  (last-write-wins on the log).
- `tests/todo-reminder.spec.ts` — `injects the current list after the configured number of assistant
  messages` (reminder content, exact `todo-reminder` source shape, and "the first three requests have
  no reminder, the fourth does"), `uses each injected reminder as the next cadence anchor`, `resets on
  a Todo write and stops once the replacement list is complete`.

The remaining reminder cases keep their seam-level Go tests (`TestReminder*`), which assert the
pre-step decision and projection state directly.

## Audit 2026-12-03 (parity re-check)

`reminder.go` was re-diffed against `reminder.ts`: the projection fold (write resets the anchor, a
reminder snapshot resets it, assistant messages count only while unfinished work exists), the
64-step default cadence, the outermost pre-step injection, and all four excerpt boundary cases plus
the minimum-cap case are equivalent and covered by `TestReminderExcerpts` /
`TestReminderReconstructsDefaultCadence`. No divergence found; no code changed.

## 未移植（非宿主行为）

- Loader `unwrapExports` 的命名空间形状断言（Cordis ESM 装载细节，Go 无对应物）。
- TypeScript 类型断言（`InferArgs` 等）：Go 用泛型承担，运行期无对应物。
