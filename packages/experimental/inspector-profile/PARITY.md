status: done

# @deepseek-ai/dsh-experimental-inspector-profile → Go bundle（patch 数据 + 组合测试）

DSH 包：可选 Web bundle，`cordis.patch.yml` 插入三行（跨 realm Inspector、Session 原始日志检查、Client stats 面板），
`src/index.ts` 为 `export {}`——没有自己的 Loader 行，也没有 Remote 面。

## 文件映射

| DSH | Go | 状态 |
| --- | --- | --- |
| `cordis.patch.yml` | `rows.go`（`Rows`/`Entries`，保持 patch 声明顺序与 `disabled`/`config`） | 已移植 |
| `src/index.ts`（`export {}`） | `package.go`（`PackageName`，不注册行） | 已移植 |
| `tests/*`（patch 组成） | `rows_test.go`（对已发布 npm patch 逐行比对）、`composition_test.go`（真实 Loader 挂载三行） | 已移植 |

## patch 映射（顺序即 patch 顺序）

| # | id | name | disabled | config |
| --- | --- | --- | --- | --- |
| 1 | `experimental-inspector` | `@deepseek-ai/dsh-experimental-inspector` | `false`（显式启用） | `{captureFetch: true}` |
| 2 | `session-inspector` | `@deepseek-ai/dsh-experimental-session-inspector` | — | — |
| 3 | `client-ui-stats` | `@deepseek-ai/dsh-experimental-client-ui-stats` | — | — |

三行的实现都在仓库里：`packages/experimental/inspector`（宿主 + Worker，见其 PARITY）、
`packages/experimental/session-inspector`、`packages/experimental/client-ui-stats`（后两者是浏览器半边的宿主空操作行）。

## 测试

- `rows_test.go`：读 `frontend/node_modules/@deepseek-ai/dsh-experimental-inspector-profile/cordis.patch.yml`，逐行
  JSON 比对 `Rows[i].Entry()`；已发布包未安装时 `t.Skipf`。并固定"inspector 行显式启用且 `captureFetch: true`"。
- `composition_test.go`：真实 kernel 上挂 `webServer`+`connection`，用 `third_party/loader` 按补丁插入三行 →
  三行全部 `Active`、`Unresolved()` 为空；`experimental-inspector` 行真的提供 `inspector` 服务、`/api/experimental-inspector/bootstrap`
  返回 200 的可解析 bootstrap、`/inspector/devtools` 拒绝匿名请求。

## 未移植项

无。

## 偏差

无（bundle 的实质是 patch 数据，逐行与已发布 YAML 一致；`disabled: false` 在 Go 的 Loader 里等于缺省启用，
但 patch 文本照抄，保证与 DSH 的 YAML 字节一致）。