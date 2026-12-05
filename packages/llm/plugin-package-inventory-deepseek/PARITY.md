status: done

# PARITY — packages/llm/plugin-package-inventory-deepseek

DSH: `packages/llm/plugin-package-inventory-deepseek`
(`@deepseek-ai/dsh-plugin-package-inventory-deepseek` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-plugin-package-inventory-deepseek` → `*Plugin{}` (plugin name
`plugin-package-inventory-deepseek`, inject `['agents', 'deepseekLlmApiExtensions', 'loader']`, Config
`{enabled?: boolean}` default `true`). No service and no Remote method: the plugin contributes the
top-level request field `dsh_plugin_packages` to official DeepSeek requests.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (Config, `apply`, `activeEntries`, `collectActivePluginPackages`, `compareWireText`) | `index.go` |
| `src/index.ts` (`barePackageName`, `identityFromManifest`, `barePackageManifest`, `nearestManifest`, `PackageIdentityResolver`) | `identity.go` |
| `src/types.ts` | `types.go` |
| — | `url.go` (Go-only: `file://` → filesystem path, DSH's `fileURLToPath`) |
| `tests/inventory.spec.ts`, `tests/private-package-composition.spec.ts` | `index_test.go` (see the coverage note) |

## Wire value

`{"version":1,"packages":[{"name":"…","version":"…"}]}`: identities of active, non-structural Loader
entries plus the requesting Agent's standing preset rows; deduplicated by `name`/`version` and sorted
by name then version. Entries with no package identity (loose modules, `cordis:` builtins, non-file
URLs, manifests without a `name`) are omitted; an unreadable manifest warns once per module and omits
that package only.

## Deviations

1. **Package resolution without Node.** DSH resolves a bare specifier through
   `createRequire(anchor).resolve.paths(...)` or the profile's `pluginPackages` service, and a relative
   or absolute module through `new URL(...)` + `fileURLToPath`. **When the profile supplies the
   `pluginPackages` service, Go uses exactly that lookup and nothing else** — `PackageOf(name, anchor)`
   for every anchor, with DSH's "service present ⇒ no `createRequire` fallback" rule — so a bundle's
   package selection decides the resolved copy, as in DSH. Without the service, Go walks `node_modules`
   from each anchor directory upward (Node's own lookup order) and, when that misses, asks the Loader's
   registered package roots (`loader.ResolveRegisteredPackage`) — the place a Go build materializes a
   package that a DSH deployment would have installed under `node_modules`. Anchors are the entry's tree
   base URL, the host base and the preset `useHostBase` base, in DSH's order and deduplicated (DSH also
   includes `import.meta.url`; an embedder's own module URL has no Go counterpart).
2. **`enabled` is a pointer.** DSH's Config has `enabled?: boolean` with schema default `true`; Go keeps
   `*bool` so "absent" and "false" stay distinguishable after `schemastery.Parse` (the schema default
   still fills a missing value, as the settings page renders it).
3. **Text order is Go string order.** DSH's `compareWireText` uses JavaScript `<` (UTF-16 code units);
   Go compares bytes. The two orders agree for all BMP characters and differ only for astral-plane
   characters in a package name/version, which npm names cannot contain.
4. **Warnings use the kernel logger.** DSH logs `'… for %s: %o'` with a structured error argument; Go
   logs one rendered line through `ctx.Logger().Warn` (the kernel logger takes a message and fields).
5. **`sessionId`/preset lookup.** DSH reads `ctx.agents.get(sessionId)` and
   `presets.inspectCompositions(agent.ctx)`; Go uses the same services (`agents.Get`,
   `InspectCompositionsFor`) and the same "no matching or joined live agent → host inventory only"
   fallback.

## 未移植

无。

## 测试覆盖说明

`plugin_packages_test.go` 覆盖服务路径本身：有 `pluginPackages` 服务时按 bundle selection 解析
（bundle 声明并选中的副本优先于 profile hoist 的副本），服务解析不到的包按 DSH 的"服务存在即不回落"规则
省略，选中之后又能解析（`TestResolvesThePackageABundleSelectsThroughTheService`、
`TestOmitsAPackageTheServiceCannotResolve`）。

`index_test.go` 用真实 Loader、真实 `node_modules` 目录与真实扩展注册表覆盖：默认贡献/显式关闭、活动
条目与并行版本去重、不可读清单（非法 JSON / `null` / 删除）与只保留可读包、仅标记 `type` 的松散模块、
无版本/私有包按名上报、版本元数据与包名缺失、无匹配 Agent 时只用宿主清单、跳过 `cordis:` 与非 file
URL、按 `sessionId` 展开预设行、卸载后字段撤销、`@scope/…` 与普通裸子路径、绝对路径与 `file://` 模块
（`TestResolvesScopedAndUnscopedBareSubpathsAndFileModules`）、无清单的裸条目被省略
（`TestOmitsBareEntryWithNoPackageManifest`）。DSH 用 `ctx.loader.internal.import` 替身放行任意模块名，
Go 用 Loader 的 `Lookup` 替身达到同一效果。

## 未移植（非宿主行为）

无（`locale/*.json`、README 由 DSH 前端/文档产物提供）。