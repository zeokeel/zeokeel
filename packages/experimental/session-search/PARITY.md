status: done

# PARITY — packages/experimental/session-search

DSH: `packages/experimental/session-search`（`@deepseek-ai/dsh-experimental-session-search` v0.2.3-alpha.3），可选 bundle，
`dsh.bundle.listedByDefault: false`。

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（`export {}`） | `package.go`（`PackageName`、`ListedByDefault`；不注册 Loader 行） |
| `cordis.patch.yml` | `rows.go`（`Rows`：隔离 `sessionQuery` 的 group `optional-session-search`，内含 `optional-session-query-sqlite` → `@deepseek-ai/dsh-session-query-sqlite` `{path: ':memory:', openAt: first-search}` 与 `optional-tool-session-query` → `@deepseek-ai/dsh-tool-session-query`；`Entries()` 渲染为 Loader 行） |
| `package.json` `dsh.bundle` | `rows_test.go`：`Rows` 与发布包 `cordis.patch.yml` 结构逐项一致、manifest 名称/patch/listedByDefault 一致 |
| — | `composition_test.go`：真实 Loader 挂载补丁行（`cordis:group` + isolate），三行均激活且无 unresolved，`sessionQuery` 不泄漏到 root，五个工具注册到 root，`session_search`/`session_event_read` 经内存 SQLite 检索到同工作区历史会话 |

`locale/`、`docs/`、`icon.svg`、README 是插件市场展示资源，不是运行时行为。

## Deviations

1. **补丁以数据保存。** DSH 的 profile 组合器从已安装包读取 YAML；Go 将行保存为 `Rows` 数据（同 `packages/bundle/base`），
   由测试对发布补丁校验，避免漂移。
