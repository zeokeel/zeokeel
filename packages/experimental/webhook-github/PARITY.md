status: done

# PARITY — packages/experimental/webhook-github

DSH: `packages/experimental/webhook-github` (`@deepseek-ai/dsh-webhook-github` v0.2.3-alpha.3).
Loader 行 `@deepseek-ai/dsh-webhook-github` → `Plugin{}`；插件名 `webhook-github`。在
`ctx.webServer` 上注册**一条精确路由**（`kind: exact`、`auth: anonymous`），inject：
`webServer`、`webhookRuntime`、`credentials`。无服务、无 Remote 方法、无会话事件。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`Config`、`AssertConfig`、`Apply`、`ApplyWith`、`Plugin`）+ `package.go` |
| `src/types.ts` | `types.go` |
| `src/body.ts` | `body.go` |
| `src/handler.ts` | `handler.go` |
| `tests/body.spec.ts` | `body_test.go` |
| `tests/config.spec.ts` | `config_test.go` |
| `tests/handler.spec.ts` | `handler_test.go` |
| `tests/loader-composition.spec.ts` | `loader_composition_test.go` |
| `examples/github-review/**` | —（示例配置与 `.mjs` 规则脚本，非宿主行为） |
| `locale/*.json`、`README*`、`package.json`、`tsconfig.json` | — |

## API

| DSH | Go |
| --- | --- |
| `name = 'webhook-github'` / `inject` | `Name` / `Inject` |
| `Config { source, path, secretEnv, maxBodyBytes }` | 同名结构体（`MaxBodyBytes float64`，schema 层 `step(1).min(1).max(MAX_SAFE_INTEGER)`） |
| `Config` schema（`secretEnv` 为 `role('credential-ref')`） | `ConfigSchema`（`schemastery.String().Role("credential-ref")`） |
| `assertConfig` | `AssertConfig` |
| `apply(ctx, config)` | `Apply(ctx, config) error` / `ApplyWith(ctx, config, registrar)` |
| `createGitHubWebhookHandler(ctx, config)` | `CreateGitHubWebhookHandler(...) Handler` |
| `readBoundedUtf8Body(request, maxBodyBytes)` | `ReadBoundedUTF8Body(body io.Reader, declaredLength string, maxBodyBytes int) (string, *HTTPError)` |
| `WebhookHttpError`（400/401/405/413/415/503） | `HTTPError{Status, Message}` + 状态常量 |
| `new Webhooks({secret}).verify(body, signature)`（`@octokit/webhooks`） | `verifySignature(secret, body, signature)`（见偏差 2） |
| `GitHubWebhookEvent { name, payload }` | 同名结构体 + `GitHubEventValue` / `AsGitHubWebhookEvent` |
| `EmitterWebhookEvent(Name)` 类型 re-export | —（`@octokit/webhooks` 的类型，运行期无用；见未移植） |

响应逐字对齐：`202`（空体）、`405 method not allowed`（带 `allow: POST`）、
`415 content type must be application/json`、`400 missing x-hub-signature-256 header` /
`400 missing x-github-delivery header` / `400 missing x-github-event header`、
`403`（无）、`503 GitHub webhook secret is unavailable`、`401 invalid webhook signature`、
`400 request body is not valid JSON` / `request body must be a JSON object`（文案
`GitHub webhook payload must be a JSON object`）/ `GitHub webhook payload is not lossless JSON`、
`400 invalid Content-Length` / `413 request body is too large` / `400 request body was aborted` /
`400 request body is not valid UTF-8`、`503 webhook runtime is unavailable`、
`503 webhook ingress is unavailable`。

## 偏差

1. **`Apply` 多一个 Go-only 的 `RouteRegistrar` 接缝。** DSH 的 config spec 用
   `ctx.provide('webServer', {register})` 塞替身；Go 的服务键是具体类型 `*webserver.WebServer`，替身
   挂不上。做法：`ApplyWith(ctx, config, registrar)` 接受一个只含 `Register(route)` 的窄接口，`Apply`
   传 nil 表示用 `ctx.webServer`。用户可见后果：无——生产路径仍注册在真实 WebServer 上
   （`loader-composition` 用例用真实 WebServer + 真实回环请求验证）。
2. **改用标准库自算 HMAC，不再引入 `@octokit/webhooks`。** 校验规则按 GitHub 文档：
   `sha256=<64 位 hex>` 的 HMAC-SHA256 覆盖**原始 body 字节**；缺 `sha256=` 前缀、长度不是 64、非 hex、
   摘要不等一律返回 `false`，比较用 `hmac.Equal`（常量时间）。octokit 的 `verify` 另外支持
   `verifyWithFallback` 等未使用的入口，本包不提供。用户可见后果：无——GitHub 现网只发
   `X-Hub-Signature-256`；若某个发送方用旧的非 sha256 签名，DSH 也拒绝（同样返回 401）。
3. **`By`/`request.complete` 无对应物。** Node 的 `request.complete` 表示"完整消息已收到"；Go 的
   `io.Reader` 读到 EOF 即完整。所谓"不完整 EOF"用 `io.ErrUnexpectedEOF`/流错误表达，两者都归为
   DSH 的 `request body was aborted`（400）。用户可见后果：无——客户端中途断开仍然得到 400 而不是
   半截 body。
4. **`request.resume()` → 主动排空。** 超限或头非法时把剩余字节读到 `io.Discard`（上限 1 MiB），
   避免连接被重置——与 Node 的 `resume()` 目的一致。`body.spec.ts` 的 `resume` 调用次数断言改为
   "整段流已被消费"。
5. **投递的 `event` 是 JSON 值而非结构体。** `VerifiedWebhookDelivery.Event` 必须是 lossless JSON
   （webhook 运行时会深拷贝），所以 handler 写入 `GitHubEventValue(...)`（即 `{name, payload}`），
   规则侧用 `AsGitHubWebhookEvent(delivery.Event)` 取回类型化视图。用户可见后果：无——线上形状就是
   DSH 的普通对象 `{name, payload}`；Go 调用方多一步转换。
6. **凭据解析同步化。** `await ctx.credentials.resolve(ref)` →
   `credentials.ResolveCredentialRef(ctx, ref)`（同步，返回 `(value, configured, error)`）。
   `error` 走 DSH 的"基础设施故障"分支：记 `webhook-github: request failed` 并答
   `503 webhook ingress is unavailable`，日志里不含密钥与载荷（有用例断言）。
7. **`receivedAt`**: `Date.now()` → `time.Now().UnixMilli()`（毫秒 `float64`）。
8. **头部唯一性**：Node 的 `headersDistinct[name]` → Go `http.Header.Values(name)`；重复出现即 400。
   空值用 `strings.TrimSpace(...) == ""` 判定（Go 客户端不允许发空 header，用例以单个空格模拟）。

## 未移植（非宿主行为）

- `examples/github-review/cordis.yml` 与 `github-ready-review-rule.mjs`：示例部署配置与示例规则脚本
  （用户代码，不是宿主行为）。
- `types.ts` 里对 `@octokit/webhooks` 的 `EmitterWebhookEvent(Name)` 类型 re-export：纯 TypeScript 类型。
- `locale/*.json`（8 种语言）、`README*`、`README.i18n.yaml`、`package.json`、`tsconfig.json`。

## 未移植

无。`tests/body.spec.ts`（5 条）、`tests/config.spec.ts`（2 组 + 8 条表驱动）、
`tests/handler.spec.ts`（12 条）、`tests/loader-composition.spec.ts`（1 条）全部移植。