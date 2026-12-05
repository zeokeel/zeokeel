status: skip

# @deepseek-ai/dsh-im-session-commands → 不做（HANDOFF §7 D4）

功能：在 `dsh-im` 的消息瀑布最前面处理斜杠命令——`/stop`、`/clear`、`/new`、`/status`、`/help` 以及 `/compact` 这类透传（600 行）。
不做：D4；它只服务 IM 入口，IM 不做，这些命令也就没有触发场景。
影响：纯宿主、无前端；Web 端斜杠命令走已移植的 `packages/client/ui-commands` 与命令服务，行为不变。