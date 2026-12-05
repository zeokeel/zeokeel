status: skip

# @deepseek-ai/cordis-plugin-im-adapter-lark → 不做（HANDOFF §7 D4）

Satori 的飞书（Lark）适配器：长连接收事件，把消息在各 Lark 卡片/文本 mode 间降级渲染，做发送、回复、表情回执与成员查询。

为什么不移植：D4 明确 vendor/im 整组不做；接入飞书要企业自建应用的 AppID/Secret 与事件订阅长连接（还要内网回调可达），ZeoKeel 没有"接入 IM 平台当机器人"的产品形态，它依赖的 `core`/`markdown` 也都不移植。

影响：没有飞书 bot，也没有 im 平面的收发路由。
