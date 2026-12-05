status: skip

# @deepseek-ai/dsh-im → 不做（HANDOFF §7 D4）

功能：平台中立的 IM 宿主——接纳聊天、按 chat 序号存消息、托管 agent 会话、带持久回执地发布、驱动各平台输出渲染（6876 行，本批最大的宿主包）。
不做：D4 把 IM 产品线整体排除（同一格还点名列了 `vendor/im`）；v1 的入口只有 Web/CLI/SDK，不做"聊天平台 ↔ agent 会话"的桥。
影响：纯宿主、无前端；不注册 im 服务，`im-bundle` 与 `im-session-commands` 也无从挂载，其它会话功能不受影响。