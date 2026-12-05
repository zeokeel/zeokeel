status: done

# PARITY — packages/experimental/client-ui-stats

DSH: `packages/experimental/client-ui-stats`（`@deepseek-ai/dsh-experimental-client-ui-stats`
v0.2.3-alpha.3），由可选 bundle `inspector-profile` 插入（行 id `client-ui-stats`）。宿主入口是空
`apply()`：「Host loader entry for the browser-only performance plugin. Provides no host-side behavior.」

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（宿主入口：空 `apply()`） | `package.go`（`registry.RegisterBrowserOnly(PackageName)`：无 Config / inject / service 的空 fiber） |
| `src/client/**`（每轮/每步 context 占用、耗时、缓存命中与工具花费表、偏好与折叠） | 不移植：浏览器半边原样随内嵌 DSH 前端构建发布，由 client-modules 对已启动且带 `dsh.client` 清单的行组合 |
| `package.json`、`locale/*`、`README*`、`icon.svg` | 不移植（宿主读取已发布包元数据） |
| — | `package_test.go`（Go-only：行名可解析，挂载后 fiber 为 active，对应 DSH 空 `apply`） |

## 未移植项（非宿主行为）

- `src/client/**` 全部是浏览器代码（React 组件与统计折叠/聚合），按 CONVENTIONS §3.5 不移植；
  其数据来源是宿主已记录在会话事件里的用量，不需要新的宿主能力。

## Deviations

无行为偏差。行注册放在本包 `init` 而不是 `internal/browseronly` 的集中列表：该行只属于可选 bundle，
随 `apps/cli/plugins.go` 导入本包注册，挂载结果与 DSH 相同。