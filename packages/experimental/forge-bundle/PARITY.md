status: done

# PARITY — packages/experimental/forge-bundle

DSH: `packages/experimental/forge-bundle`（`@deepseek-ai/dsh-experimental-forge-bundle`
v0.2.3-alpha.3），20 个可选 bundle 之一，默认关闭。实质是 `cordis.patch.yml`，按顺序插入七行：
`worktree`（`@deepseek-ai/dsh-experimental-worktree`）、`tool-worktree`、`forge`（provider 注册表）、
`forge-github`、`forge-gitlab`、`forge-session`（会话绑定/命令）、`forge-panel`
（`@deepseek-ai/dsh-experimental-client-ui-forge`，浏览器面板）。`src/index.ts` 是 `export {}`：
本包没有自己的 Loader 行，也没有 Remote 面。

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go`（`PackageName`） |
| `cordis.patch.yml` | `rows.go`（`Rows`/`Entries`，七行，保持声明顺序） |
| `src/index.ts` | 无需移植（`export {}`） |
| `docs/*`、`locale/*`、`README*`、`icon.svg` | 不移植（宿主读取已发布包元数据） |
| — | `rows_test.go`（Go-only：`Entries` 与已发布 npm 的 `cordis.patch.yml` 逐条相等；行表顺序固定） |
| — | `composition_test.go`（Go-only 验收：base 服务 + gateway 就位后，七行按补丁顺序经真实 Loader 挂载并全部 active） |

## 未移植（非宿主行为）

- 七行对应的前端半边（`src/client/**`、`locale/*`、README）不移植：浏览器代码原样随内嵌 DSH 前端构建发布。
- 七行的实现包均已移植且各自 PARITY 为 done（`worktree`、`tool-worktree`、`forge`、`forge-github`、
  `forge-gitlab`、`forge-session`、`client-ui-forge`）。

## Deviations

无行为偏差。bundle 层本身不注册行（与 DSH 一致：bundle 包只是补丁数据）。
