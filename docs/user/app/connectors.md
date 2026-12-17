# 连接器、Webhook 与密钥（P1）

规格依据：第 5.14 节（`Connector`）、第 11.7 节（Webhook）、第 4.6.2 节（应用密钥）、第 16.6 节（出站请求）。

## 1. 应用密钥

连接器与 Webhook 的密钥不写在 DSL 中，DSL 只写引用名（`secretRef`）。密钥加密存储在应用中。

- 在 "应用管理 → 密钥"（路由 `/apps/:app/admin/secrets`）中设置或删除（`<app>.secret.list` / `set` / `delete`）。
- 只有应用管理员能在**界面**中操作；这些能力不经 MCP 暴露，Agent 和 AI 助手无法读写密钥（第 10.12 节）。
- 列表只显示名称，密钥值永不回显。

## 2. 连接器（`Connector`）

声明可以被流程调用的外部 HTTP 接口：

```yaml
apiVersion: paas.example.com/v1
kind: Connector
metadata:
  name: erp
  title: ERP 系统
spec:
  baseUrl: https://erp.internal.example.com/api
  auth:
    type: bearer                 # none | basic | bearer | oauth2_client_credentials
    secretRef: erp_token
  allowedPaths: ["/orders/*", "/customers/*"]
  timeoutMs: 5000                # 实际超时 = min(timeoutMs, 30000)，省略时 10000
```

- `baseUrl` 必须是 `http://` 或 `https://`；面向公网的服务建议使用 `https://`。
- 内网地址（内部系统接口）可以直接访问，不需要白名单。
- `allowedPaths` 中 `*` 只匹配一个路径段；路径先规范化再匹配。
- 响应上限 1 MB；重定向最多 3 次。
- 流程中用 `call: http` 调用，只能调用连接器中声明的地址（第 5.7.1 节）。

## 3. Webhook

事件发生时向外部系统推送 CloudEvents。在 `Application.spec.webhooks` 中登记：

```yaml
spec:
  webhooks:
    - name: erp_sync
      url: https://erp.example.com/hooks/zeokeel
      events: [com.example.paas.record.created, com.example.paas.record.transitioned]
      secretRef: erp_webhook_key
```

| 键 | 说明 |
|---|---|
| `name` | 应用内唯一 |
| `url` | 出站规则同连接器 |
| `events` | 订阅的事件类型（见 [平台事件](workflows-approvals.md#13-平台事件)） |
| `secretRef` | 签名密钥的引用名 |

投递规则（第 11.7 节）：

- HTTP POST，CloudEvents 结构化模式（`application/cloudevents+json`）。
- 签名头：`X-ZeoKeel-Signature: t=<时间戳>,v1=<HMAC-SHA256(密钥, "<时间戳>." + 请求体)>`。接收方应校验签名。
- CloudEvent 的 `id` 在重试时不变，接收方据此去重。
- 2xx 视为成功；否则重试，最多 12 次，累计约 24 小时。
- 连续失败 100 次后自动停用并通知应用管理员；重新发布包含该 Webhook 的 DSL（或修改其 `url`、`secretRef`）后恢复。
