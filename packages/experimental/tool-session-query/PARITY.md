status: done

# PARITY — packages/experimental/tool-session-query

DSH: `packages/experimental/tool-session-query`（`@deepseek-ai/dsh-tool-session-query` v0.2.3-alpha.3），由可选 bundle
`@deepseek-ai/dsh-experimental-session-search` 插入（行 id `optional-tool-session-query`，与 `session-query-sqlite` 同处隔离 `sessionQuery` 的 group）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`Plugin`/`Apply`、`Config`/`ConfigSchema`、五个工具定义、prompt 段 `tool:session-query`）、`package.go`（Loader 行注册） |
| `src/input.ts` | `input.go`（参数 schema、查询规范化、会话/事件过滤编译、ISO 时间戳精确解析与相邻浮点边界） |
| `src/operations.ts` | `operations.go`（五个工具的执行流程、内部分页收集） |
| `src/presentation.ts` | `presentation.go`（模型文本渲染、generic presenter） |
| `src/service-boundary.ts` | `service_boundary.go`（取消优先、错误净化与日志、固定安全错误表） |
| `src/workspace-access.ts` | `workspace_access.go`（调用者、工作区授权、标题读取、非递归后代裁剪） |
| `tests/tool-session-query.spec.ts` | `harness_test.go`（FakeQuery/mount 夹具）、`registration_input_test.go`、`workspace_test.go`、`paging_test.go`、`rendering_test.go` |
| `tests/sqlite-integration.spec.ts` | `sqlite_integration_test.go`（真实 JSONL 持久化 + SQLite provider，2 例） |

Loader 行 `@deepseek-ai/dsh-tool-session-query` → `Plugin{}`（name `tool-session-query`，inject `tools, systemPrompt, sessionQuery, agents`）。
工具名（`session_search`、`session_event_search`、`session_trace`、`session_event_trace`、`session_event_read`）、参数
schema 与描述、执行模式（两个搜索独占、三个精确读并行）、超时、错误码与模型可见错误文本、结果文本、presenter 均与 DSH 一致。

## Deviations

1. **服务接口与测试接缝。** DSH 规格用 `vi.spyOn(ctx.sessionQuery, ...)` 替换方法；Go 的 `sessionQuery` 是具体类型
   `*SessionQueryEngine`，所以包内声明只读的 `queryService` 接口（引擎实现它），并在 `Plugin` 上留一个未导出的
   `wrap` 字段供测试装饰。生产路径（Loader 行、`Apply`）不设置它，行为不变。
2. **取消与信号。** DSH 用 `AbortSignal` 及 `signal.reason`；Go 用 `context.Context` 与 `context.Cause`。测试里
   "收到的就是调用者那个 signal" 的身份断言改为断言转发的取消原因（Go 工具管线会派生 context），可观察结果
   （错误码、文本、等待服务清理后才结束、不记日志）一致。
3. **错误检查的防御。** DSH 防御会抛异常的 getter/Proxy；Go 对应地以 `recover` 防御 `Error()`/`ErrorName()`/
   `Unwrap()`/`ErrorCode()` panic，失败时同样落到 `[unprintable session query failure]` 与通用失败。
4. **标题失败原因类型。** DSH 的 `rejected.reason` 可以是任意值（如字符串）；Go 的是 `error`，测试用 `errors.New`
   表达字符串原因，日志里同样包含原文。
5. **超时用例。** DSH 用 fake timers 推进 1234ms；Go 用 50ms 真实截止时间，断言相同（`TOOL_TIMEOUT`、
   `TimeoutReason{code, timeoutMs}`、清理结束前不结算、`Error: tool call timed out after 50ms`）。

## 未移植（非宿主行为）

- `rejects a normalized timestamp when the platform parser cannot produce a finite value`（A，JS 平台）：该用例 spy
  `Date.parse` 返回 NaN；Go 的时间戳由 `time.Date` 精确构造，不存在"平台解析器返回 NaN"的分支。
- `fails generic when inspecting ...` 中 `a hostile prototype trap`（Proxy `getPrototypeOf`）与 `a non-string code`
  （A，JS 专属对象模型）：Go 无 Proxy/原型与非字符串 code；其余五条以 panic 方法的 Go 错误类型对应移植。
  `retains a fixed safe typed failure ...` 与 `isolates an unprintable per-title failure ...` 的嵌套 Proxy 改为
  `Error()` panic 的 cause/reason 移植。
- `fails generic when internal warning logging throws`（A，JS 宿主）：用例 mock `ctx.logger.warn` 抛异常；Go 的
  cordis logger 不提供可替换为抛异常的 warn 实现（日志写入不会失败），`sanitizeError` 仍以 `recover` 保底返回通用失败。
