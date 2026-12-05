status: done

# PARITY — packages/client/hmr

DSH: `packages/client/hmr` (`@deepseek-ai/dsh-client-hmr` v0.2.3-alpha.3). Host half only; the
browser half (`src/client/**`) ships as the embedded DSH build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`client-hmr` plugin, Config) |
| `src/plugin-events.ts` | `plugin_events.go` (`pluginEvents` service, `pluginEvents/follow`) |
| `src/types.ts` | `types.go` (`PluginsEventFrame` wire shape) |
| `tests/plugin-events.host.spec.ts` | `plugin_events_test.go` |
| `tests/node-half.host.spec.ts` | `index_test.go` (activation + Config), `plugin_events_test.go`, `e2e_test.go`; the bundle stat poll is a product decision (see below) |
| — | `e2e_test.go` (real Gateway over `/api/remote.mux`), `schema_json_test.go` (helper) |

## 结论（1:1 功能面判定）

**done。** 宿主可观察面全部按 DSH 工作，唯一的缺口是「宿主自己发现 client bundle 变了」这一能力，
它是 PORTING §7 的产品决定且在本产品里没有作用对象（内嵌产物运行期不变），因此不影响 1:1 的功能面：

| 面 | 状态 | 依据 |
| --- | --- | --- |
| `pluginEvents` 服务 + `pluginEvents/follow` 流 | 一致 | baseline → graph / rebuilt 帧逐字节相同（`TestFrameWireShape`；`e2e_test.go` 走真实 `/api/remote.mux` WebSocket） |
| 图变更转发（含 synced 配置） | 一致 | `TestBaselineThenGraphAndRebuiltIncrementsInOrder`、`TestNonOwnerReceivesSchemaDefaultsWhileOwnerReceivesConfiguredValues` |
| 卸载结束所有打开的流 | 一致 | `TestEndsOpenStreamsAndReleasesListenersWhenUnloaded` |
| 已取消的信号在 baseline 前失败 | 一致 | `TestRejectsAFollowWhoseSignalIsAlreadyAborted`（DSH `throwIfAborted`） |
| `pollIntervalMs` 校验 | 一致 | schemastery `number().step(1).min(1).default(500)`，JSON 形状对已发布 schemastery 的 `toJSON()`（`TestConfigSchemaShape`，含 0.5/0/-1 拒绝与缺省 500） |
| bundle stat 轮询 → `clientModules.rebuilt` | **不做（产品决定）** | 见下一节；`clientModules.Rebuilt` 本身已移植并有测试（`packages/client/modules`），只是本插件不轮询、不触发 |

## 产品决定：不做 bundle stat 轮询（可审计说明）

决定来源：PORTING §7「HMR（`boot/hmr`、`client/hmr`、`vendor/hmr`）：内嵌产物不变化，实现接口、无事件」，
并在本节记录其后果。**这不是能力缺失，而是本产品的产物模型决定的。**

**1. 哪一段不做。** DSH `src/index.ts` 里 `apply()` 的整个 bundle 监视块：`watched` 表、`bundleStat` /
`sameBundleStat`、`watchRow`（启动快照比对）、`pollWatches`（`setInterval(pollIntervalMs)`）、`syncWatches`
（跟随 `clientModules.onGraphChanged` 增删监视），以及 `ctx.effect('client-hmr: bundle watches')` 里安装的
interval。约 100 行，唯一的出口是 `ctx.clientModules.rebuilt(id)`。

**2. DSH 怎么工作。** 客户端 bundle 是磁盘上的文件；插件每 `pollIntervalMs`（默认 500 ms）对每个图行的
bundle 做一次 `statSync`，比较 `mtimeMs/ctimeMs/size`，与上一次发布值不同就调用
`clientModules.rebuilt(id)`。`rebuilt` 产生新 rev、触发图变更，`pluginEvents` 向浏览器发
`{type:'rebuilt', id, rev}`，浏览器半边据此重新 import 那一行的 bundle 并热替换。DSH 用轮询而不是
inotify 是刻意的（注释写明：网络挂载不产生 inotify 事件）。

**3. ZeoKeel 里改东西会发生什么。**
- 前端产物来自 `embed.FS`（已发布的 DSH 前端包），运行期字节不变；没有「重建」这件事，改源码要重新
  `make frontend` **并重新编译/启动** `zeokeel web`。所以即使装了轮询，它永远不会看到变化。
- 改**配置**：设置页走 `config-editor`，它直接调 `appboot.ReconcileProfilePatches`，改动**热生效**；
  生效后若客户端图（行或 synced config）随之变化，`clientModules` 的 flush 会通知本包，本包向所有
  follower 发 `graph` 帧（帧形状与 baseline→graph→rebuilt 的顺序由 `e2e_test.go` 在真实
  `/api/remote.mux` 上断言；浏览器实际渲染未在本仓库实测）。手工改盘上的 `cordis.patch.yml` 不会被察觉
  （DSH 靠 `boot/hmr` 的文件监视，见该包 PARITY）。
- `pollIntervalMs`：照 DSH 校验（`step(1).min(1).default(500)`），但**不生效**——改成任何合法值都不改变行为，
  也不报错。

**4. 用户需要重启吗。** 前端产物：不需要热更新，因为它不会变；升级 ZeoKeel 后按正常流程重启即生效。
配置：设置页改的立即生效；手工改盘上的 profile 文件需重启 `zeokeel web`（`boot/hmr` 未装文件监视）。

**5. 浏览器会怎样。** 浏览器半边是 DSH 发布的 `@deepseek-ai/dsh-client-hmr` 产物，未改一行：它连
`pluginEvents/follow`、吃 `baseline`、吃 `graph`（synced 配置/图结构变化——帧的消费逻辑属 DSH 前端产物，本仓库只断言帧序列）、吃
`rebuilt`（重新 import 某行 bundle）。在 ZeoKeel 里最后一路永远收不到帧，因此不会有热替换动作；
页面不会因此报错或退化（该分支只是不会触发），需要新 bundle 时刷新页面即可（而新 bundle 只在重启后才有）。
浏览器半边的重连/重取 baseline 行为属 DSH 前端自身实现，本仓库不断言。

**为什么可以不做（等价条件）。** 只有当「运行期磁盘上的 client bundle 会变」时，轮询才有可观察效果；
本产品的产物是编译进二进制的 `embed.FS` 快照，该前提不成立，所以省略轮询与 DSH 的可观察行为等价
（除了 DSH 会多发 `rebuilt` 帧——而它在本产品里不可能发生）。

## 未移植（非宿主行为）

- `src/client/**`、`tests/transport.client.spec.ts`、`tests/generated-remote-stub.ts`（浏览器半边）：
  由已发布的 DSH 前端产物提供，按 CONVENTIONS §3 不移植。
- `tests/node-half.host.spec.ts` 的 6 个 bundle 监视用例（watch/unwatch、图变更增删监视、启动快照竞争、
  ctime 变化、删后重现、rename 竞争）：它们断言的正是上面「不做」的那段代码，故不移植；被断言的**可观察
  结果**（`rebuilt` 帧到达 follower）由 `e2e_test.go` 用 `clientModules.rebuilt` 直接驱动同一个出口覆盖。

## Deviations

1. **No bundle watch (PORTING §7).** See the auditable section above: the stat poll is not installed
   and this plugin never calls `clientModules.Rebuilt`. `pollIntervalMs` is validated and unused.
   Graph changes and any rebuild published by `clientModules` still reach every follower.
2. **Principals.** `principalOf(invocation)` is the Gateway invocation's Peer principal; direct
   Go callers pass nil (the owner).
3. **Streams.** `Follow` yields through a callback; an already-cancelled signal fails before the
   baseline (DSH `throwIfAborted`); unloading ends open streams without error.

## 测试

`go test -tags purego -count=1 -p 1 ./packages/client/hmr/` → ok（8 个用例：激活与配置校验（含
`pollIntervalMs` 拒绝与缺省）、`pluginEvents/follow` 的 baseline/graph/rebuilt 帧与 owner/非 owner 可见性、
卸载结束流、线格式、schema JSON、真实 Gateway `/api/remote.mux` 端到端）；`-race` → ok。