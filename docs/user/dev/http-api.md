# HTTP 接口

规格依据：第 10.11 节（HTTP 适配器）、第 7.2–7.4 节（查询与聚合）、第 13.1 节（附件）、第 9.3 节（OAuth 端点）。

## 1. 认证方式

| 入口 | 认证 | 适用对象 |
|---|---|---|
| `/api/*` | 浏览器会话 Cookie（BFF 模式，`__Host-zeokeel_sid`）；非 GET 请求校验 `Origin` 必须等于站点 origin | 平台前端 |
| `/mcp/*` | `Authorization: Bearer <access token>`（OAuth 2.1） | MCP 客户端、服务账号 |

- 浏览器不持有任何 OAuth token（ADR-010）。
- 外部程序集成请使用 MCP 端点与 OAuth 令牌（见 [接入 MCP 客户端](../ai/mcp-clients.md)；无人值守的程序使用 [服务账号](../ai/mcp-clients.md#7-服务账号client_credentials)）。MCP 与 HTTP 是同一能力的两个入口，行为一致（第 10.1 节）。

## 2. 能力调用

| 端点 | 方法 | 说明 |
|---|---|---|
| `/api/call/{capabilityId}` | POST | body 为参数 JSON（`Content-Type: application/json`） |
| `/api/capabilities` | GET | 当前用户可用的能力及其 Schema（按权限裁剪）；`?app=crm` 过滤 |
| `/api/openapi.json` | GET | 由能力注册表生成的 OpenAPI 3.2 文档（当前用户视角） |

**请求示例：**

```http
POST /api/call/crm.opportunity.update HTTP/1.1
Content-Type: application/json
X-Request-Id: 01JFAB...

{"id": "0193...", "row_version": 3, "amount": "120000.00", "idempotency_key": "upd-0193-3"}
```

**响应规则：**

| 情况 | 响应 |
|---|---|
| 成功 | HTTP 200，`Cache-Control: no-store`；body 只有结果值本身（即 MCP 中的 `structuredContent`，不包裹） |
| 幂等重放 | 另带响应头 `ZeoKeel-Replayed: true`；body 为保存的标识性字段（如 `{id, row_version}`），不含记录内容，需要时用 `get` 重新读取 |
| 失败 | HTTP 状态码与 body 见 [错误码](errors.md) |
| 需要确认 | HTTP 428，确认字段在 body 顶层：`{"code", "message", "confirmUrl", "confirmationId", "expiresAt", …}` |
| 限流 | HTTP 429，带 `Retry-After`（秒） |

- 请求头 `X-Request-Id`（≤ 128 个可见 ASCII 字符）作为请求 ID；缺失时服务端生成。`internal` 错误的 `traceId` 取该值。
- 写操作建议带 `idempotency_key`（≤ 128 字符）。同一用户、客户端、能力、key 的重复请求返回第一次的结果；同一 key 用于不同参数时返回 `invalid_input`。幂等记录保留 24 小时（第 10.7 节）。

## 3. 查询与聚合

### 3.1 `<app>.<obj>.query`

```json
{
  "filter": {
    "and": [
      {"field": "stage", "op": "in", "value": ["quoting", "negotiating"]},
      {"field": "total", "op": "gte", "value": "100000"},
      {"or": [
        {"field": "owner_id", "op": "eq", "value": "$me"},
        {"field": "owner_id", "op": "subordinate_of", "value": "$me"}
      ]},
      {"field": "customer.level", "op": "eq", "value": "A"}
    ]
  },
  "sort": [{"field": "updated_at", "dir": "desc"}],
  "fields": ["name", "total", "stage", "owner_id", "customer"],
  "expand": ["customer"],
  "limit": 50,
  "cursor": null
}
```

**过滤语法**（第 7.2.1 节）：

- 节点：条件 `{field, op, value}`；组合 `{and: [...]}`、`{or: [...]}`、`{not: {...}}`。嵌套深度 ≤ 5，条件总数 ≤ 50。
- `field`：本对象字段、系统列，或 `<ref 字段>.<目标对象字段>`（只允许一层）。
- 特殊值：`$me`（当前用户）、`$my_department`（主部门）、`$today`。
- decimal / money 的值必须是字符串。

| op | 适用类型 | value |
|---|---|---|
| `eq` `ne` | 全部标量 | 标量 |
| `gt` `gte` `lt` `lte` | 数值、日期、时间 | 标量 |
| `between` | 数值、日期 | `[低, 高]`，闭区间 |
| `in` `nin` | 标量 | 数组，最多 500 项 |
| `contains` | text、longtext | 字符串（不区分大小写） |
| `starts_with` | text | 字符串 |
| `is_null` | 全部 | `true` / `false` |
| `has_any` `has_all` | multienum、multiuser | 数组 |
| `subordinate_of` | user | 用户 ID 或 `$me`：直接和间接下属 |
| `in_department` | user、department | 部门 ID 或 `$my_department`：含下级部门 |
| `relative_date` | date、datetime | `today` `yesterday` `this_week` `last_week` `this_month` `last_month` `this_quarter` `this_year` `last_n_days:<n>` `next_n_days:<n>` |

**其他参数**（第 7.2.2 节）：

| 参数 | 规则 |
|---|---|
| `sort` | 最多 3 项；需要以该字段为首列的索引，或对象估算行数 ≤ 10000；末尾自动追加 `id`；空值排在最后 |
| `fields` | 省略时返回全部可读字段；`id`、`row_version` 总是返回 |
| `expand` | ref 字段附带目标记录的 `{id, title}`；最多 5 个 |
| `limit` | 默认 50，最大 200 |
| `cursor` | 上一页返回的 `nextCursor`（签名防篡改，排序定义必须一致） |
| `search` | 全文检索关键词（P1） |
| `includeDeleted` | 包含已删除记录，需要 `delete` 权限 |

**输出：** `{"items": [...], "nextCursor": "…", "hasMore": true}`。不提供总数；无权读的字段直接省略；长文本在列表中截断为 500 字符并附 `"_truncated": ["field"]`。

过滤、排序只能使用在你所有授予 `read` 的权限条目中都未被 deny 的字段，否则返回 `forbidden`。

### 3.2 `<app>.<obj>.aggregate`

```json
{
  "filter": {},
  "groupBy": ["stage", {"field": "created_at", "trunc": "month"}],
  "metrics": [
    {"fn": "count", "as": "n"},
    {"fn": "sum", "field": "total", "as": "amount"}
  ],
  "having": {"field": "n", "op": "gt", "value": 0},
  "sort": [{"field": "amount", "dir": "desc"}],
  "limit": 100
}
```

- `fn`：`count`、`count_distinct`、`sum`、`avg`、`min`、`max`。
- `groupBy` 最多 3 个：enum、user、department、ref、boolean，以及日期截断（`day` `week` `month` `quarter` `year`，按应用时区）。
- `having` 与 `sort` 只能引用 `metrics` 的别名或 `groupBy` 字段。
- `limit` 默认 100，范围 1–1000。
- 输出 `{"items": [...]}`；decimal 为字符串；`avg` 一律为 decimal 字符串；无匹配行时 `count` 为 0，其余为 `null`。

（第 7.4 节）

### 3.3 写操作的输入

| 能力 | 输入 |
|---|---|
| `create` | 对象中全部非系统、非计算、非状态字段；`required` 同对象定义 |
| `update` | `{id, row_version, ...字段（全部可选）}` |
| 流转 | `{id, row_version, ...requiredFields, ...流转 input 的属性, comment?}` |
| `assign` | `{id, row_version, owner_id}` |

`row_version` 与数据库中的值不一致时返回 `conflict`（409）。（第 10.4.3 节）

## 4. 附件

附件内容不经过能力管道，走 `/files/*`（第 13.1.3–13.1.4 节）。

**上传：**

1. 调用 `<app>.file.upload`：`{object, field, name, size, mime, sha256?, contentBase64?}`，返回 `{fileId, uploadUrl, uploadToken, expiresAt}`。
2. `PUT <uploadUrl>`，请求头 `Authorization: Upload <uploadToken>`，body 为文件内容（上传令牌 1 小时有效）。
3. 在记录的 `create` / `update` 中把 `fileId` 写入附件字段。

≤ 5 MiB 的小文件可以直接在第 1 步传 `contentBase64` 一步完成。

**下载：**

1. 调用 `<app>.file.get`：`{fileId}`，返回 `{name, size, mime, downloadUrl, downloadToken, expiresAt}`。
2. `GET <downloadUrl>`，请求头 `Authorization: Download <downloadToken>`（60 秒有效）；浏览器无法设置请求头时用 `POST`，表单字段 `token`。

`uploadUrl` / `downloadUrl` 为 `<base>/files/<app>/<fileId>`，`<base>` 是 `files.public_url`（未配置时为 `server.public_url`）。

## 5. OAuth 与发现端点

| 端点 | 说明 |
|---|---|
| `/.well-known/oauth-authorization-server`、`/.well-known/openid-configuration` | 授权服务器元数据 |
| `/.well-known/oauth-protected-resource/mcp/platform` | 平台端点的 Protected Resource Metadata |
| `/.well-known/oauth-protected-resource/mcp/apps/{app}` | 应用端点的 Protected Resource Metadata |
| `/oauth/authorize` | 授权端点（授权码 + PKCE S256） |
| `/oauth/token` | 令牌端点（`authorization_code`、`refresh_token`、`client_credentials`） |
| `/oauth/revoke` | 吊销 |
| `/oauth/jwks` | 公钥 |
| `/oauth/register` | 动态客户端注册（P1，默认关闭） |

（第 9.3.1 节）

## 6. 运维端点

| 端点 | 说明 |
|---|---|
| `/healthz` | 进程存活 |
| `/readyz` | 数据库可连接、快照已加载、未处于关闭中 |
| `/metrics` | Prometheus 指标 |

（第 15.7、15.9 节）
