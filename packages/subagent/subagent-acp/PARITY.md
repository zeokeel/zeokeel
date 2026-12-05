status: done

# PARITY — packages/subagent/subagent-acp

DSH: `packages/subagent/subagent-acp` (`@deepseek-ai/dsh-subagent-acp`
v0.2.3-alpha.3), 747 宿主 TS 行。Loader 行 → `&Plugin{}`（name
`subagent-acp`，inject `subagents`、`subprocess`）。配置 `providerName`
（默认 `acp`）、`command`（必填）、`args`（默认 `[]`）、`permission`
（`allow` | `reject`，默认 `reject`）、`env`（默认 `{}`）、
`disposeEofGraceMs`（默认 6000）、`disposeGraceMs`（默认 3000）。无服务、无 Remote。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`Config`/`ConfigSchema`、`AcpProvider`、`Plugin`） |
| `src/run.ts` | `run.go`（`PermissionPolicy`、`AcpFailureFacts`、`AcpStopReason`、`ToAcpPrompt`、`DisposeAcpChild`、`StartAcpRun`） |
| `tests/subagent-acp.spec.ts`（1598）、`tests/mock-acp-server.ts` | `acp_test.go` |

## 已移植的宿主行为

- provider 广告四项能力全 false、`inheritsParentContext = false`、`start` 入口；
  `assertUsableCwd` 在 spawn 前校验并映射为 `stage: initialize; category:
  configuration`；两个 grace 都要求"正有限且不超过 MAX_TIMER_DELAY_MS"。
- ACP 客户端：`initialize`（`protocolVersion: 1`、`clientCapabilities: {}`）、
  `session/new`（`cwd`、`mcpServers: []`）、`session/prompt`（仅 text 块）、
  `session/cancel`（尽力而为）；`session/update` 只消费 `agent_message_chunk`
  的 text 内容（其它 update/内容块忽略），用 `subagent.AssistantOutputFold` 选答案。
- `session/request_permission`：`reject` 策略答 `{outcome:'cancelled'}`；`allow`
  策略选第一个 `allow_once`/`allow_always` 选项答 `{outcome:'selected',optionId}`；
  工具种类只保留闭合词汇表（未知 → `unknown`）。
- 终止原因映射：`end_turn`→`completed`、`max_tokens`→`max-tokens`、
  `refusal`→`refusal`、`cancelled`→`aborted`、`max_turn_requests` 与未知→`error`；
  `max_turn_requests` 与未知原因附加 `stage: prompt; category: remote-limit|unknown`
  诊断，带权限决定时追加固定权限行。
- 生命周期：发布前完成握手与会话创建（失败回滚并排空），发布后失败按
  `transport`/`process-exit` 分类；处置是"stdin EOF（eof grace）→ terminate →
  whole-range 退出证明"的阶梯，幂等。

## 未移植用例（非宿主行为 / 环境与测试机制，逐条）

本包的**宿主行为全部移植**（provider 行、ACP 驱动、权限策略、处置阶梯）；下表是 DSH spec 里没有
逐条翻译的**用例**及原因，按 [CONVENTIONS.md](../../../docs/CONVENTIONS.md) §5.1 的三类标注。

| DSH spec | 类别 | 原因 |
| --- | --- | --- |
| `tests/subagent-acp.e2e.ts` | 环境（D13） | 需要真实的 ACP 子 agent 可执行文件（本机无、不访问外网）；其断言的握手/权限/取消行为由 `acp_test.go` 的假 ACP 服务（真实子进程 + 真实 ndjson 线）覆盖。 |
| `tests/loader-composition.e2e.ts` | 覆盖在别处 | 依赖 DSH loader 的 YAML 组合夹具；同一行注册/注入/配置面由 `TestPluginRegistersTheProvider` 与 `spec_extra_test.go` 覆盖。 |
| `subagent-acp.spec.ts` 的 `Tier 1/2/3` 计时精度 | 不可表达 | DSH 用假时钟推进 `vi.useFakeTimers()`；Go 只能断言"分级结果正确（退出码/信号）"，由 `TestDisposeAcpChildTiers` 与 `TestDisposeAcpChildProvenance` 覆盖同一可观察结果。 |
| `subagent-acp.spec.ts` 的 `keeps a newer request diagnostic after replaying an older early item` 等"同一 chunk 内次序"断言 | 不可表达 | Go 没有单线程事件循环，读序由管道保证（偏差 3）；同一可观察结果由 `spec_more_test.go` 的并发隔离用例覆盖。 |

其余 `subagent-acp.spec.ts` 用例已在本轮逐条翻译（见"测试"一节）。

## 偏差

1. **`@agentclientprotocol/sdk` → `packages/sdk/protocol` 的 `LineTransport`**：DSH 用
   ACP SDK 的 `client()`/`ndJsonStream`（zod 校验每一帧、`RequestError` 映射错误码）。
   Go 用同一套换行分隔 JSON-RPC 传输，只校验本适配器消费的字段（`protocolVersion`、
   `sessionId`、`stopReason`、prompt 内容块），未知的 client 请求返回 `-32603` 而不是
   SDK 的 `-32601`。
2. **`child.stdin/stdout` 的 Web Stream 投影**：DSH 用 `Writable.toWeb`/`Readable.toWeb`
   交给 SDK；Go 直接把 `io.ReadCloser`/`io.WriteCloser` 交给传输层。
3. **`AbortSignal.timeout` / `AbortSignal.any`**：Go 用 `context.WithTimeout` 与
   `select` 表达同一有界观察。
4. **provider 注册随 fiber 释放**：同 codex 包（disposer 挂到本行 effect）。

## 测试

`acp_test.go`：终止原因映射表、prompt 内容块过滤、真实子进程旅程（happy / 两种权限
策略 / 五种终止原因 / 缺 sessionId / 提前退出 / 预取消 / 本地取消 / 不可用 cwd）、
插件行注册与能力/默认名/HMR 释放/必填 command。

`spec_more_test.go`（本轮新增，逐条注明 spec 与用例名）：子进程环境分层（凭证形状的 ambient
变量被 scrub、显式 extras 生效；显式 `DSH_*` 条目透传、ambient 同名被丢）、非 message update
（`agent_thought_chunk` / 未知 update 种类）不进输出、allow 策略在"没有 allow 选项"时回落
`cancelled`、处置阶梯 tier 1/2/3（真实 `/bin/sh` 子进程：EOF 自退 / SIGTERM / SIGKILL）与
"已结算子进程无需求收"、provenance（最终等待才权威、EOF 观察失败仍 terminate+终等、两个观察失败
按序聚合）、以及并行 run 的权限诊断隔离。

假二进制 = 测试二进制自身以 `-test.run=TestFakeAcpAgentMain` 重执行，按 ACP 的 ndjson
JSON-RPC 协议应答（含 `session/update` 流与 `session/request_permission` 反请求）。
