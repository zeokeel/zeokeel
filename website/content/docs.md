---
title: 文档
description: 用户文档、管理员手册、应用搭建、接入 AI、开发者参考与技术规格，都在 GitHub 仓库里。
lead: 文档和代码放在同一个仓库里，随版本一起更新。技术规格 docs/spec/ 是唯一权威。
---

## 按角色阅读

| 我是 | 从这里开始 |
|---|---|
| 平台管理员（企业 IT） | {{< doc "docs/user/install.md" >}}安装与部署{{< /doc >}} → {{< doc "docs/user/admin.md" >}}管理员手册{{< /doc >}} |
| 应用管理员 / 实施人员 | {{< doc "docs/user/app/dsl-basics.md" >}}DSL 入门{{< /doc >}} → {{< doc "docs/user/app/templates.md" >}}模板使用{{< /doc >}} |
| 业务用户 | {{< doc "docs/user/ai/personal-assistant.md" >}}个人助理使用说明{{< /doc >}} → {{< doc "docs/user/business-user.md" >}}业务用户手册{{< /doc >}} |
| 想让 Claude、Cursor 等 Agent 使用平台 | {{< doc "docs/user/ai/mcp-clients.md" >}}接入 MCP 客户端{{< /doc >}} |
| 集成开发者 | {{< doc "docs/user/dev/capabilities.md" >}}能力清单{{< /doc >}}、{{< doc "docs/user/dev/http-api.md" >}}HTTP 接口{{< /doc >}}、{{< doc "docs/user/dev/errors.md" >}}错误码{{< /doc >}} |

## 安装与运维

- {{< doc "docs/user/install.md" >}}安装与部署{{< /doc >}}：单 compose 部署、首次启动、修改域名、升级、备份恢复、KEK 与排障
- {{< doc "docs/user/restore.md" >}}备份与恢复演练{{< /doc >}}
- {{< doc "docs/user/sandbox-acceptance.md" >}}助理电脑上线验收{{< /doc >}}
- {{< doc "docs/user/admin.md" >}}管理员手册{{< /doc >}}：用户与组织、身份源、OAuth 客户端与服务账号、审计、AI 助理就绪清单、浏览器插件

## 应用搭建

- {{< doc "docs/user/app/dsl-basics.md" >}}DSL 入门{{< /doc >}}
- {{< doc "docs/user/app/objects-fields.md" >}}对象与字段{{< /doc >}}
- {{< doc "docs/user/app/validation-cel.md" >}}校验规则与 CEL{{< /doc >}}
- {{< doc "docs/user/app/state-machine.md" >}}状态机{{< /doc >}}
- {{< doc "docs/user/app/roles-permissions.md" >}}权限与数据范围{{< /doc >}}
- {{< doc "docs/user/app/forms-views.md" >}}表单、视图与导航{{< /doc >}}
- {{< doc "docs/user/app/workflows-approvals.md" >}}流程与审批{{< /doc >}}
- {{< doc "docs/user/app/actions-scripts.md" >}}动作与脚本{{< /doc >}}
- {{< doc "docs/user/app/publish-migration.md" >}}发布与迁移、回收站、漂移处理{{< /doc >}}
- {{< doc "docs/user/app/templates.md" >}}模板使用{{< /doc >}}

## 接入 AI

- {{< doc "docs/user/ai/personal-assistant.md" >}}个人助理使用说明{{< /doc >}}
- {{< doc "docs/user/ai/assistant.md" >}}AI 配置助手{{< /doc >}}
- {{< doc "docs/user/ai/mcp-clients.md" >}}接入 MCP 客户端{{< /doc >}}
- {{< doc "docs/user/ai/mcp-stage-disclosure.md" >}}MCP 接入阶段与渐进式披露{{< /doc >}}

## 规格与发布说明

- {{< doc "docs/user/README.md" >}}用户文档目录{{< /doc >}}
- {{< doc "docs/spec/00-README.md" >}}技术规格{{< /doc >}}（开发人员，唯一权威）
- {{< doc "docs/releases/README.md" >}}发布说明{{< /doc >}}，也可以看本站的[更新日志](/releases/)
