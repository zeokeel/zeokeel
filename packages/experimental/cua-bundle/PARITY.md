status: done

# PARITY — packages/experimental/cua-bundle

DSH: `packages/experimental/cua-bundle` (`@deepseek-ai/dsh-cua-bundle` v0.2.3-alpha.3)，DSH 0.2.3
`OPTIONAL_BUNDLES` 之一（插件管理里可开启，默认关闭）。`src/index.ts` 是 `export {}`，实体是
`cordis.patch.yml`：插入 `cua-provider-registry`（`@deepseek-ai/dsh-computer-use`）、`cua-macos`
（`disabled: !!js process.platform !== 'darwin'`）、`cua-windows`（`!== 'win32'`）、`ui-cua`
（`@deepseek-ai/dsh-cua`）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`（`PackageName`；无运行时 API，不注册 Loader 行） |
| `cordis.patch.yml` | `cordis.patch.yml`（逐字节相同，`go:embed` 为 `Patch`）、`rows.go`（`Row`/`Rows`，按声明顺序，含平台门） |
| `tests/platform.spec.ts` | `platform_test.go` |

宿主读取的是内嵌前端产物里的同一份补丁（`frontend` `dist/bundles/@deepseek-ai/dsh-cua-bundle/cordis.patch.yml`，
见 `packages/boot/app-boot` PARITY 偏差 1）；本包内嵌的副本只用于测试与数据，`TestPatchMatchesThePublishedPackage`
在装有 npm 产物时校验逐字节一致。

测试：`TestLoadsTheExportedPatchDirectlyAndSelectsItsNativeProvider` 对 darwin/win32/linux 三种
`process.platform`，用真实 `third_party/loader` 与记录型 Lookup 挂载补丁行（非 darwin 时 macOS provider
"不在安装里"），断言 `dsh-cua`、`dsh-computer-use` 总被解析，`dsh-cua-macos` 只在 darwin、`dsh-cua-windows`
只在 win32 被解析；`TestRowsMatchThePatch` 用生产求值器核对每行的 `disabled` 平台门与 `Rows` 一致；
`TestEnabledRowsMountFromTheGoRegistry` 用生产注册表把当前平台（Linux）启用的行挂载到真实 Loader，`computerUse` 服务激活；同时校验四个行名（含 darwin/win32 专用的两个 provider）都能解析到编译期实现。

## Deviations

1. DSH 的 spec 用 `vi.spyOn(loader.internal, 'import')` 替身模块导入；Go 没有模块导入层，改为
   `Options.Lookup` 记录被解析的行名，断言语义相同（禁用行不解析其实现）。

## 未移植（非宿主行为）

- `docs/`、`icon.svg`、`locale/*.json`、`README*`：插件管理展示用的包内资源，由前端产物提供。
