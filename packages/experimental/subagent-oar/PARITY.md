status: skip

# @deepseek-ai/dsh-experimental-subagent-oar → 不做（HANDOFF §7 D4）

通过 OAR 运行时做一次性子代理：把独立文本任务委托给 Codex / Claude Code，内嵌 OAR 库（无需单装 OAR CLI），每次调用可按别名选运行时。

为什么不移植：D4；它把任务交给外部 coding-agent CLI 的登录态与设置（D7 只使用已存在、已认证的 CLI），与 ZeoKeel 的 `subagent` 主线（原生子会话）是两套不同的委托模型，v1 不做外部 runtime 面。

影响：没有 `subagent_oar` provider，`subagent_oar` 工具不出现，`packages/subagent` 主线不受影响。
