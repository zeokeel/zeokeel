status: done

# PARITY — packages/experimental/plugin-market-bundle

DSH: `packages/experimental/plugin-market-bundle`
(`@deepseek-ai/dsh-experimental-plugin-market-bundle` v0.2.3-alpha.3). One of DSH's
`OPTIONAL_BUNDLES`: shipped, switched off by default, marked Experimental in the plugin manager's
lists (`packages/util/official-bundles` already carries all of those lists). Its substance is its
patch: enabling it composes the plugin market Host service (the reader of the index sources the user
configures) and the Web Discover tab of the Plugins page. The patch and the display metadata
(`icon.svg`, `locale/*.json`, `docs/DETAIL.md`) are embedded from the published package by
`tools/dshfrontend` (`frontend/dist/bundles/@deepseek-ai/dsh-experimental-plugin-market-bundle`), so
enabling it in the plugin manager composes its two rows; both rows resolve to Go Loader entries.

| DSH file | Go file |
| --- | --- |
| `cordis.patch.yml` | `rows.go` (`Rows`: `plugin-market` → `@deepseek-ai/dsh-plugin-market` with `disabled: !!js "!ctx.get('profileContext')"`; `ui-plugin-market` → `@deepseek-ai/dsh-client-ui-plugin-market`; no `config`). `Row.Options()` renders a row as the Loader entry options the profile composer inserts, keeping `disabled` a `!!js` expression. |
| `package.json` | `package.go` (`PackageName`; the bundle registers no Loader row, as in DSH) |
| `src/index.ts` | — (`export {}`; the bundle is only its patch) |
| — (DSH has no test file) | `rows_test.go`: `TestRowsMatchThePublishedPatch` (the published `cordis.patch.yml`, read with the profile composer's own `include.ParsePatchList`/`ComposeEntries`, must deep-equal `Rows` — the `!!js` node included), `TestRowsHaveUniqueIDsAndNames`, `TestTheBundleRowsMountAndListIndexesInAProfile` (both rows inserted into the real Loader on a composed Host: `plugin-market` and `ui-plugin-market` active, `pluginMarket/listIndexes` answered over the real HTTP transport), `TestTheMarketRowStaysDisabledWithoutAProfile` (without `profileContext` the market row is disabled and the service never mounts, while the Discover-tab row still activates) |

## 语义

- **`disabled` 是行级字段，不是 config**: 与 DSH 一样，`plugin-market` 行只在 profile 里挂载。嵌入的
  patch 由 `third_party/include` 读成 `loader.JsExpr`，`third_party/loader` 对 `ctx.get('profileContext')`
  求值（该标识已在白名单内）；`app-boot` 的 `profileContext` 服务由 launcher 提供，因此 profile 里求值为
  `false`（启用），脱离 profile 求值为 `true`（禁用）。`rows.go` 保存同一表达式字符串，`Row.Options()`
  以 `loader.JsExpr` 形式交给 Loader，两个方向都被 `rows_test.go` 固定。
- **装配顺序**：先 Host 服务行，后 Discover 页行，与 patch 的声明顺序一致；无 `config`，索引源由
  Settings（`pluginMarket/setIndexes`）写入。
- **与其它行的关系**：`plugin_market` 工具行（Creator 预设里的
  `@deepseek-ai/dsh-plugin-market/tools`）只在 `pluginMarket` 挂载时才注册工具，本 bundle 不插入它。

## Deviations

- DSH 的组合只经 YAML；Go 把同一 YAML 作为数据放在 `rows.go`（与 `packages/bundle/*/rows.go`、
  `read-aloud-bundle`、`office-frame-forwarding-bundle` 的约定一致），并由 `rows_test.go` 与已发布
  patch 逐字段比对；运行时真正的组合仍由 `packages/boot/app-boot` 读取嵌入的 YAML，因此组合结果相同。
- 已发布包测试在 `frontend/node_modules` 未安装时 `t.Skipf`（同 `packages/bundle/base` 等）。

## 按产品决定不做（C 类）

- **从 Discover 页安装插件**：HANDOFF §7 D6 —— ZeoKeel 只有源码插件，Discover 页的
  Install/Update/Remove 交给 `plugin-manager`，后者返回 DSH 自己的"不支持"错误形状（见
  `packages/boot/plugin-manager/PARITY.md`）。市场目录、搜索、详情（npm 文件 CDN / 托管 Git 仓库）都由
  `packages/boot/plugin-market` 完整实现。
  User-visible consequence: 打开 bundle 后 Plugins 页出现 Discover 页签，可以浏览/搜索/阅读配置索引里的
  插件详情，但点击安装得到的是 DSH 的"本构建不能安装插件"错误，而不是 pnpm 安装。
- **Discover 页与 bundle 卡片**（`ui-plugin-market` 浏览器半边、`icon.svg`、`locale/*.json`、
  `docs/DETAIL.md`）：随已发布前端产物提供；bundle 行的浏览器半边由 `internal/browseronly` 注册为空
  `apply` 行（DSH 的 Host 入口同样是 `export {}`），因此该行在 profile 里激活但不做任何事。

## 未移植（非宿主行为）

- `icon.svg`、`locale/*.json`、`docs/DETAIL.md`、`docs/preview*.svg`、`README*.md` 与构建配置：由已发布
  包/前端产物提供，复制进 Go 会把前端分叉。
- 无 `src/client/**`（DSH 该包 Host 侧只有 `export {}`）。