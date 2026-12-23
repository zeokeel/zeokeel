---
sections:
  pillars:
    title: 两件事：一个助理，一个应用平台
    lead: 员工用助理办事，业务系统在应用平台上搭建和运行。助理调用的就是应用平台的能力，经过同样的权限检查和审计。
  arch:
    eyebrow: 整体架构
    title: 一个进程，一条能力管道，一个数据库
    lead: >-
      单个 Go 进程加 PostgreSQL 19，队列、事件、定时和锁都用 PostgreSQL 实现。
      界面、个人助理和外部 Agent 的每次调用都走同一条能力管道，最后由数据库行级安全再过滤一次。
  steps:
    eyebrow: 工作方式
    title: 从一句需求到上线的应用
    lead: AI 生成的是可检查、可预演、可回滚的配置，发布始终由人确认。
  principles:
    eyebrow: 设计理念
    title: 懂业务就够了
    lead: 为了做到这一点，平台在结构上做了这些取舍。
    more: 阅读全部设计理念
  security:
    eyebrow: 安全与合规
    title: 约束在平台和数据库里执行，不依赖模型自觉
    lead: 让 AI 读写业务数据，前提是它做不了用户本人做不了的事，而且做过的每件事都查得到。
    more: 查看安全与权限设计
  deploy:
    eyebrow: 部署
    title: 三条命令部署
    text: >-
      Release 只发布一个 docker-compose.yaml，启动 caddy、平台本体、postgres:19.0 三个容器。
    more: 环境要求与完整步骤
    points:
      - 首次启动自动生成主密钥、数据库口令和管理员初始密码
      - 正式环境只改 compose 里的一行域名，Caddy 自动申请 HTTPS 证书
      - 升级：docker compose pull && docker compose up -d
  cta:
    title: 在自己的服务器上试一试
    text: 代码、规格和文档都在 GitHub，以 MIT 协议开源。
arch:
  - title: 三类调用方，同一个入口
    icon: plug
    text: 员工用网页和 H5 工作台；浏览器助手在员工允许的网站上操作；外部 Agent 经 MCP 接入，令牌代表授权它的那个用户。
  - title: 一条能力管道
    icon: layers
    text: 每个功能都是一个能力，HTTP 和 MCP 共用。暴露判定、授权、限流、确认闸门、审计只实现一次。
  - title: 运行时与数据库
    icon: server
    text: 对象、流程、视图由 DSL 定义；查询编译器把数据范围编译成 SQL，PostgreSQL 行级安全兜底。
  - title: 助理电脑
    icon: sandbox
    text: 每个对话一台隔离的 Linux 沙箱。沙箱里的程序读写业务数据只能回到能力管道，与界面走同一套权限检查。
security:
  - title: Agent 始终代表真实用户
    icon: key
    text: 内置 OAuth 2.1 授权服务器，所有客户端强制 PKCE。最终权限是 scope 与用户角色的交集，禁止共享超级账号。
  - title: 权限在数据层执行
    icon: layers
    text: 查询编译器把数据范围注入 SQL、裁剪字段；每个请求 SET LOCAL ROLE，由 PostgreSQL 行级安全再过滤一次。
  - title: 高风险操作由本人确认
    icon: confirm
    text: 确认页展示冻结的参数和预览。确认页、OAuth 授权同意、重新认证不能由任何助理或自动化代为完成。
  - title: 审计哈希链
    icon: audit
    text: 所有能力调用写审计，平台和每个应用的审计都是哈希链，篡改或删除中间记录会被发现。
  - title: 沙箱隔离
    icon: sandbox
    text: Linux namespace + cgroup v2 + overlay，非 privileged、只读根文件系统；出网强制走平台代理。
  - title: 企业内部署，不绑定模型厂商
    icon: server
    text: 数据在企业自己的 PostgreSQL；平台核心不调用大模型，没有配置模型的内网环境也能完整运行。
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
