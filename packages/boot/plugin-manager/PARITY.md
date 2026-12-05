status: done

# PARITY — packages/boot/plugin-manager

DSH: `packages/boot/plugin-manager` (`@deepseek-ai/dsh-plugin-manager` v0.2.3-alpha.3).

This build runs **source plugins only** (HANDOFF §7 D6): the manager lists the
rows the compiled-in registry mounted, enables and disables them, selects and
deselects bundle layers, reads local package display metadata, serves a bundle's
detail document and its images, and refuses installation, removal, updates, and
the marketplace with DSH's own failure shapes. The pnpm-backed half of the DSH
package (package operations, install controls, install logs, npm-CDN detail
reads, plugin references) is not ported.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (PluginManager, `listPlugins`, `setPluginEnabled`, `listBundles`, `setBundleEnabled`, `registries`, `change`, `reload`, `diskState`) | `index.go` |
| `src/index.ts` (`installBundle`, `updateBundle`, `removeBundle`, `waitForInstall`, `cancelInstall`, `inspect`, `listVersions`, `listVersionExemptions`) | `unsupported.go` (DSH's pre-pnpm answers, then the product-decision refusal; see 未移植) |
| `src/index.ts` (`setVersionExemption`) + `app-boot` `src/profile-compatibility.ts` (`setProfileVersionExemption`, `validatePluginVersionExemption`) | `version_exemption.go` (writer; the reader half is `app-boot`'s `ReadProfileCompatibility`) |
| `tests/` exemption cases | `version_exemption_test.go` (grant/revoke/refusals/damaged file/unchanged repeat) |
| `src/install-spec.ts` (`parseInstallSpec`, `pinnedGitOrigin`; `dependencySpec` unported) | `install_spec.go` |
| `tests/install-spec.spec.ts` (`parseInstallSpec`, `pinnedGitOrigin` tables) | `install_spec_test.go` |
| — | `refusal_shapes_test.go` (spec-level `inspect` answers, pre-pnpm install/update/remove rejections) |
| `src/index.ts` (`readBundleDetail`, `serveDetailFile`) | `detail.go` |
| `src/bundle-detail.ts` | `detail.go` (`listedBundle`, `bundleFiles`, `readBundleImage`, `detailImageResponse`) |
| `src/tools.ts` (`plugin_manager`) | `tools.go` (`ToolsPlugin`, `definePluginManagerTool`, `withNextStep`) |
| `../app-boot/src/package-meta.ts` (`readPluginMeta`), `../app-boot/src/profile-resolution/service.ts` (`PluginPackages`) | `packages/boot/app-boot/package_meta.go` (`PluginPackages`, `ReadPluginMeta`, `BarePackageName`) |
| `tests/bundle-detail.spec.ts` (all cases whose answer this build can produce: the `meta.detail` document and README fallback, the image route and its refusals, the no-published-version `none` answer, the offered bundle's unavailable-CDN refusal, and a listed bundle whose directory is gone) | `detail_test.go` |
| `tests/tools.spec.ts` (source-plugin cases) | `tools_test.go` |
| `src/patch.ts` | `patch.go` (`WritePluginEnabled` is the exported form the CLI's `plugin enable`/`disable` uses; `WritePluginConfig` and `WritePluginInsert` are Go-only siblings for the CLI's `plugin config` and `plugin add`) |
| `src/types.ts` | `types.go` |
| `src/catalog.ts` (`bundleCatalogEntry`) | `packages/extensions/creation-recommendations/skill.go` (`catalogEntry`; the on-demand recommendation skills are its only callers) |
| `src/error.ts` (`PLUGIN_MANAGER_ERROR_CODES`, `PluginManagerError`) | `index.go` (`ErrorProfileReadFailed` / `ErrorUnavailable`, `pluginManagerError`) |
| `src/failure.ts` (`ManagementFailure`) | `index.go` (`managementFailure`), `types.go` (`ManagementError`) |
| `src/operations.ts` (`bundleManifest`, `saveManifest` only) | `bundles.go` |
| `src/index.ts` (`readBundles`, `listing`, `selectBundle`, `bundleRows`, `declaredRows`, `protectsManager`) | `bundles.go` |
| `@deepseek-ai/dsh-host-plugin-inventory` `readPluginInventory` (entries half, including `meta`) | `inventory.go` |
| `tests/patch.spec.ts` | `patch_test.go` |
| `tests/manager.spec.ts`, source-plugin cases | `manager_test.go` |
| — | `e2e_test.go` (real Gateway over `/api/remote.mux` and `/api/pluginManager/*`) |
| `packages/boot/app-boot/src/profile.ts` `resolveBundleDir`, `bundlePatchPaths` (plugin-manager's `bundleManifest` needs them) | `packages/boot/app-boot/bundle_access.go` (Go-only accessors over the existing unexported resolver) |

## Loader row and public API

Loader row `@deepseek-ai/dsh-plugin-manager` → `Plugin` (name `plugin-manager`,
inject `loader`, `profileContext`; `Config` = DSH's full schema — every
pnpm-facing field is validated and unused). Service `pluginManager`
(`Key`, `*PluginManager`).

Remote namespace `pluginManager`, methods registered with `gateway.Register`:
`listPlugins`, `setPluginEnabled`, `listBundles`, `setBundleEnabled`,
`registries`, `listVersionExemptions`, `waitForInstall`, `cancelInstall`,
`readBundleDetail`, `setVersionExemption` — served; `installBundle`,
`updateBundle`, `removeBundle`, `inspect`, `listVersions` — refused with DSH's
result shapes (see 未移植). The `GET /api/plugin-manager/detail-file` Fetch route is
registered when the Connection service is mounted.

Two Loader rows: `@deepseek-ai/dsh-plugin-manager` (`Plugin`) and the
model-facing `@deepseek-ai/dsh-plugin-manager/tools` (`ToolsPlugin`, name
`plugin-manager-tools`, inject `tools`, `pluginManager`, `sandboxPolicy`). The
tool's action set, paging (`offset`/`limit`, `total`, `nextOffset`), the
GUI-only fields it drops (`meta` on plugin rows and bundle rows, `update` and
`listedByDefault` on bundles), `nextStep` for a non-`applied` change, and the
danger-full-access approval before anything runs are DSH's. The row is
`disabled: true` in the base bundle, so only a preset that enables it runs the
tool.

`listPlugins` returns DSH's `PluginInfo`: `entryId`, `moduleName`, `enabled`,
`fiberPhase` (`pending`/`loading`/`active`/`failed`/`unloading`/null),
`diagnostic`, and either `patchId` or a `readOnlyReason`
(`management-required` for `PROTECTED_PLUGINS` and for the manager's own row,
`unaddressable` for a row without a unique profile patch target).
`setPluginEnabled` saves the toggle in `cordis.patch.yml` through the
comment-preserving edit of `src/patch.ts`, then reloads: with a live HMR
service it recomposes inside `hmr.runExclusive`, so the saved toggle applies to
the running tree (`application: "applied"`). The gate is DSH's
`ctx.get('hmr') !== undefined` — the composed `hmr` service always recomposes
(`packages/boot/hmr` installs app-boot's recomposition in its own `Activate`).
Only a startup-only profile without the `hmr` row takes DSH's other path: the
saved patches are checked by composing them and the change reports
`application: "restart-required"`, `restartReason: "no-hmr"`.

## Deviations

1. **No package-moved restart reason.** Live recomposition is wired
   (2026-12-03): `change`/`reload` apply through `ctx.get('hmr')`, the manager
   runs inside `hmr.runExclusive` and reports `applied` with the
   reconciliation's warnings. The only restart reason DSH's HMR can add,
   `package-moved`, needs a runtime resolution to publish, which this build's
   profile does not carry (app-boot PARITY), so `ReconcileProfile` never sets it;
   a startup-only profile still reports `restart-required`/`no-hmr` exactly as
   DSH does without the `hmr` row. Evidence:
   `TestSetPluginEnabledAppliesWithoutARestartWithTheHostRecomposer` (the real
   composed rows stop and start in the running tree) and
   `TestSetPluginEnabledSavesWithoutApplyingInAStartupOnlyProfile` (no `hmr`
   row), `TestSetPluginEnabledOverTheRealGatewayAppliesLive` (the wire envelope
   `application: "applied"` over the real gateway), plus `apps/cli`'s
   `TestWebProfileAppliesPluginEnablementWithoutARestart` on the real booted web
   profile.
2. **Package lookup stands in for the Node module resolver.** DSH resolves a
   specifier through the Node ESM resolver and reads `locale/*.json` plus the
   exported `./icon`. Go has no module resolver: `appboot.PluginPackages`
   locates a package by name in the profile's `node_modules` and the
   installation's embedded browser halves (`frontend.FS dist/packages`), and
   reads `./icon` through the manifest's `exports` map, honouring Node's rule
   that a package with an `exports` map hides every unlisted file (so the
   manifest's own `name`/`description`/`icon` are display metadata only when
   `./package.json` is exported). Display text, language-file rules, icon rules
   and the 256 KiB limit, and every diagnostic, are DSH's.
   Consequence: a **host-only** package has no embedded browser half, so its
   `meta` is absent unless the package is installed under the profile — the
   wire field is optional and the client falls back to technical names, as DSH's
   schema documents. An invalid `dsh.bundle.listedByDefault` declaration now
   surfaces beside `meta.error`, as in DSH.
3. **No version *comparison* in this package; the writer is ported.** This
   build's compiled-in plugins declare no `engines.dsh`, so this manager's own
   listing never reports `incompatible-version`. A profile's third-party rows
   **are** checked: `app-boot`'s startup preflight evaluates `engines.dsh`/peer
   ranges against `compatibility.json`, so `setVersionExemption` genuinely grants
   or revokes admission there (`version_exemption.go` ports DSH's writer:
   validation, `acceptRisk`, exact runtime version, file lock, DSH's 2-space
   JSON in the file's own key order, mode 0600, and its exact refusals).
   `listVersionExemptions` reads the same file (a missing file authorizes
   nothing; a rejected record is reported as a warning, as DSH's reader does).
4. **No update eligibility.** `BundleInfo.update` is never reported: DSH derives
   it from a registry/Git saved spec, and this build never replaces a package,
   so the client offers no update affordance (a DSH-listed `update` would invite
   a call that is refused).
5. **The installation's bundle set** is the embedded `dist/bundles` tree, not the
   `dsh` installation manifest's `dependencies` (`appboot.InstallationBundleNames`).
6. **Profile manifest writes** sort object keys (Go maps have no insertion
   order) and are atomic with mode 0600; DSH keeps insertion order.
7. **Patch document rendering.** A block-style patch keeps every item's text,
   its comment run, the header and the trailing comment byte for byte. A
   flow-style patch (`[]`, and what DSH writes after one edit) is re-rendered from
   the parsed model, as eemeli does, which drops inline comments inside a flow
   item. Adding an override to a block patch renders it as a block item
   (`- id: x` / `  disabled: true`).
8. **`registries().resolved` is always null** — DSH reads it from pnpm; this
   build runs no package manager, which is also DSH's answer when pnpm cannot be
   read. The configured registry and fallbacks are normalized the same way.
9. **The root Include row is listed** as an unaddressable plugin row (DSH lists
   it too), but its module name here is the kernel builtin `cordis:include`
   rather than `@deepseek-ai/cordis-plugin-include`, so it carries
   `unaddressable` instead of `management-required`.
10. **`plugin-manager/operation`** diagnostics are emitted (started/settled) and
    `plugin-manager/changed` is emitted on every saved change, as DSH does.
    **安装/更新进度事件（2026-12-03 补齐）**：三个事件名、载荷类型与发出点按 DSH 落地在
    `events.go`——`plugin-manager/install-log`（`PluginInstallLogChunk`，字段序与可选
    `requestId`/`exitCode` 同 DSH，未结束的块不写 `exitCode` 键、结束的块写 `exitCode: null`）、
    `plugin-manager/install-state`（`PluginInstallProgress`，`phase` + `installing` 时的
    `attempt{registry,index,total}`）、`plugin-manager/update-state`（`PluginUpdateProgress`）。
    本构建跑不了 pnpm，所以发出点落在"没有可用安装器"的等价路径上，与 DSH 相同：
    - `installBundle`：合法的 spec（不触发 `invalid-spec` 那一步，DSH 在那之前就抛出，因而不发事件）
      → 先发 `install-state {phase:"installing", attempt:{registry, index:1, total:<plan 长度>}}`
      （注册表计划由新移植的 `RegistryPlan` 给出，`attempt.total` 因此与 DSH 一致），再发一条
      `install-log {argv:["pnpm","add",spec,…], cwd:<profile>, stream:"stderr", text:<不支持诊断>,
      exitCode:null}`；答案的 `registries` 里带这次"问过"的注册表。这正是 DSH 在 pnpm 起不来时的
      可观察序列（`runPnpm` 的 catch 分支：一条 stderr 块 + `exitCode: null`），只是诊断文本换成产品决定。
      没有 `requestId` 时只发 `install-log`（DSH 的 phase 播报无 requestId 即静默）。
    - `updateBundle`：DSH 在**任何**判断之前先播 `checking`，所以每条拒绝路径（含
      `invalid-spec` 与被产品决定拒绝）都恰好发一条 `update-state {step:"checking"}`，之后不再有
      `removing`/`installing`/`restoring`（那三步要 pnpm）。
    - `applying`/`cancelling` 仍永不发出：前者要求安装成功后才加载 bundle，后者要求存在进行中的
      安装（`cancelInstall` 恒答 `not-running`，与 DSH 对未知 requestId 的答案一致）。
    测试：`events_test.go`（线形状与字段序、上面两条序列、无 requestId 的静默、`invalid-spec` 零事件、
    `updateBundle` 只 `checking`、载荷通过转发白名单的 JSON 无损校验）、
    `registry_plan_test.go`（DSH `registry.spec.ts` 的 `registryPlan` 全表）。

11. **`setVersionExemption` 是真正的写操作**：`version_exemption.go` 按 DSH 的
    `setProfileVersionExemption` 落地（校验、`acceptRisk`、必须等于当前运行版本、`compatibility.json`
    文件锁 + 原子写、DSH 的两空格缩进与文件内键序、0600），失败按 DSH 原文进 `operation-error`；
    `change` 增加可选的 operation identity（target = 规范包名、version），使 `plugin-manager/operation`
    记录与 DSH 一致。它在 `app-boot` 的启动预检里**真的会改变准入**（`compatibility_preflight.go`
    读取同一文件的豁免）。
12. **`ChangeResult` 带齐全包的 wire 字段**：`packageResult`（以及它的 `PackageResult` 结构）、
    `pendingBuilds`、`approvedBuilds`、`registries`、`failedAt` 按 `lib/typert.remote-client.js` 的
    `pluginManager/*` 结果 schema 声明为可选字段——本构建不跑 pnpm，所以永远是缺席；声明它们的目的是
    让 7 个变更方法（`setPluginEnabled`/`setBundleEnabled`/`installBundle`/`updateBundle`/`removeBundle`/
    `setVersionExemption`/`waitForInstall`）的线上形状与描述符逐字段一致，将来接回安装层只需填值。
    `registries` 的元素类型是 `*string`（DSH `Registry` 是 `string | null`）。
13. **`PluginSpecInspection` 的 accepted 形状带显式 `null`**：发布描述符把 `bundle`
    （`null | false | true`）和 `registry`（`null | string`）标成**必填**，所以
    `types.go` 的 `MarshalJSON` 按 DSH 的字段序输出 accepted 记录（`status, kind,
    bundle, registry, name?, version?, description?, host?`，未知时写 `null`），refused
    记录只写 `status, problem, reason, registries?`。DSH 的 `name/version/description/host`
    也按此序。
14. **`no readable package.json at the path: <原因>` 的 `<原因>`** 是 Go 的 JSON/IO 错误文本
    （DSH 是 JS 的 `Error.message`）；前缀与结构一致，只有括号后的措辞因语言而异。
15. **`Meta.Title`/`Meta.Description` 是 `*LocalizedText` + `omitempty`**：描述符把两者标成可选
    （缺失时消费方回退到技术名），包没声明就省略键；`Meta.TitleText()`/`DescriptionText()`
    给只需要取值的调用方（model-facing 目录、推荐卡片）一个零值安全入口。

## 按产品决定不做（D6：本构建无包管理器、无外网）

**用户可见后果**：`install`/`update`/`remove` 到达 pnpm 的那一步以产品错误答复（`application: failed` + `operation-error` 诊断，文案说明本构建不装包）；版本查询 `listVersions` 对第三方包给 `not-updatable`，未安装 bundle 的详情文档给 `plugin-manager/detail-unavailable`（reason `network`）。所有 DSH 在跑 pnpm 之前就能给出的拒绝/接受答案都照旧返回。

- **`installBundle`, `waitForInstall`, `cancelInstall` (the run itself),
  `removeBundle`, `updateBundle`** — DSH's package operations run pnpm (plus Git
  connectivity probes, build-script approval, lockfile restore, bundle detail
  CDNs). HANDOFF §7 D6 keeps this build to compiled-in plugins. **DSH's own
  pre-pnpm answers are reproduced first**: `installBundle` rejects an empty or
  `-`-prefixed spec as `invalid-spec` (no diagnostic, as DSH's
  `ManagementFailure`), `updateBundle` rejects an un-updatable target and a
  version that is not newer with DSH's exact `invalid-spec` texts, and
  `removeBundle` rejects a name no removable bundle holds as `not-removable`.
  Only a target that would really reach pnpm gets the product decision: a
  `ChangeResult` with `application: "failed"`, `error.code: "operation-error"`
  and the diagnostic stating it. `waitForInstall` answers `null` and
  `cancelInstall` answers `{status: "not-running"}` — DSH's exact answers when
  no installation of that id runs.
- **`inspect`, `listVersions`** — the pnpm/registry half. Everything the spec or
  the file system answers is ported: `inspect` reproduces DSH's
  `invalid-spec` refusals (the ported parser's reasons), `not-a-package` for a
  missing path/tarball and a package.json that is unreadable, nameless, or
  declares no `dsh.bundle`, `already-installed` for a known name, and the
  `accepted` records for a git spec, a tarball URL, and a readable local
  package. Only the registry-manifest lookup (`pnpm view`) is refused, as
  `problem:"unknown"` with the product diagnostic (DSH's `unknown` is its
  unusable-answer problem). `listVersions` reproduces DSH's `not-updatable`
  reason for a name that is not a third-party package installed in this
  profile; a genuinely updatable target cannot be listed without a registry.
- **An offered (not installed) bundle's detail document** — DSH reads it from
  the npm file CDNs (`jsdelivr`, `unpkg`, `npmmirror`). This build performs no
  outbound requests (HANDOFF §0), so `readBundleDetail` answers
  `plugin-manager/detail-unavailable` with reason `network` for such a bundle;
  installed and shipped bundles are read from their own files, and the
  `GET /api/plugin-manager/detail-file` route serves images beside those.
- **Operations layer**: `operations.ts` (`runProfilePnpm`, `viewProfilePackage`,
  `readProfileRegistry`, `runPnpm` wrapper), `install-spec.ts`,
  `install-failure.ts`, `registry.ts` (plan/attribution), `build-approval.ts`,
  `github-connection.ts`, `git-transport.ts`, `official-install-target.ts`,
  `versions.ts`, `run-tree.ts`, `diagnostic.ts`, `plugin-reference.ts`,
  `grammar.ts` — all serve installation, registry lookups, or the
  `pluginManager/operation` durable reader. Not ported for the same reason.
  `bundle-detail.ts` is NOT in this list: it is ported (`detail.go`), and only
  its npm-CDN reads are not (the "offered (not installed) bundle's detail
  document" entry above). `install-spec.ts`'s `parseInstallSpec`/`pinnedGitOrigin`
  ARE ported (they decide every pre-pnpm answer above); only `dependencySpec`
  (which builds the `pnpm add` argument) is unused here.
- **Remaining spec cases of the package-manager paths** (host behaviour, not
  browser code — hence listed here rather than under 未移植（非宿主行为）):
  `tests/operations*.spec.ts`、`tests/registry.spec.ts`、
  `tests/github-connection.spec.ts`、`tests/git-transport.spec.ts`、
  `tests/build-approval.spec.ts`、`tests/official-install-target.spec.ts`、
  `tests/run-tree.spec.ts`、`tests/versions.spec.ts`、
  `tests/diagnostic.spec.ts`、`tests/plugin-reference.spec.ts` 的用例规格化上面列出的
  pnpm 路径，全部不移植。三个**部分已重写**的文件其已移植用例见上表，其余用例同属这些路径：
  `tests/install-spec.spec.ts`（8 例中 6 例 → `install_spec_test.go`，
  缺 `classifyInstallFailure` 两例）、`tests/bundle-detail.spec.ts`（本地源用例、无可用版本时的 `none`、
  以及不可达 CDN 的失败映射 → `detail_test.go`；只缺真正抓取 npm file CDN 的那一例）、`tests/tools.spec.ts`（源插件用例 →
  `tools_test.go`，缺 pnpm 与审批/授权路径的用例）。
- (removed) `@deepseek-ai/dsh-host-plugin-inventory`'s Remote: `pluginInventory/list`
  is ported in `packages/host/plugin-inventory` (that package's PARITY records
  it as `done`); this package still reads the projection directly from
  `inventory.go`, which is why it does not chain through the Remote.

## 未移植（非宿主行为）

- `src/client/**` and `tests/*.client.spec.ts` (browser half; DSH publishes it
  and the embedded frontend serves it).
- TypeScript type-only modules (`types.ts` re-exports of Typert brands).