status: done

# PARITY — packages/experimental/hook-protocol

DSH: `packages/experimental/hook-protocol` (`@deepseek-ai/dsh-hook-protocol` v0.2.3-alpha.3).
纯库包（无 `src/index.ts` 插件导出）：**不注册任何 Loader 行、不提供 ctx 服务、无 Remote 方法**，只有
`PackageName = "@deepseek-ai/dsh-hook-protocol"`。会话事件 `hook/invoked`、`hook/result`（log-only）。

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` |
| `src/matcher.ts` | `matcher.go` |
| `src/codec.ts` | `codec.go` |
| `src/merge.ts` | `merge.go` |
| `src/errors.ts` | `errors.go` |
| `src/events.ts` | `events.go` |
| `src/runner.ts` | `runner.go` |
| `src/detached.ts` | `detached.go` |
| `src/index.ts`（仅 re-export barrel） | `index.go`（导出面映射，Go 无 re-export 层） |
| — | `package.go`（`PackageName`；纯库包不注册） |
| `tests/matcher.spec.ts` | `matcher_test.go` |
| `tests/codec.spec.ts` | `codec_test.go` |
| `tests/merge.spec.ts` | `merge_test.go` |
| `tests/events.spec.ts` | `events_test.go` |
| `tests/runner.spec.ts` | `runner_test.go` |
| `tests/detached.spec.ts` | `detached_test.go` |
| `README*`, `README.i18n.yaml`, `package.json`, `tsconfig.json` | —（包元数据/文档，无宿主行为） |

## API

| DSH | Go |
| --- | --- |
| `HookDialect`（`'claude-code'｜'codex'`） | `HookDialect = string`；`HookDialectClaudeCode` / `HookDialectCodex` |
| `MatcherMode`（同两值） | `MatcherMode = string`；`MatcherModeClaudeCode` / `MatcherModeCodex` |
| `CommandHook`、`MatcherGroup` | 同名类型；`Matcher` 为 `*string`（`nil` = DSH `undefined`） |
| `HookOutput`（含可选 `decision`） | `HookOutput`；`Decision` 为 `string`，`""` = DSH `undefined`；`Continue`/`StopReason`/`ExitCode` 用指针表示"缺失" |
| `matcherDiagnostic(matcher, mode)` | `MatcherDiagnostic(matcher *string, mode) string`（`""` = 通过） |
| `matchesMatcher(matcher, query, mode)` | `MatchesMatcher(...) bool` |
| `selectHookGroups(groups, query, mode)` | `SelectHookGroups(...) []MatcherGroup` |
| `parseHookOutput(exitCode, stdout, stderr, expected?)` | `ParseHookOutput(exitCode *int, stdout, stderr string, expectedEventName *string) HookOutput` |
| `mergeHookOutputs(outputs)` | `MergeHookOutputs([]HookOutput) MergedHookOutcome`（`Reason`/`StopReason` 指针；`AdditionalContext`/`SystemMessages` 恒为非 nil 切片） |
| `HOOK_ERROR_NAME` / `HOOK_DENIED` / `HOOK_BLOCKED` | `HookErrorName` / `HookDenied` / `HookBlocked`（值逐字相同） |
| `DEFAULT_HOOK_TIMEOUT_MS`（600000） | `DefaultHookTimeoutMS` |
| `runHook(bash, hook, options, now)` | `RunHook(bash HookShell, hook CommandHook, options RunHookOptions, now func() float64) RunHookResult`；`HookShell` = `Pick<ShellExecutor,'resolve'|'execute'>` |
| `summarizeStderr(stderr, maxChars)` | `SummarizeStderr(stderr string, maxChars int) *string` |
| `DEFAULT_STDERR_SUMMARY_MAX_CHARS`（500） | `DefaultStderrSummaryMaxChars` |
| `appendHookInvoked(session, invocation)` | `AppendHookInvoked(*session.Session, HookInvocation) error` |
| `appendHookResult(session, record)` | `AppendHookResult(*session.Session, HookResultRecord) error` |
| `createDetachedRuns()` / `DetachedRuns` | `CreateDetachedRuns() DetachedRuns`；`Signal() context.Context`、`Track(func() error)`、`Drain()` |

事件数据逐字对齐（字段顺序即 DSH 字面量顺序，用 `session-format` 的有序对象 `sf.NewObject` 写盘）：

- `hook/invoked`：`{turn, point, dialect, handlerId, matcher?}`（`matcher` 缺失时不写该键）
- `hook/result`：`{turn, point, handlerId, decision, exitCode?, stderrSummary?, durationMs}`

## 偏差

- `AbortSignal` → `context.Context`：`ParseHookOutput`/`RunHook` 的取消语义用 `context.Cause`；`RunHook`
  把 `Signal` 原样传给 `ShellExecRequest`，由执行器在取消时杀进程组。`DetachedRuns.Signal()` 返回
  `context.Context`，`Drain()` 用 `context.CancelCause` 取消，cause 为 `ErrHookBridgeDisposed`
  （文案 `hook bridge disposed` 与 DSH 相同）。用户可见后果：取消仍然是协作式的，调用方必须把该
  context 传给 `RunHook`；不传时进程不会被杀。
- `DetachedRuns.track(run: Promise)` → `Track(run func() error)`：Go 没有可 await 的 Promise 句柄，
  改为接受一段同步函数并在自己的 goroutine 里跑完；结算记账吸收其错误（与 DSH 的 `.then(settled, settled)`
  等价），失败处理仍由调用方的 handler 负责。`Drain()` 是同步阻塞调用（DSH 返回 Promise）。
  用户可见后果：`drain()` 的返回值不再可 await，桥接包把 `Drain` 作为 effect cleanup 注册即可。
- `runHook` 的 `now` 返回毫秒数（`func() float64`），`durationMs` 为 `float64`；与 DSH 的时钟形参一一对应。
- `agent.AgentSession` 化：`HookInvocation.Turn` / `HookResultRecord.Turn` / `DurationMs` 为 `float64`
  （JSON 数字形状），与 DSH 的 `number` 一致；Go 字面量 `1`、`5` 可直接赋值。
- 正则：`new RegExp(pattern)` → Go `regexp`（RE2）。**RE2 不支持后向引用与 lookaround**，配置里写这类
  matcher 时 DSH 运行、Go 判为非法（`MatcherDiagnostic` 返回诊断，运行时按非匹配处理）。charset
  `^[A-Za-z0-9_|]+$` 与 pipe 拆分的字面量语义完全一致（逐条用例固定）。
- JavaScript 的 `undefined`：`HookOutput` 的可选值用 `*bool`/`*int`/`*string` 表示"缺失"，`Decision`/
  `Reason`/`HookEventName`/`AdditionalContext`/`SystemMessage` 用 `""` 表示"缺失"（这些字段没有合法的
  空字符串取值，行为等价）。`MatcherGroup.Matcher` 用 `*string` 区分 `undefined` 与 `""`。
- `stderrSummary` 的截断按 **UTF-16 码元**计数（`str.slice` 语义），与 DSH 一致；Go 的 `len(string)`
  是字节数，故显式换算。
- 会话事件写入返回 `error`（DSH 的 `session.append` 同步抛）。调用点在 `AppendHookResult` 内不吞错。
- `mergeHookOutputs` 的 `additionalContext`/`systemMessages` 恒返回非 nil 空切片，与 DSH 的 `[]` 一致。

## 未移植（非宿主行为）

- `src/index.ts` 的 `export type`/`export {}` barrel：Go 包内符号直接导出，无需 re-export 层（`index.go`
  记录映射）。
- `README*`、`README.i18n.yaml`、`package.json`、`tsconfig.json`：文档与构建元数据。

## 未移植

无。DSH 的 6 个 spec 文件全部逐条移植（`tests/matcher.spec.ts` 6 组、`codec.spec.ts` 21 条、
`merge.spec.ts` 12 条、`events.spec.ts` 8 条、`runner.spec.ts` 11 条、`detached.spec.ts` 6 条）。
`runner.spec.ts` 的 `expectTypeOf` 类型断言改为编译期签名断言（`HookShell` 接口 + 显式 `context.Context`）。