status: done

# PARITY — packages/mcp/mcp-client

DSH: `packages/mcp/mcp-client` (`@deepseek-ai/dsh-mcp-client` v0.2.3-alpha.3). Loader row `mcp-client`
→ namespace plugin (`inject = ['tools']`); also exports `McpClientHost` (service `mcpClientHost`) for a
managing plugin.

## 文件对照

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (Config union, `apply`) | `index.go` (`Plugin`, `activate`), `config.go` (`Config`, `StdioSchema`, `StreamableHttpSchema`, `ConfigSchema`) |
| `src/config.ts` | `config.go` (`ParseConfig`, `ReconnectSchema`, `HasOAuthWithAuthorizationHeader`, `ServerNamePattern`) |
| `src/types.ts` | `types.go` (status union, probe results, attempt view, close result) |
| `src/diagnostic.ts` | `diagnostic.go` (codes, `McpLocalError`, `McpToolError`, `McpRequestError`, `OAuthFailure`, `SessionRejected`, `EventStreamRefused`, `RedactSecrets`, `DescribeError`) |
| `src/deadline.ts` | `deadline.go` (`WithDeadline`, `WithDeadlineContext`) |
| `src/generation.ts` | `generation.go` (`McpGeneration`) |
| `src/connection.ts` | `connection.go` (`ResolveReconnectPolicy`, supervisor, `McpCallRecovery`) |
| `src/transport.ts` | `transport.go` (factory + `Transport` seam), `transport_stdio.go`, `transport_http.go`, `child_unix.go`, `child_windows.go` |
| `src/tools.ts` | `tools.go` (`PublicToolName`, `SyncTools`, `createMcpToolDefinition`, content/image projection) |
| `src/tool-loading.ts` | `tool_loading.go` (`McpToolLoader`, on-demand catalog + loader tool) |
| `src/status.ts` | `status.go` (`McpStatusCell`, `RegisterStatusCell`, `ConnectionStatusIn`) |
| `src/templates.ts` | `templates.go` (token syntax, `ResolveTemplateString`) |
| `src/credentials.ts` | `credentials.go` (`McpTemplateBinding`: resolve, remember, redact) |
| `src/oauth-options.ts` | `oauth_options.go` (`McpOAuthConfig`, `OAuthSchema`) |
| `src/oauth-credentials.ts` | `oauth_credentials.go` (grant/client records, refresh, transport auth) |
| `src/oauth.ts` | `oauth.go` (explicit authorization owner: `authorization` flow, callback page, PKCE/DCB/token exchange) |
| `src/probe.ts` | `probe.go` (`ProbeServer`) |
| `src/server-context.ts` | `server_context.go` (`RegisterServerContext`) |
| `src/host.ts` | `host.go` (`McpClientHost`: `Validate`, `Mount`, `Probe`, `Authorization`) |
| `@modelcontextprotocol/client` (JSON-RPC, initialize, transports) | `jsonrpc.go` (framing, correlation, cancellation, initialize/version negotiation, tools/resources/prompts methods), `transport_http.go` (Streamable HTTP + `Last-Event-ID` resumption) |
| `src/client/**` (browser spec, none here) | 不移植（非宿主行为） |
| `tests/*.spec.ts` | `mcp_client_test.go` (handshake, instructions, tool calls, errors, cancellation, timeouts, reconnect, probe, naming, templates), `protocol_test.go` (naming, reconnect policy, redaction, diagnostics, probe, config refusals, server-request answers), `transport_http_test.go` (JSON/SSE answers, session id, session rejection, plugin mount, `Last-Event-ID` resumption), `tool_loading_test.go` (catalog rendering and truncation, per-agent loads, per-agent restore), `oauth_test.go` (authorization-service flow, callback CSRF/`iss` checks, cancellation, missing-service refusal) |

## 偏差

- **无 SDK**：`@modelcontextprotocol/client` 不在允许依赖内，JSON-RPC 2.0、SSE 解析、会话头
  （`MCP-Session-Id` / `MCP-Protocol-Version`）与 `initialize` 版本协商由 `jsonrpc.go` +
  `transport_*.go` 用标准库实现；帧字节与 SDK 相同（stdio 为按行 JSON，HTTP 为裸 JSON 或每条
  SSE `data:` 一个对象）。
- **激活不阻塞**：DSH 的 `apply` 等 `connection.ready` 再返回激活。Go 的 `Activate` 是同步
  事务，监督器在独立 goroutine 上连；只有 `failOnStartupError: true` 时才等首个结果并把失败
  变成激活失败。消费者的可见差异：工具在激活后极短时间内出现，而不是激活前。
- **状态单元按 Fiber 身份键控**：内核每次 `Context.Fiber()` 都返回新的包装指针，因此键是
  `(Registry 指针, FiberID)`；`activeServerNames` 的键是注册作用域（父 Fiber）而不是实例 Fiber。
- **结构化输出校验**：DSH 用 AJV 校验 `structuredContent`；这里用 `packages/core/tools` 的
  JSON Schema 校验器（`AssertSupportedJsonSchema` + `ValidateJsonSchemaValue`）。不支持的
  词汇退回「只要求存在 structuredContent」。
- **OAuth 的协议细节在本地**：显式授权的生命周期（`registerFlow` / `begin` / `session.commit`
  / 取消与退休）走 `packages/credentials/authorization`，与 DSH 相同；但 RFC 8414 发现、
  RFC 7591 动态注册、PKCE S256、授权码交换与刷新由 `oauth.go` 实现（SDK 的
  `auth`/`exchangeAuthorization`/`validateAuthorizationResponseIssuer` 等价物），因为 Go 没有
  SDK。回调校验与 SDK 一致：`state` 定长时间比较、`code`/`error` 互斥与单值、请求的 host+path
  必须等于 redirect URI、`iss` 按 RFC 9207 对已发现的 issuer 校验，令牌请求回带 `iss`。
  提供方缺失时的拒绝文案为 DSH 原文 `Starting MCP OAuth requires authorization and WebServer
  services`。
- **令牌注入**：DSH 由 SDK 的 `AuthProvider` 在每次请求上注入 bearer；这里在连接时把 grant 的
  access token 写入 `Authorization` 头（`oauth_credentials.go` 的 `Transport` 仍提供 token /
  onUnauthorized 回调与刷新）。
- **会话过期重试**：DSH 用 `replacement` promise 让被拒的调用在重连后重发一次；这里在
  `syncTools` 成功后向带缓冲通道发布新 generations 的 sends，被拒调用最多等 `toolCallTimeoutMs`
  再发一次（`McpSessionRefusal`）。语义一致，未覆盖「重连失败时的等待取消」细节。
- **`Last-Event-ID` 续传的触发点**：DSH 由 SDK 在 405 以外每次流中断后按
  `initialReconnectionDelay 1000` / `×1.5` / 上限 `30000` / `maxRetries 2` 退避重连。这里
  `transport_http.go` 的 `eventStream` 用同一套预算与同一句超出错误
  （`Maximum reconnection attempts (2) exceeded.`），在 POST 响应流的 SSE 断在中途且带过事件 id
  时另起一路 GET 续传（SDK 的 `_startOrAuthSse` 语义）。GET 流在
  `notifications/initialized` 之后打开（SDK 同样在 202 应答后打开）。
- **stderr 日志**：`stdio` 子进程的 stderr 行通过 `SetLogger` 暴露；DSH 的 SDK 默认把 stderr
  接 `inherit`。桥自身不写日志（DSH 也不写），差别仅在父进程可见性。
- `McpLocalError` / `McpToolError` 是 `packages/util/error` 的 `HarnessError` 子类型，错误码
  与 DSH 完全一致；`MissingTemplateValue` / 工具注册失败 / 会话拒绝用错误码判定而不是类型
  （Go 无 `instanceof`）。

## 未移植（非宿主行为）

- `src/client/**` 的浏览器 spec：前端用 DSH 发布产物，不移植。
- TypeScript 类型断言与 `tests/*.e2e.ts` 里针对真实外部服务的用例：Go 侧用本地 stdio /
  `httptest` 假服务替代（真实网络访问被任务约束禁止）。

## 测试

`CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./packages/mcp/...` 全绿；
`-race`（`CGO_ENABLED=1`）全绿。

- `mcp_client_test.go`：本地 stdio 假服务（`fake_server_test.go`，`@modelcontextprotocol/server-everything`
  的精简替身）——握手与工具列表、服务器 instructions 进入 system prompt、`isError` 结果、协议错误、
  取消（`notifications/cancelled`）、每次调用超时、结构化输出、图片投影降级、崩溃后按退避重连并
  重新注册工具、`serverName` 命名空间冲突、on-demand 加载器、分页聚合、无 tools 能力、处置后
  状态 `closed` 且工具撤销。
- `transport_http_test.go`：httptest 上的 Streamable HTTP——JSON 应答、SSE 应答、`MCP-Session-Id`
  捕获、404 归类为会话过期、插件侧整套挂载与调用、`Last-Event-ID` 续传（首条流带 id、断线后带
  `evt-1`/`evt-2` 续传、405 拒绝即停止）。
- `protocol_test.go`：`PublicToolName`（截断哈希、确定性、非法字符）、重连策略默认值与拒绝、
  模板语法与解析、脱敏、诊断链、请求错误映射、OAuth 失败分类、探测（成功/连接失败/截断）、
  Config 联合默认值与拒绝、OAuth 与 Authorization 头互斥、`WithDeadline`，以及服务器发起的
  `ping`/`roots/list`/`sampling/createMessage`/`elicitation/create` 应答（`initialize` 声明
  空能力，只有 `ping` 应答 `{}`，其余 `-32601 Method not found`）。
- `tool_loading_test.go`：目录文本（含 JS 字符串长度语义的截断）、空目录、每 Agent 独立加载、
  「已加载」/未知名的拒绝文案、新一代恢复已加载工具并丢弃不再提供的、单个 Agent 恢复失败不影响
  他人、loader 名被占用时整代失败。
- `oauth_test.go`：真实 WebServer + 真实 credential provider + 真实 `authorization` 服务上的
  一次完整授权——流在途时 `authorization` 可见、错误 `state` 被拒且不消耗尝试、正确 `state` 后
  经 `session.commit` 写入 grant、流在结束后注销、`Cancel` settle 为 `cancelled` 且不写 grant、
  缺 `authorization` 服务时的拒绝文案与错误码。