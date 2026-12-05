status: done

# PARITY — packages/extensions/plugin-recommendations

DSH: `packages/extensions/plugin-recommendations` (`@deepseek-ai/dsh-plugin-recommendations`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-plugin-recommendations` → `*Plugin{}` (plugin name
`PluginRecommendations`, inject `['pluginManager', 'agents', 'skills', 'actionCards']`). Service
`pluginRecommendations` (`Key`, `*PluginRecommendations`), Remote namespace `pluginRecommendations`,
method `describe` (`agent` lookup, `cardId`). Action card kind `enable_official_plugin`; skill
`official-plugins` via `actionCards.skillProvider`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `Plugin`, `PluginRecommendations` (`start`, `Describe`, `confirm`, `enable`, `changeRefusal`, `showConnectorsTab`, `settle`, `phaseOf`) |
| `src/skill.ts` | `skill.go` — `Usable`, `Eligible`, `TargetOf`, `skillDescription`, `catalogEntry`, `RegisterOfficialPluginsSkill`, the composing provider |
| `src/connectors.ts` | `connectors.go` |
| `src/types.ts` | `types.go` |
| `skills/official-plugins.md` | `official_plugins.md` + `policy.go` (`embed`, DSH reads the npm file at run time) |
| — | `manager.go` (Go-only `Manager` seam over the `pluginManager` service) |
| `tests/recommendations.spec.ts` (catalog, card text, enabling), `tests/catalog-entry.spec.ts` | `index_test.go` |
| `tests/status-context.spec.ts`（2 例，不依赖安装脚本的那两条） | `status_context_test.go`（同一 `agent/pre-step` waterfall、同一 `action-cards` 来源、同一份「已记录决策 → 下一次请求」链路；restart-required 指引、提交后消费、插件重载后的 dismissed 文案都断言了） |
| `tests/loader-composition.spec.ts`, `tests/connectors.spec.ts` | — (see 未移植) |

## What the card does

`enable_official_plugin` cards offer one official plugin; only a human click enables it. `enable`
enables an installed optional bundle through `pluginManager.setBundleEnabled`, or installs an official
connector the profile does not hold through `pluginManager.installBundle("<name>@<version>", {saveExact})`
after switching on the Connectors tab bundle. A settled change records `enabled` (with
`application: restart-required` when that is the outcome) or `failed` with the manager's error code;
`unconfirmed` marks a change an unload cut off, and the next action (including Not now) reconciles it.
`describe` returns the current catalog text of the card's plugin (`available`, `installable`, or a
`refused` reason), validated against the card's `details`.

## Deviations

1. **The plugin manager is read through a Go `Manager` seam.** DSH calls `ctx.pluginManager` directly.
   Go's manager is a concrete struct whose listing needs a real profile directory, so this package
   resolves the untyped `pluginManager` service and asserts it to `Manager` (which
   `*pluginmanager.PluginManager` satisfies); the test provides a controlled implementation of the same
   three operations. The wire-visible behavior is unchanged.
2. **`pendingBuilds` is never recorded.** DSH records the install scripts a failed pnpm run left
   awaiting approval (`ChangeResult.packageResult.kind === 'build-blocked'` → `pendingBuilds`) and
   offers `approve` for exactly those. The Go `ChangeResult` carries no package result because this build
   runs no package manager (HANDOFF §7 D6), so `blockedBuilds` has nothing to read, `approve` always
   refuses with `unavailable`, and `InstallBundle` never receives approved scripts. The recorded-data
   field and the `approve` verb stay declared so the wire shape matches DSH.
3. **Installation is refused by the product decision, not by pnpm.** `installBundle` in this build
   answers DSH's failed-installation record with code `operation-error` and the "this build installs no
   packages" diagnostic (plugin-manager PARITY), so a connector card settles `failed` with that code.
   All of the surrounding logic (Connectors tab switch, `already-installed` → enable, `settle`) is
   ported and runs unchanged.
4. **The runtime version is a constant.** DSH reads `getDshRuntimeVersion()` from app-boot's
   `package.json`; that helper is not ported (app-boot PARITY), so `dshRuntimeVersion` is the literal
   `0.2.3-alpha.3` this port targets. It only appears in the installation spec, which this build refuses.
5. **The skill body is embedded.** DSH reads `skills/official-plugins.md` from its own package directory
   at lookup time; the Go build embeds that file (`policy.go`), byte for byte.
6. **Cancellation.** DSH's `options.signal?.throwIfAborted()` becomes a `context.Cause` check on the
   skill lookup context; the composed provider re-composes on every lookup instead of caching one
   promise per Plugin Manager change (the registry's own catalog cache already serves repeated lookups,
   and the Go loader emits `plugin-manager/changed` → `InvalidateSkills`).

## 剩余项（按产品决定不做 / 环境与形状限制）

A 类（纯测试缺口）为零：本轮复核后，DSH 侧剩下的 spec 全部落在已书面决定的范围或 Go 形状差异上，
每条的等价证据写在下面。

- **`tests/connectors.spec.ts` 的安装类用例**（`installs a connector the profile does not hold at the
  DSH version`、`records a rejected/cancelled installation as failed and installs again on the next
  click`、`retries a blocked installation allowing exactly the scripts its failure recorded`）：断言
  pnpm 的安装结果、`pendingBuilds` 与 `packageResult`。本构建不跑包管理器（D6），`installBundle` 一律
  回答 failed-installation 记录（偏离 2），该断言面不存在。目录拼接、分类与 `describe` 半边由
  `index_test.go` 的 catalog/card-text 用例覆盖（同一 `officialbundles.OfficialConnectorCatalog`）。
- **`tests/status-context.spec.ts` 第三条**（`reports a blocked connector installation without the
  package names awaiting approval`）：断言 `pendingBuilds` 进入卡片数据；同上（偏离 2/3），该字段按产品
  决策恒缺。其余两条由 `status_context_test.go` 覆盖。
- **`tests/loader-composition.spec.ts`**：整条用例是一个临时 home 的 profile 引导——npm 安装锚点、
  `node_modules` 里的 bundle 目录、`plugin.mjs` 行与 HMR 侦听。本构建没有 JS 模块加载器（D4）也没有
  npm 运行时解析（D10），`compositionInventory()` 不存在对应面；该用例钉住的卡片/技能行为已由
  `index_test.go` 与 `status_context_test.go` 在同一份真实服务上覆盖。
- **`evaluation/intent-cases.json`**：DSH 的离线评测语料（提示词意图分类），不是宿主行为。

## 未移植（非宿主行为）

无（`locale/*.json`、README、`icon.svg` 由 DSH 前端/文档产物提供）。