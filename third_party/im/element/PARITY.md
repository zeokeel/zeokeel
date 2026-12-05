status: skip

# @deepseek-ai/satori-element → 不做（HANDOFF §7 D4）

Satori 的类型化元素词汇表：`ElementMap`/`VariantMap`、块/行内分类与层级表、带 JSX runtime 的 `h` 工厂、`normalize`（根 `<message>` 包装、内容模型校验）、`toText` 投影。

为什么不移植：D4 明确 vendor/im 整组不做；元素词汇表只为 IM 消息段构造与渲染服务，没有 IM 平面就没有消费者。注意它与已 skip 的 `third_party/element`（`vendor/element` = `cordis-element`）不是同一个包。

影响：无——不移植不影响任何非 IM 包。
