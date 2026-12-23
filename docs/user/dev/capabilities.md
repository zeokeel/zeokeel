# 能力清单

本清单按规格第 10.4 节（应用能力）与第 10.13 节（平台能力）整理，授权要求取自第 8.11 节，scope 取自第 8.2 节，风险与确认默认值取自第 10.1.2 节。规格中的表是**完整清单**：未列出的能力不存在。

**阅读说明：**

- **能力 ID**：`<app>` 为应用 key，`<obj>` 为对象名。HTTP 调用路径为 `/api/call/<能力 ID>`。
- **MCP 工具名**：应用端点去掉 `<app>.` 前缀、点换成下划线（`crm.opportunity.win` → `opportunity_win`）；平台端点去掉 `platform.`（`platform.user.me` → `user_me`）。长度 ≤ 48 字符（第 10.2 节）。
- **Kind**：`query`（只读）、`mutation`（写）、`job`（后台任务，立即返回 `{jobId, status: "queued"}`）。
- **Tier**：渐进式披露层级，见 [MCP 接入阶段与渐进式披露](../ai/mcp-stage-disclosure.md#2-渐进式披露)。`hidden` 表示只在界面暴露，MCP 中不存在。
- **Risk / 确认**：确认 "human" 表示需要在确认页确认；MCP 通道还会按应用阶段额外要求确认（第 10.6.2 节）。
- 所有 mutation 和 job 都接受可选的 `idempotency_key`（≤ 128 字符）。
- 标注 P1 / P2 的能力在对应里程碑提供（第 1.4、18 章）。

## 1. 每个对象生成的能力

（第 10.4.1 节）

| 能力 | 条件 | Kind | Tier 默认 | Risk / 确认 | 需要的 `Role` 动作 |
|---|---|---|---|---|---|
| `<app>.<obj>.query` | 总是 | query | core | low / none | `read` |
| `<app>.<obj>.get` | 总是 | query | core | low / none | `read` |
| `<app>.<obj>.aggregate` | 总是 | query | core | low / none | `read` |
| `<app>.<obj>.create` | 总是 | mutation | 对象 `mcp.tier` | low / none | `create` |
| `<app>.<obj>.update` | 总是 | mutation | 对象 `mcp.tier` | low / none | `update` |
| `<app>.<obj>.<流转名>` | 每个流转 | mutation | 对象 `mcp.tier` | low / none（有审批时创建审批） | 流转名 |
| `<app>.<obj>.<动作名>` | 每个对象级 `Action` | 按 `Action.spec.kind` | 对象 `mcp.tier` | `Action.spec.risk` / `confirm` | 动作名 |
| `<app>.<obj>.assign` | 总是 | mutation | extended | low / none | `assign` |
| `<app>.<obj>.delete` | 总是 | mutation | extended | medium / none | `delete` |
| `<app>.<obj>.restore` | 总是 | mutation | extended | medium / none | `restore` |
| `<app>.<obj>.history` | `history` 开启 | query | extended | low / none | `history` |
| `<app>.<obj>.share` / `unshare` | 总是 | mutation | extended | medium / none | `share` |
| `<app>.<obj>.shares` | 总是 | query | extended | low / none | `share` |
| `<app>.<obj>.bulk_update` / `bulk_transition` / `bulk_delete`（P1） | 总是 | job | extended | high / human | `update` / 流转名 / `delete` |
| `<app>.<obj>.import` / `export`（P1） | 总是 | job | extended | high / human | `create`、`update` / `export` |

- 对象的 `capabilities.disabled` 中列出的能力不生成（`query`、`get` 不能禁用）。
- 对象 `mcp.tier: hidden` 时，该对象全部能力都是 hidden。
- 应用的 `mcp.defaultRisk.delete` / `.bulk` 可以调高删除与批量类的风险。
- `assign` 输入 `{id, row_version, owner_id}`；对无负责人的记录 assign 给自己即公海领取。

## 2. 每个应用生成的能力

（第 10.4.2 节；授权见第 8.11 节）

| 能力 | Kind | Tier | Risk / 确认 | 授权 | scope |
|---|---|---|---|---|---|
| `<app>.<动作名>`（应用级 `Action`） | 按 `Action.spec.kind` | `Action.spec.mcp.tier`，默认 extended | `Action.spec.risk` / `confirm` | 有效角色的 `appActions` 含该动作 | read / write |
| `<app>.ui.manifest` | query | extended | low / none | 在该应用有任一角色 | read |
| `<app>.search`（P1，有对象声明 `search.fields` 时） | query | core | low / none | 在该应用有任一角色；结果按权限过滤 | read |
| `<app>.approval.list_tasks` | query | core | low / none | 本人为审批人的任务 | read |
| `<app>.approval.list_instances` | query | core | low / none | 本人发起或参与的实例；应用管理员全部 | read |
| `<app>.approval.get` | query | core | low / none | 发起人、审批人、应用管理员 | read |
| `<app>.approval.decide` | mutation | core | medium / none（MCP 默认需确认） | 任务的审批人本人 | write |
| `<app>.approval.withdraw` | mutation | core | medium / none | 实例的发起人 | write |
| `<app>.approval.transfer` / `add_signer`（P1） | mutation | extended | medium / none | 任务的审批人本人 | write |
| `<app>.approval.reassign` | mutation | extended | medium / none | 应用管理员 | admin |
| `<app>.file.upload` | mutation | core | low / none | 对目标对象可新建或更新，且目标字段可写 | write |
| `<app>.file.get` | query | core | low / none | 上传者（未关联时），或对引用该文件的记录及字段可读 | read |
| `<app>.file.extract_text`（P1） | query | core | low / none | 同 `file.get` | read |
| `<app>.job.get` | query | core | low / none | 任务创建者或应用管理员 | read |
| `<app>.job.cancel` | mutation | core | medium / none | 任务创建者或应用管理员 | write |
| `<app>.catalog.search` / `describe` | query | core（progressive 时） | — | 在该应用有任一角色 | read |
| `<app>.catalog.invoke` | 视被调用能力 | core（progressive 时） | 按被调用能力 | 按被调用能力 | 按被调用能力 |
| `<app>.dsl.get` / `schema` / `versions` / `draft.get` / `draft.validate` / `draft.plan`；大应用按需读取 `outline` / `read` / `search` / `refs` | query | extended | low / none | 应用管理员 | admin |
| `<app>.dsl.draft.save` | mutation | extended | medium / none | 应用管理员 | admin |
| `<app>.dsl.draft.revert`（把草稿中的指定资源恢复为发布版本） | mutation | extended | medium / none | 应用管理员 | admin |
| `<app>.dsl.publish` | mutation | extended | 计划风险（最低 medium）/ human；critical 时重新认证 | 应用管理员 | admin |
| `<app>.dsl.rollback`（把历史版本的原文存为草稿并返回计划，不发布） | mutation | extended | medium / none | 应用管理员 | admin |
| `<app>.migration.get` / `list` / `drift_check` | query | extended | low / none | 应用管理员 | admin |
| `<app>.migration.resume` / `abort` | mutation | extended | 迁移计划风险（最低 medium）/ human | 应用管理员 | admin |
| `<app>.migration.drift_accept` | mutation | extended | high / human | 应用管理员 | admin |
| `<app>.migration.drift_repair` | mutation | extended | critical / human，重新认证 | 应用管理员 | admin |
| `<app>.role.list` / `members` | query | extended | low / none | 应用管理员 | admin |
| `<app>.role.bind` / `unbind` | mutation | extended | high / human | 应用管理员 | admin |
| `<app>.trash.list` | query | extended | low / none | 应用管理员 | admin |
| `<app>.trash.restore`（P1） | mutation | extended | medium / none | 应用管理员 | admin |
| `<app>.trash.purge` | mutation | extended | high / human | 应用管理员 | admin |
| `<app>.flow.list` / `get`（P1） | query | extended | low / none | 应用管理员 | admin |
| `<app>.flow.cancel`（P1） | mutation | extended | medium / none | 应用管理员 | admin |
| `<app>.bi.credentials.reset`（P1） | mutation | extended | high / human | 应用管理员 | admin |
| `<app>.secret.list` | query | hidden（仅界面） | low / none | 应用管理员 | — |
| `<app>.secret.set` / `delete` | mutation | hidden（仅界面） | high / human | 应用管理员 | — |
| `<app>.comment.list`（P1） | query | extended | low / none | 对关联记录可读 | read |
| `<app>.comment.create`（P1） | mutation | extended | low / none | 对关联记录可读 | write |
| `<app>.comment.delete`（P1） | mutation | extended | medium / none | 评论作者或应用管理员 | write |
| `<app>.view.save` / `delete`（P1，个人保存的视图） | mutation | hidden（仅界面） | low / none | 本人；对视图所属对象可读 | — |
| `<app>.assistant.chat`（P1） | mutation | hidden（仅界面） | — | 在该应用有任一角色 | — |

另外，每个应用端点都提供平台能力 `platform.confirmation.get`（工具名 `confirmation_get`，需要 `app:<key>:read`，只返回该应用能力的确认）。

## 3. 平台能力

（第 10.13 节；授权见第 8.11 节。平台管理类能力确认默认 human，删除应用为 critical + 重新认证，第 10.1.2 节）

| 能力 ID | MCP 工具名 | Kind | Risk | 授权 |
|---|---|---|---|---|
| `platform.user.me` | `user_me` | query | low | 已登录用户（本人） |
| `platform.user.list` / `get` | `user_list` / `user_get` | query | low | `platform_admin` |
| `platform.user.create` / `update` / `disable` / `enable` / `reset_password` / `revoke_sessions` | `user_*` | mutation | high | `platform_admin` |
| `platform.org.tree` / `search` | `org_tree` / `org_search` | query | low | 已登录用户（不返回 email、phone） |
| `platform.department.create` / `update` / `move` / `archive` | `department_*` | mutation | high | `platform_admin` |
| `platform.group.list` / `get` | `group_list` / `group_get` | query | low | `platform_admin` 或任一应用的应用管理员 |
| `platform.group.create` / `update` / `delete` / `add_member` / `remove_member` | `group_*` | mutation | high | `platform_admin` |
| `platform.role.list` | `role_list` | query | low | `platform_admin` |
| `platform.role.bind` / `unbind` | `role_bind` / `role_unbind` | mutation | high | `platform_admin` |
| `platform.app.list` / `get` | `app_list` / `app_get` | query | low | 已登录用户（只返回本人有角色的应用）；`platform_admin`、`auditor` 全部 |
| `platform.app.create`（可选 `template`）/ `disable` / `enable` / `export` / `import` | `app_*` | mutation / job | high | `platform_admin` |
| `platform.app.delete` | `app_delete` | mutation | critical | `platform_admin` |
| `platform.idp.list` / `get` | `idp_list` / `idp_get` | query | low | `platform_admin` |
| `platform.idp.create` / `update` / `delete` / `sync`（P1） | `idp_*` | mutation / job | high | `platform_admin` |
| `platform.oauth.client.list` / `get` | `oauth_client_list` / `oauth_client_get` | query | low | `platform_admin` |
| `platform.oauth.client.create` / `revoke` | `oauth_client_create` / `oauth_client_revoke` | mutation | high | `platform_admin` |
| `platform.oauth.client.policy.get` / `update` | `oauth_client_policy_get` / `oauth_client_policy_update` | query / mutation | low / high | `platform_admin` |
| `platform.consent.list` / `revoke` | `consent_list` / `consent_revoke` | query / mutation | low | 本人 |
| `platform.consent.get` / `decide` | —（仅界面） | query / mutation | low | 本人，浏览器会话 |
| `platform.settings.get` / `update` | `settings_get` / `settings_update` | query / mutation | low / high | `platform_admin` |
| `platform.audit.query`（可选 `app`） | `audit_query` | query | low | `platform_admin` 或 `auditor` |
| `platform.notification.list` / `mark_read` | `notification_list` / `notification_mark_read` | query / mutation | low | 本人 |
| `platform.notification.send` | `notification_send` | mutation | medium | `platform_admin` 或 `system` |
| `platform.job.list` / `get` | `job_list` / `job_get` | query | low | 本人创建的任务；`platform_admin` 全部 |
| `platform.job.retry` / `cancel` | `job_retry` / `job_cancel` | mutation | medium | 本人创建的任务；`platform_admin` 全部 |
| `platform.system.status` | `system_status` | query | low | `platform_admin` |
| `platform.confirmation.get` | `confirmation_get` | query | low | 本人：`user_id` 与 `client_id` 都与发起时相同 |
| `platform.confirmation.view` / `decide` | —（仅界面） | query / mutation | low | 本人，浏览器会话 |
| `platform.ui.preferences.get` / `set` | —（仅界面） | query / mutation | low | 本人 |
| `platform.auth.webauthn.register_begin` / `register_finish` / `list` / `delete`（P1） | —（仅界面） | mutation / query | medium | 本人 |
| `platform.catalog.search` / `describe` / `invoke` | `catalog_search` / `catalog_describe` / `catalog_invoke` | 同应用目录工具 | — | 已登录用户 |

平台端点默认只把 `user_me`、`org_search`、`notification_list`、`app_list`、`confirmation_get`、`catalog_*` 放在 `core`，其余为 `extended`（第 10.9.1 节）。

**平台端点 scope**（第 8.2 节）：`platform:read` 覆盖查询类；`platform:write` 只覆盖 `notification.mark_read`、`consent.revoke`、本人任务的 `job.cancel` / `retry`；其余写操作需要 `platform:admin`。

### 3.1 `platform.notification.send` 的输入

```json
{"toUsers": ["<用户 ID>"], "toRole": "<app>/<角色名>", "title": "…", "body": "…",
 "link": {"app": "crm", "object": "opportunity", "id": "…"}}
```

- `toUsers`（≤ 100 个）与 `toRole` 至少给出一个；`toRole` 形如 `crm/finance`，展开为该应用角色的当前成员。
- `title` 必填，≤ 200 字符；`body` 可选，≤ 2000 字符纯文本；`link` 可选。
- 流程中调用时，`toRole` 与 `link.app` 只能是流程所属应用。

## 4. 不是能力的入口

以下按协议要求实现为普通路由（第 10.12 节）：

| 路由 | 用途 |
|---|---|
| `/api/call/*`、`/api/capabilities`、`/api/openapi.json` | 能力的 HTTP 入口 |
| `/mcp/*` | MCP 端点 |
| `/oauth/authorize`、`/oauth/token`、`/oauth/revoke`、`/oauth/jwks`、`/oauth/register`、`/.well-known/*` | OAuth 协议 |
| `/auth/*` | 浏览器登录、登出、重新认证、WebAuthn |
| `/confirm/*`、`/consent/*` | 确认页、OAuth 授权页 |
| `/files/*` | 附件上传下载（凭签名令牌） |
| `/healthz`、`/readyz`、`/metrics` | 运维 |

CLI 运维命令（`init`、`upgrade`、`doctor`、`rotate-kek` 等）不是能力，见 [安装与部署](../install.md)。
