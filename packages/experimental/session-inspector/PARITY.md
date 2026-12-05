status: done

# PARITY — packages/experimental/session-inspector

DSH: `packages/experimental/session-inspector`（`@deepseek-ai/dsh-experimental-session-inspector`
v0.2.3-alpha.3），由可选 bundle `inspector-profile` 插入（行 id `session-inspector`）。宿主入口是一句
注释加空 `apply()`：「Mount the inert Host half; Session inspection belongs to the Client.」

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（宿主入口：空 `apply()`） | `package.go`（`registry.RegisterBrowserOnly(PackageName)`：无 Config / inject / service 的空 fiber） |
| `src/client/**`（虚拟化原始 Session 日志视图、Chat group/node 表、流式 delta 行、分页与更新高亮） | 不移植：浏览器半边原样随内嵌 DSH 前端构建发布，由 client-modules 对已启动且带 `dsh.client` 清单的行组合 |
| `package.json`、`locale/*`、`README*`、`icon.svg` | 不移植（宿主读取已发布包元数据） |
| — | `package_test.go`（Go-only：行名可解析，挂载后 fiber 为 active，对应 DSH 空 `apply`） |

## 未移植项（非宿主行为）

- `src/client/**` 全部是浏览器代码（jsdom/React 用例测的也是它），按 CONVENTIONS §3.5 不移植；
  发布产物里的该半边在挂载后照常工作。

## Deviations

无行为偏差。行注册放在本包 `init` 而不是 `internal/browseronly` 的集中列表：该行只属于可选 bundle，
随 `apps/cli/plugins.go` 导入本包注册，挂载结果与 DSH 相同。