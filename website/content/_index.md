---
sections:
  pillars:
    title: 两件事：一个助理，一个应用平台
    lead: 员工用助理办事，业务系统在应用平台上搭建和运行。助理调用的就是应用平台的能力，经过同样的权限检查和审计。
  steps:
    title: 从一句需求到上线的应用
  principles:
    title: 设计理念
    lead: 懂业务就够了。为了做到这一点，平台在结构上做了这些取舍。
    more: 阅读全部设计理念 →
  deploy:
    title: 三条命令部署
    text: >-
      Release 只发布一个 docker-compose.yaml，启动 caddy、平台本体、postgres:19.0 三个容器。
      首次启动自动生成密钥、初始化数据库；正式环境只改 compose 里的一行域名，Caddy 自动申请 HTTPS 证书。
    more: 环境要求与完整步骤 →
  cta:
    text: 代码、规格和文档都在 GitHub，以 MIT 协议开源。
description: 企业内部署、MIT 协议开源的业务应用平台。每位员工有一个 AI 助理；业务系统由一份声明式 DSL 定义，人和 Agent 用同一套能力。
intro: >-
  员工像跟同事交代工作一样说出想要的系统，表单、审批、报表、权限、数据结构由内置 AI 搭好，人逐项确认后发布。
  应用贴合企业现有的流程，而不是让企业去适应一套现成软件。
facts:
  - 企业内部署
  - MIT 协议开源
  - 一个 docker-compose.yaml，三个容器
  - 不绑定任何大模型厂商
pillars:
  - title: 个人助理
    link: /assistant/
    summary: 每位员工一个持久的 AI 同事。它以员工本人的身份、在员工有权限的应用里办事，权限永远不超过员工本人。
    points:
      - 助理工作台：对话、任务、待处理事项在同一处
      - 助理电脑：每个对话一个隔离的 Linux 沙箱，文件保存在个人工作区
      - 浏览器助手：在员工允许的网站上读网页、帮着操作
      - 定时任务、人设与记忆、连接器与外部 MCP
      - 每一步写进审计，员工看得到助理做了什么
  - title: 应用平台
    link: /platform/
    summary: 一个应用由一份声明式 DSL 定义：数据模型、业务规则、权限、界面和 MCP 工具。平台是 DSL 的运行时。
    points:
      - 数据库是唯一事实来源，DSL、版本、流程、审计都在 PostgreSQL
      - 每个功能都是一个能力，同时以 HTTP 接口和 MCP 工具提供
      - 所有写操作走同一条管道，规则和权限只实现一次
      - 权限在数据层执行，PostgreSQL 行级安全兜底
      - 在线修改应用结构，迁移期间业务不停机
steps:
  - title: 说需求
    text: 在工作台描述想要的系统，例如“给行政做一个访客登记，来访要前台确认”。没有配置 AI 时，用模板库或分步向导。
  - title: AI 生成 DSL 草稿
    text: 内置 AI 读取当前应用，生成资源级的修改提议。它生成的是配置，不是代码。
  - title: 检查与预演
    text: 检查器一次报出全部错误，附位置和修复建议；迁移计划列出每一步的风险，DDL 先在临时 schema 里预演。
  - title: 测试版试用
    text: 草稿先进入隔离的测试版，有独立的数据，可以一键生成示例数据，邀请同事按真实角色试用。
  - title: 人确认后发布
    text: 应用管理员在确认页看到 diff、迁移计划和风险后点击发布。助手自己不能发布。回滚就是再发布一次旧版本。
principles:
  - title: DSL 即应用
    text: 对象、规则、权限、界面、工具全部由 DSL 定义。
  - title: 数据库是唯一事实来源
    text: DSL、版本、脚本、流程实例、审计都存在 PostgreSQL。
  - title: MCP 原生
    text: 界面能做的，Agent 都能做，因为两者调用同一套能力。
  - title: 业务动作优先于 CRUD
    text: Agent 调用 opportunity_win 赢单，而不是直接改 stage 字段。
  - title: 权限在数据层执行
    text: 不靠提示词约束模型，靠查询编译器和数据库行级安全。
  - title: AI 生成配置，不生成代码
    text: 配置可校验、可预演、可回滚，也能翻译成人话。
---
