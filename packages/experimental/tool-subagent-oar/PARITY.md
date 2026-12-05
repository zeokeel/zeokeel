status: skip

# @deepseek-ai/dsh-experimental-tool-subagent-oar → 不做（HANDOFF §7 D4）

模型侧的 `subagent_oar` 工具：一次调用按配置里的运行时别名，把一条独立文本任务交给外部 coding agent 执行；每个任务独立上下文，返回子代理名，完成通知稍后送达父会话。

为什么不移植：D4；它只是 `subagent-oar` provider 的模型面外壳，运行时别名与外部 CLI 的登录态都由那个不移植的包提供（D7 也只使用已存在的 CLI）；v1 的子代理走 `packages/subagent` 的主线工具。

影响：模型没有 `subagent_oar` 工具；原生 subagent 工具行为不变。
