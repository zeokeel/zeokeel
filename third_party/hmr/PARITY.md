status: done

# PARITY — third_party/hmr

DSH: `vendor/hmr`（`@deepseek-ai/cordis-plugin-hmr`，vendored `@cordisjs/plugin-hmr` 1.0.15）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`hmr` 服务、`Config`、`Plugin`、`ResolveBaseDir`） |
| `src/error.ts` | `error.go`（`HandleError`、`CodeFrame`、`Describe`） |
| — | `hmr_test.go` |

Loader row `@deepseek-ai/cordis-plugin-hmr` → `Plugin`（inject `loader`、`timer`），服务 `hmr`
（`Key`、`*Hmr`）。DSH 的 profile 用 `@deepseek-ai/dsh-hmr`（`packages/boot/hmr`）而不是这一行。

## 结论（1:1 功能面判定）

**done。** 除「文件变了就重载」外，本包的每一项都有实现并逐项测过；那一项是 PORTING §7 的产品决定，
在本产品里没有作用对象，因此不影响 1:1 的功能面：

| 面 | 状态 | 依据 |
| --- | --- | --- |
| `Config` schema（`base`、`root` 默认 `['.']`、`ignored` 四项、`debounce` 自然毫秒默认 100） | 一致 | `TestConfigDefaults`、`TestConfigRejectsValuesDSHRejects`（非数组 `root`/`ignored`、小数/负 `debounce`、非字符串 `base` 都被拒） |
| `baseDir`（`new URL(base || '.', ctx.baseUrl)`：先取 Loader 的 base URL，否则取工作目录） | 一致 | `TestServiceSurface`（`base: sub` → `<loader base>/sub`） |
| `getOuterStack()` | 一致 | 返回空切片（DSH 里唯一一行被注释掉，实际就是 `[]`） |
| `getLinked(url)` | 等价 | Go 无 ESM 载入缓存 → 恒为空；DSH 对未缓存的 url 也返回 `[]`，对已缓存模块才返回 linked urls（见偏离 2） |
| `handleError` + `CodeFrame`（`@babel/code-frame` 无颜色布局） | 一致 | `TestHandleErrorForwardsUnrecognizedFailures`（vendored 的宽松判定：`errors` 数组每个元素 `text` 为真值）、`TestHandleErrorFormatsLocations`（含无 location 与源文件消失） |
| chokidar 监视、模块图、`hmr/change`/`hmr/reload` emit | **不做（产品决定）** | 见下一节 |

## 产品决定：不做文件监视与模块替换（可审计说明）

决定来源：PORTING §7（同一条决定覆盖 `boot/hmr`、`client/hmr` 与本包）。

**1. 哪一段不做。** DSH `src/index.ts` 的 `[Service.init]` 全部机器：`loadDependencies`（从
`process.argv[1]` 的静态图取 `externals`）、`chokidar` 的 `watch(root, {...})`、`analyzeChanges`
（`accepted`/`declined`/`stashed` 分类）、`partialReload`（重新 import 受影响插件模块并换 fiber）、
`loader.exit()` 的全量重载分支、`Include.refresh()` 的配置刷新，以及 `hmr/change`、`hmr/reload`
两个事件。

**2. DSH 怎么工作。** 监视模块根；文件变化时按 Node 的 ESM 载入缓存判断该文件属于哪个插件，重新 import
并把插件 fiber 换掉（部分重载），框架自身的文件变化则整进程退出重启（全量重载）；不属于任何插件的
变化发 `hmr/change`，替换完成发 `hmr/reload`。ZeoKeel 的插件是编译进二进制的 Go 源码插件，运行期没有
可替换的 ESM 模块，也没有模块图可比较；`include` 的配置刷新在本仓库由 `config-editor` 主动触发。

**3. ZeoKeel 里改东西会发生什么。** 改源码/前端产物：不会被察觉，需重新编译并重启 `zeokeel web`。
改 profile 配置：本包不会察觉（没有 watcher）；设置页的改动由 `config-editor` 直接生效
（`appboot.ReconcileProfilePatches`），手工改盘上的文件需重启。改配置**不会**报错，也不会打日志——
与 DSH 的差别只是「DSH 会重载/重组，ZeoKeel 什么也不做」。

**4. 用户需要重启吗。** 需要：改插件源码或前端产物、改盘上的 profile 文件、插件启用/停用，都要重启
`zeokeel web`；设置页的配置改动不需要。

**5. 浏览器会怎样。** 不 emit `hmr/reload`，所以不会出现「服务端换了插件代码、浏览器随之重载」的路径；
事件名作为常量保留（`EventChange`/`EventReload`），监听者永远收不到事件。浏览器侧的图/配置更新走
`client/hmr` 的 `pluginEvents/follow`，与本包无关。

**为什么可以不做（等价条件）。** 只有当「插件是运行期可替换的 ESM 模块」时，监视才有可观察效果；
本产品的插件模型不成立该前提，所以省略后与 DSH 的可观察行为等价（差别是改源码必须重新编译/重启，
那是产品决定的一部分）。此外 DSH 的 `watching %o` / `watching %o in %s` 启动日志也不打印——本产品并不
监视，打印会误导。

## 未移植（非宿主行为）

（无。本包没有浏览器半边；不做的部分全部是上述产品决定，不属于「未移植的能力」。）

## 偏离

1. 事件名是常量而非 emit 点；监听者不会收到任何 HMR 事件（产品决定，见上）。
2. `getLinked` 恒为空：Go 没有 ESM 载入缓存，而 DSH 的返回值只在「该 url 已被载入」时非空。
   `Instance` 的 `--expose-internals` 前置检查（`this.ctx.loader.internal`）在 Go 无对应物，故不报该错。
3. `handleError` 的判定沿用 **vendored** 的宽松版本（`errors` 是数组且每个元素 `text` 为真值），
   与 `packages/boot/hmr` 的严格版本（`text` 必须是字符串）不同——两处在 DSH 里本来就不同，Go 照抄。
4. `CodeFrame` 不产生 ANSI 颜色（DSH 的 `@babel/code-frame` 在 TTY 下上色）；测试固定无颜色输出。

## 测试

`go test -tags purego -count=1 -p 1 ./third_party/hmr/` → ok（5 个用例：Config 默认值、Config 拒绝非法值、
`baseDir` 与服务面、`handleError` 的两条路径）；`-race` → ok。