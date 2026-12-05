status: done

# PARITY — packages/experimental/client-ui-read-aloud

DSH: `packages/experimental/client-ui-read-aloud`（`@deepseek-ai/dsh-client-ui-read-aloud` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-read-aloud-bundle` 插入（行 id `ui-read-aloud`）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（宿主入口：空 `apply()`） | `package.go`（`registry.RegisterBrowserOnly(PackageName)`：无 Config / inject / service 的空 fiber） |
| `src/client/**`（消息操作行"朗读"按钮、设置页、播放器、分段调度） | 不移植：浏览器半边原样随内嵌 DSH 前端构建发布，由 client-modules 对已启动且带 `dsh.client` 清单的行组合 |

浏览器半边调用的 Remote 面（`readAloud/follow|configure|plan|synthesize|sample`）由 Go 包
`packages/experimental/read-aloud` 提供，线名、参数、结果与 `@deepseek-ai/dsh-read-aloud` 的
`lib/typert.remote-client.js` 描述符一致（见该包 PARITY.md 与 `e2e_test.go`）。

DSH 用例 `tests/*.client.spec.*` 全部是浏览器端（jsdom/React）用例，测的是不移植的 client 半边，跳过。
Go 用例 `package_test.go`：行名可解析，挂载后 fiber 为 active（对应 DSH 空 `apply`）。

## Deviations

无行为偏差。行注册放在本包 `init` 而不是 `internal/browseronly` 的集中列表：该行只属于可选 bundle，
随 `apps/cli/plugins.go` 导入本包注册，挂载结果与 DSH 相同。
