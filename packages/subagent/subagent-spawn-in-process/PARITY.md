status: done

# PARITY — packages/subagent/subagent-spawn-in-process

DSH: `packages/subagent/subagent-spawn-in-process` (`@deepseek-ai/dsh-subagent-spawn-in-process`
v0.2.3-alpha.3), 59 宿主 TS 行。Loader 行 → `&Plugin{}`（name `subagent-spawn-in-process`，
inject `subagents`）。配置 `providerName`（默认 `spawn`）。无服务、无 Remote。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`SpawnInProcessProvider`、`Config`、`ConfigSchema`、`Plugin`） |

## 已移植的宿主行为

在 `ctx.subagents` 注册 provider：`capabilities` 全开（`agentOptions`/`agentPreset`/
`outputSchema`/`depthLimit`），`inheritsParentContext = false`（spawn 的子 Agent 从零开始，
看不到父对话），`prepareContinuable` 返回空 seed（子会话身份、组合、投递、恢复全部归管理器）。
`apply` 不注入 `tools`（child factory 在 setup 里提供），因此本 provider 的 apply 时序不变。
注册由本行 fiber 拥有（`ctx.Effect` 持有 `RegisterProvider` 返回的 disposer）：卸载本行即注销
provider，重挂即重新注册（HMR 换行的语义与 DSH 的 effect-scoped 注册一致）。

## 未移植

无。

## 偏差

1. Go 的 provider 契约是可组合接口：`subagent.Provider`（必须有）+ `ProviderContinuable`
   （实现 `prepareContinuable` ⇒ 走本地激活路径）。DSH 用可选方法；语义相同。
2. `tests/*` 通过本包注册的 provider 由 `packages/subagent/subagent` 与
   `packages/subagent/tool-subagent` 的 e2e 覆盖（真实 agent-loop），本包无独立测试文件；
   行卸载即注销注册由 `packages/subagent/subagent/e2e_test.go` 的
   `TestProviderRegistrationFollowsItsRow` 覆盖（含自定义 `providerName`）。

## 测试

由 `packages/subagent/subagent/e2e_test.go`（spawn 激活、消息、中断、人名、容量）与
`packages/subagent/tool-subagent/tool_test.go`（模型可见委派工具）覆盖。
