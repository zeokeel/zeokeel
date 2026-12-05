status: done

# PARITY — packages/subagent/tool-subagent-control

DSH: `packages/subagent/tool-subagent-control` (`@deepseek-ai/dsh-tool-subagent-control`
v0.2.3-alpha.3), 388 宿主 TS 行。Loader 行 → `&Plugin{}`（name `tool-subagent-control`，
inject `tools`、`subagents`、`agents`、`systemPrompt`）。配置 `interrupt`（默认 true）。
无服务、无 Remote。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`send_message`、`interrupt_agent`、`subagent:identity` 上下文、`Config`） |
| `src/list-agents.ts` | `list_agents.go`（`list_agents` + 行投影） |
| `src/wait-agent.ts` | `wait_agent.go`（`wait_agent`、`AgentWaitError`、插件级 wait 生命周期） |

## 已移植的宿主行为

`send_message`（名字解析 → `subagents.sendMessage`，回执 `messageId`，渲染
`message delivered to agent <name>`）、`interrupt_agent`（`resolveName` +
`interrupt(target, {kind:'ancestor', agent})`，受服务端祖先授权约束；`interrupt:false` 时不注册）、
`list_agents`（`rootOf` + `listDescendants` + `capacityOf`，running/inactive/corrupt/
unsupported/unavailable 状态、只列 continuable 子、root 行固定 `lead`/`root agent`）、
`wait_agent`（10s–3600s 校验、同一 tool call 内已报告过的 next-step 输入不会结束等待、
disposed/unload/取消三种收敛、`timedOut` 渲染）、`subagent:identity` 提示上下文
（root/子身份、`send_message` 指引、team 模式下不索取汇报、root 不可用时退化文案）。

## 未移植（非宿主行为）

下列 DSH spec 用例没有逐条翻译，原因是它们经本包的工具**断言别的包的实现**；本包对同一行为只覆盖到
工具边界，边界内的行为由拥有者包的测试固定：

- `tool-subagent-control.spec.ts` "keeps the send_message definition and ordering byte-identical in a fork
  child"（fork 子代理的 tools 定义）、"cold-resumes a settled child and reports delivery"、"steers the
  nearest step of an open turn"：cold resume 与 turn steering 在 `packages/subagent/subagent`
  （`continuation_test.go` 等）；fork 在 `subagent-fork-in-process`。
- `tool-subagent-control.spec.ts` "keeps parent/caller result delivery independent of messaging tools"、
  `wait-agent.spec.ts` 的 `code:ptc:*` root-call-id 用例：PTC 的调用 id 归 `tool/tool-registry-ptc`。
- `list-agents.spec.ts` "omits external leaves without diagnostics"、"counts a live external child…"、
  "omits one-shot intermediates…"、"walks the complete descendant tree in pre-order"、
  "shows the same complete subagent tree from the root and each branch"、"reports an unreadable historical
  branch"：目录/容量/诊断行来自 `subagent.ListDescendants`/`Capacity`（外部执行器与 one-shot 目录语义
  属 `subagent-*` 适配器包）。本包的 `project()` 映射已验证 running/inactive/lead 三种行
  （`TestListAgentsReportsTheWholeTree`、`TestListAgentsRendersTheLeadWhenTheTreeHasNoChildren`）。
- 浏览器/前端侧的断言（`tests/test-session-query.ts`、`park-parent.ts` 等夹具的类型面）不移植。

## 偏差

1. **`ctx.get('agentTeams')?.isEnabled(agent)`**：`packages/team/agent-team` 属另一代理的阶段 2 工作，
   本包不能 import。改用服务名查询 `ctx.GetNamed("agentTeams")` 并对
   `interface{ IsEnabled(agent.Agent) bool }` 做类型断言：team 服务缺席或形态不同 ⇒ false
   （与 DSH 缺省"未启用 team"一致）。
2. **`AgentWaitError`**：DSH 继承 `HarnessError` 携带 `WAIT_INVALID_TIMEOUT`/`WAIT_UNAVAILABLE`；
   Go 结构相同（`dsherror.Named`），取消时保留调用方的 signal 原因。
3. **`WeakMap<Agent, ReportedInput>`**：Go 用带锁的普通 map（Agent 为接口键）——wait 状态只活到
   插件卸载，泄漏面等同 WeakMap 的生命周期。
4. **`config` 解析**：DSH `config.interrupt !== false`；Go 用 `schemastery.Parse` 应用 schema
   默认值（true），缺省即启用。

## 测试

`go test -tags purego -count=1 -p 1 ./packages/subagent/tool-subagent-control/` → ok（14 个用例，
`-race` 同样通过）。`control_test.go` + `spec_cases_test.go`：真实 tools pipeline + 真实 agent-loop + spawn provider +
脚本化 adapter（`wait_agent` 的输入用例走真实 10 秒超时窗口）。`spec_cases_test.go` 补的是
DSH spec 里此前只有散文描述的那些：四个工具的注册形状与参数（`send_message` 两必填、`interrupt_agent`
一必填、`list_agents` 无参、`wait_agent` 可选 `timeout_ms`）、`ConfigSchema` 缺省为 true 且拒绝非布尔、
三个工具在无调用 agent 时的 `TOOL_CONTEXT_UNAVAILABLE` 原文、空树只列 lead、identity context 的顺序
（identity → send_message 指引 → list_agents）、跨树 caller 用真实 child session id 被
`send_message`/`interrupt_agent` 拒绝、插件 fiber 卸载/重挂后工具不丢不重、以及调用方取消时
`wait_agent` 立即失败。
