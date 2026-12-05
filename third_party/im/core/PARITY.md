status: skip

# @deepseek-ai/cordis-plugin-im-core → 不做（HANDOFF §7 D4）

Satori 内核：`Bot`/`Adapter` 抽象与单条发送管线、mode 解析与降级渲染引擎、流式消息调度、`PlatformError` 发布结果语义、`satori:` 内部路由与离线测试套件。

为什么不移植：D4 明确 vendor/im 整组不做；它的唯一消费者是 `packages/experimental/im`（同样不做）与两个 adapter，ZeoKeel 没有 IM 平面，移植内核等于维护一套无人调用的协议栈。

影响：`third_party/im` 整组保持空目录说明，IM 相关 Remote/服务不存在。
