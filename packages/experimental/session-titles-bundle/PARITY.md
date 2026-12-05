status: done

# PARITY — packages/experimental/session-titles-bundle

DSH: `packages/experimental/session-titles-bundle`
（`@deepseek-ai/dsh-experimental-session-titles-bundle` v0.2.3-alpha.3），20 个可选 bundle 之一，
默认关闭。实质是 `cordis.patch.yml`：

- 顶层把 base 的 `session-title-llm` 行关掉（`disabled: true`）；
- `insert` 一行 `optional-session-title-all-prompts` → `@deepseek-ai/dsh-session-title-all-prompts-llm`
  （config：`targetWords: 5`、`targetCjkCharacters: 10`、`maxInputBytes: 4096`、
  `maxOutputTokens: 64`、`timeoutMs: 60000`）。

`src/index.ts` 是 `export {}`：本包没有自己的 Loader 行，也没有 Remote 面。

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go`（`PackageName`） |
| `cordis.patch.yml` | `rows.go`（`Rows`：顶层 disabled 操作 + insert 行，保持声明顺序；`Entries`、`InsertedRows`） |
| `src/index.ts` | 无需移植（`export {}`） |
| `docs/*`、`locale/*`、`README*`、`icon.svg` | 不移植（宿主读取已发布包元数据） |
| — | `rows_test.go`（Go-only：`Entries` 与已发布 npm 的 `cordis.patch.yml` 逐条相等；首条是 `session-title-llm` 的 disabled） |
| — | `composition_test.go`（Go-only 验收：base 服务 + `sessionTitle` 服务就位后，把补丁插入的行经真实 Loader 挂载，`optional-session-title-all-prompts` 解析并激活，无未解析行） |

## 未移植项（无）

无。插入行的 provider `@deepseek-ai/dsh-session-title-all-prompts-llm` 已移植在
`packages/experimental/session-title-all-prompts-llm`，其行为用例在该包；前端半边（`docs/*`、`locale/*`、
图标）随已发布包提供，不需要 Go 代码。

## Deviations

无行为偏差。disabled 操作以数据形式保留（`Rows[0]`），组合测试跳过它——它是针对 base 行的补丁操作，
不是新挂载的行；Go 的 Loader 与应用补丁的路径（`app-boot` overlay）对 base 行的 `disabled` 语义与 DSH 一致。