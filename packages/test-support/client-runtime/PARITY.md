status: skip

# PARITY — packages/test-support/client-runtime

DSH `@deepseek-ai/dsh-client-test-runtime` (v0.2.3-alpha.3)。**不做。**

## 为什么不做

这是一个 **jsdom 里的浏览器测试运行时**：`SlotTestRuntime.create()` 在 jsdom 中驱动
生产的槽位（slots）、store、Session/Workspace fixture 与 DOM 断言，
`createClientTest` 启动 web profile 的 bundle 名册并用 `remote-mock` 供给 Host 应答。
它的依赖是 `@testing-library/react`、`react`、`react-dom`、`vitest` 和整套
`@deepseek-ai/dsh-client-ui-*` 浏览器包。

ZeoKeel 的边界（HANDOFF §0、CONVENTIONS §3）：**前端直接用 DSH 已发布的 npm 产物，
不移植 `src/client/**`、`*.tsx`**；宿主侧只有 Go。因此这里没有"浏览器测试运行时"的
宿主对应物——Go 不需要、也无法承载 jsdom/React 测试运行时。它的功能由
DSH 前端包自身的测试与本仓库的 `tools/e2e`（Playwright 驱动真实前端 + 比对轨迹）
覆盖，而不是靠 Go 移植。

## 未移植（非宿主行为）

- 全部 `src/**`（3303 行）：jsdom 槽位运行时、React 组件 fixture、DOM 断言、
  浏览器 bundle 名册启动（`createClientTest`）、`remote-mock` 的浏览器侧接线。
- 它的 `devDependencies`（`@testing-library/*`、`react`、`react-dom`、`vitest`）：
  Go 侧不引入前端测试栈。

## 备注

`docs/dsh-packages.json` 把本包标为 `host: true`，只是因为存在 `src/index.ts`；
其内容全部是浏览器测试支撑，没有任何 Host 侧行为，因此按 CONVENTIONS §5 用 `skip`
而不是 `partial`。