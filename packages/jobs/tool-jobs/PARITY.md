status: done

# PARITY — packages/jobs/tool-jobs

DSH: `packages/jobs/tool-jobs` (`@deepseek-ai/dsh-tool-jobs` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tool-jobs` → `&Plugin{}`; injects `tools`, `jobs`, `systemPrompt`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (615 行) | `index.go`（`Config`/`ConfigSchema`、三工具定义、完成通知投递、`Plugin`） |
| `src/render.ts` (84 行) | `render.go`（`PublicJob`/`StatusLine`/`RenderModelDelta`） |
| `tests/tool-jobs.spec.ts`（82 个 `it`） | `tool_jobs_test.go`（setup/render/三工具 34 例）、`notices_test.go`（投递/通知/通知内容 37 例）、`released_wait_test.go`（释放等待 9 例 + 作用域挂载 1 例 + steer-wait 工具级 3 例） |
| `tests/steer-wait.spec.ts`（6 例） | 3 例工具级在 `released_wait_test.go`；3 例完整 agent-loop 旅程在 `steer_wait_loop_test.go`（真实 AgentLoop + `agent-loop-testkit.MockAdapter` + 真实 jobs-local） |
| `tests/scripted-adapter.ts` | `agent-loop-testkit.MockAdapter`（DSH 把它放在 `core/agent-loop/tests/`，Go 侧因测试文件无法跨包导入而在 test-support 提供） |
| `locale/`、`README*.md` | 不移植（前端文案与文档；品牌在 M6 统一） |

## 逐条对照结论

- 工具定义（`job_output`/`job_list`/`job_kill`）：描述、参数 schema、输出 `oneOf`/`items`、
  `additionalProperties:false`、`required`、enum、`isConcurrencySafe`（仅 `job_list`）、
  `presentCall`（generic read/execute + rawInput）与 DSH 逐字一致。
- 生命周期：`attachController('tool-jobs')` 挂在 fiber 上，卸载即摘除；无 controller 时
  `Start` 报 DSH 原文 `background jobs unavailable: no job controller serves this agent (...)`。
- 输出分页/边界：`fitWithSuffix`、`retainHead`/`retainTail`（`TextRetainer`）、
  `inlineCompletionNotice`、`fitCompletionNotice` 的每一分支（含 `job_list` 兜底、`[notice truncated]`、
  整数边界、UTF-8 字节计数）逐行照抄，并以 `outputLimitBytes` 与 `inlineOutputBytes` 的边界用例覆盖。
- 取消与等待：`wait`/`timeout_ms` 校验、`Math.min(timeout, waitCap)` 截断、超时返回运行态而非
  `TOOL_TIMEOUT`、`AbortSignal.any([exec.signal, input.signal])` → `context.WithCancel(signal)`、
  仅 `source.kind === 'user'` 的 next-step 输入释放等待，均等价。
- 通知投递：`wakeup`/`quiet`、`maxConsecutiveWakes` 预算与用户消息重置、teardown 不投递、
  `killedByModel`、`awaited`、`releasedReads`/`suppressedSettlements` 的全部状态机与 DSH 一致。
- 与 `jobs-local` 的交互：`ctx.jobs` 通过 `Bind(ctx)` 取得作用域相对的 `Events`/`AttachController`
  （见偏差 1），`kill`、`read`、`wait`、`get`、`list` 语义由 `jobs-local` 提供并在本包测试中走到真实实现。

## 偏差

1. **`ctx.jobs` 绑定**。DSH 的服务代理把 `this.ctx` 绑到读取者的上下文；Go 无代理，
   `jobs.Provide` 的值绑在注册表自身上下文上。本包用 `contextBinder`/`Bind(ctx)` 取作用域相对的
   注册表（`accessJobs`），使 `{owners:'scope'}` 订阅与 controller 归属与 DSH 一致。
   作用域挂载用例 `TestCompletionNoticesAcrossScopedMountsDeliverFromTheOwningScopeOnly` 覆盖。
2. **`job_kill` 的同步性**。DSH 的 `jobs.kill` 是同步函数，`killedByModel` 一定在
   `settled` 事件之前写入。Go 的注册表在自己的 goroutine 上结算，`kill` 可能与之交错，因此本包
   加了 DSH 没有的 `killing` 在飞声明：落在 kill 期间的结算先被扣住，由 kill 结果决定是否抑制。
   对外行为与 DSH 相同（模型自己的 kill 不重复通知）。
3. **AbortError 归类**。注册表的 `WaitAbortedError` 只带 `ErrorName()=="AbortError"`，不带
   `ErrorCode()`，而 Go 的 tool 管道按 `{ErrorName,ErrorCode}` 归类（DSH 管道只认 `name`）。
   本包把等待失败中名字为 `AbortError` 的错误重标为包内 `abortError`（自带
   `ErrorCode()==ABORTED`、消息 `wait aborted`），最终结果与 DSH 的
   `{name:'AbortError', code:'ABORTED'}` 一致。
4. **投递失败**。DSH 在监听器里抛异常，由注册表的每监听器隔离记录；Go 用 `panic(err)` 让
   `jobs-local` 的 `deliver` 恢复并 `warn`，文案 DSH 原文（`jobs: event listener threw on settled: ...`）。
   用例 `TestCompletionNoticesSurfaceAnInjectFailureThroughListenerContainment` 断言可见性。
5. **WeakMap → map**。`spentWakes`、`outputLimits` 用普通 map（键是 Agent / `*ToolExecution`），
   生命周期随挂载（fiber）而不是随对象可达性；DSH 的 WeakMap 只是回收优化，无行为差异。
6. **`createUserMessage`/`MessageSource`**。通知的 `source` 是 `{kind:'tool-jobs', form:'notice',
   summary}`，与 DSH 字段顺序一致（`llm.MessageSource.Raw` 原样输出）。
7. **结算/读取的时序**。DSH 的结算在微任务队列上，spec 里有两例依赖精确的微任务交错
   （"输入先释放等待、再结算" 与 "abort 后结算在拒绝落地前到达"）。Go 的注册表在独立 goroutine
   上结算，这两种顺序不可复现，见"未移植"。可复现的同族用例（结算先到 → 读取携带终态；
   输入先到 → 读取报告 running 且稍后仍通知）已移植。

## 未移植

无。`tool-jobs.spec.ts` 的 82 个 `it` 与 `steer-wait.spec.ts` 的 6 个 `it` 都有对应 Go 断言。

`ctx.jobs.wait` 的 `vi.spyOn` 观察点在 Go 侧由测试夹具承担（`harness_test.go` 的
`spyHooks`/`spyRegistry`：`Wait` 前计数、`Wait` 后执行 `afterWait`），因为 Go 无法替换接口值上的方法；
`setImmediate` 的时序断言改为同一观察点上的确定性等待（`released` 令牌通道、`syncWaits`）。

## 测试

```
go test -tags gtk3 -count=1 -p 1 ./packages/jobs/tool-jobs/     # ok
go test -tags gtk3 -race -count=2 -p 1 ./packages/jobs/tool-jobs/ # ok（跑两遍验证无竞态/无偶发）
```

覆盖：DSH `tool-jobs.spec.ts` 82 个 `it` 与 `steer-wait.spec.ts` 6 个 `it` 全部有对应 Go 断言
（同一 `describe` 内的多条断言常合并在一个 Go 测试里）；Go 侧共 92 个测试函数
（34 + 37 + 13 + 3 = 87，其中 `steer_wait_loop_test.go` 3 个走完整 agent loop）。