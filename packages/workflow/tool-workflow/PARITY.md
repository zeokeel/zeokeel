status: done

# PARITY — packages/workflow/tool-workflow

DSH: `packages/workflow/tool-workflow` (`@deepseek-ai/dsh-tool-workflow` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (name `tool-workflow`, inject `tools`, `workflowEngine`, `systemPrompt`): registers the
model-facing `workflow` tool and the `tool:workflow` prompt section (order `TOOL_WORKFLOW`,
retirement notice). Config `toolName` (`workflow`), `maxResultChars` (50000),
`enableRunInBackground` (true). Foreground calls await the run and always dispose it;
`run_in_background: true` registers the run as an owned `ctx.jobs` job (`kind: workflow`) and
returns its id. Durable record events `tool-workflow/run-start|agent-start|agent-end|run-end`
are appended to the calling parent Session.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Config`, tool definition, execute, background starter, `RenderResult`, `StopReasonError`, `JobOutcomeOf`, recorder) |
| `src/record.ts` | `record.go` (`CreateWorkflowRecordMirror`, job-ring progress taps) |
| `src/types.ts` | `types.go` (the four record payloads, `Event*` names, `KindWorkflow`) |
| `tests/tool-workflow.spec.ts` | `index_test.go` |

## Deviations

1. `[Service.init]`-free `apply(ctx, config)` is `Plugin.Activate`. The prompt section and the tool
   are registered on the plugin's fiber, so HMR/dispose unwinds both.
2. `ctx.jobs.start({... run: (job) => hooks})` is `jobs.JobRegistry.Start(jobs.JobSpec{Run: ...})`;
   the starter returns `jobs.JobHooks{Cancel, Done}` instead of `{cancel, done}`. The settled
   outcome is produced by one goroutine that disposes, stops the mirror, closes the record, and
   then computes `JobOutcomeOf`.
3. `exec.signal` is snapshotted once at the top of `execute`: the tools pipeline restores
   `exec.Signal` when the body returns, so the abort bridge must not read it afterwards (a race
   the Go pipeline exposes and JS promises do not).
4. `AbortSignal.throwIfAborted()` is `context.Cause(signal)`.
5. `JSON.stringify(value, null, 2)` is `encoding/json` with `SetEscapeHTML(false)` and two-space
   indentation, so the rendered text matches DSH's (DSH's `JSON.stringify` does not escape
   `<`/`>`/`&`); `maxResultChars` counts UTF-16 code units like JS `String.length`.
6. The agent-start record omits `phase` when it is empty (`omitempty`): DSH can distinguish
   `phase: ''` from an absent phase, Go's `WorkflowAgentInfo.Phase` cannot.
7. Presentation uses `tools.GenericCallView`/`GenericResultView` (card `generic`), matching DSH's
   `{ card: 'generic', title, rawInput }`.
8. `WorkflowRun.result` (a promise) is `Result()`, blocking; `dispose()` is `Dispose() error`.
   The run is disposed before the record closes, in DSH's `finally` order
   (dispose → run-end → abandon).
9. Test harness: a stub engine (like DSH's `StubEngine`) plus the real jobs registry,
   `tool-jobs` controller and a production Agent; tool calls go through
   `tooltestkit.ExecuteToolFixture` (the real tools pipeline).

## 未移植

（空）

## 未移植（非宿主行为）

- `tests/tool-workflow.spec.ts` 的 namespace export-shape 用例（`has the namespace-plugin export
  shape (no stray default)`）：Go 没有 default 导出，无对应断言。
- `describe('composition with the sandboxed PTC workflow engine')` 的两条用例（脚本停在无人拥有的
  promise 上被 abort 释放、以及背景 run 走真实 PTC 引擎）：这两条属于 `workflow-ptc` 的端到端，
  已在 `packages/workflow/workflow-ptc/node_e2e_test.go` 覆盖（真实 Node，环境不满足时按 D9 跳过）。
- 依赖 `vi.spyOn`/`Promise.withResolvers` 的精确交错用例（dispose barrier 等）：Go 侧以
  `stubRun.dispose` 的 barrier 通道与 goroutine 顺序覆盖了同样的前置/后置断言。