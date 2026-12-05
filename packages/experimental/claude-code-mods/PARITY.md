status: skip

# @deepseek-ai/dsh-experimental-claude-code-mods → 不做（HANDOFF §7 D4）

功能：把 Claude Code 的 mods 当 DSH 插件跑——加载其 `register(on, options)` 钩子，映射成工具调用守卫、提示改写、命令与工具注册、提示条 UI（3818 行，本批最大的桥接包）。
不做：D4；"兼容第三方 agent 生态的 mod 运行时"不在 v1 目标里，v1 的扩展面是 DSH 自己的插件行与技能，不需要再造一层 Claude Code 语义。
影响：纯宿主、无前端；不做时 Claude Code mod 无法挂载，DSH 原生插件、技能与工具不受影响。