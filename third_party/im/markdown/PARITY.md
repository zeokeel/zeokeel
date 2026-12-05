status: skip

# @deepseek-ai/cordis-plugin-im-markdown → 不做（HANDOFF §7 D4）

Satori IM 平面的 `<markdown>` 元素插件：把 markdown/HTML 经 mdast→hast→Satori 元素，最终由各平台 mode 渲染成自己的 markup；流式 `append` 中间态只渲染已稳定部分。

为什么不移植：D4 明确 vendor/im 整组不做；它服务于 IM 渲染（例如 Lark 卡片 `element_id` 的稳定 id），随 IM 平面一起缺席。

影响：无 IM 渲染插件；前端自带的 markdown 渲染不受影响。
