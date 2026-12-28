# 快速开始

本文带平台管理员从一台空机器走到 "员工能用助理、能用第一个应用"，大约需要 30 分钟。顺序是先搭底座（部署、建组织、配模型），再让员工用上助理：底座里的组织和权限决定了每个助理能做什么（规格第 1.1.3 节）。每一步只写最少的操作，细节放在后面链接的文档里。

## 1. 准备一台机器

| 项目 | 最低要求 |
|---|---|
| 系统 | Linux amd64，cgroup v2，Docker Engine + Docker Compose v2 |
| 资源 | 4 核、4 GB 内存（建议 8 GB）；Docker 所在磁盘至少 20 GB 空闲 |
| 网络 | 能拉取 `ghcr.io` 与 Docker Hub 的镜像；宿主 80、443 端口空闲 |
| 域名（可选） | 想用 HTTPS 和浏览器插件时，准备一个解析到这台机器的域名 |

逐项检查命令见 [安装与部署](install.md#1-环境要求)。

## 2. 启动

```bash
mkdir zeokeel && cd zeokeel
curl -fsSLO https://github.com/zeokeel/zeokeel/releases/latest/download/docker-compose.yaml
docker compose up -d
```

正式环境在 `docker compose up -d` **之前**先改 `docker-compose.yaml` 里的三项（只在首次初始化时生效）：

- `x-site-url`：改成 `https://你的域名`，Caddy 会自动申请证书；
- `x-db-admin-password`、`POSTGRES_PASSWORD`：改成你自己的强口令。

等一两分钟，`docker compose ps` 显示 `zeokeel` 为 `healthy` 即可访问。

## 3. 第一次登录

1. 打开 `x-site-url` 的地址（默认 `http://localhost`）。也可以用服务器 IP 或内网主机名打开，见 [安装与升级](install.md) 的 "访问地址"。
2. 用户名 `admin`，初始密码在 `./data/secrets/platform_admin_password` 里：

   ```bash
   cat ./data/secrets/platform_admin_password
   ```

3. 登录后立即在 "我的 → 安全设置"（`/me/security`）修改密码，建议同时开启两步验证。

## 4. 接入 AI 模型

员工的个人助理和搭建应用的 AI 都需要一个大模型。

1. 打开 "平台管理 → 模型"（`/admin/models`），添加模型：填接入方式、API Key 和模型名（自建或代理的服务另填接口地址），保存后测试一下确认能连通。
2. 打开 "平台管理 → AI 助理"（`/admin/assistant`），看就绪清单：AI 模型、用量与计费、助理电脑、浏览器插件、Skill，每项显示 "已就绪 / 可选 / 需要处理"。最少只需要 "AI 模型" 就绪。
3. 决定 **助理免确认** 是否保持开启（默认开启，同一页 "助理自动执行规则" 卡片）。开启时员工自己的助理任务直接执行、照常审计；对 "网页里的诱导内容借员工身份操作" 敏感的部署请关闭，关闭后恢复逐项确认。说明见 [管理员手册](admin.md#12-ai-助理启用与概览)。

没有配置模型时，助理不可用，其他功能（应用、审批、数据）照常可用。

## 5. 把员工加进来

任选一种：

| 方式 | 入口 | 适合 |
|---|---|---|
| 手工添加 | "平台管理 → 用户"（`/admin/users`） | 试用、人数少 |
| 企业微信 / 钉钉 / 飞书 / 单点登录（OIDC）/ LDAP | "平台管理 → 登录方式"（`/admin/login-methods`） | 正式使用，员工用公司账号登录 |

然后在 "平台管理 → 部门"（`/admin/departments`）整理组织架构并设置部门负责人。审批里的 "直属上级""部门负责人" 都从这里取，助理说出的公司名称也取自员工主部门往上的根部门。

需要别人帮你管理平台时，在 "平台管理 → 平台角色" 绑定 `platform_admin`、分级管理员 `org_admin` 或应用构建者 `app_creator`（见 [管理员手册](admin.md#1-平台角色)）。

## 6. 建第一个应用

最快的方法是用内置模板：

1. 在侧栏应用弹层底部点 "模板库"（`/templates`），按部门或关键字挑一个，例如 "访客登记""费用报销""客户关系管理"。
2. 点 "使用此模板"，填应用名称和应用标识（例如 `visitor`，创建后不能修改）。
3. 新建向导里可以继续用一段话描述要调整的地方，交给 AI 改；每一步都能预览。
4. 在 **测试版** 中试用：模板带示例数据，可一键生成；可以邀请同事按某个角色试用。
5. 满意后 "发布到正式版"。
6. 在应用的 "角色" 页把部门、用户组或用户绑定到模板里的角色，员工才能看到这个应用。

不想用模板时，在同一个向导里直接描述需求（"销售报价要经过区域经理和财务两级审批，超过 50 万抄送总经理"），AI 生成草稿，检查器通过后同样走测试版和发布。全部模板见 [模板使用](app/templates.md)，DSL 写法见 [DSL 入门](app/dsl-basics.md)。

## 7. 让员工用起来

- 员工登录后首页就是助理工作台（`/assistant`）：左侧是对话和自己能用的应用，直接说要做的事即可。使用方法见 [个人助理使用说明](ai/personal-assistant.md)。
- 手机浏览器打开同一地址就是移动端；在企业微信、钉钉、飞书工作台里打开可以免登。
- 想让助理操作公司内网网页，需要 HTTPS 访问并安装浏览器插件（见 [管理员手册](admin.md#14-浏览器插件)）。
- 业务操作（列表、表单、流转、审批、导入导出）见 [业务用户手册](business-user.md)。

## 8. 上线前检查清单

| 检查项 | 怎么做 |
|---|---|
| 使用 HTTPS 域名 | `x-site-url` 为 `https://…`，浏览器访问无证书警告 |
| 数据库口令已改 | 首次启动前改了 `x-db-admin-password` 与 `POSTGRES_PASSWORD` |
| 管理员密码已改、开启两步验证 | `/me/security` |
| KEK 已离线保存 | 把 `./data/secrets/kek` 复制到另一台机器或离线介质；丢失后加密数据无法恢复 |
| 有备份计划 | 按 [备份与恢复演练](restore.md) 至少演练一次恢复 |
| 助理电脑可用 | `docker compose exec zeokeel zeokeel runtime doctor` 最后一行为 "必需检查全部通过"；完整验收见 [助理电脑上线验收](sandbox-acceptance.md) |
| 免确认开关已决定 | `/admin/assistant` 的 "助理自动执行规则" |
| 花费有上限（可选） | "平台管理 → 模型" 的计费页设置预算与价目，再开启拦截 |
| 监控 | `/readyz` 接入你的监控；更多指标见 [管理员手册](admin.md#10-系统状态与监控) |

## 下一步

- 部署细节、升级与排障：[安装与部署](install.md)
- 日常管理：[管理员手册](admin.md)
- 让 Claude、Cursor 等外部 Agent 接入：[接入 MCP 客户端](ai/mcp-clients.md)
