status: done

# PARITY — packages/experimental/badge-skill-bundle

DSH: `packages/experimental/badge-skill-bundle`（`@deepseek-ai/dsh-experimental-badge-skill-bundle`
v0.2.3-alpha.3），20 个可选 bundle 之一，默认关闭。实质是 `cordis.patch.yml`：插入一行
`skill-badge` → `@deepseek-ai/dsh-skill-badge`（可发现的"powered by DSH"徽章技能，让 agent 在文档/PR 等产出
里署上徽章；实体是技能文档与图标）。`src/index.ts` 是 `export {}`：本包没有自己的 Loader 行，也没有 Remote 面。

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go`（`PackageName`） |
| `cordis.patch.yml` | `rows.go`（`Rows`/`Entries`，一行，保持声明顺序） |
| `src/index.ts` | 无需移植（`export {}`） |
| `docs/*`、`locale/*`、`README*`、`icon.svg` | 不移植（宿主读取已发布包元数据） |
| — | `rows_test.go`（Go-only：`Entries` 与已发布 npm 的 `cordis.patch.yml` 逐条相等；行经真实 Loader 挂载为 active） |

## 未移植项（无）

无。行实现 `@deepseek-ai/dsh-skill-badge` 已移植在 `packages/experimental/skill-badge`，其技能文档/图标
随已发布 npm 包提供；D15 的品牌覆盖层只替换外壳文案，不改这个可选包的内容。

## Deviations

无行为偏差。bundle 层本身不注册行（与 DSH 一致：bundle 包只是补丁数据）。