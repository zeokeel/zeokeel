status: done

# PARITY — packages/mcp/mcp-resources

DSH: `packages/mcp/mcp-resources` (`@deepseek-ai/dsh-mcp-resources` v0.2.3-alpha.3). Loader row
`mcp-resources` → service package (`ctx.mcpResources`, `inject = ['tools']`).

## 文件对照

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`McpResourceRuntime`, scoped layers, prompt section, `Register`) |
| `src/tools.ts` | `tools.go` (`RegisterResourceTools`: `list_mcp_resources`, `list_mcp_resource_templates`, `read_mcp_resource`) |
| `src/render.ts` | `tools.go` (`RenderResourceResult`, ordered `blob` substitution) |
| default export (plugin) | `plugin.go` |
| `tests/resources.spec.ts` | `resources_test.go`（注册/撤销、三个工具、未知服务器、重复服务器、prompt 目录、二进制投影） |
| `src/client/**` | 不移植（非宿主行为） |

## 对外服务

- 服务：`mcpResources`（`Key`, `*McpResourceRuntime`）；`Register(server, provider)` 返回幂等撤销函数。
- 工具（宿主全局）：`list_mcp_resources`、`list_mcp_resource_templates`、`read_mcp_resource`，
  三者并发安全、输出为原始协议 JSON 的文本渲染。
- 提示段：`mcp-resource-servers`（`MCP_SERVERS` 排序位）。

## 偏差

- **作用域层**：DSH 的 `ScopedLayers`/`NamedEntries` 语义由 `packages/core/scope` 提供；这里按
  同一形状使用（全局层 + 精确作用域覆盖、父链合并、最近者优先），`registerTools` 在作用域内用
  `scope.CreateScope` 拥有工具注册。
- **渲染的顺序**：`JSON.stringify` 保留键序，Go 的 `encoding/json` 不保留；`RenderResourceResult`
  用 `json.Decoder` 逐 token 重编码以保留原始键序（模型可见字节与 DSH 一致），并把 `blob`
  字符串换成 `[binary resource: N base64 characters; available to programmatic callers]`。
- 工具定义走 `packages/core/tools` 的 `ToolDefinition`（含 `IsConcurrencySafe`），参数/输出 schema
  的形状与 DSH `defineTool` 相同。

## 未移植

（无）

## 测试

`CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./packages/mcp/mcp-resources` 全绿；
`-race` 全绿。