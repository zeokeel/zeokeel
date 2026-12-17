# 错误码

规格依据：第 10.5.1 节。界面、HTTP、MCP、脚本（`ctx.call` 的错误对象）使用同一套错误码。

## 1. 错误结构

```json
{"code": "validation_failed", "message": "折扣超过 30% 必须填写理由",
 "fieldErrors": [{"field": "reason", "reason": "FieldValueRequired", "message": "..."}],
 "hint": "请补充 reason 字段后重试", "retryable": false}
```

| 字段 | 说明 |
|---|---|
| `code` | 错误码，见下表 |
| `message` | 中文说明 |
| `fieldErrors` | 字段级错误：`field`、`reason`（`FieldValueInvalid` / `FieldValueRequired` / `FieldValueForbidden` / `FieldValueDuplicate`）、`message` |
| `hint` | 处理建议 |
| `retryable` | 是否可以重试 |

## 2. 错误码一览

| code | HTTP | MCP | 含义与处理 |
|---|---|---|---|
| `invalid_input` | 400 | `isError: true` | 参数不符合 Schema（列出全部错误）；同一 `idempotency_key` 用于不同参数；排序字段没有索引等 |
| `unauthenticated` | 401 | HTTP 401（传输层） | 未登录、会话过期、令牌无效。MCP 客户端据 `WWW-Authenticate` 发起授权 |
| `insufficient_scope` | 403 | HTTP 403（传输层）；经 `catalog_invoke` 时为 `isError: true` | 令牌的 scope 不足。MCP 客户端据 `WWW-Authenticate` 追加授权；经 `catalog_invoke` 时 `hint` 写明需要的 scope |
| `forbidden` | 403 | `isError: true` | 没有权限；或过滤、排序引用了不可读字段 |
| `confirmation_unavailable` | 403 | `isError: true` | 流程、服务账号调用需要人工确认的能力，无法完成确认 |
| `not_found` | 404 | `isError: true` | 能力或记录不存在，或记录对你不可读 |
| `conflict` | 409 | `isError: true` | `row_version` 不符（记录已被他人修改）；确认已被处理或过期；审批实例状态已变；不能移除最后一个管理员 |
| `confirmation_required` | 428 | 见第 3 节 | 需要在确认页确认 |
| `confirmation_pending` | 428 | 见第 3 节 | 确认尚未决定 |
| `validation_failed` | 422 | `isError: true` | 校验规则、必填字段、附件约束不满足；`fieldErrors` 给出明细 |
| `rule_violated` | 422 | `isError: true` | 业务规则不满足 |
| `record_locked` | 422 | `isError: true` | 记录处于审批锁定中 |
| `rate_limited` | 429 | `isError: true` | 调用频率超限，或导出额度用尽；带 `retryAfterMs`（HTTP 另带 `Retry-After`） |
| `unavailable` | 503 | `isError: true` | 应用迁移中、字段回填中、应用停用；脚本或同步流程超时 |
| `internal` | 500 | `isError: true` | 内部错误；消息不含内部细节，带 `traceId` |

- MCP 中 `isError: true` 的结果只带文本内容（一句中文说明加上述 JSON），不带 `structuredContent`。
- 未知工具名、未暴露的能力、请求格式错误使用 JSON-RPC 错误 `-32602`；`Mcp-Method` / `Mcp-Name` 请求头与请求体不一致返回 HTTP 400 + `-32020`（第 10.10.1 节）。
- MCP 资源读取：记录不存在或无权读取一律返回 "资源不存在"（`-32602`），其他错误 `-32603`（第 10.9.2 节）。

## 3. 确认相关的返回

需要人工确认时（第 10.6.3 节）：

| 通道 | 返回 |
|---|---|
| HTTP | 428，body：`{"code": "confirmation_required", "message", "confirmUrl", "confirmationId", "expiresAt"}`；前端直接打开确认对话框 |
| MCP，客户端声明支持 URL 模式 elicitation | `resultType: "input_required"` 的结果，其中是指向 `https://<host>/confirm/<id>` 的 URL 模式 elicitation |
| MCP，客户端不支持 URL 模式 | `isError: true` 的文本结果：`{"code":"confirmation_required","confirmUrl":"...","confirmationId":"...","expiresAt":"..."}` 与提示 "请在浏览器中打开链接确认" |

- 用户尚未决定时重试返回 `confirmation_pending`；之后可以用 `confirmation_get` 轮询。
- 确认有效期 10 分钟；被拒绝、过期、执行失败时返回对应的错误。

审批型能力不返回错误，而是返回成功结果 `{"status": "pending_approval", "approvalInstanceId": "..."}`（第 10.6.4 节）；带审批的流转同样返回 `{status: "pending_approval", approvalInstanceId}`（第 11.5.2 节）。

## 4. 界面中的表现

| 错误 | 界面 |
|---|---|
| 409 冲突 | 提示 "记录已被他人修改"，提供 "查看最新" 和 "覆盖" |
| 428 需要确认 | 打开确认对话框 |
| 422 校验失败 | 字段下方显示错误，页面顶部汇总 |
| 422 `record_locked` | 提示 "记录正在审批中，暂不能修改"，禁用编辑和流转按钮 |
| 503 字段回填中 | 该列显示 "计算中"，禁用该列的筛选和排序 |

（第 12.3.4 节）
