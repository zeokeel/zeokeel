status: skip

# @deepseek-ai/dsh-web-frontend → 不做（前端产物原样使用，CONVENTIONS.md §4）

ZeoKeel 直接内嵌 **已发布 npm 包** `@deepseek-ai/dsh-web-frontend/dist` 与所有声明了 `dsh.client` 的包
（由 `tools/dshfrontend` 收集进 `frontend/dist`，`embed.FS` 内嵌），不从源码构建前端，因此本包（Vite 外壳）
不需要移植。品牌替换在 M6 用覆盖层处理（HANDOFF §7 D15），不改 DSH 前端包本身。
