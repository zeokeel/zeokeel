status: done

# PARITY — packages/subagent/subagent-fork-in-process

DSH: `packages/subagent/subagent-fork-in-process` (`@deepseek-ai/dsh-subagent-fork-in-process`
v0.2.3-alpha.3), 83 宿主 TS 行。Loader 行 → `&Plugin{}`（name `subagent-fork-in-process`，
inject `subagents`）。配置 `providerName`（默认 `fork`）。无服务、无 Remote。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`ForkInProcessProvider`、`completedTurnPrefix`、`Config`、`Plugin`） |

## 已移植的宿主行为

注册 fork provider：`capabilities` = `agentOptions`/`outputSchema`/`depthLimit`，
`agentPreset = false`（子继承父的 preset 组合），`inheritsParentContext = true`。
注册由本行 fiber 拥有（`ctx.Effect` 持有 `RegisterProvider` 返回的 disposer），卸载本行即注销
provider（HMR 换行）。
`prepareContinuable` 在创建时把父会话日志的**已完成轮次前缀**（到最后一个 `turn/end`，含）
作为 seed 捕获一次；之后的冷恢复重放该前缀，而不是重新 fork 父的新历史。没有完成的轮次时返回空
spec（子从零开始）。

## 未移植

无。

## 偏差

1. 同上：provider 契约拆成可组合接口；`prepareContinuable` 的存在选择本地激活路径。
2. DSH 用 `session.snapshotEvents()` 读全部事件；Go 用 `session.Events()`（同一快照口径，
   seq == 数组下标），切片语义一致。
3. `tests/*` 由 `packages/subagent/subagent/e2e_test.go` 的 `TestForkSeedsParentHistory`
   覆盖（真实 agent-loop：父跑完一轮 → fork 子会话 `isSeeded`、`inheritedEventCount > 0`、
   继承前缀含父的 `turn/end`）。

## 测试

见上。父 agent 的一轮 turn 由脚本化 adapter 真实跑完后 fork。
