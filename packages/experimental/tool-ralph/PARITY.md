status: done

# PARITY — packages/experimental/tool-ralph

DSH: `packages/experimental/tool-ralph`（`@deepseek-ai/dsh-tool-ralph` v0.2.3-alpha.3），由可选 bundle
`@deepseek-ai/dsh-experimental-ralph-bundle` 插入（行 id `tool-ralph`，config `{subagentProvider: spawn, maxRounds: 64}`）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`Plugin`/`Apply`、`Config`/`ConfigSchema`、固定 workflow 脚本 `RalphScript`、`Description`/`PromptText`、报告校验、结果渲染、presenter）、`package.go`（Loader 行注册） |
| `src/error.ts` | `error.go`（`RalphError`、`RALPH_ERROR_CODES`） |
| `tests/tool-ralph.spec.ts` | `tool_ralph_test.go`（15 例逐条对应） |
| `tests/integration.spec.ts` | `integration_test.go`（4 例；真实 spawn provider + 沙箱 Node PTC workflow + 脚本化模型） |
| — | `published_test.go`：固定脚本、描述与提示文本对发布产物 `src/index.ts` 逐字节校验 |

Loader 行 `@deepseek-ai/dsh-tool-ralph` → `Plugin{}`（name `tool-ralph`，inject `tools, workflowEngine, subagents, systemPrompt`）。
工具名、参数 schema、描述、system prompt 段（`tool:ralph`，order `TOOL_RALPH`）、RalphError 名称/错误码、
结果文本与 generic presenter 全部与 DSH 一致；固定 workflow 脚本（在 PTC Node 沙箱内执行）为 DSH 源码原文。

## Deviations

1. **取消桥接。** DSH 给 `run.cancel` 挂 `AbortSignal` 监听；Go 用一个 goroutine 等 `signal.Done()` 后调用
   `run.Cancel("parent step aborted")`，执行结束时关闭桥接并 `Dispose` run。可观察行为（取消原因、已取消信号
   不派发、总是 dispose）与 DSH 相同。
2. **配置数值用 `*float64`。** 对应 JS number 语义（`Number.isSafeInteger` 判定），以便与 DSH 拒绝 `1.5`、`0`
   的行为与报错文本一致。

## 未移植（非宿主行为）

- `rejects absent authority...` 中 `maxRounds: Number.NaN` 一条（A，JS 专属值）：NaN 不能出现在 JSON 工具参数里，
  Go 的参数由 JSON 解码，此输入不可构造；同用例其他断言均已移植。
- `has the namespace-plugin export shape` 中 `Loader.unwrapExports` / `'default' in module` 部分（A，JS 模块形态）：
  Go 没有 ES 模块导出包装；保留 name/inject 断言，Loader 解析由 bundle 组合测试覆盖。
