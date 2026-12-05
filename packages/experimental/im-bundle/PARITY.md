status: skip

# @deepseek-ai/dsh-im-bundle → 不做（HANDOFF §7 D4）

功能：把飞书/Lark 群接到同一个共享 agent 会话上的可选 bundle（含 chat 内斜杠命令，2 行宿主 + patch 行）。
不做：D4；IM 宿主不做，这个 bundle 要挂的 `dsh-im`、`dsh-im-session-commands` 都不存在。
影响：可选 bundle，v1 插件列表不列出，不会出现"接飞书群"的开关；飞书连接器（`packages/connector/feishu`）仍是独立的 CLI 分发方式（D7）。