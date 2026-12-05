status: done

# PARITY — packages/extensions/tool-cordis

DSH: `packages/extensions/tool-cordis` (`@deepseek-ai/dsh-tool-cordis` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-cordis` → `*Plugin{}` (plugin name `tool-cordis`, inject
`['tools', 'cordisInspect']`). Registers the model-facing tool `cordis_inspect`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `Plugin`, `InspectArgs`/`InspectQuery`, `inspectParameters`, `executeInspect`, `requireAgent`, `inspectResult`, `prettyJSON` |
| `src/present.ts` | `index.go` — `PresentInspectCall` |
| `tests/tool.spec.ts` | `index_test.go` |
| `tests/cordis-lifecycle.spec.ts` | — (see 未移植: needs the dynamic runner's lifecycle) |

## Go API

The row plus one `tools.ToolDefinition` named `cordis_inspect`: DSH's description, parameters
(`query.platform|provider|method|input`, closed object, `platform` enum `host|client`), `json` output
schema rendered as `JSON.stringify(value, null, 2)`, `isConcurrencySafe` only for a well-formed
argument object, and the `generic`/`read` presenter (`List Cordis Inspect Providers`, or
`Query Cordis <platform> <provider>.<method>`).

## Deviations

1. **`cordisInspect` 是移植在 `packages/extensions/cordis-host-runner` 的注册表。** DSH 在运行器
   （`inspect-registry.ts`）里声明该服务并从它注册第一方 Host 提供者。本移植提供注册表的服务名、查找顺序、
   manifest 校验、JSON-Schema 输入/输出校验与全部拒绝码；Host 目录里有该构建能回答的两个提供者
   （`Runtime`、`Tool`），DSH 的 `Service`/`Config` 不在其中（理由见该包 PARITY §5）。`cordis_inspect`
   的目录因此是这两项，外加页面同步来的 Client 目录。
2. **Client 查询已按 DSH 全链路路由。** `cordis/inspect-query` 广播、页面经
   `dynamicCordisRunner/resolveInspectQuery` 回答、`clientInspectTimeoutMs` 截止、首个失败诊断保留、
   `cordis/inspect-query-resolved` 通报，都与 DSH 一致；无活页面时是 DSH 的
   `INSPECT_CLIENT_UNAVAILABLE` 快速失败。
3. **The optional-registry refusal is Go-only wording.** DSH cannot miss `cordisInspect` (its own
   package provides it); this port keeps a `ToolContextUnavailableError` for the case the registry row
   is absent from the composition.

## 按产品决定不做（D5：本构建无动态 Cordis 运行器）

**用户可见后果**：模型不能用 `cordis` 工具定义/启动/停止动态插件（工具以 D5 的产品拒绝答复），但 `inspect` 侧的 Host 提供者查询仍可用。

- **`tests/cordis-lifecycle.spec.ts`**：验证动态 Cordis 插件的定义/运行/审批/停止生命周期与 inspect 提供者
  的注册/撤销。**产品决策 D5 不移植运行器**（HANDOFF §7），本移植没有这些对象可测；`inspect-registry.ts` 的注册与撤销行
  为由 `packages/extensions/cordis-host-runner/inspect.go` 提供，并在该包的 `index_test.go` 路径之外
  由本包的 `TestQueriesOneHostProviderThroughTheRegistry` 覆盖（注册 → 目录 → 查询 → 输出校验）。

## 未移植（非宿主行为）

无（`locale/*.json`、README 由 DSH 前端/文档产物提供）。