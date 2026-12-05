status: skip

# @deepseek-ai/cordis-plugin-im-adapter-qq → 不做（HANDOFF §7 D4）

Satori 的 QQ 官方机器人适配器：只支持群聊与 C2C 单聊，通过 `plugin-im-core` 的 mode 发文本或 markdown，带被动回复配额与 v2 gateway 心跳/续传。

为什么不移植：D4 明确 vendor/im 整组不做；接入 QQ 要开放平台 bot 凭据与平台审核，并长期维持 gateway 会话，ZeoKeel 无此部署形态。

影响：没有 QQ bot 通道；`adapter-qq` 的流式与 token 语义随之缺席。
