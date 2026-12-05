status: done

# PARITY — packages/boot/hmr

DSH: `packages/boot/hmr` (`@deepseek-ai/dsh-hmr` v0.2.3-alpha.3)。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`Hmr`、`RunExclusive`/`RunExclusiveValue`、`WatchConfig`、`ReconcileProfile`、`RecomposeProfile`、`Plugin`） |
| `src/error.ts` | `error.go`（`HandleError`） |
| `src/watch-config.ts` | `index.go`（`WatchConfig` 注册 + `canonicalPath`；无 watcher） |
| `src/module-files.ts`、`src/package-manifest.ts` | —（模块比较；Go 无 ESM 模块图） |
| `tests/coordination.spec.ts`、`tests/error.spec.ts`、`tests/profile.spec.ts`、`tests/watch-config.spec.ts` | `hmr_test.go`（与文件监视无关的用例全部重写：串行队列与嵌套/卸载错误、事务内卸载、`WatchConfig` 重复路径记账（含符号链接别名）、profile readiness 契约、`ReconcileProfile` 守卫，外加 Go-only 的真实重组用例——真实 profile 目录 + 真实补丁写入 → 行被卸载/重新挂载） |
| `tests/modules.spec.ts`、`tests/package-manifest*.spec.ts`、`tests/package-reload.spec.ts`、`tests/reconciliation.spec.ts`、`tests/module-files.spec.ts` | —（断言 ESM 模块替换/包清单比较，见「不做」） |

Loader row `@deepseek-ai/dsh-hmr` → `Plugin`（name `hmr`，inject `loader`、`timer`），Config 为 vendored schema
（`base`、`root` 默认 `['.']`、`ignored`、`debounce` 自然毫秒默认 100）；服务 `hmr`（`Key`、`*Hmr`）。

## 结论（1:1 功能面判定）

**done。** 可观察功能面与 DSH 一致：串行队列与事务语义、`WatchConfig` 记账、readiness 契约、
错误分类与 code frame，以及**运行期重组**（`ReconcileProfile` → app-boot 的 reconciliation）。
唯一不移植的是 ESM 模块监视/替换本身，属 PORTING §7 的产品决定（`Module` 图在 Go 里不存在），
后果写实在下一节。

| 面 | 状态 | 依据 |
| --- | --- | --- |
| `runExclusive` 串行、嵌套拒绝、卸载后可判 disposed、清理可重入 | 一致 | `TestSerializesMutationsRejectsNestingAndKeepsTheQueueUsableAfterFailure`、`TestCanDisposeHmrFromItsOwnTransactionWithoutWaitingOnItself`（文案逐字："HMR transactions cannot be nested"、"HMR is disposed"） |
| `watchConfig` 的重复路径记账（含符号链接别名）与释放 | 一致 | `TestCollapsesFilesystemAliasesBeforeRegisteringAnExactWatch`（"config path already registered: …"）；但**不装 watcher**，`refresh` 永不调用 |
| profile readiness 契约 | 一致 | `TestRejectsAProfileLauncherThatOmitsApplicationReadiness`（有 `profileContext` 无 `appReady` → "Profile HMR requires application readiness"） |
| `ReconcileProfile` 守卫（事务外 / 无 profile） | 一致 | `TestReconcileProfileGuards` |
| **`ReconcileProfile` 的重组本体** | **一致（2026-12-03 接线）** | `RecomposeProfile`（默认 Recomposer，由 `Plugin.Activate` 装配，见下节）+ `TestRecomposesTheRunningProfileFromItsPatchFile`：真实 profile 目录、真实改写补丁文件，被禁用的行停止、恢复后重新挂载，`Pending`/`RestartReason` 皆空 |
| ESM 模块监视/替换、`hmr/change`/`hmr/reload` | 不做（产品决定） | 见下一节 |
| `HandleError`（esbuild 错误分类 + `@babel/code-frame` 布局） | 一致 | `TestHandleErrorForwardsUnrecognizedFailures`、`TestHandleErrorFormatsCompilerSourceLocations` |

### 重组接线（2026-12-03 补齐，上一轮记为「可做未做」的那一项）

- **做法**：`RecomposeProfile(ctx, requiredIDs)` 就是 DSH `recomposeProfile` 在本构建里的那一半——
  `appboot.ReadProfilePatches(BinName, profile, nil)`（bundle 层 + profile 补丁文件 + home 补丁层 +
  命令行 overlay + 遥测开关）→ `appboot.ReconcileProfilePatches(loader, patches, BinName, requiredIDs)`
  （把完整补丁表应用到根 Include、判激活、告警/拒绝）。`Plugin.Activate` 把它装到 `Hmr.Recompose`，
  与 DSH「`reconcileProfile` 直接调 app-boot」等价，**不需要各 launcher 各自注入**（DSH 也没有这个注入点）；
  `Recompose` 仍是可替换字段，测试可替身。
- **与 DSH 的差别只有一半**：DSH 的 `recomposeProfile` 还发布 runtime resolution（`withResolution: true`），
  本构建 profile 没有运行期可发布的 package 表（app-boot PARITY 已记：解析表在启动时算好后只被查询），
  所以走 `withResolution: false` 那条路径；`RestartReason` 因此永远不会是 `package-moved`，
  `Pending` 永远为空（没有可比较的 ESM 模块），`module-comparison` 也不出现——DSH 里这两个值都描述
  「模块/包换了要重启」，本产品不存在该情形。
- **用户在插件页启用/停用后不再需要重启**：`plugin-manager` 的门改为 DSH 的 `ownerContext.get('hmr')
  !== undefined`（服务在即可重组），保存后立即重组，结果为 `applied`；只有没有 `hmr` 行的
  startup-only profile 才保持 `restart-required` + `no-hmr`（DSH 同）。证据：
  `plugin-manager.TestSetPluginEnabledAppliesWithoutARestartWithTheHostRecomposer`（真实 profile + 真实补丁写入，
  断言行在运行树里卸载/重新挂载）与 `apps/cli.TestWebProfileAppliesPluginEnablementWithoutARestart`
  （真实启动的 web profile 上同一断言）。

## 产品决定：不做 ESM 模块监视与替换（可审计说明）

决定来源：PORTING §7「HMR：内嵌产物不变化，实现接口、无事件」。这是产品决定（不是能力缺失），
本节把后果写实。

**1. 哪一段不做。** DSH `src/index.ts` 里除排队/记账以外的全部机器：`chokidar` 的模块根 watcher
（`root`/`ignored`/`debounce`、`externals` 外部依赖判定、`accepted`/`declined`/`stashed` 分类、
`planReplacement`/`stopPlanned`/`importRemaining` 的 fiber 替换与 `hmr/reload`），
`src/module-files.ts`（124 行，模块根与文件归属比较）、`src/package-manifest.ts`（330 行，
`package.json` 解析与清单缓存），以及 profile patch 文件的 `watchConfig` 安装（`refresh` →
`runExclusive(reconcileProfile)`、`restart required: …` 与 `changed modules keep running their previous
code until a restart: …` 两条告警）。

**2. DSH 怎么工作。** 它监视模块根与 profile 的 patch/manifest 文件：文件变了就按 ESM 载入缓存判断
「这是哪个插件模块」，把受影响插件的模块重新 import 并替换其 fiber（`hmr/reload`），profile 文件变了就
在事务里重组组织（`reconcileProfile`）。ZeoKeel 的插件是**编译进二进制的 Go 源码插件**，前端产物是
`embed.FS` 快照，运行期没有任何可替换的 ESM 模块；Go 也没有模块图可比较。

**3. ZeoKeel 里改东西会发生什么。**
- 改 `~/.zeokeel/profile/cordis.patch.yml`（或 profile 的 `package.json`）**不会**被察觉，也没有任何告警；
  DSH 会即时重组并在必要时打印 "restart required"。
- 设置页改配置 **立即生效**（`config-editor` → `appboot.ReconcileProfilePatches`），与本包无关。
- 插件启用/停用保存后**立即生效**：保存的补丁经 `plugin-manager` → `ReconcileProfile` →
  `RecomposeProfile` 重组正在跑的组织（缺的只是「文件变化自动触发」这一层，见第 4 点）。
- `WatchConfig` 仍可注册：重复路径、符号链接别名去重、释放都照 DSH 记账，只是 `refresh` 永不调用。

**4. 用户需要重启吗。** 手工改 profile 文件后需要（没有 watcher 去察觉它）；插件页的启用/停用与设置页的
配置改动都**不需要**（两者都走 app-boot 的 reconciliation，立即生效）。

**5. 浏览器会怎样。** 不产生 `hmr/reload`，所以不存在「服务端换掉插件代码后通知浏览器」这条路径
（事件名作为常量保留，`EventChange`/`EventReload` 从不 emit，监听者收不到任何 HMR 事件）。
浏览器侧与图有关的行为走 `client/hmr` 的 `pluginEvents/follow`（见该包 PARITY）：页面加载后即取 baseline；
本包不发帧，页面不会因 HMR 而刷新或热替换。

**为什么可以不做（等价条件）。** 只有当「插件是运行期可替换的 ESM 模块」时，监视+替换才有可观察效果。
本产品的插件模型（编译期链接的源码插件 + 内嵌前端产物）不成立该前提，所以省略后与 DSH 的可观察行为
等价；剩下的差异只有「改源码要重新编译/重启」，那是 M6 产品决定的一部分。

## 未移植（非宿主行为）

- `src/module-files.ts`（124 行）与 `src/package-manifest.ts`（330 行）：模块根枚举、包 `package.json`
  解析与「哪个文件属于哪个模块」的比较，只被 ESM 热替换使用 → 见「产品决定」一节。
- 文件监视与事件（`src/index.ts` 的 watcher 安装、`hmr/change`/`hmr/reload` 的 emit、patch 文件的
  `watchConfig` 安装）：见「产品决定」一节。

两条都是产品决定（PORTING §7）；可观察结果等价，见该节的「为什么可以不做」。

## 偏离

1. 事务成员判定用调用方 goroutine 的 id（DSH 用 AsyncLocalStorage）；在事务内另起 goroutine 做的事
   不算在事务里。
2. `WatchConfig` 只注册与记账，不建立 watcher；`refresh` 回调永不调用（DSH 在文件变化时经
   `runReload` 调用）。`Hmr.Config` 的 chokidar 选项（`awaitWriteFinish` 等）不建模——它们是 TS 类型扩展，
   没有 schema 字段。
3. 不打印 DSH 的 `watching %o` / `watching %o in %s` 日志：本产品并不监视，打印会误导。
4. `handleError` 无颜色：DSH 的 `@babel/code-frame` 在 TTY 下上色，Go 固定无颜色布局（测试固定该字节）。
5. 重组没有可发布的 runtime resolution，故走 app-boot 的 `withResolution: false` 路径：`Pending` 恒空、
   `RestartReason` 只可能是空（`package-moved` 需要发布解析表）。`recomposeProfile` 因而不另设 `running`
   选项——Go 的重组不先停行再重启，Loader 的包含树更新自己完成该顺序。

## 测试

`go test -tags purego -count=1 -p 1 ./packages/boot/hmr/` → ok（8 个用例，含真实 profile 的重组用例
`TestRecomposesTheRunningProfileFromItsPatchFile`）；`-race` → ok。
调用方证据：`./packages/boot/plugin-manager/` 与 `./apps/cli/` 的「保存后已应用、无重启」用例。