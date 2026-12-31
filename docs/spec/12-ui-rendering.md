# 12 界面渲染与前端工程

## 12.1 原则

1. **界面由 DSL 渲染。** 应用界面（菜单、列表、表单、详情、看板、仪表盘）全部由 `Navigation`、`View`、`Form`、`Object` 渲染；前端代码中**禁止**出现任何具体应用、对象、字段的名字。
2. **默认生成，按需覆盖。** 没有定义 `View` / `Form` 的对象，按第 5.10、5.11 节自动生成。
3. **按钮就是能力。** 界面上每个操作都对应一个能力调用。
4. **权限自动生效。** 前端从 `/api/capabilities` 和对象的字段权限信息决定显示什么；后端仍然完整校验。
5. **两类界面，各司其职（v2）。** **控制台**面向平台管理员与应用构建者（工作台、新建向导、模板库、构建工作室、平台管理，12.11）；**应用站点**面向终端用户（每个应用独立 URL 与外壳，12.12）。终端用户的日常使用只发生在应用站点中，不出现平台控制台的导航与术语（DSL、能力、迁移等）。
6. **一套设计系统（v2）。** 控制台与应用站点使用同一套设计 token 与组件规范（12.10）；应用站点只允许通过 DSL `branding` 改变主色、Logo、标题、导航布局与密度。

## 12.2 前端工程结构（pnpm 工作区）

```
web/
├── apps/
│   ├── console/          桌面端：平台管理 + 应用工作台（一个 SPA，按路由区分）
│   └── mobile/           H5（P1）
├── packages/
│   ├── api-client/       能力调用客户端、错误处理、确认流程（428 → 打开确认对话框）
│   ├── schema-types/     由 dsl/schemas 生成的 TypeScript 类型（DSL 各 kind、平台能力的输入输出）
│   ├── renderer/         DSL 渲染器（本章核心）
│   ├── jsonforms-antd/   JSON Forms 的 antd 6 渲染器集合（自研）
│   ├── cel/              cel-js 封装：与后端一致的变量和函数库
│   ├── designer/         可视化建模设计器（对象、关系、状态机、流程、审批、表单、视图、导航；P1）
│   ├── dsl-editor/       Monaco + monaco-yaml，JSON Schema 补全与校验
│   ├── ui/               设计系统（v2：`src/theme/` 设计 token 与 antd 主题、`src/components/` 平台通用组件，12.10）与通用业务组件（人员选择、部门选择、记录选择、附件、金额输入等）
│   ├── assistant/        AI 构建助手的对话面板、提议（变更清单）与追问卡片（第 14 章）
│   └── i18n/             文案资源（zh-CN、en-US）
├── biome.json
├── turbo.json
└── pnpm-workspace.yaml
```

- 构建产物输出到 `internal/web/dist`，由 Go `embed` 打包进二进制。
- 首屏体积（ADR-045）：入口只含外壳、登录页（含确认、授权页）与首页跳转（第八轮取消工作台后，登录后的首屏是按需加载的 AI 首页，ADR-440）；其余功能页面一律按路由懒加载（`features/lazy.tsx` 的 `lazyPage`，带 `HydrateFallback`；构建工作室布局同样懒加载），设计器（xyflow）、DSL 编辑器（Monaco）、图表（ECharts，`@zeokeel/charts` 的 `Chart` 挂载时动态加载）、AI 助手面板、平台管理都不进入入口。共享包（`renderer`、`ui`、`jsonforms-antd`、`schema-types`、`designer`、`api-client`、`i18n`）的源码在构建配置中声明为无副作用（样式文件除外），入口只用到的轻量导出不会带入整个包；不设手工分块（`codeSplitting.groups`）。端到端用例 `tests/mock/16-first-screen-perf.spec.ts` 断言登录页下载的脚本 < 2 MB（未压缩）、登录后 `/` 跳到 AI 首页时入口脚本即登录页的同一份（< 2 MB）、AI 首页不下载上述重型块，且 AI 首页下载的脚本总量不超过取消工作台前的实测值（ADR-440）。界面文案同样分首屏与按需两份（ADR-215）：`features/<名>/i18n.ts` 只放导航标签与外壳、登录 / 确认 / 授权页、工作台用到的文案，随入口加载；按需页面的文案放在同目录 `i18n.lazy.ts`，首次进入任一按需页面（`lazyPage`，以及以 `withPageMessages` 包装的 `React.lazy` 组件）时一次性加载全部功能的页面文案，与页面模块并行下载、都就绪才渲染。`features/messages.test.ts` 从 `main.tsx` 沿静态 import 检查入口可达源码引用的功能文案键都在首屏文案中、入口携带的功能文案 ≤ 40 KB。实测登录页脚本 2,107,045 → 约 1,838,000 字节。
- 压缩（ADR-045）：构建时为 ≥ 1 KB 的可压缩产物（js、css、html、svg、json 等）生成同名 `.gz`（gzip -9，压缩后至少小 10%，`web/scripts/build/precompress.ts`，移动端共用）。`internal/web` 对 `Accept-Encoding` 接受 gzip（q > 0，或 `*`）的请求发送 gzip 表示（`Content-Encoding: gzip`），优先用构建时的 `.gz`，没有时（`public/` 中的文件、测试）首次请求时压缩一次并缓存；`.gz` 本身不单独对外提供。可压缩资源一律带 `Vary: Accept-Encoding`；gzip 表示的强 ETag 为原 ETag 加 `-gz` 后缀，条件请求按所选表示比较；图片、woff2 等已压缩格式与 < 1 KB 的文件不压缩。
- 构建配置（React Compiler 经 `reactCompilerPreset()` 接入）见第 2.3.2 节。
- 样式与 CSP：antd 6 使用默认的 CSS-in-JS，主站 CSP 为 `style-src 'self' 'unsafe-inline'`（第 2.3.2 节、第 16.2 节）；不使用 nonce。
- 路由：`react-router` 8，路由表固定，应用和对象作为路由参数。v2 起分为控制台与应用站点两组（同一个 SPA、两个根布局 `ConsoleShell` / `SiteShell`，按路由懒加载）：

**控制台（`ConsoleShell`，12.11）**

| 路由 | 页面 |
|---|---|
| `/` | 跳到 `/assistant` AI 首页（ADR-440：第八轮取消工作台，任何身份相同；`?view=workbench` 等旧地址同样跳转） |
| `/todo` | **待我处理**（ADR-246）：顶部按 `platform.me.pending` 分组显示 "助理在等你"（追问 / 命令审批 / 待确认 / 已暂停，主按钮 "去处理" 到 `/assistant/c/<会话>?task=<任务>`）与 "待你确认"（MCP、API、CLI 客户端发起的人工确认，`platform.confirmation.list`，主按钮 "查看并确认" 到 `/confirm/<id>`）；有内容才出现。其下为全部待办（审批、抄送与外部系统的待办，`platform.todo.list`，ADR-092）；侧边栏主导航中 "工作台" 之后的 "待我处理"；委托的待办标签显示 "代 <原审批人> 处理" |
| `/new` | 新建应用向导（第 14.6 节）；`?template=<名>` 从模板开始，`?mode=steps` 分步构建（第 14.7 节） |
| `/templates`、`/templates/:name` | 模板库、模板详情（第 14.8 节） |
| `/studio/:app` | 构建工作室 · 概览（12.11.3） |
| `/studio/:app/build` | AI 构建：对话 + 变更面板（第 14.3 节）；空对话显示能力说明、按草稿对象生成的 4 个示例提问（空白应用为 "描述业务" 的示例）与 "修改保存为草稿、发布需本人确认" 的说明（ADR-134）；未配置 AI 时显示 "可视化建模" 入口 |
| `/studio/:app/model`、`/studio/:app/model/:object` | 数据模型：对象关系图、字段、状态机（`packages/designer`） |
| `/studio/:app/flows`、`/studio/:app/flows/:name` | 流程与审批（设计器） |
| `/studio/:app/pages` | 页面与导航：视图、表单、导航菜单 |
| `/studio/:app/roles` | 角色与权限：角色定义（设计器）与正式版成员 |
| `/studio/:app/test` | 测试版：状态、示例数据、成员、被拦截的外部副作用、重置与清空（第 6.20 节） |
| `/studio/:app/publish` | 发布到正式版：差异、迁移计划、测试状态、外部副作用提示（第 6.20.7 节）；页头 "从导出包更新"（`platform.app.import` 升级导入：选择 v1 导出包 → 预检来源应用、版本、导出时间与定义数量 → 人工确认 → 存为待发布的修改，本页的变更与计划即为预览；已有未发布修改时可勾选覆盖，ADR-122） |
| `/studio/:app/runs` | 自动化流程运行记录（`<app>.flow.list` / `get` / `cancel`，应用管理员，ADR-124）：按流程与状态筛选（最近 100 次）、详情抽屉（`?run=<ID>`：状态、当前步骤、出错原因、等待条件、触发数据、步骤记录），运行中与等待中的可取消；工作室导航归入 "流程与审批"，流程设计器工具栏与 "高级" 入口页有 "运行记录" |
| `/studio/:app/versions`、`/studio/:app/versions/:migration` | 版本历史（版本号、发布人、时间、变更摘要；迁移记录折叠在技术详情中，ADR-043）与发布详情 / 迁移进度。非当前的已发布版本提供 "恢复到此版本"（ADR-097）：调用 `<app>.dsl.rollback` → 计划对话框（业务摘要、"此版本之后新增的字段与对象将移入回收站，N 天内可恢复；已有记录的数据不会回退"、折叠的技术详情）→ "发布"（`dsl.publish`，人工确认）或 "稍后发布"（草稿保留）；已有未发布的修改时先确认覆盖 |
| `/studio/:app/settings/*` | 设置页默认只展开 "基本信息" 与一个默认折叠的 "更多设置" 区（ADR-555）：更多设置内包含外观（`branding`，带实时预览）、所属公司、集成与访问（按能力链接密钥 `settings/secrets`、入站接口 `settings/inbound`、BI 访问 `settings/bi`，ADR-121）、MCP 接入阶段（业务说明、本应用与测试版的 MCP 地址，ADR-105）与客户端策略；外观页、密钥、入站、BI 与 MCP 独立地址保持不变 |
| `/studio/:app/advanced/*` | DSL 源码编辑器（12.5）、结构漂移、回收站 |
| `/admin/*` | 平台管理：应用、用户、部门、用户组、平台角色（含应用构建者）、身份源、OAuth 客户端与服务账号（页首显示 AI 客户端接入地址，ADR-105）、外部服务（`/admin/federation`）、AI 模型（`/admin/ai`，`assistant.*` 设置，第 14.2.1 节）、审计、平台任务、站点设置、系统状态、发送公告（`/admin/announce`：全体员工 / 部门（含下级）/ 应用角色 / 指定人员，标题、正文、可选的打开应用，发送前二次确认，`platform.notification.send`，ADR-123）。应用页 "导入应用"（`platform.app.import` 新建导入：上传 v1 导出包（`content`，浏览器内预检）或从本人的导出记录中选择（`fileId`，含数据与附件）→ 新应用标识与名称 → 人工确认，ADR-122）；成功的导出任务在任务列表与详情中提供 "下载导出包"（`fileId` 经 `<app>.file.get` 下载）与 "只下载应用定义"（`content` 在浏览器中保存为 `<key>-v<版本>.zeokeel.json`） |
| `/me/*` | 个人设置：通知（通知中心 `/me/notifications`、通知设置 `/me/notification-settings`）、安全设置（TOTP、WebAuthn）、偏好、我的授权、连接 AI 助手（`/me/mcp`，MCP 接入地址与客户端配置示例，第 10.10.2 节，ADR-105）、外部连接（`/me/connections`）、我的任务（`/me/jobs`）、审批委托（`/me/delegate`）、API 令牌（`/me/api-tokens`）、保存的视图（`/me/saved-views`）。顶栏用户菜单固定列出个人设置、安全设置、我的授权，其后按权限列出 `me` 分组中其余可见项与 "全部个人设置"（`/me`），门户用户（无左侧导航）由此进入（ADR-121） |
| `/assistant`、`/assistant/c/:conversationId`、`/assistant/tasks`、`/assistant/tasks/:taskId`、`/assistant/files`（第 20.6、21.3 节；ADR-203～208，**布局按 ADR-220～224 第二版、ADR-287～289 第五轮**，`features/assistant/`） | **AI 工作台**（自己的外壳 `AiShell`，第八轮起即全站统一外壳的默认侧栏，第 12.11.1 节、21.3.3 节）：没有顶栏，对话页内容区顶部的页面工具条只放 "本对话" 按钮（ADR-425；连接器小图标在输入框下侧工具行、附件按钮旁边，ADR-444）；左侧可收起的侧栏（窄屏为抽屉，第八轮重排，ADR-424）自上而下：品牌区、全局搜索（也搜对话）、新对话（整行）、两行小图标（待办（带数量）/ 任务 / 定时 / 文件；技能 / 连接器 / 知识库 / 记忆，图标下短标签）、"应用（N）" 一行（点开九宫格弹层：搜索、固定、"全部应用"，以及有权限时的新建应用、模板库）、按 今天 / 昨天 / 更早 分组的对话列表（占剩余高度）、底部（浏览器连接状态 / 助理身份与设置）；中间对话列（≤ 760px）：新对话首屏为问候 + 居中大输入框 + 按可用应用生成的 "可以让我做" + "我的应用" 卡片（图标、说明、待办数、最近访问、"让助理帮我…" 预填指令）+ 浏览器连接引导，有消息时为消息流（步骤默认折叠为 "已完成 N 步"，应用去处仍直接可点）+ 底部输入区（"应用" 选择 / `@` 提及插入应用名、上传文件；连接器小图标在输入框下侧工具行、附件按钮旁边，ADR-444）；不再有常驻右栏（ADR-425）：本对话有事等你处理时消息流上方一行提示条 "有 N 件事等你处理 · 定位"，文件、记录等在顶栏 "本对话" 按钮打开的抽屉里。`/assistant/tasks/:taskId` 阻塞只有一张卡、等待确认直接链接确认页、产出物可下载；`/assistant/files` 为真实工作区文件（第 21.3.6 节）。应用站点的 "问助理" 抽屉见第 21.3.5 节。主导航「助理」按 `platform.assistant.personal.chat` 可用显示（管理员、构建者从侧栏进入）。后续："总是允许"、表单 / 图表卡片、移动端站点 "问助理" |
| `/admin/assistant`（第 20.6.6 节，ADR-209） | **启用与概览**（AI 助理分组首页，`platform_admin`）：就绪清单（助理开关、AI 模型、模型价目、计费模式、预算、运行环境、浏览器插件、Skill / MCP 授权；每项状态 + 业务说明 + 去配置，原因原文折叠在技术详情；数据来自 `platform.agent.readiness`）、一句话结论（可以使用 / 还差 N 项）、本月运营摘要、暂停名单；计费关闭时「开启计费」入口（开启前检查） |
| `/admin/runtime`（第 20.6.6 节，ADR-214 修订） | **运行环境**：首屏状态卡（可以使用 / 未开启（可选）/ 服务器环境不支持，已自动停用）+ 使用概况 + 环境自检业务说明（原因原文折叠）；页签「运行中的会话」（列表、详情事件、停止/重置危险确认）、「出网记录」、「空间回收」（先预览再回收）；主视图不出现 upper/GC/Dry run/宿主 UID 等技术词 |
| `/admin/mcp` | MCP：应用开放度（stage）、人员授权（`mcp_grant`，含 `tool_filter`）、外部 MCP 列表（`/admin/federation` 的入口卡片） |
| `/admin/skills` | Skill：列表、版本、分发范围、启停、`spec` 预览；侧栏归入「AI 助理」分组（分组只有一项时显示「Skill」本名，ADR-209） |
| `/admin/billing`（第 20.6.6 节，ADR-210 修订） | **用量与计费**：页签（`?tab=overview|usage|budgets|prices`）。概览：计费模式横幅（关闭时「当前只记录用量，不拦截」+ 开启计费）、四张数字卡（本月花费 / 预计月底 / 使用人数 / 组织可用额度）、需要处理、部门预算前 5（点入部门用量）、成员排行前 10（异常标红；菜单：查看明细 / 设置本月额度 / 暂停或恢复助理 / 查看操作记录）。用量：筛选（时间、部门含下级、员工、模型、用途、应用，写入 URL `?user=&dept=&model=&purpose=&app=&range=&group=`）、分组（明细 / 按员工 / 部门 / 模型 / 应用 / 天）、明细列含员工与部门、按当前筛选导出对账 CSV。预算与账户：组织预算卡（平台管理员可见；显示本月组织可用额度或「尚未开启」，「设置组织预算」常驻，只计量时也能设，ADR-549）、默认额度、部门预算执行（375 下两行布局）、账户表与设预算 / 充值 / 调整。价目：生效与历史、新增 / 改价（`?model=` 预填）。`org_admin` 所辖范围、`auditor` 只读；金额统一 `formatMoney`（ADR-212） |
| `/admin/usage?dept=`（第 20.6.6 节，ADR-210） | **部门用量**：部门选择（分级管理员默认第一个管辖部门）、预算执行率与预计月底、成员排行（异常 = 金额 > 中位数 5 倍且至少 3 人，标红）、按模型 / 应用拆分（`platform.billing.usage.summary`）、成员点入 `/admin/billing?tab=usage&user=` |
| `/admin/browser`（第 20.6.6 节） | 浏览器插件站点黑名单：编辑 / 恢复默认；硬禁止项只读展示 |
| `/me/usage`（第 20.6.7 节；2026-12-14 已实现明细/合计/分页） | 用量：近 7/30/90 天明细、按币种分别合计、分页加载；**待补**：本月/今日已用、按用途与模型拆分、明细点进任务、导出 CSV |
| `/me/browser`（第 20.6.5 节；2026-12-14 已实现） | 浏览器：待确认请求（2s 轮询+倒计时+脚本折叠+允许/拒绝）、活动时间线（时间/站点/摘要/耗时；**结果 result 展示待补**）、站点黑名单只读说明、顶部状态（待确认/最近 5 分钟活动/idle 近似）+「断开全部连接」；**待补**：精确在线会话清单/实时连接状态（当前无会话清单能力） |
| `/me/skills` | 我能用的 Skill 列表与说明 |
| `/confirm/:id` | 确认页 |
| `/consent/:id` | OAuth 授权页（12.4.1） |
| `/federation/callback` | 外部服务 OAuth 授权回调（不带平台框架；以 `{state, code}` 调用 `platform.federation.connect_finish` 后回到发起页，第 10.14.4 节） |

**应用站点（`SiteShell`，12.12）**：`/a/:app/*` 为正式版，`/t/:app/*` 为测试版（下表以 `/a` 为例，`/t` 相同）

| 路由 | 页面 |
|---|---|
| `/a/:app` | 站点首页（`branding.home`：Navigation 第一项、我的待办或指定视图） |
| `/a/:app/views/:view` | 视图 |
| `/a/:app/objects/:object` | 对象默认列表 |
| `/a/:app/objects/:object/new` | 新建 |
| `/a/:app/objects/:object/:id` | 详情 |
| `/a/:app/objects/:object/:id/edit` | 编辑 |
| `/a/:app/approvals` | 我的待办与审批 |
| `/a/:app/search` | 全文检索（`<app>.search`，P1） |
| `/a/:app/notifications` | 本应用的通知 |
| `/a/:app/me` | 个人：偏好、我的保存的视图、我的任务（本应用） |

**旧地址（v1）重定向（前端，保留一个大版本）：** `/apps/:app/admin/*` → `/studio/:app/*`（`dsl` → `advanced/dsl`，`migrations` → `versions`，`roles` → `roles`，`settings` → `settings`，其余 → 同名或概览）；`/apps/:app/assistant` → `/studio/:app/build`；`/apps/:app/*`（其余）→ `/a/:app/*`（子路径相同）。

## 12.3 渲染器

### 12.3.1 数据来源

渲染一个应用页面需要的数据，全部通过能力获取：

| 数据 | 能力 |
|---|---|
| 应用的 UI 元数据：Navigation、View、Form、对象的 JSON Schema（已按当前用户的字段权限标注 `x-zeokeel-access: read\|write\|none`）、当前用户保存的视图（P1，12.9） | `<app>.ui.manifest`（一次返回，带 ETag；ETag 由快照号、用户角色集合、保存的视图的最近修改时间计算，任一变化即失效） |
| 记录 | `<app>.<obj>.query` / `get` |
| 操作 | 对应的 mutation 能力 |

`<app>.ui.manifest` 是 `Expose.MCP = true` 的普通能力（Tier `extended`，第 10.4.2 节；Agent 也可以用它了解界面结构，M1 起进入 MCP，第 10.9.5 节）。

`<app>.ui.manifest` 的输入输出（实现：`internal/schema/uimanifest`，属 schema；字段权限经 `uimanifest.Permissions`（authz 实现），保存的视图经 `uimanifest.SavedViews`（platform 实现），均由 `cmd/zeokeel` 注入，第 3.3 节）：

- 输入 `{ifNoneMatch?}`：上次返回的 `etag`。与当前 ETag 相同时只返回 `{etag, notModified: true}`；否则返回完整内容。能力经 `POST` 调用，ETag 放在结果中而不是 HTTP 头。
- 输出 `{etag, snapshot, timeZone, user, objects, objectIds, navigation?, views, forms, actions, savedViews, app}`（v2 新增 `app`，见第 10.4.2 节：站点外壳据此显示标题、Logo、主题色、环境与 "尚未发布" 状态）：
  - `etag`：带引号的强 ETag，由快照号、用户的有效角色 ID 集合、所属部门（`user.departments`）、保存的视图的条数与最近修改时间计算（与顺序无关）；条数使删除视图也会改变 ETag，部门使 CEL `user` 变量变化时失效。
  - `user`：CEL 的 `user` 变量 `{id, roles（本应用角色名）, departments, primaryDepartment?}`（第 5.15.1 节）。
  - `objects`：当前用户可读（存在授予 `read` 的条目）的对象，按 DSL 顺序，`{id, title, titleField, schema, stateMachine?, relations?, compositions?, history, sla?}`（`sla` 为对象的服务时限 `[{name, title, dueField?, stateField?}]`，M5，ADR-091；声明了状态写回字段时，该字段的 schema 另加 `x-zeokeel-ui.colors: {running: blue, paused: default, met: green, breached: red}`）。`schema` 为 DSL 中的对象 JSON Schema（保持字段顺序，去掉 `x-zeokeel-db`），每个字段加 `x-zeokeel-access`：所有授予 `read` 的条目都 deny 时为 `none`；存在授予 `create` 或 `update` 的条目且字段不在其 deny ∪ readOnly 中（且不是计算、只读字段）时为 `write`；否则为 `read`（第 8.8 节）。`stateMachine` 为 `{field, initial, transitions: [{name, title, from, to, requiredFields?, input?}]}`，`from` 中的 `"*"` 已展开为除 `to` 以外的全部状态；`relations` 只含目标对象可读的反向关系；`history` 为该对象是否有 `history` 能力。
    - `compositions`（ADR-060）：组成关系 `[{name, object, fk, title?, minItems, maxItems, editable, editableWhen?, orderBy?}]`，按关系名排序；只含明细对象可读的项。`minItems` / `maxItems` 已填默认值（0 / 200）；`editable` 为调用者对单据有 `update` 权限（经 `uimanifest.Permissions.VerbAllowed`），`editableWhen` 原样下发、前端按单据当前值求值（后端权威）。
    - `schema` 中的 `x-zeokeel-validations` 每条可带 `serverOnly: true`：规则引用了 `ref` / `parent` / `children` 跨对象变量（第 8.6 节），前端不执行，提交后以后端结果为准；未标注的规则（如构建预览直接取 DSL）前端同样按词法识别这三个变量并跳过（ADR-067）。带值（`x-zeokeel-lookup: {ref, field, editable}`，ADR-064）随字段 schema 原样下发。
  - `actions`：当前用户有权执行的 `Action`（ADR-050），键为动作名，值 `{id, title, titles?, description?, object?, kind, input?, output?, risk, confirm, confirmText?, bulk}`：对象级动作要求对象可读且某个有效角色的权限条目授予该动作名（行范围与 `when` 在执行时由后端判定），应用级动作（`object` 省略）按 `Role.spec.appActions`（第 8.4 节）；`risk` / `confirm` 已填入默认值；`input` / `output` 同 DSL。
    - 单据转换（`Conversion`，ADR-066）同样出现在 `actions` 中，键为转换名，`kind: "conversion"`，另带 `to`（目标对象）、`when?`、`whenServerOnly?`（`when` 引用跨对象变量时为 true，前端不据此禁用）与 `lines?: {from, to, quantity?, converted?}`；只在源对象可读、调用者被授予该转换名、且对目标对象有 `create` 权限时出现。与同名 `Action` 冲突时保留 `Action`。执行能力为 `<app>.<from>.<name>`，入参 `{id, lines?: [{source, qty?}], values?}`，输出 `{object, id, row_version}`。
  - 显示名的多语言：对象、视图、表单、动作带 `titles`（来自 `metadata.titles`），字段在 `schema` 中保留 `x-zeokeel-titles`；`app.titles` 为 `Application.metadata.titles`，`app.defaultLocale` 为 `Application.spec.defaultLocale`（缺省 `zh-CN`，`title` 所用的语言）。前端按用户语言选取（第 12.7 节），服务端不按语言裁剪（ETag 与语言无关）。
  - `objectIds`：可读对象的稳定 ID → api_name（审批列表等返回的 `objectId` 由此映射到记录链接）。
  - `views` / `forms`：键为 api_name，值 `{id, title, spec}`（`spec` 同 DSL）；只含所属对象可读的项。`navigation` 为 `Navigation.spec`，已按第 5.12 节过滤（不可读的对象、视图不出现，子项全部被过滤的分组去掉）；应用没有 `Navigation` 时省略，前端列出全部可读对象。
  - `savedViews`：见 12.9。
- 调用者在应用中没有任何有效角色时 `forbidden`（第 8.11 节）。服务端不缓存 manifest（每次按当前权限生成）；第 12.9 节的 `ui_manifest` 缓存失效事件保留给将来的服务端缓存。

### 12.3.2 组件映射

| DSL 元素 | 渲染组件 |
|---|---|
| `Navigation` | 应用站点外壳中的 antd `Menu`：统一外壳左侧栏中（ADR-424 起 `navLayout` 两种取值都在左侧，12.12.2）；平台页面中不渲染应用菜单 |
| `View(table)` | TanStack Table 9 + antd 6 样式；虚拟滚动（antd `Table` 内置的 `virtual`，当前页超过 200 行时启用，固定表体高度 640；不引入 `@tanstack/react-virtual`，ADR-048）；列设置；快捷筛选；高级筛选（生成 7.2 的 filter）；保存的视图（P1，12.9）。工具栏一行（ADR-140）：保存的视图在前，快捷筛选（文本筛选为带搜索图标的单个输入框，回车或失焦生效）居中，高级筛选与列设置靠右，放不下时整体换行；高级筛选打开时默认带一条条件。行操作列固定在右侧、宽 140，始终带左侧分隔阴影；表头不换行 |
| `View(kanban)` | 按 enum 分列；拖动卡片调用流转能力；不存在对应流转的列禁止放置 |
| `View(calendar)` | 月 / 周 / 日视图 |
| `View(dashboard)` | ECharts 6；每个 widget 调用一次 `aggregate` |
| `View(detail)` | 页头（ADR-138）：记录标题 + 状态标签 + 面包屑 "对象 › 记录"，标题下方一行关键字段摘要（按声明顺序取有值的选项、人员、部门、金额、百分比、日期、关联字段，最多 4 个，不含标题与状态字段）。字段区（只读渲染，无边框两列描述列表，标签次要色；空字段默认收起为 "另有 N 个空字段"，展开后空值以弱化的 "—" 显示）+ 组成明细表格（只读，关联字段显示名称，底部合计；单据 `get` 带 `expand: [<关系名>]`）+ 关联列表 + 历史时间线 + 附件 + 审批记录 + 评论（P1） |
| `Form` | JSON Forms（`@jsonforms/core` 3.9）+ 自研 antd 6 渲染器集合；新建 / 编辑页在表单卡片之外有页头："新建<对象>" / "编辑：<记录标题>"，面包屑 "对象 › 新建 / 编辑"（ADR-138） |
| 字段控件 | 按第 5.5.4 节 "默认界面控件" 列；`x-zeokeel-ui.widget` 可覆盖 |
| 流转和动作按钮 | 流转：详情页右上角，按状态机与能力显示。动作（`Action`，ADR-050）：详情页右上角（流转之前）与列表的选中行工具栏（第 12.3.6 节 `BulkToolbar`，与批量操作共用；表格首列为选择框；`ui.bulk` 的动作可选多条，否则恰好一条）；按 manifest 的 `actions` 与视图的 `actions` 显示。`when` 与行范围的最终判定在后端 |
| 更换负责人与删除（ADR-115、116） | 详情页右上角 "更多" 菜单：有 `<obj>.assign` 时 "更换负责人"（选人对话框，调用 `assign {id, row_version, owner_id}`）；有 `<obj>.delete` 时 "删除"（危险确认，说明能否自行恢复），删除后回到列表并提示 "已删除「<标题>」"，有 `<obj>.restore` 时提示中带 "撤销"（`restore {id}` 后回到该记录）。列表选中行工具栏有 "更换负责人"（逐条调用 `assign`，汇总同自定义动作）。同时有 `delete` 与 `restore` 时列表页头 "更多" 菜单中有 "最近删除"（ADR-140）：抽屉列出本人删除、仍在保留期内的记录（`query` 带 `includeDeleted`，`deleted_by = $me`），可逐条 "恢复" |

### 12.3.3 JSON Forms 渲染器集合（`packages/jsonforms-antd`）

渲染器集合自研：社区的 `@great-expectations/jsonforms-antd-renderers` 只支持 antd 5 / React 18，不采用（第 19 章 Q7）。

必须实现的渲染器（每个是一个 tester + 组件）：

| 类别 | 渲染器 |
|---|---|
| 布局 | VerticalLayout、HorizontalLayout、Group、Categorization（antd Tabs）、Label |
| 基础控件 | 文本、多行文本、整数、小数、金额、百分比、布尔、日期、日期时间、时间、枚举（下拉）、多选、邮箱、电话、链接、JSON |
| 平台控件 | 人员、多人员（按姓名搜索在职人员 `platform.org.search`；未输入时先列本人主部门及下级部门的成员 `platform.org.tree {rootId, includeMembers}`，没有部门或部门没人时按姓名列前 20 位（`platform.org.search {query: ""}`，关键词可为空，ADR-542）；平台管理后台的人员 / 多人员选择（上级、部门负责人、用户组成员、角色成员等）规则相同，打开下拉框即列出默认人员；已选人员的显示名用 `platform.user.lookup`，都是任何登录用户可调用的能力，ADR-111）、部门、记录选择（调用目标对象的 query，带搜索）、多记录、附件、多附件、富文本、自动编号（只读） |
| 状态 | 只读、禁用、错误提示（显示后端 `fieldErrors`） |

- 表单客户端校验：`ajv`（`ajv/dist/2020`）校验 JSON Schema 约束，并用 `ajv-formats` 断言 `format`（与后端 `AssertFormat()` 一致，第 5.5.2 节）；`cel-js` 执行 `x-zeokeel-validations`（变量 `self`、`oldSelf`、`user`、`now`，语义同第 5.15.1 节：值为 NULL 的字段不出现在 `self` 中）。引用 `oldSelf` 的状态转换规则在新建表单中不执行；`optionalOldSelf: true` 的规则在新建时执行，`oldSelf` 为 optional 类型（第 5.5.5 节）：`packages/cel` 以 `new Environment({enableOptionalTypes: true})` 创建环境，并把 `oldSelf` 声明为 `optional<dyn>`（声明为 `dyn` 时 `.value()` 报错）；这类规则前后端都执行。前端不做 CEL 成本限制（cel-js 无成本机制，后端权威）。客户端校验只用于即时反馈，提交后以后端结果为准。
- 规则（`rule`）：效果支持 JSON Forms 3.9 的 `HIDE`、`SHOW`、`DISABLE`、`ENABLE`、`READONLY`、`WRITABLE`；条件支持 JSON Forms 标准条件（schema 条件、AND / OR）和平台扩展条件 `x-zeokeel-cel`。
- `x-zeokeel-cel` 的实现：JSON Forms 的规则在 `@jsonforms/core` 中求值，core 对未知条件类型**恒返回 true**（例如 `HIDE` 规则会永远隐藏元素），自定义 tester 无法改变这一点。因此 `packages/renderer` 在加载 UI Schema 时**必须**预处理：把每个 `x-zeokeel-cel` 条件转换为 JSON Forms 3.6+ 的 `ValidateFunctionCondition`（`{scope: '#', validate: (ctx) => boolean}`），`validate` 调用 `packages/cel` 求值，变量 `self` = `ctx.fullData` 去掉值为 `null` / `undefined` 的键后的副本（与第 5.15.1 节一致：值为 NULL 的字段不出现在 `self` 中）、`user` = 当前用户；求值出错按 false 处理并在控制台告警。DSL 中使用 JSON Forms 标准 schema 条件时，建议写 `failWhenUndefined: true`，使字段未填时条件为假而不是为真。**禁止**把未转换的自定义条件交给 core；预处理后若仍存在未知条件类型，渲染器报错而不是渲染。
- 计算字段：表单中实时预览公式结果（cel-js 求值）；汇总字段显示 "保存后计算"。组成明细的行内公式逐行求值；对明细的汇总（无 `filter` 的 sum / count / avg / min / max）在表单中实时预览（十进制精确相加，按目标字段小数位银行家舍入），带 `filter` 的仍显示 "保存后计算"。
- 组成明细（ADR-060）：前端在 manifest 本地化后把每个 `compositions` 项注入单据 schema，成为数组属性 `<关系名>`（`items` 为明细对象 schema 去掉外键与 `none` 字段，带 `x-zeokeel-composition` 元数据；字段只读时整列只读），由明细子表控件 `SubtableControl`（tester：数组且带 `x-zeokeel-composition`，rank 30）渲染；未出现在 Form 中的组成关系追加在表单末尾。子表为原生表格：行号、各字段一列（附件、富文本、JSON 字段不在子表中编辑），每行 "复制"、"删除"；底部 "添加一行"（达到 `maxItems` 时禁用并提示上限）与 "共 N 行，最多 M 行"；删除后可撤销最近一次删除；合计行实时显示金额类公式列与被汇总的列。键盘：在文本、数字输入框中按 Enter 移到同一列的下一行（最后一行时新增一行），Shift+Enter 移到上一行；下拉、日期控件自行处理 Enter。行按 memo 渲染，关联字段的显示名按目标批量解析（同一时刻的解析合并为一次 `query`，`id in` 每批 ≤ 200），200 行时输入不卡顿。`editableWhen` 为假或无 `update` 权限时编辑表单中的明细只读，并提示原因。
- 明细提交：新建时提交完整数组；编辑时提交补丁——新行不带 `id`，改动的行 `{id, row_version, <改动字段>}`（清空为 null），删除的行 `{id, row_version, _delete: true}`，未改动的行不提交。服务端错误路径 `<关系>[i].<字段>` 中的 `i` 是请求数组下标，前端按提交时记录的下标 → 表格行号映射回单元格。
- 带值（ADR-064）：选择关联记录（单据或明细行中）后，读取目标记录（`get`）把 `field` 预填到本字段；`ref: parent` 取表单中的单据值。`editable: false` 的字段只读；用户已填的值在关联不变时不覆盖；目标对象不可读时显示 "保存后带出"。服务端在创建或关联变化时同样拷贝，界面预填只是提前显示。

### 12.3.4 交互规范

| 场景 | 规定 |
|---|---|
| 保存冲突（409） | 提示 "记录已被他人修改"，提供 "查看最新" 和 "覆盖"（覆盖 = 用最新 row_version 重新提交本人修改的字段） |
| 需要确认（428） | 打开确认对话框（复用确认页组件） |
| 需要审批 | 提示 "已提交审批"，详情页显示审批进度 |
| 校验失败（422） | 字段下方显示错误，页面顶部汇总 |
| 表单操作栏与错误定位 | 新建 / 编辑表单的操作栏（取消、提交）固定在视口（或抽屉 / 弹窗滚动区）底部，左侧实时显示 "N 项必填未完成"；错误汇总吸顶在页面顶栏下方，每一项可点击，滚动到并聚焦对应字段；提交失败（前端或 422）时自动滚动并聚焦第一个错误字段（按表单自上而下的顺序）。字段在页签中时页签标题显示错误字段数，聚焦时切换到该页签。桌面端与移动端一致 |
| 未填字段与规则 | 空值（null；表单中的空字符串提交时为 null，同样视为空值，但更新时未改动的原值 `""` 不提交，服务端保留，按有值处理）不出现在 `self` 中（第 5.15.1 节）：字段级规则只在有值时执行；对象级规则与状态转换规则因访问空字段（`self` / `oldSelf` / `oldSelf.value()` 上不出现的键）而求值出错时跳过，不论该字段是否必填，与服务端一致（第 5.5.5 节）；空的必填字段只报 "必填"。`packages/cel` 的 `evaluateRule` 对这类错误返回 `skipped`（字段级规则传 `fieldLevel: true`，self 是字段值，不适用） |
| 新建表单的必填与默认值 | 必填标记与 create 的 inputSchema 一致：有 `default` 的必填字段不标必填、可留空，留空时由服务端填充默认值（第 10.4.3 节）；常量默认值可预填到表单中 |
| 执行动作（ADR-050） | 有 `input` 时先弹出参数表单；`ui.confirmText` 或 `risk` 为 `high` / `critical` 时再确认（确认按钮为危险样式）。成功提示 "已完成：<动作>"，`output` 有属性时在结果对话框中按字段显示名列出；多条执行逐条调用，完成后提示 "成功 N 条，失败 M 条" 并列出失败记录与原因（`errorText`，ADR-041）；单条失败按 ADR-041 显示。执行后刷新列表或记录 |
| 明细校验与错误定位（ADR-060） | 明细字段的 ajv / CEL 错误与服务端 `<关系>[i].<字段>` 错误显示在对应单元格下方，单元格与整行标红；错误汇总写明 "<关系标题> 第 N 行 <字段>"，点击滚动并聚焦该单元格；行数少于 `minItems` 或多于 `maxItems` 时在子表下方提示。移动端同样在卡片上标出该行错误数 |
| 单据转换（ADR-066） | 详情页（及列表选中一行时，`bulk` 恒为 false）显示转换按钮（标题为转换名的 `title`）；`when` 为假（且不含跨对象变量）时禁用并提示 "当前状态不能执行 “<转换>”"。有 `lines.quantity` 时打开对话框：列出还有剩余可转数量的源明细（数量、已转、可转、本次数量，本次默认为可转数量，可改为 0 跳过；超过可转数量时标红并禁用提交）；没有可转明细时提示。提交后提示 "已生成<目标对象>" 并打开新单据；失败按 422 / 404 / 403 显示业务文案 |
| 级联选择（ADR-051） | 引用字段带 `x-zeokeel-ref.match` 时，记录选择按表单中上游字段的当前值筛选（第 5.5.3 节）；上游字段变化后已选值若不再匹配则清空，并在该字段下提示 "已清空：与当前所选不再匹配，请重新选择"。上游字段为空时不筛选 |
| 记录审批锁定中（422 `record_locked`） | 提示 "记录正在审批中，暂不能修改"，详情页显示审批进度，禁用编辑和流转按钮 |
| 字段回填中（503） | 列表中该列显示 "计算中"，禁用该列的筛选和排序 |
| 应用迁移中 | 顶部横幅提示，不阻止使用 |
| 加载 | 骨架屏；首屏（列表页）在 1.5 秒内可交互（第 1.5 节的规模条件，以及该节的网络条件：客户端到服务器 RTT ≤ 50 ms、带宽 ≥ 10 Mbps） |

### 12.3.5 应用框架与 AI 助手入口

- v2 起应用页面只在应用站点外壳（`SiteShell`，12.12）中渲染；渲染器（`packages/renderer`）不依赖外壳，同一组件也用于构建工作室中的预览（第 14.6 节第 ③ 步）与 MCP Apps（12.8）。
- 站点外壳的菜单：应用 `Navigation` 之外只有 "我的待办"（有审批能力时）与 "检索"（有 `<app>.search` 时），每项按 `/api/capabilities` 判定是否显示（第 12.1 节第 4 条）；**不**出现应用管理入口。该应用的负责人 / 开发者在用户菜单中看到 "进入构建工作室"，业务管理员看到 "应用设置"（进入工作室中仅有的 "角色与成员"、"运行记录"）。
- AI 构建助手只在构建工作室中提供（`/studio/:app/build` 整页，以及构建工作室各页操作栏中的 "AI 助手" 按钮打开的右侧面板：位于顶栏之下；宽屏 ≥ 1200 时非模态停靠，内容区让出面板宽度，页面按钮不被遮挡；较窄时为带遮罩的模态抽屉。空对话时给出 3–4 个示例提问，点击填入输入框，ADR-042），只在当前用户可调用 `<app>.assistant.chat` 时显示（该能力只在 `assistant.enabled = true` 时生成，第 14 章）。应用站点中不提供构建助手。
- 应用站点（正式版）左侧栏应用名旁提供 "问数据"（AI 数据问答，第 14.10 节、ADR-056）：只在当前用户可调用 `<app>.assistant.chat` 时显示，测试版站点不显示；打开与构建助手相同外观的右侧面板（停靠规则同上），以 `mode: "data"` 对话；模型未配置时面板提示 "AI 助手尚未配置，请联系平台管理员"。
- 前端实现：各功能在 `web/apps/console/src/features/<功能>/routes.tsx` 中导出路由与导航项，并声明所属外壳（`shell: 'console' | 'site'`），由中央路由用 `import.meta.glob` 自动收集（约定见该目录的 README.md）；路由表仍然固定，不出现具体应用、对象名。

### 12.3.6 列表页的导入、导出与批量操作（ADR-054、ADR-055）

只在桌面端应用站点（及构建工作室预览）的对象列表 / `View(table)` 中提供；每个入口按 `/api/capabilities` 判定，没有对应能力（或无权）时不显示。

| 入口 | 位置与能力 | 交互 |
|---|---|---|
| 导入 | 页头 "更多" 菜单中的 "导入"（ADR-140；`<object>.import` 与 `<app>.file.upload`） | 对话框三步：① 选择文件（CSV / XLSX，≤ 50 MB），提供 "下载模板"（`import` 的 `mode: template`）与填写说明（人员、部门、关联可填名称或编号，第 7.12.1 节）；可选 "按某个唯一字段更新已有记录"（`upsert_key`）。② 预检（`mode: precheck` 后台任务，显示进度）：显示识别到的列 → 字段对应、可导入行数与逐行错误表（行号、字段、原因，原因为后端业务文案）；全部失败时不能继续。③ 确认导入（`mode: execute`，同一 `file_id`），显示进度，完成后显示新建 / 更新 / 失败数并刷新列表。任务进度经 `<app>.job.get` 轮询（1 秒），对话框关闭后任务继续在后台执行 |
| 导出 | 页头 "更多" 菜单中的 "导出为 Excel" / "导出为 CSV"（`<object>.export`，ADR-140） | 按列表当前的筛选（视图筛选 + 保存的视图 + 快捷 / 高级筛选）、排序和可见列导出；任务完成后自动下载（`<app>.file.get` + 第 13.1.4 节表单下载），失败时提示原因（如今日导出额度不足） |
| 批量操作 | 表格首列复选框（有任一批量能力或自定义动作时才出现），选中后在表格上方显示选中行工具栏 `BulkToolbar`："已选 N 条"、清除选择，以及 "批量修改"（`bulk_update`：选择一个可写字段并填写新值）、"批量流转"（`bulk_transition`：只列出有该能力的流转）、"批量删除"（`bulk_delete`，danger）、"更换负责人"（`assign`，没有批量能力，逐条调用，ADR-115）；对象的自定义动作（作用于选中行时）放在同一工具栏 | 提交后按第 12.3.4 节走确认对话框（428），确认执行后显示任务进度与结果（成功数、失败明细：记录标题 + 原因），完成后清除选择并刷新列表 |

- 一次最多选中当前已加载的行（≤ 1000，第 7.11 节 `ids` 上限）；跨页 "全选筛选结果" 不提供（避免误操作）。
- 移动端（12.6）不提供导入与批量操作。

### 12.3.7 审批链、退回、审批人填写字段与按部门授予（M3，ADR-071～075）

**审批详情的审批链**（`features/approvals/ApprovalFlow.tsx`；视图模型 `@zeokeel/api-client` 的 `approvalFlow`，与移动端共用）取代原来的"步骤条 + 审批记录表"，目标是一眼看出谁审过、谁在审、谁还没审：

- 竖向时间线：第一项为"提交申请"（发起人、时间），之后每个节点一项，审批结束时末尾显示结果。节点图标按状态：已完成（绿色对勾）、正在审批（蓝色时钟）、未开始（空心圆）、已拒绝（红叉）、已跳过。
- 普通步骤：直接列出审批人；会签 / 或签在标题旁说明"会签：需全部同意 · 2/3 人已同意"或"或签：任一人同意即可 · 0/2 人已同意"（转交、作废、取消的不计）。
- 逐级审批（`managerChain` / `leaderChain` 展开的 `<step>#k`，按 `chainOf` / `chainLevel`，缺省时按名字中的 `#` 推断）合并为一个节点，说明"逐级上级审批，共 N 级"，每级一行（"第 k 级"）。
- 并行步骤（`parallel` + `join`）：说明"并行审批：全部分支通过 / 任一分支通过即可进入下一步"，每个分支一行，带分支状态与各自的会签 / 或签进度。
- 每个审批人一行：姓名（本人加"（我）"并加粗）、状态（已同意 / 已拒绝 / 审批中 / 还没轮到 / 已转交 / 已退回 / 无需处理 / 已作废）、决定时间、意见（引用样式，纯文本）、审批时填写的字段；委托代审显示紫色标签"代 张三 审批（委托）"，测试版代审批沿用"代 XXX 审批"。
- 还没生成待办的步骤按审批人规则显示为"还没轮到"，规则用业务语言："「CFO」岗位""部门负责人""逐级上级""部门内的「财务BP」""「销售经理」角色成员"等；带 `when` 的步骤注明"满足条件时才需审批"，有 `editableFields` 的注明"审批人需填写：…"（字段显示名取 manifest）。
- 抄送：已生成的抄送人逐个显示"未读 / 已读"，未生成时显示抄送规则，并注明时机（进入此步时 / 此步通过后 / 审批结束后抄送）。
- 被退回而作废的审批（`superseded`）收在节点末尾可展开的"退回前的审批（已作废）"中，姓名加删除线；退回历史（`returns`）列在审批链下方："李四 从「部门与财务会审」退回到「直属上级逐级审批」：原因"。

**本人待办的操作**：
- "同意 / 拒绝"之外，`approval.get` 给出 `returnTargets` 时显示"退回"：对话框"退回到哪一步"单选列出可退回节点（"退回给发起人（张三）修改后重新提交"、"「直属上级逐级审批」第 1 级"、"「部门审批」"），说明"被退回的步骤会重新审批，它之后已完成的审批将作废（保留在记录中）"，可填退回原因；调用 `<app>.approval.return_to {taskId, step, comment?}`（发起人为 `initiator`）。
- `fieldSchema` 存在时显示"需要你填写"区（桌面端 `SchemaForm`，移动端 `MobileForm`，控件与记录表单相同），点"同意"时先检查必填（`required`），缺少时提示"请先填写：付款日期"且不提交；只提交 schema 中有值的字段（`decide.fieldValues`）。拒绝不提交字段。
- 本人待办是委托来的（`delegatedFrom`）时顶部提示"这条审批原本由 张三 处理，因其委托由你代审"。
- 转交与加签（ADR-110，第 11.5.2 节第 7 条；`@zeokeel/api-client` 的 `approvalOps` 按 `/api/capabilities` 与实例状态判定，桌面与移动端共用）：实例审批中、本人有待办且有 `<app>.approval.transfer` / `add_signer` 时，在"退回"旁显示"转交""加签"。"转交给其他人处理"对话框按姓名搜索在职人员（`platform.org.search`，单选），选到自己或发起人时提示"不能转交给自己""不能选择发起人（张三）"且不能提交，可填转交说明，调用 `transfer {taskId, to, comment?}`，成功提示"已转交给 李四"。"加签：请其他人也审批"对话框可选多人（不能有发起人），多于一人时选"全部同意才通过 / 任一人同意即可"（`mode`，默认 all），可填说明，调用 `add_signer {taskId, assignees, mode, comment?}`，成功提示"已加签，N 人将在这一步之后审批"。成功后刷新详情、审批列表与"我的待办"（`platform.todo.list`）。
- 挂起（`suspended`，第 11.5.2 节第 9 条）：详情顶部警告"审批已暂停：没有找到审批人"，说明"「<当前步骤标题>」这一步按规则没有可以审批的人，已通知应用管理员指定审批人"（步骤没有标题时不显示内部名）。有 `<app>.approval.reassign`（应用管理员）时另说明"你是应用管理员，可以指定审批人让审批继续"并显示"指定审批人"：选一到多人（不能有发起人），调用 `reassign {id, assignees}`，成功提示"已指定审批人，审批继续进行"。挂起通知的链接打开同一详情。

**我的待办页签**：待我审批、抄送我的（`list_tasks {kind: "cc"}`，状态列为未读 / 已读）、我发起的、我参与的、我委托的（`list_tasks {delegated: true}`，标题旁"由 李四 代审"）；有 `<app>.approval.reassign`（应用管理员）时最后另有"已挂起"（`list_instances {role: "all", status: "suspended"}`，ADR-110），没有该能力时 `?tab=suspended` 回到待我审批。待我审批中委托来的待办带"代 张三 审批（委托）"标签。

**按部门授予的角色**（应用角色页 `/studio/:app/roles` 与测试版 / 正式版成员页共用 `shared/RoleScopeFields.tsx`）：`role.list` 中 `scopedByDepartment` 的角色标注"按部门授予"；为其添加成员时必须选择"负责的部门"（部门树，默认勾选"含下级部门"），说明"成员只管理所选部门的数据，同一个人负责多个部门时逐个部门添加"，未选部门时"确定"不可用；提交 `role.bind` 带 `scopeDepartmentId`、`scopeIncludeChildren`。成员列表每条绑定一行，显示"负责 华东销售部 及下级部门"；移除时带 `scopeDepartmentId`。"从测试版复制成员"按（成员, 部门）比较并带上部门。

**审批流设计器**（`packages/designer` 的 `approval.ts` / `ApprovalDesigner`）支持 ADR-072～075 的全部写法：审批人类型新增"逐级上级（managerChain）""逐级部门负责人（leaderChain）""部门负责人（departmentLeader）""按岗位（position）""部门内角色（roleInDepartment）"，选中后在审批人下方填写参数（起点用户、截止条件 until、最多层数、部门 CEL、岗位编码、含下级部门、含分管领导）。步骤的"审批人安排"二选一：一组审批人（assignees + mode），或并行审批（parallel + join）；切换为并行时原审批人成为第一个分支，删到只剩一个分支时自动转回普通步骤，因此 DSL 中 parallel 与 assignees 不会同时出现。每个步骤可设置抄送人（cc）和抄送时机（ccOn，清空抄送时一并删除），以及审批人可填写的字段（editableFields，只能从审批对象的非只读、非计算字段中选）和其中必填的字段（approverRequired，始终是 editableFields 的子集）。审批设置中"拒绝时退回到"可选发起人、上一步、任一已完成步骤（由审批人选择）、终止审批或指定步骤；不是终止时可选"重新提交后"从第一步重新审批或直接回到退回人。只有发起人、上一步、终止且未指定 resubmit 时写成旧的字符串写法，其余写成对象 `{to, resubmit}`。另可设置 dedupe、selfApprove、allowDelegate；默认值不写入 DSL。流程图节点显示并行分支及汇合方式、"逐级"标记、抄送项数与可填字段数。

### 12.3.8 组织与人员管理界面（M3，ADR-070、075、076、078、079）

- **岗位与职级（`/admin/positions`）**：列出岗位名称、编码、职级（"N 级"）、在任人数与状态，职级高的在前；可新建、编辑、归档（归档后不能再分配，现有任职不受影响，默认隐藏）。编码只用字母、数字、下划线、短横线，审批"按岗位"指定审批人时使用。
- **用户管理**：列表"岗位"列显示主岗位与职级，兼任时显示"+N"。编辑时可添加多个岗位（可选所在部门），单选唯一主岗位，职级取主岗位；岗位有变化才调用 `platform.user.set_positions`。直属上级下方显示汇报线（逐级向上，最多 8 层，遇循环停止）。停用员工返回 `handoverSuggested` 时询问是否交接，"去交接"跳到 `/admin/handover?from=<id>`。在职的非服务账号有"审批委托"操作：在侧边抽屉中为该员工新建、查看、撤销委托和转交现有待办（与个人设置的委托界面相同，调用时带 `userId`，平台管理员权限）。
- **部门管理**：增加"负责人""分管领导"两列；编辑时可设置分管领导（`supervisorId`，清空提交 null）。
- **离职交接（`/admin/handover`）**：选离职员工（可搜到已停用的人）与接收人（在职且不能是本人）；交接内容为负责的记录、待办审批、记录分享（默认勾选）与应用角色（默认不勾），应用范围为全部或指定。必须先"预览"（`platform.handover.preview`）：按应用列出记录、待办、分享与需手工调整的条数及合计，并用警告框列出流程或角色中写死该员工的位置；改了条件需重新预览。确认后后台执行，进度页每 2 秒刷新（`platform.handover.get`），结果分"失败（附原因，已转移的不重复处理）""需人工处理（写死的引用、未能转交的待办）""已完成（记录 已转/总数、待办、分享、角色）"三组；下方为交接记录列表。交接失败时读取其后台任务（`platform.job.get`）：任务已失败或已取消时显示"重试"，调用 `platform.job.retry` 重新执行原交接（已完成的应用跳过）；任务仍在排队或执行（队列自动重试中）时只提示"系统正在自动重试"；读不到任务时显示"重新发起"，带上离职员工回到发起表单。
- **身份源（LDAP）**：不再手写 JSON，分"目录连接""属性映射（唯一标识、用户名、邮箱、姓名、直属上级、职务、停用标记、部门负责人；留空用默认）""组织同步（开关、部门来源 OU / 属性 / 组及组过滤器、同步人员过滤器、直属上级取自目录属性或主部门负责人、员工离职时自动交接给直属上级或只通知管理员、同步时间、每页条数、只同步某部门及下级、职务与岗位对照）"三块。职务与岗位对照是两列的可增删表格（目录中的职务 → 岗位编码），写入 `config.positionMap`，空行忽略，没有行时删除该键（同步不改岗位，ADR-079）。保存时保留表单之外的配置项（如账号关联规则），关闭同步时提交 `sync: null`。
- **身份源（企业微信 / 钉钉 / 飞书，ADR-083、084、085）**：类型选择企业微信、钉钉或飞书时不再编辑 JSON，使用结构化表单：应用凭据（企业 ID / AppKey / App ID、AgentId、飞书站点与员工标识字段）、应用 Secret 与（企业微信）通讯录 Secret（分开填写，编辑时留空表示不修改）、可复制的回调地址 `<站点>/auth/im/<ID>/callback`（新建时保存后显示）与可信域名提示、扫码登录与客户端内自动登录开关、账号关联、工作通知开关与推送类别、组织同步（直属上级来源、离职交接、同步时间与范围），以及 "先用测试账号验证再开放给全员" 的提示。
- **身份源（OIDC：企业微信 / 钉钉，旧配置）**：配置仍为 JSON，其下增加"组织同步"：开关、通讯录来源（企业微信 / 钉钉）、企业 ID（仅企业微信，必填）、直属上级取自（通讯录中的直属上级 / 主部门负责人，`managerFrom`）、员工离职时（自动交接给直属上级 / 只通知管理员，`handoverTo`）、同步时间、只同步某部门及下级；关闭时提交 `sync: null`（原来没有同步配置时不提交）。
- **个人设置 → 审批委托（`/me/delegate`）**：说明委托用途与"委托不传递"；新建委托选受托人（不能是自己）、期间（结束晚于开始）、适用应用（全部或指定）、原因；受托人同期也有委托时预先警告，保存后显示后端返回的提示。列表按生效中、未开始、已结束排序；未结束的可撤销（已交出的待办不收回），生效中的可把现有待办一并转给受托人（显示转交数与未能转交的项）。

### 12.3.9 打印、透视表、甘特图与树形列表（ADR-087、ADR-088）

- **打印入口**：manifest 的 `printTemplates`（对象可读且满足模板 `roles` 的模板：`{id, title, object, mode, paper, orientation}`）中有当前对象的模板、且 `/api/capabilities` 含 `<obj>.print` 时，详情页页头显示 "打印"，列表页选中行工具栏显示 "打印"（选中的记录，`record` 模式每条一页、`list` 模式排在一起）。
- **打印对话框**：选择模板（只有一个时直接使用）→ 调用 `<obj>.print` 取 HTML → 在 `<iframe sandbox="allow-same-origin allow-modals" srcdoc>` 中预览（不允许脚本；纸张与方向显示在标题旁）；"打印" 调用 iframe 的 `print()`，由浏览器的打印对话框输出（可另存为 PDF）。批量打印按 50 条一批顺序请求并合并（显示进度）；合并后的 HTML 超过 5 MB 时停止并提示减少选择。跳过的记录（无权限或已删除）提示 "N 条记录无法打印"。"下载 PDF" 调用 `format: pdf`，成功后经 `<app>.file.get` 下载；服务未配置或不可用时显示后端返回的提示，按钮不再可用。
- **透视表**（`pivot` 视图与部件）：两级行分组时行表头合并显示，列为列分组的取值，单元格为指标（多个指标时每列分组下并排）；合计行 / 合计列按 `totals`；数值右对齐、按字段格式显示；列太多时提示未显示的列数；"导出 CSV" 导出当前所见表格（含合计）。
- **甘特图**：左侧任务表（标题、开始、结束、进度），右侧时间轴按 `scale`（日 / 周 / 月，可切换）显示条形与进度，今天以竖线标出，依赖以连线显示；有 `groupBy` 时按分组折叠。条形可拖动（整体平移）或拖右端（改结束日期），松开后保存，失败时回滚并提示原因；无写权限时只读。点击条形打开详情。
- **树形列表**：按 `parentField` 逐层展开（首次展开 `expandDepth` 层，其余按需读取并显示加载状态），每行显示 `titleField` 与 `columns`；每层超过 200 条时显示 "加载更多"；点击标题打开详情。
- **仪表盘多来源部件**：按 `join` 把各来源对齐为一行，`computed` 列按 `format` 显示（`percent` 显示百分数，超过 100% 标红）；任一来源的对象对当前用户不可读时该部件不出现在 manifest 中。
- 移动端（12.6）：`pivot`、`gantt` 视图显示 "请在电脑上查看" 与 "打开桌面版"；`tree` 为逐层进入的列表（点一项进入其下级）；打印不在移动端提供。

### 12.3.10 工作日历与服务时限（M5，ADR-090、091）

- **工作日历**（控制台 "平台管理 · 工作日历"，`/admin/calendars`，导航按 `platform.calendar.create` 显示）：左侧日历列表（内置日历带 "内置" 标记），右侧为所选日历的工作日、每日工作时间、时区与特殊日期数，以及按年的 12 个月历：休息日灰色、放假红色、调休上班蓝色，悬停显示说明。点击某天设置 "按工作日规则 / 放假 / 上班（调休）" 与说明（`set_days`）；"导入节假日" 粘贴 CSV（可勾选 "先清空该年"）；"新建日历" 与 "修改设置" 填写标识、名称、工作日（周一到周日多选）、每日工作时间（`09:00-12:00, 13:00-18:00`，格式错误时就地提示）与时区（默认跟随服务器）。全天候日历只显示 "不需要设置"。
- **服务时限区块**：manifest 中对象有 `sla` 且 `/api/capabilities` 含 `<app>.sla.get` 时，记录详情在页头下方显示 "服务时限" 卡片：每个时限一行，标题、状态标签（计时中蓝色、剩余不足 1 小时或目标的 20% 时橙色、已超时红色、按时完成绿色、已暂停灰色）、"剩余 X 小时 Y 分" / "已超时 X 小时" / "完成于 …"、运行中的 "截止 YYYY-MM-DD HH:mm"、暂停时 "暂停期间不计时"，卡片底部注明 "按工作时间计算"。记录版本变化时与每分钟重新读取。列表中的写回字段（截止时间、状态）可筛选；状态字段按 manifest 给出的颜色显示为徽标（桌面端表格与移动端卡片）。移动端记录详情在字段区之前显示同样内容的 "服务时限" 卡片。
- 工作日函数不在前端求值（serverOnly，第 5.15.2 节）：含它们的表单规则与条件在前端跳过，以保存时服务端结果为准；公式字段在保存后显示服务端计算值。

## 12.4 确认页

- 路由 `/confirm/:id`，也以对话框形式嵌入（HTTP 428 时）。
- 通过 `platform.confirmation.view` 加载冻结的参数和预览；通过 `platform.confirmation.decide` 确认或拒绝。两者**只在界面暴露**（`Expose.MCP = false`，第 10.12 节），非界面通道在 registry 第 ① 步即视为能力不存在（第 10.6.1 节）；只有浏览器会话用户 = 冻结的 `user_id` 时可以调用，否则 403（第 10.6.3 节）。
- MCP 客户端通过 `platform.confirmation.get`（`confirmation_get`）取结果，与本页无关。
- 页面内容：能力中文名、所属应用、发起方（客户端名称；个人助理任务——`ChannelAgent`——发起的显示 "助理"，平台界面直接调用显示 "平台界面"，ADR-217）、风险标签、**影响摘要**（预览的第一段，例如 "本次发布：新增 1 个字段、修改 1 个表单，不影响已有数据。"）、参数表（业务名称 + 按字段类型格式化的值，ADR-217：标题取输入 Schema 的 `title`（后端从能力目录给出），没有时取应用清单中对象字段的标题；`<app>.<对象>.*` 能力按应用清单的字段类型显示——选项标签、金额（带币种）、日期、人员姓名、关联记录标题、是 / 否，更新与流转的 `id` 显示为本对象记录的标题；清单取不到时按纯文本；行版本 `row_version` 归入技术详情；没有面向用户的参数时不显示。桌面确认页 `/confirm/:id` 与对话内确认卡共用 `ConfirmView` + `useConfirmParamRows`；**通用参数**（ADR-263）——没有应用清单字段可用时（平台能力、`<app>.role.*` 等非对象能力），按参数名识别常见参数：`userId`/`subjectId`（主体类型为用户时）显示姓名，`subjectType` 显示 "用户 / 用户组 / 部门"，`departmentId`/`scopeDepartmentId`（及主体为部门时的 `subjectId`）显示部门名称，`app` 显示应用名，`role` 显示角色名称（应用角色取 `<app>.role.list`，平台角色取固定中文名），布尔显示 是 / 否，并给出中文标题（"人员"、"授予对象" 等）；识别不了的仍按纯文本。**不显示英文键名与内部编号**（ADR-373）：标题按 "输入 Schema `title` → 对象字段标题 → 本能力专用（`confirmParam.cap.<能力>.<参数>`）→ `id` / `key` 按能力所属对象命名（`confirmParam.resource.<对象>`，如 `platform.group.delete` 的 `id` 显示 "用户组"）→ 常见参数名（`confirmParam.title.<参数>`）→ 输入 Schema 说明的开头（≤ 12 字）" 依次取；值仍是查不到名称的系统编号（UUID）时这一行移入 "技术详情"；密码、密钥类参数只显示 "（已填写，不显示）"。守卫：Go 测试 `TestKnownConfirmCapsFixtureInSync` 从能力目录生成 "助理可调用的平台写能力及参数" 清单（`web/apps/console/src/confirm/knownConfirmCaps.json`），前端 `confirmParamGuard.test.ts` 逐个检查中英文确认卡都有业务名称。**技能步骤确认**（`platform.skill.step.confirm`）读 "我的技能" 把 `skill` 换成技能名称（查不到时 "你的个人技能"，不露出 `personal-…`）、`step` 换成 "第 6 步：交付报告"，并给出一句话说明 "技能「xx」执行到第 6 步，需要你确认后继续。"——对话内确认卡用它作提示行，确认页没有预览时用它作摘要；其他确认卡的提示行改为通用的 "助理要执行下面的操作，需要你确认"（不再一律说 "要修改数据"）。格式化逻辑在 `@zeokeel/renderer` 的 `confirmParams` / `confirmSkillStep`，**控制台与移动端共用**）、过期倒计时；预览空行之后的部分（例如迁移计划说明、SQL）与内部参数（输入 Schema 中 `"x-zeokeel-internal": true`，例如 `contentHash`；没有 Schema 时按名称识别哈希与幂等键）放在默认折叠的 "技术详情" 中（ADR-040）。拆分在 `@zeokeel/api-client` 的 `toConfirmationView` 中完成（`summary`、`details`、`internalParams`），console 与移动端共用。
- 发布前展示的迁移计划（构建工作室发布页、AI 提议卡片；设计器页不再有页内发布对话框，发布统一经顶部条进入发布页）同样先显示 `summary` 与风险，迁移步骤与计划说明折叠在 "技术详情" 中；资源种类按中文名显示（对象、表单、视图……）。
- 能力 `Risk = critical`（`Reauth = true`，第 10.1.2 节）且 `auth_time` 不在 5 分钟内时，先显示重新认证步骤（第 9.2.4 节）；`high` 及以下不要求重新认证。
- `decide` 返回 `conflict`（重复点击、其他标签页已处理、已过期）时，页面刷新为该确认的当前状态，不再显示操作按钮。
- 页面不渲染调用方提供的任何文字；参数中的字符串值按纯文本显示。

### 12.4.1 OAuth 授权页

- 路由 `/consent/:id`（不在后端 `/oauth/*` 前缀下）。授权决定通过 `platform.consent.decide`（仅界面，第 10.12 节）提交。
- 页面内容按第 9.3.6 节：客户端名称（`client_name`）、`client_id` 的域名、redirect_uri 的主机名、申请的 scope 与资源（端点）；只有 localhost 回调地址的客户端显示警告。与确认页相同，不渲染客户端提供的任何说明文字与富文本（`client_name` 按纯文本显示）。

## 12.5 DSL 编辑器（构建工作室 · 高级）

- Monaco Editor + monaco-yaml；补全和校验使用 `<app>.dsl.schema` 返回的各 kind 的 JSON Schema。
- 编辑的是**草稿**；保存调用 `<app>.dsl.draft.save`，校验调用 `draft.validate`（错误标注到行号）。
- "发布" 按钮：v2 起统一跳转到 "发布到正式版" 页（`/studio/:app/publish`，第 6.20.7 节）：先调用 `draft.plan`，展示差异、迁移计划（步骤、风险、影响、需要的确认）与测试状态，用户确认后调用 `dsl.publish`。
- 保存草稿后（`valid = true`）测试环境自动同步，编辑器状态栏显示 "测试版同步中 / 已同步 / 受阻"（轮询 `<app>.testenv.get`）。
- 迁移进度页：轮询 `migration.get`，显示阶段、步骤、回填进度、错误；提供续跑和中止。
- 编辑器加载与回写基于每个资源的原始 YAML 文本（`dsl_version.sources`，第 6.17 节），保留注释和键顺序。
- 可视化建模（P1）：对象、字段、关系的表单式编辑，结果写回 YAML（保留注释和顺序）。

## 12.6 移动端 H5（P1）

- `apps/mobile`，antd-mobile 5；共享 `renderer`、`api-client`、`cel`。
- 站点路径前缀 `/m/`：构建产物输出到 `internal/web/dist/m`（随桌面端一起 `embed`；桌面端构建会清空 `dist`，移动端在其后构建）。桌面端与移动端必须一起构建：`cmake --build build --target web-build`、`zeokeel` 目标（等待 web 产物）、`go test ./internal/web`（`TestEmbeddedBuildComplete`）与镜像构建在只有其中一端的产物时失败（ADR-045、ADR-449）；两端都未构建（只有占位文件，开发与单元测试）时允许，此时 `/m/*` 运行时返回 503 "移动端前端未构建"。`/m`、`/m/*` 的非资源路径回退到 `m/index.html`；`/m/assets/*` 带内容哈希，永久缓存（immutable）；`/m/confirm/:id` 与 `/confirm/:id` 一样不缓存。
- 路由（相对 `/m`）：`/`（我的应用）、`/todo`（待我处理：顶部 "助理在等你" 与 "待你确认" 两组来自 `platform.me.pending`（ADR-246），其下待办与审批，`?app=`、`?tab=`；列表来自 `platform.todo.list`，与工作台同一数据，外部待办在新窗口打开，ADR-092）、`/notifications`（底部 "通知" 标签的徽标与页内未读数取 `platform.notification.count`，"全部已读" 只在当前类别有未读时显示）、`/me`（另含个人设置入口：审批委托 `/me/delegate`（有 `platform.delegate.set` 时；列表、新建（搜索选人、期间、原因，适用全部应用）、撤销）、通知设置 `/me/notification-settings`（每类通知的邮件、IM 开关，切换即保存）、修改密码 `/me/password`（有本地密码时，`POST /auth/password`），ADR-120 / ADR-121）、`/login`、`/confirm/:id`、`/assistant`（底部标签 "助理"，个人助理可用时显示并排在第一位；页面为移动端 AI 工作台首页：问候、输入入口、"可以让我做"、最近对话，ADR-224）与 `/assistant/new`、`/assistant/c/:id`（对话页，第 21.3.7 节，ADR-208）；v2 起应用页面为 `/a/:app` 起（测试版 `/t/:app` 起）的应用、视图、对象、新建、详情、编辑路由，子路径与 12.2 的应用站点相同；审批详情为 `/a/:app/approvals/:id`。`/m/apps/:app/*` 重定向到 `/m/a/:app/*`。
- 主题（ADR-127）：移动端全局注入与桌面同源的 antd-mobile 主题变量（`@zeokeel/ui` 的 `mobileThemeText`：`--adm-color-primary` 等取自设计 token），登录按钮、底部标签栏等使用平台主色 `#3358D4`，不出现 antd-mobile 默认蓝；状态标签与桌面端同用 `StatusTag`。明暗（ADR-147）：跟随个人偏好 `theme`（`light` 缺省 / `dark` / `system` 跟随 `prefers-color-scheme`），暗色时 `--zk-*` 与 `--adm-*` 取 `darkTokens`、声明 `color-scheme`，`<html>` 带 `data-zk-scheme` 与 antd-mobile 的 `data-prefers-color-scheme`；样式表的底色一律走变量。antd-mobile 里写死颜色的组件改走令牌：`NoticeBar` 的默认 / info / alert / success / error 用状态色板（default / blue / orange / green / red）的 fg / bg / border（`@zeokeel/ui` 的 `mobileComponentText`，ADR-376），深色下不再是浅色块；守卫测试检查 antd-mobile 每个写死颜色的变体与源码用到的每种颜色都已覆盖。应用站点的 branding 主色在暗色下向白色提亮到与卡片底色 ≥ 4.5:1。登录页与公开表单页不读偏好，固定浅色。"我的" 页的 "外观" 可选择浅色 / 深色 / 跟随系统（`platform.ui.preferences.set` 的 `theme`，与控制台偏好页同一键）；"沉浸玻璃" 开关默认关闭，开启后显示 "背景" 与 "减少透明度"（见 12.10.7，ADR-439、553）。
- 图示与状态（ADR-146）：错误、空状态、站点状态页（找不到应用、无权限、尚未发布等）一律用 `@zeokeel/ui` 的 `EmptyState`（与桌面端同一套线稿插画；错误为 `ErrorView` → `EmptyState illustration="error"`，弹层内用区块级），不使用 antd-mobile 的 `ErrorBlock` / `Empty` / `Result`（mobile `sourceGuards.test.ts` 静态检查）。
- "我的应用" 列表每项左侧为应用图标（`AppIcon`：Logo，或 branding 图标 / 名称首字 + 品牌色底块，与桌面工作台一致），下方一行应用描述（ADR-145）。"我的" 页（ADR-145）：顶部头像卡片（姓名首字头像、姓名、账号、主部门与职务在前的部门、平台角色标签），其下依次为待提交、个人设置、通用（外观、打开桌面版），退出登录在最下方（单独一组，居中的危险色文字）。
- 应用页面使用该应用的 `branding`（标题、Logo、主色；`navLayout` 在移动端一律为底部标签栏：首页、待办、我的，以及 Navigation 的前两项），测试版显示与桌面端相同的 "测试版" 标识（12.12.3）。
- 确认链接：`confirmUrl` 是站点根路径 `/confirm/{id}`；移动设备（按 User-Agent 判断，含企业微信、钉钉、飞书、微信内置浏览器）访问时后端 302 到 `/m/confirm/{id}`（保留查询串，响应带 `Vary: User-Agent`）；未构建移动端时仍用桌面端确认页。
- 支持：待办与审批、对象列表（卡片式）、详情、表单、通知。详情页显示当前用户可执行的动作按钮（ADR-050，规则同桌面端，参数表单与确认使用 antd-mobile 弹层）；表单中的级联选择同桌面端（ADR-051）。组成明细（ADR-060）在移动端为卡片列表：每张卡片显示行号、明细标题字段与前几个有值字段，有错误时标红并显示错误数；点击卡片在底部弹层中编辑该行（与表单相同的控件），弹层中可删除（需确认）、复制；底部 "添加一行" 与合计。编辑时按已保存的单据求值 `editableWhen`（为假时明细只读），选择关联记录后按 `x-zeokeel-lookup` 预填，均与桌面端一致（服务端仍以自身判定为准）。审批详情（桌面端）中，记录摘要的明细（`record.<关系名>` 数组，第 11.5.2 节）以表格显示 "<关系标题>（共 N 行）"，字段按 manifest 中的显示名。移动端列表不提供多选与批量动作。仪表盘、DSL 编辑不在移动端提供。看板视图在移动端为按分组字段分段的卡片列表（每段带记录数、独立分页）；有计数能力时整板没有记录显示整体空状态（"还没有<对象>"，有搜索或筛选时为 "没有符合条件的记录"），空分组默认折叠、标题只显示 "0 条"，展开后为一行简洁占位 "暂无"（ADR-145）。详情页底栏（ADR-145）：可编辑时 "编辑" 为主按钮；不可编辑时第一个可用的状态流转为主按钮（直接执行，需要填写时弹出对话框）；其余流转、动作与记录操作收进次要按钮（一项时显示该项名称，多项时为 "更多操作"），主按钮在右侧。详情页（ADR-115～118）：底部 "更多" 面板除流转与动作外，按能力列出 "更换负责人"（底部弹层选人）、"打印"（有打印模板与 `<obj>.print` 时：弹层中选样式、预览，"打印" 与 "下载 PDF"）与 "删除"（确认后回到列表）；单据转换按桌面端规则（12.3.4）：有 `lines` 时在底部弹层中列出可转明细与本次数量，提交后提示 "已生成<目标对象>" 并打开新单据。详情区块包含附件（逐个显示名称与大小，图片可预览，其余下载）与评论（列表、一层回复、@ 提及同事、作者或应用管理员可删除），视图未声明评论区块时追加在末尾（与桌面端相同）。有 `<app>.search` 时应用首页顶部有检索框，检索页 `/a/:app/search?q=` 列出结果（对象、标题、命中摘要），点击打开记录。记录共享（`share`）与 "问数据" 不在移动端提供（共享是权限管理，留在桌面端；问数据见第 14.10 节）。审批详情的审批链、退回、审批人填写字段与委托提示与桌面端一致（12.3.7，共用 `approvalFlow` 模型）：审批链用竖向步骤条，每个节点下逐行列出分支 / 级别与审批人；退回在底部弹层中单选目标节点；待办页签增加"抄送我的"与"我委托的"（行说明带"由 李四 代审"）。转交、加签与挂起提示、指定审批人同桌面端（ADR-110）：处理按钮下方"转交 / 加签"，在底部弹层中搜索选人（`platform.org.search`）、填写说明；挂起时显示提示条，应用管理员另有"指定审批人"。
- 设备能力（ADR-098）：站点页面（`/m/*`、`/a/*`、`/t/*`、`/p/*`）的 `Permissions-Policy` 开放摄像头与定位（第 16.2 节）。表单控件 `scan`、`location`、`camera`（第 5.5.3 节 `x-zeokeel-ui`）只用浏览器原生 API（`BarcodeDetector`、`geolocation`、`<input accept="image/*" capture="environment">` 与 canvas），不引入第三方解码库；iOS 等不支持 `BarcodeDetector` 的浏览器提示 "当前浏览器不支持扫码，请手工输入"。摄像头不可用时扫码弹层提供 "拍照识别"。
- 离线草稿与待提交（ADR-098）：表单值每 2 秒（防抖）保存到本机 IndexedDB `zeokeel-drafts`（键 `用户/环境/应用/对象/记录 ID 或 new`），打开表单时提示 "恢复上次未提交的内容"，提交成功后删除。离线或连接失败时新建提交进入本机队列（生成 `idempotency_key`，离线拍的照片以 Blob 暂存，总量 ≤ 50 MB，超出时提示），表单顶部显示离线提示；恢复联网或应用回到前台时按入队顺序自动提交并提示结果；校验失败的条目留在 "我的 · 待提交" 中显示原因，可打开表单修改后提交或删除。编辑已有记录不进离线队列（避免与他人修改冲突），只保存草稿。登出时清空本人的草稿与队列。Service Worker 应用外壳缓存不在范围内（离线时不能重新打开页面）。
- 嵌入企业微信 / 钉钉 / 飞书工作台（ADR-083）：在客户端内打开登录页（桌面端或移动端）时，User-Agent 含 `GET /auth/idps` 给出的 `uaHint`（`wxwork`、`dingtalk`、`lark`）且该 IdP 开启了 `inAppLogin`，自动跳转 `inAppUrl`（带 `returnTo`）完成免登；sessionStorage 记下已尝试（键 `zeokeel.imAutoLogin`），同一标签页只自动跳转一次，登录页带 `?error=` 时不跳转，避免免登失败时循环。登录页另显示 "企业微信 / 钉钉 / 飞书扫码登录"（移动端为 "xx 登录"）按钮（`qrLogin` 开启时），失败原因按 `?error=` 显示业务提示（第 9.2.5 节）。工作台应用的首页地址可直接配置为站点地址（如 `<public_url>/m/`），未登录时经登录页自动免登。不加载厂商 JSAPI。

## 12.7 国际化与可访问性

- 界面文案全部来自 `packages/i18n`；DSL 中的显示名使用 `metadata.titles` / `title`（字段为 `x-zeokeel-titles` / `title`）：`packages/renderer` 的 `localizeManifest` 在 manifest 读取后按当前界面语言把应用、对象、字段、视图、表单、动作的 `title` 换成对应语言的显示名（规则见第 5.3.1 节，缺省回落 `title`），桌面端与移动端共用；切换语言后立即生效，不重新请求 manifest（ADR-052）。枚举项、流转与导航项的显示名暂只有一种语言。
- 日期、数字、金额按用户 locale 格式化；时间按用户时区显示。日期时间统一由 `@zeokeel/ui` 的 `datetime.ts`（`formatDateTime` / `formatDate` / `formatRelative`、`useDateTimeFormat`、`TimeText`）输出，控制台、应用站点、移动端共用（ADR-126）：绝对时间为年月日两位数 + 24 小时制、精确到分钟（"2026/12/01 16:05"），运行日志（平台任务、流程运行、审计、入站日志、测试版同步记录）带秒；相对时间只用于动态流（通知、待办、审批中心、助手历史），一周以内显示 "5分钟前"、"昨天"、"3小时后"，更早显示绝对时间，悬停显示绝对时间；空值显示 "—"。业务代码不自建 `Intl.DateTimeFormat` / `toLocaleString`（静态检查 `designGuards.test.ts`）。
- 金额（ADR-128）：`money` 字段显示带币种符号（`Intl.NumberFormat` 的 `currency` 样式、窄符号，如 "¥1,234.50"、"$1,200.00"），币种取字段 `x-zeokeel-ui.currency`（ISO 4217，第 5.5.3 节），缺省人民币 CNY；表格、详情、透视表、仪表盘指标与 `format: money` 的计算列一致。CSV 导出为原值。仪表盘指标卡的空值：没有匹配记录时计数与合计是计算结果 0（显示 "0" / "¥0.00"），平均、最小、最大无法计算时显示 "—" 并在卡内注明 "暂无数据"；数值使用等宽数字。
- 可访问性：遵循 WCAG 2.2 AA 的对比度和键盘可操作性；所有交互元素有可访问名称。

## 12.8 MCP Apps（P2，M5）

- 扩展 `io.modelcontextprotocol/ui`（状态 Stable）。应用端点在 `server/discover` 的 `capabilities.extensions` 中声明；只有客户端在本次请求 `_meta` 的 `clientCapabilities.extensions` 中声明了 `io.modelcontextprotocol/ui` 时，工具定义才带 UI 引用，否则按普通工具返回文本与结构化结果。
- UI 资源：URI 为 `ui://<app>/<资源名>`，MIME 类型 `text/html;profile=mcp-app`，通过 `resources/read` 提供；工具在 `_meta.ui.resourceUri` 中引用对应的 `ui://` 资源。资源内容由同一套渲染器（`packages/renderer`）构建为独立 HTML，在客户端的沙箱 iframe 中显示表单或审批卡片。
- 提供 UI 资源的能力：`create`、`update`、流转、`<app>.approval.decide`——**仅当**该能力在当前应用 MCP 阶段与 10.6.2 下**不需要**人工确认时。需要确认的能力不提供 UI 资源（否则会出现 "卡片提交后再打开确认页" 的二次操作）。
- iframe 中的提交由宿主代发 `tools/call`，服务端无法区分它和模型发起的调用：**不算**人工确认（第 10.6.1 节），照常经过 scope、权限、确认闸门、审计。
- UI 资源中不嵌入记录数据和令牌；数据通过宿主转发的工具调用获取。
- 实现（最小范围）：`packages/renderer/src/mcpapp` 由 `vite.mcpapp.config.ts` 打包为单个 IIFE 脚本与样式，输出到被忽略的 `internal/web/mcpapp/`（与 `dist` 分开，`.keep` 占位；生成物不入库，未构建时不提供 MCP Apps，`server/discover` 不声明扩展）。`resources/read` 返回的 HTML 内联脚本与样式（宿主沙箱 iframe 不加载站点资源），页面配置 `{app, tool, capability, title, kind: form|approval, inputSchema}` 以 JSON 放在 `<script type="application/json" id="zeokeel-mcp-app">` 中（只有能力元数据）。页面经 postMessage JSON-RPC 与宿主通信（`ui/initialize` → `ui/notifications/initialized`；接收 `ui/notifications/tool-input` / `tool-result`；提交为 `tools/call`；`ui/notifications/size-changed`）：`form` 按 `inputSchema` 渲染表单（初值为宿主转发的工具参数，隐藏 `idempotency_key`，每次提交生成新的幂等键），`approval` 为 "同意 / 驳回 + 意见" 卡片（`taskId` 取自工具参数），两者都显示工具结果。语言与明暗主题取自 `hostContext.locale` / `theme`。

## 12.9 保存的视图（P1）

用户在表格视图上保存的个人筛选、排序、列设置。表 `app_<key>_sys.saved_view`（第 4.6 节索引到本节）：

```sql
CREATE TABLE app_<key>_sys.saved_view (
  id            uuid PRIMARY KEY,                 -- UUIDv7
  user_id       uuid NOT NULL,                    -- 不建外键（应用 owner 对平台表没有任何表权限，第 4.2.2 节）
  object_id     text NOT NULL,                    -- 对象稳定 ID（obj_…）
  base_view_id  text,                             -- 所基于的 View 稳定 ID（viw_…）；为空表示对象默认列表
  name          text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64),
  spec          jsonb NOT NULL,                   -- {filter, sort, columns, pageSize}，见下
  is_default    boolean NOT NULL DEFAULT false,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, object_id, name)
);
CREATE UNIQUE INDEX ux_saved_view_default ON app_<key>_sys.saved_view (user_id, object_id) WHERE is_default;
ALTER TABLE app_<key>_sys.saved_view ENABLE ROW LEVEL SECURITY;
ALTER TABLE app_<key>_sys.saved_view FORCE ROW LEVEL SECURITY;
CREATE POLICY p_saved_view_own ON app_<key>_sys.saved_view FOR ALL TO zeokeel_app_<key>_rw
  USING (user_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid)
  WITH CHECK (user_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON app_<key>_sys.saved_view TO zeokeel_app_<key>_rw;
```

- `spec` 中的字段一律用**稳定 ID**（`fld_…`）引用，字段改名后视图仍然有效：`filter` 结构同第 7.2.1 节（`field` 为稳定 ID），`sort` 为 `[{field, desc}]`，`columns` 为 `[{field, width?}]`，`pageSize` ≤ 200。`spec` 序列化后必须 ≤ 16 KB。例外：系统列（第 5.5 节：`id`、`created_at`、`owner_id` 等）没有稳定 ID，保留原名；跨对象过滤的 `<ref 字段>.<目标对象字段>` 只把 ref 字段部分转换为稳定 ID（`fld_….<目标字段名>`），目标对象字段保留 api_name。
- 每个用户在每个对象上最多 50 个保存的视图。
- 读取：随 `<app>.ui.manifest` 返回当前用户的保存的视图（12.3.1）。引用的字段已删除或当前用户不可读时，加载时忽略该项并在界面提示 "部分条件已失效"；执行查询时 `filter` 照常经过查询编译器的字段读规则校验（第 8.8 节），保存的视图不扩大任何权限。manifest 中的每一项结构为 `{id, object, baseView, name, spec, isDefault, updatedAt}`：`object` 为对象 api_name，`baseView` 为所基于的 View 的 api_name（对象默认列表时为 `null`），`spec` 同上（字段为稳定 ID），`updatedAt` 为 RFC 3339 时间。界面打开表格时，应用当前用户在该对象、该 View（或对象默认列表）上 `isDefault = true` 的视图；保存的视图的 `filter` 与 View 的默认过滤用 `and` 合并。
- 写入：`<app>.view.save`（新建或按 `id` 覆盖，输入 `{id?, object, baseView?, name, spec, isDefault?}`）、`<app>.view.delete`（输入 `{id}`）。`view.save` 输入中的 `object`、`baseView` 为 api_name（后端转换为稳定 ID 存入 `object_id`、`base_view_id`），输出 `{id}`。`isDefault = true` 时，后端在同一事务中先把该用户在该对象上原有的默认视图置为 `false`（`ux_saved_view_default` 按 `(user_id, object_id)` 唯一，不区分 `base_view_id`），再写入本行。两者 Tier 为 hidden、只在界面暴露（第 10.4.2 节、第 10.12 节），只能操作本人的行（RLS 兜底）。
- 写入的约束：`name` 1–64 字符，同一用户同一对象内唯一（重名返回 `validation_failed`）；每个用户每个对象 ≤ 50 个（超出返回 `conflict`）；`isDefault: true` 在同一事务中取消该用户该对象原来的默认视图；按 `id` 覆盖时省略 `isDefault` 表示保持原值，不能改变所属对象。输出 `{id}`。写入与应用审计、幂等同一事务（`zeokeel_app_<key>_rw`），并发送 `NOTIFY zeokeel_events, '{"type":"cache_invalidate","cache":"ui_manifest","key":"<app>:<用户 ID>"}'`（第 4.3 节），使该用户的 manifest 缓存失效。
- manifest 中每项的结构：`{id, object（对象 api_name）, baseView（View api_name 或 null）, name, spec（字段为稳定 ID）, isDefault, updatedAt}`；所属对象已删除或当前用户不可读的项不返回。
- 平台不提供删除用户的能力（用户只会被停用，第 9 章），停用用户的保存的视图保留不清理，重新启用后仍可使用；应用删除时随 `app_<key>_sys` 一起删除。

## 12.10 设计系统（v3 清晰；ADR-553）

目标：控制台与应用站点看起来是一个**克制、清晰、专业**的企业产品：浅色为主、留白充足、一屏只有一个主操作、信息层级靠字号与字重而不是颜色和边框。v1 试用暴露的问题（黑色大顶栏、页面缺少层次、空状态无引导）由本节规范统一解决。

实现位置：`web/packages/ui/src/theme/tokens.ts` 是**唯一**的 token 来源，导出 `antdTheme(tokens, branding?)`（antd 6 `ConfigProvider` 的 `theme`）与 CSS 变量（`--zk-*`，供非 antd 元素使用）。业务代码**禁止**写死颜色、字号、间距数值（Biome 规则与评审检查 `#[0-9a-f]{3,6}`、`px` 字面量只出现在 `theme/` 中）。

### 12.10.1 色彩

| token | 值 | 用途 |
|---|---|---|
| `colorPrimary` | `#3358D4` | 主操作、选中态、链接；应用站点可由 `branding.primaryColor` 覆盖（仅此一项） |
| `colorPrimaryHover` / `colorPrimaryActive` | `#2848B8` / `#213C9E`（暗色 `#94ABFF` / `#6B86E8`） | 主按钮与链接的悬停 / 按下态；branding 主色按同方向派生（浅色压暗、深色提亮） |
| `colorSuccess` | `#1A7F4B` | 成功、已通过、已完成 |
| `colorWarning` | `#A15C07` | 警告、待处理（原 `#B25E09` 在页面背景上对比度不足 4.5:1，见第 19 章） |
| `colorError` | `#C8322F` | 错误、驳回、删除类操作 |
| `colorErrorHover` | `#A92724`（暗色 `#FF9E9A`） | 危险操作悬停态 |
| `colorInfo` | `#3358D4` | 提示 |
| `colorEnvTest` | `#D97706`（背景 `#FFF7E6`；作文字时用 `colorEnvTestText` `#B45309`） | **测试版**专用标识色（站点顶部色带、"测试版" 徽标、控制台中的测试版入口）；其他场景禁止使用 |
| `colorBgLayout` | `#F5F6F8` | 页面背景 |
| `colorBgContainer` | `#FFFFFF` | 卡片、表格、顶栏 |
| `colorBgSider` | `#FAFBFC` | 侧边栏 |
| `colorBorder` / `colorSplit` | `#E3E5EA` / `#EDEFF2` | 边框 / 分割线 |
| `colorText` / `Secondary` / `Tertiary` / `Disabled` | `#1D2129` / `#4E5669` / `#697184` / `#828A99` | 正文 / 次要 / 辅助说明 / 禁用（原 `#C2C7D0` 在禁用控件底色上只有 1.51:1，见 ADR-042） |
| `colorFocusRing` | 同 `colorPrimary`；主色与页面背景对比度 < 3:1 时为 `colorText` | 键盘焦点环（按钮、链接、芯片、菜单的 `outline`；输入框为焦点色边框 + 1px 外描边），与背景 ≥ 3:1（ADR-042） |
| `colorScrim` | 浅色 `rgba(15, 17, 21, 0.48)` / 暗色 `rgba(0, 0, 0, 0.58)` | 模态遮罩 |

- 规则：顶栏与侧边栏一律浅色（`colorBgContainer` / `colorBgSider`），**禁止**深色大面积色块；彩色只用于状态与主操作。一个视图中主色实心按钮最多一个。
- 状态色映射（`StatusTag`）：DSL 枚举值可在字段的 `x-zeokeel-ui.colors` 中指定 `default | blue | green | orange | red | purple`（不允许任意色值）；未指定时按状态机位置自动分配：`initial` 为 default，终态（没有以它为显式起点的流转；`from: ["*"]` 通配不计入）中名称含 `won|done|approved|closed|completed` 为 green、`lost|rejected|cancelled` 为 red，其余为 blue。
- `branding.primaryColor`：站点以它替换 `colorPrimary`（antd 由此派生 1–10 色阶）；与白色对比度 < 3:1 时主色按钮文字改为 `colorText`，并在构建工作室外观页提示。
- 状态的语义色调（ADR-125）：平台界面（非 DSL 枚举）的状态标签一律用 `StatusTag` 的 `tone`：`success` 成功 / 已完成 / 已上线 / 已连接（green）、`processing` 进行中 / 一般标记（blue）、`warning` 警告 / 待处理 / 未保存（orange）、`error` 失败 / 驳回 / 已撤销 / 高风险（red）、`neutral` 中性 / 已停用 / 已取消（default）、`accent` 强调（委托、部门范围、关联，purple）；共用映射如风险等级 `RISK_TONE`、审批状态 `APPROVAL_STATUS_TONE` 在 `@zeokeel/ui` 中定义，桌面端与移动端一致。禁止 antd / antd-mobile 带 `color` 的 `Tag`（静态检查 `designGuards.test.ts`；部署环境标识用平台设置的环境色，例外）。
- 克制配色（ADR-352）：颜色 token `fillActive`（浅 `#E8EBF0` / 暗 `#2C313D`）用于导航与列表的选中态（中性灰底 + 正文色，不用主色浅底）；`StatusTag` 的 `tone` 为 success / processing / neutral 时为安静样式（中性底 + 语义色圆点，`data-variant="quiet"`），warning / error / accent 仍为彩色底；DSL 枚举配色不变。数量徽标底色与白字对比 < 4.5:1 时用深红 `#C8322F`。
- 暗色主题（ADR-129）：`tokens.ts` 另有 `darkTokens`（只替换颜色与状态色），文字 / 背景组合同样 ≥ 4.5:1（主色提亮为 `#7B96F7`，主色按钮上用深色文字）；antd 使用 `darkAlgorithm`，`--zk-*` 与 `--zk-status-*` 变量换为暗色值并声明 `color-scheme`。个人偏好 `theme`：`light`（缺省）/ `dark` / `system`（跟随 `prefers-color-scheme`；登录页不读个人偏好，登录后经前端路由进入页面时立即读取并生效，不需刷新：`ThemedRoot` 在路由之外，经 `routerPath(router)` 订阅路径变化，ADR-480），作用于控制台、桌面应用站点与移动端（站点 branding 主色在暗色下与卡片底色对比度不足 4.5:1 时向白色提亮；移动端见 12.6，ADR-147）；登录页仍为浅色。

### 12.10.2 字体

- 字体栈（不打包字体文件）：`-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif`；等宽：`"SFMono-Regular", Consolas, "Liberation Mono", "Noto Sans Mono CJK SC", monospace`（DSL 编辑器、能力 ID、代码片段）。
- 字号与行高（px）：12/20（辅助说明、表格次要信息）、13/20（表头、密集文本与文件预览页签）、**14/22（正文基准）**、16/24（卡片标题、表单分组、分区标题）、20/28（次级标题与图标）、24/32（页面标题、KPI 数值）、30/38（AI 问候、空状态与向导的大标题，每页至多一处）。页面标题用 24/32，不再用 20/28；表头用 13/20。
- 字重：400 正文、500 强调与表头、600 标题；不使用 700 以上。数字列使用 `font-variant-numeric: tabular-nums` 并右对齐。

### 12.10.3 间距、尺寸、圆角、阴影、动效

| 类别 | 取值 |
|---|---|
| 间距刻度（4 的倍数） | 4、8、12、16、20、24、32、40、48、64 |
| 页面内边距 | 桌面 24；窄屏（< 768）16 |
| 卡片内边距 / 卡片间距 | 20 / 16 |
| 表单 | 标签在上；字段纵向间距 16；分组间距 32；单列最大宽度 720，双列在 ≥ 1200 时启用 |
| 控件高度 | 默认 36，紧凑 32（`density: compact`），大 40（向导主操作） |
| 控件宽度（筛选 / 输入，ADR-480） | `tokens.control.width`：sm 140（状态、级别、类型等短选项下拉）、md 200（普通下拉、数字与时长输入、应用 / 能力选择）、lg 240（搜索框、人员 / 部门选择）；窄屏由 `maxWidth: '100%'` 或工具栏换行兜底。页面不写其他像素宽度（守卫 `apps/console/src/tokenGuards.test.ts`）；间距属性取刻度外的值时贴近最近一档 |
| 侧边栏 | 没有顶栏（ADR-424）；侧边栏宽 260，品牌区高 56，右侧 1px `colorSplit`；< 900 时为抽屉 |
| 内容最大宽度 | 列表与看板不限；详情、表单、设置页 1200；工作台 1280 居中 |
| 圆角 | 4（标签、徽标、内联代码、快捷键）、8（按钮、输入框、选择框、芯片、导航项）、12（卡片、表格容器、对话框内分区、AI 输入框、首页卡片）、16（对话框、抽屉、下拉 / 气泡 / 日期面板、向导面板）；`full`（9999px）只用于头像、状态点和圆形图标按钮；文字按钮禁止使用 999px 胶囊（认证页品牌场景例外，见 12.11.1） |
| 阴影 | 只用三级：`sm`（悬浮提示 / 聚焦小元素）、`md`（下拉、气泡、抽屉）、`lg`（对话框、抽屉）；平铺卡片不加阴影，hover 只改边框 / 底色，不位移；认证页品牌场景可用自身阴影 |
| 动效 | 150 ms（悬停、展开）、240 ms（抽屉、对话框），`ease-out`；遵守 `prefers-reduced-motion` 时关闭非必要动效 |

### 12.10.4 组件规范（`packages/ui/src/components`）

| 组件 | 规范 |
|---|---|
| `PageHeader` | 标题（24/32，600）+ 可选说明（14，次要色）+ 右侧操作区（主操作在最右）；面包屑只在三级以上页面出现。所有页面的标题都用它放在卡片之外，不写在卡片头里；一屏最多一个主色按钮（顶栏 "新建应用" 为次要样式，见 12.11.1）；新建按钮写全名 "新建<对象>"（新建用户、新建应用），对应对话框标题相同（ADR-137）。应用站点列表页头只有 "新建<对象>" 一个按钮，导入、导出、最近删除收进次要按钮 "更多"；空状态的操作不与页头主按钮重复（列表 / 看板空状态不再放 "新建"，管理页空状态的新建为文字链接，ADR-140） |
| `EmptyState` | 两档（ADR-131）：**整页级**（`default` / `large`）为插图（线条风格 SVG，内置 7 种）+ 一句话说明 + 一个主操作；**区块级**（`inline`，旧写法 `compact` 同）为一行小图标 + 一句话 + 可选操作（高约 48），用于卡片内区块、关联表、详情页分区。**每个列表、待办、应用列表都必须有空状态**，不允许只显示 "暂无数据"；antd 组件未自定义空状态时（`ConfigProvider.renderEmpty`）显示区块级空状态；不直接使用 antd / antd-mobile 的 `Empty` |
| `QueryState` / `queryEmpty` | 数据外壳（ADR-130）：加载、错误、空、内容只显示一种；出错且没有已加载的数据时只显示 `ErrorState`（不同时显示 "还没有…·新建…"）；表格的 `emptyText` 用 `queryEmpty(query, empty)` |
| `StatusTag` | 见 12.10.1 状态色映射与语义色调；颜色经 `--zk-status-<色>-fg / bg` 变量取值（暗色主题替换） |
| `TimeText` | 日期时间文字（`<time>`，相对时间悬停显示绝对时间），规则见 12.7 |
| `EnvBadge` / `EnvBanner` | 测试版徽标与站点顶部 4px 色带 + 提示条（12.12.3） |
| `AppTile` / `AppCard` | 应用图标块（Logo 或 `icon` + 主色底；没有设置主色时按应用名稳定生成底色，ADR-289）、名称、描述一行、状态（构建中 / 测试版有未发布变更 / 已上线）、"打开" 与 "构建" 两个入口 |
| `TemplateCard` | 截图位（16:10，无截图时显示该分类插图）、标题、一句话摘要、范围计数（对象 / 角色 / 审批 / 报表）、分类标签 |
| `StepWizard` | 横向步骤条（≥ 1024）/ 纵向（窄屏）；每步一个主操作 "下一步"，"上一步" 为次要按钮；步骤状态可回看。窄屏（< 1024）步骤条与附加操作（"稍后继续"、"放弃此应用"）上下排列，附加操作在上方右对齐、可换行，面板内边距 24（< 768 时 16），页脚按钮可换行；布局由样式类 `.zk-wizard-*` 负责（ADR-480） |
| `ChangeList` | AI 提议与草稿变更清单：按 数据模型 / 权限 / 流程 / 界面 / 设置 分组，每项含资源类型图标、显示名、变更类型（新增 / 修改 / 删除）、复选框、"查看差异"（Monaco DiffEditor）；依赖项自动勾选并提示（第 14.3.3 节） |
| `QuestionCard` | AI 追问：问题 + 选项（单选 / 多选芯片）+ "其他（自填）"；提交后折叠为摘要 |
| `KpiCard`、`ChartCard` | 仪表盘部件外框；标题 14/500，数值 24/600 |
| `DataTable` 约定 | 表头 13/20、500、次要文字色、`colorBgSider` 底色；行高 44（紧凑 36）；首列为记录标题且可点击（行内操作不再重复 "打开"，应用站点列表只有能编辑时才有操作列 "编辑"，ADR-480）；操作列在最右，最多 2 个可见按钮，其余收入 "更多"；数字右对齐。管理列表的行内操作统一用 `RowActions`：默认外露 1 个（最多 2 个）高频操作，以文字链接显示；其余收进 "⋯"（"更多操作"）菜单；删除、停用、撤销等危险操作不在行内外露，放在菜单末尾（红字、与普通项之间有分隔线），执行前二次确认；当前不可用的操作不在行内显示灰块，在菜单中置灰并在名称下方说明原因（ADR-135）。窄屏（< 768）表格单元格不折行、表格横向滚动（ADR-139） |
| 确认与危险操作 | 删除、清空、重置、丢弃使用 `Modal.confirm` + `colorError` 按钮，文案写明后果（"将删除测试版中的全部 1,284 条记录，正式版不受影响"）。页面里需要二次确认的按钮一律用 `ConfirmButton`（ADR-472）：`danger` 时为对话框 + 红色确认按钮，否则为气泡确认（`Popconfirm`）；确认按钮文字缺省与操作同名（"删除"、"下线"），不用笼统的 "确定"；`confirm.description` 写后果。表格行内的确认仍由 `RowActions` 的 `confirm` 负责 |
| `Toolbar` | 列表上方的筛选与操作栏（ADR-472）：搜索框、筛选下拉、视图切换在左（`children`），针对整张列表的操作（导出、批量操作）在右（`actions`，主操作在最后）；窄屏各自换行；与下方表格的间距为卡片间距 16。管理列表不再各自用 `Space` + `marginBottom` 拼 |
| `SectionTitle` | 卡片、对话框、抽屉、详情内的分区小标题（ADR-480）：16/600、正文色，与 `Section` 标题、卡片标题同级，下边距 8（`inline` 与标签、按钮同行时无外边距）；页面里不再用 `Typography.Title` 作小标题（守卫 `apps/console/src/pageHeaderGuards.test.ts`）。整块带边框的分区仍用 `Section` |
| `LinkButton` | 按钮样式的站内链接（ADR-472）：渲染为一个带 `href` 的 `<a class="ant-btn">`，单击单页导航、可在新标签页打开。替代 `<Link tabIndex={-1}><Button/></Link>`（链接里套按钮，键盘与读屏重复）；页头操作区里的跳转（"通知设置"、"返回版本列表"）也用它，不用文字链接 |

**按钮与操作区（ADR-472）**：规格此前只规定了页头与行内操作，以下按 antd 与常见后台惯例补齐，桌面端与移动端一致。

- **位置与顺序**：页头（`PageHeader.actions`）、列表工具栏（`Toolbar.actions`）、卡片头（`extra`）、对话框与抽屉底部的操作一律右对齐；从左到右为 次要操作 → 危险操作 → 主操作，主操作在最右；对话框的 "取消" 在确认按钮左边（antd 默认）。表单页的提交按钮在表单末尾左对齐（标签在上的单列表单，与字段左边对齐），"取消" 在其右侧。
- **类型**：每个操作区至多一个主色按钮（`type="primary"`），一屏至多一个（12.10.1）；危险操作用 `danger`（默认样式，红字红框），不与 `primary` 叠加，除非是确认对话框本身的确认按钮；文字链接（`type="link"`、`<Link>`）只用于句中、表格行内（`RowActions`）与区块内的 "查看全部"，页头与工具栏不放文字链接，跳转用 `LinkButton`。
- **二次确认**：见上表 "确认与危险操作"；页面里一律用 `ConfirmButton`，不手写 `Popconfirm` 包 `Button`（守卫 `apps/console/src/buttonGuards.test.ts`）。
- **文案**：按钮以动词开头；同类操作同名——表单与设置的提交为 "保存"（`common.save`），新建类对话框的确认为 "创建"（`common.create`），只显示结果的对话框（如密钥只显示一次）为 "完成"（`common.done`），取消为 "取消"（`common.cancel`）；带 `onOk` 的对话框必须给 `okText`，不出现笼统的 "确定"。
- **图标**：按钮图标只用 `@ant-design/icons` 的 Outlined 线性图标；Filled 实心图标只用于结果与状态的大图标（成功、失败、警告）。页头的 "新建<对象>" 不带图标，区块内的 "添加<子项>" 可带 `PlusOutlined`。
- **列表布局（ADR-480）**：列表页只有一种布局——`PageHeader` 在卡片外；筛选工具栏（`Toolbar`）、分类页签（`Tabs`）、批量操作条与表格 / 列表放在页头下方的**同一张卡片**里（管理列表、应用站点列表、通知、待办、审批中心一致）。窄屏（< 768）站点列表工具栏的 "高级筛选"、"列设置" 只显示图标（按钮名不变），与视图选择留在同一行。
- **确认对话框文字**：`modal.confirm` / `Modal.confirm` 都给 `okText`（与操作同名），守卫同 `buttonGuards.test.ts`（ADR-480）。
- **间距 token**：页面样式里间距、字号、字重、圆角取刻度内的值时用 `tokens`（`tokens.space[n]`、`tokens.font.size.*`、`tokens.font.weight.*`、`tokens.radius.*`），不写数字字面量（守卫 `apps/console/src/tokenGuards.test.ts`，覆盖控制台与移动端）。

### 12.10.5 文案

- 面向终端用户（应用站点）不出现：DSL、能力、迁移、快照、schema、MCP 等术语；按钮以动词开头（"提交审批"、"新建商机"）。
- 面向构建者（控制台）用业务语言优先、术语可在 "高级" 中出现：用 "数据模型、字段、角色、流程、页面、发布" 而不是 "Object、Role、Workflow、View、publish"。
- 内部标识不直接展示（ADR-132）：资源程序名、稳定 ID（`fld_…`）、内部任务类型、内置客户端 ID、SQL 报错原文。字段稳定 ID 只在 "高级" 折叠区；内置客户端显示名称（`web-console` → "平台控制台"）；站点的视图 / 对象不存在不拼接其名称；模板说明只写显示名。库中已有的旧格式通知（标题含内部任务名、正文含 SQLSTATE 等）由 `@zeokeel/ui` 的 `notificationText` 在展示层换成业务化文本。
- 错误提示写清 "发生了什么 + 怎么办"，例如 "测试版未更新：草稿中视图 '商机看板' 引用了不存在的字段 stage。请让 AI 修复，或在页面与导航中修改"。

### 12.10.6 实现约束

- 列表类能力的输出一律是对象（`{items, …}`，第 10.13 节），前端从 `@zeokeel/schema-types` 生成的类型取值，禁止假设能力直接返回数组（v1 试用中工作台的 `n.filter is not a function` 即此类错误）；每个页面的数据加载放在 react-query 中并有错误边界（错误时显示 `EmptyState` 的错误变体 `ErrorState`；可重试的错误才有 "重试"，见下条）。
- **查询缓存键**（ADR-219）：同一个 `QueryClient`（console 应用含其使用的 `@zeokeel/renderer` 等包；移动端独立）里，**同一 `queryKey` 只对应一种缓存形状**——各处 `queryFn` 的原始返回必须一致（数组与 `{items}`、整包与单个字段、`useInfiniteQuery` 的 `{pages}` 与普通查询都不得混用），展示差异用 `select`；`setQueryData` 写入的也必须是同一形状。约定：① 被多处使用的查询，把键与 `queryFn` 收敛到一个共享工厂（返回 `queryOptions(...)` 或封装成 hook，如 `shared/apps.ts` 的 `appsQuery` / `useApps`、`builder/api.ts` 的 `testEnvEffectsQuery`），键常量与工厂同处定义，调用方只覆盖 `enabled`、`select` 等；② 同一前缀下用字面量作判别符时，不得与在同一位置放参数的键同长（如 `['capabilities', 'titles']` 与 `['capabilities', app]`：应用键恰为 `titles` 即撞），判别符另起一位或改用不同长度；③ 守护测试 `apps/console/src/queryKeys.test.ts` 扫描两个应用的全部查询定义与 `setQueryData`，键规范成签名（字面量与常量保留、参数记作 `*`），多处共用的签名必须已核对登记，同签名不得混用 infinite 与普通查询，判别符相撞须有理由登记。v2 试用中侧栏的 `o.some is not a function`（`['platform.app.list']` 一处缓存数组、另两处缓存 `{items}`）即此类错误。
- **错误显示统一归类**（ADR-041）：所有错误显示（`ErrorState`、移动端 `ErrorView`、操作失败提示 `useAction` / `Toast`）都经过 `@zeokeel/api-client` 的 `describeError`（文案由 `@zeokeel/ui` 的 `errorText` / `ErrorState` 输出），不各自取 `error.message`：
  - **平台缺陷**——`internal`；`not_found` 且 `details.reason = capability_not_found`（界面调用的能力 ID 由代码给出，不存在即缺陷，第 10.5.1 节）；`retryable = false` 的 `unavailable`——统一显示 "平台内部错误，已记录，编号 `<ref>`"（`error.defect`），`ref` 取 `traceId`，没有时取响应头 `X-Request-Id`（每个 `/api/*` 响应都带，与访问日志、调用日志是同一个编号，ADR-467）；不显示原始消息（可能含能力 ID 等内部细节）。`ErrorState` 有编号时在文案后提供 "复制编号"（`error.copyRef`）；`capability_not_found` 的 `details.appLoadError`（应用定义加载失败的原因，字符串）由 `describeError` 返回为 `cause`，`ErrorState` 放在默认收起的 "技术详情"（`error.technicalDetails`）里——`@zeokeel/ui` 不知道当前用户是否平台管理员，原因不含密钥，折叠显示供管理员排查（ADR-467）。操作失败不提供 "重试"；**加载失败**（`ErrorState`）若是瞬时故障（网络不可达、5xx、429，`isTransientError`）提供 "重试"（ADR-130）。
  - 其他错误显示后端 `message`（及 `hint`）；只有 `retryable = true`（含网络不可达）时才提供 "重试"。非 `ApiError` 的前端异常显示其消息并保留 "重试"。
  - 查询自动重试（ADR-130）：所有 `QueryClient` 的 `retry` 为 `@zeokeel/api-client` 的 `shouldRetryQuery`——只对网络错误与 5xx 重试，最多 2 次；4xx 立即显示错误态。
  - 能力 ID 不直接展示给用户：需要指称能力时用 `/api/capabilities` 的 `title`（确认页用后端给出的 `capabilityTitle`）。
- 构建工作室以测试版（`env: test`）调用应用能力（成员 `role.*` 等）前，先确认测试版能力分区已加载（`testenv.get` 的状态为 `ready` / `syncing` / `blocked`，第 6.20.3 节）；未创建、创建中或失败时显示 "测试版创建后即可邀请同事试用"，不发起调用。
- **错误边界**（ADR-260）：渲染异常不得白屏，也不得出现 React Router 默认的英文 "Unexpected Application Error"。控制台与移动端的根路由、外壳内每个页面路由（控制台外壳、AI 工作台外壳、应用站点外壳的子路由，外壳保留）都有 `ErrorBoundary`；关键区块（助理对话消息流、记录表单、列表）另有区块级边界，一块出错不影响页面其余部分。错误页为业务化文案："页面出了点问题" + "已记录，诊断编号 `ZK-…`"，操作 "重试"（重新渲染该路由 / 区块）、"返回"（上一页，无历史时回首页）、"复制诊断信息"（编号、时间、地址、错误名与消息、浏览器；不含页面数据）；前端模块下载失败（新版本发布后旧页面按需加载失败）改为 "页面已更新，请刷新" + "刷新"。诊断编号同时写入浏览器控制台（`console.error`），本版不上报服务端（无新增能力）。路由内的 404 / 403 仍由各自页面处理。
- 端到端冒烟测试遍历控制台与站点的全部固定路由，页面渲染无未捕获异常、无控制台错误、无 CSP 违规（第 17.3 节）。
- 可访问性沿用 12.7（WCAG 2.2 AA）：token 中的文字色与背景色组合均满足 4.5:1（`colorTextDisabled` 用于禁用态，WCAG 豁免，但仍要求与禁用底色及各背景 ≥ 3:1，看得清；`colorEnvTest` 只作色带与描边等图形，≥ 3:1）。另外（ADR-042）：
  - 每个页面恰好一个 `main` 地标（外壳的内容区，`id="main"`），页面第一个可聚焦元素是 "跳到主要内容"；嵌入外壳的组件不得再渲染 `main`（antd `Layout.Content` 即 `<main>`）。
  - 键盘焦点环用 `colorFocusRing`，与背景 ≥ 3:1。
  - 点击目标至少 32×32（句中的行内链接除外）；粗指针（触屏）上芯片、文字链接、图标按钮至少 44×44。
  - 模态对话框：`role="dialog"`、`aria-modal`、`aria-labelledby` 指向标题；打开时焦点在对话框内，Tab / Shift+Tab 不离开对话框，Esc 关闭，关闭后焦点回到触发元素；触发元素已被移除（确认后按钮消失、列表刷新）时，焦点回到它原来所在、仍在页面上的最近祖先区块（`@zeokeel/ui` 的 `installFocusFallback`，控制台启动时安装），不落到 `<body>`（否则下一次 Tab 跳到 "跳到主要内容"）（ADR-480）。
  - 登录页：用户名自动聚焦，键盘顺序 用户名 → 密码（及 "显示密码"）→ 登录。

### 12.10.7 液态玻璃、背景与透明度（可选沉浸外观；默认清晰实底；ADR-435～439、442、478、553）

参考来源：Apple WWDC25《Meet Liquid Glass》与 Human Interface Guidelines · Materials；华为 HarmonyOS 6 "沉浸光感"（HDS `systemMaterialEffect`：NONE / ADAPTIVE / IMMERSIVE）；荣耀 MagicOS 的流光与弹性动效。原则：**透镜为主、模糊为辅；玻璃只用于浮在内容之上的导航与控件层；内容层实底；不叠玻璃；静止时安静，交互时才"活起来"**。

**默认关闭（ADR-553）**：桌面、应用站点与移动端默认 `appearance.immersive=false`，界面为清晰实底、无环境光、无背景图，`<html data-zk-glass="off">`；只有本人在外观设置里开启 "沉浸玻璃" 后才启用本章的液态玻璃、环境光与背景图。旧偏好里选了非纯色背景（本人或全站默认）的视为已开启沉浸外观，保持原有玻璃体验；显式 `immersive: false` 时无论背景如何都强制实底。认证页（登录、确认、授权）是固定的品牌场景（12.11.1），仍保持液态玻璃，不随个人外观偏好变化，但同样受减少透明度、系统设置与性能降级约束。以下效果均指沉浸外观开启时的样式。

- **分层**（`packages/ui/src/theme/glass.ts`，宿主选择器 `GLASS_HOSTS` 是样式与运行时的单一来源）：
  - **导航 / 控件层 = Regular 玻璃**：侧栏、页面工具条（非 AI 页面）、对话输入框（`.zk-ai-composer`）、AI 页的模式切换（分段控件）、下拉 / 选择框 / 气泡 / 日期面板、对话框、抽屉、通知与全局提示、`GlassSurface`。按尺寸分三档 control < nav < overlay：尺寸越大材质越"厚"（模糊、透镜位移与阴影依次加强）。
  - **内容层 = 实底**：卡片 / 区块（`.zk-card`、`.zk-section`、`.ant-card`）、表格、列表、表单输入框、默认按钮、AI 首页的待办与下一步卡、对话正文（`.zk-ai-thread`）为 `bgContainer` 实底 + 1px 细线与极轻阴影（`--zk-glass-sheet-shadow`），没有背景滤镜；管理后台等页面的内容板（`.zk-shell-col`）为 sheet 层（浅色 96%、深色 94%，无滤镜）。
  - **禁止玻璃叠玻璃**：玻璃上的元素（菜单项、输入框、按钮）只用填充、透明度与次要文字色做成材质的一部分，不再有自己的背景滤镜；嵌套的卡片同样实底。
  - **着色只给主操作**：主按钮（`type="primary"`，危险按钮除外）为主色玻璃：`color-mix(主色 var(--zk-glass-tint), transparent)` + 顶部 6% 镜面 + 内高光 + 指针光；`--zk-glass-tint` = 让按钮文字在主色叠在纯白 / 纯黑 / 页面色 / 卡片色（再叠镜面）上都 ≥ 4.5:1 的最小值，下限 88%（`tintAlpha`）。其他按钮不着色。
  - **Regular 与 Clear 不混用**：默认全站 Regular。Clear 只在背景图模式（`data-zk-bg="image"`）下用于导航层：去掉顶部镜面，叠一层页面色暗化（`--zk-glass-clear-dim`，16% → 6%），不透明度仍按背景计算。
- **材质构造**：宿主 `isolation:isolate`、背景透明；玻璃面画在宿主的 `::before`（`z-index:-1`）：`backdrop-filter: var(--zk-glass-lens,) blur(…) saturate(…)` + 底色 `--zk-glass-fill` + 指针光 + 顶部镜面 + 1px 内高光；`::after` 是 1px 的边缘高光环（`conic-gradient(from var(--zk-glass-angle), …)` + 遮罩只留边：左上最亮、侧边弱、底部弱反光）。**外投影只在宿主上**（Chromium 会把带 `backdrop-filter` 元素的外阴影裁出硬边）。底色一律 `color-mix(in srgb, var(--zk-color-…) calc(var(--zk-glass-<层>) * var(--zk-glass-k)), transparent)`，层为 `shell / sheet / menu / panel / open`。
- **参数**（深浅分开调参）：模糊 control / nav / overlay = 浅色 4 / 7 / 9 px、深色 5 / 8 / 10 px；saturate 1.25（深色 1.2，附近彩色内容的溢光）；透镜（位移强度 / 位移带宽度）10/8、18/14、26/20 px，登录卡片 44/26；边缘高光环浅色白 98% / 40% / 70%，深色白 34% / 7% / 16%；指针光浅色白 55%、深色 4%。不透明度设计下限浅色 shell 56 / sheet 96 / menu 92 / panel 94、深色 50 / 94 / 80 / 90（%），每层实际值 = max(设计下限, 文字所需)：正文、次要、辅助说明、链接在 "玻璃底色叠在背景最深 / 最浅颜色上" 的合成色上 ≥ 4.5:1（`glassLevels`；shell / menu / panel 按 saturate 后的背景计算，sheet / open 没有滤镜按原背景计算）。有背景图时背景层组件按当前背景把结果写到 `<html>` 的 style 上。
- **边缘透镜**（`packages/ui/src/theme/glassRuntime.ts`）：按宿主的边框盒尺寸与圆角生成圆角矩形边缘位移图（`lensMapPixels`：中部不位移，越靠近边缘位移越大、朝内取样，圆角处沿对角方向；半分辨率 canvas → data URL），放进隐藏 `<svg>` 的 `<filter>`（`feImage` + `feDisplacementMap`，userSpaceOnUse），写到宿主的 `--zk-glass-lens: url(#zk-lens-<w>x<h>r<r>b<b>s<s>)`。`ResizeObserver` 跟随尺寸，同尺寸同参数共用一个滤镜（引用计数 + 最近最少使用淘汰，容量 32），面积 > 1.6M px² 的宿主不做透镜；新出现的宿主由 `MutationObserver` 发现（只在 immersive 档位运行）。只有 Chromium（`userAgentData.brands` 含 Chromium 且 `CSS.supports('backdrop-filter','url(#…)')`）开启，其余浏览器为轻模糊。
- **交互**：
  - 指针光：`pointermove`（鼠标 / 笔）在最近的宿主或主按钮上写 `--zk-glass-px / py`（rAF 节流），`--zk-glass-lit` 置 1，`::before` 的径向光跟随指针；边缘高光环的 `--zk-glass-angle` 转向指针方向（注册为 `<angle>`，0.7s spring 过渡），即"光沿边缘流动"。离开时光退去、高光回到左上。
  - 按压弹性：`pointerdown` 给按钮（链接按钮除外）与 `GlassSurface pressable` 加 `data-zk-press`：0.12s 缩到 0.965、`--zk-glass-press` 让光从触点扩散到整个元素；松手后按 `--zk-glass-spring`（`cubic-bezier(0.34,1.56,0.64,1)`，带过冲）回弹；按下至少保持 120ms。触摸时光从触点亮起、松手后退去。
  - 流光（荣耀）：`GlassSurface` 的 `aria-busy="true"` 时边缘高光环匀速绕一圈（1.8s）；主按钮 loading 时扫过一道流光。
  - 静止时保持安静：没有常驻动画（环境光呼吸除外，且只在 immersive）。
- **出现与消失 = 凝结 / 消散**，不靠整体淡入淡出：注册属性 `--zk-glass-k`（0–1）同时调节模糊、饱和、底色强度与高光环；antd 弹层外层（`.ant-dropdown`、`.ant-select-dropdown`、`.ant-picker-dropdown`、`.ant-popover`、`.ant-modal` 等）的进场动画替换为 `zk-glass-condense`（k 0→1，0.34s）+ `zk-glass-pop`（0.94→1，spring），离场为 `zk-glass-dissolve`（0.18s），外层 `opacity` 固定为 1（祖先 opacity < 1 会成为 backdrop root，玻璃在淡入期间看不到背后的内容）；只有宿主的子元素（文字内容）做 0.3s 渐显。`GlassSurface condense` 挂载时同样凝结。
- **自适应阴影与滚动边缘**：阴影透明度随 `--zk-glass-depth` 加深；页面滚动后 `<html data-zk-scrolled="true">`（内容在工具条下方）。非 AI 页面的页面工具条下沿用 18px 遮罩渐隐（scroll edge effect），对话页的消息滚动区上下 20px 用遮罩溶解，不硬切。
- **焦点光感**（鸿蒙）：窗口失焦或页面隐藏时 `<html data-zk-window="blur">`，所有玻璃边缘光降到 0.45 倍（玻璃"退后"）；宿主内有焦点时边缘光 1.2 倍；对话输入框与 `GlassSurface focusGlow` 聚焦时另加主题色光晕。
- **环境光（沉浸外观 + 纯色背景）**：`<html data-zk-glass="on">` 且没有背景图时，`<html>` 铺微渐变底色，`body::before`（fixed、z-index -1）铺四个低饱和光斑（蓝 / 紫 / 青 / 暖，28–30%）；immersive 档位光斑以 16s 周期在 0.72–1 倍间缓慢呼吸（只动 opacity / transform，合成层完成），颜色界限 `AMBIENT_BOUNDS` 不变，自动测试证明各层设计下限在环境光上仍让文字 ≥ 4.5:1。默认实底时 `data-zk-glass="off"`，不铺环境光。
- **性能分档**（`<html data-zk-glass-tier>`，`glassTier`）：`off` = 玻璃关闭（见降级）；`adaptive` = ≤ 4 个逻辑核、≤ 4 GB 内存（`navigator.deviceMemory`）、不能渲染透镜，或首屏 2.5s 后 40 帧探测平均帧间隔 > 22ms（本次会话记在 `sessionStorage['zeokeel.glass.slow']`）：轻模糊 + 高光 + 指针光，无透镜、无环境光呼吸；其余为 `immersive`（全部效果）。运行时由 `ZkThemeProvider` 与移动端 `MobileTheme` 安装（幂等），服务端渲染与测试环境下不做任何事。
- **降级与可访问性**：`<html data-zk-glass="on|off">`——默认 off；只有本人开启沉浸外观（认证页品牌场景除外）且没有 "减少透明度"、系统 `prefers-reduced-transparency`、浏览器不支持 `backdrop-filter`、不是低性能设备（≤ 2 核、≤ 2 GB 内存或省流量）时为 on。off 时玻璃规则全部不生效，外壳回到 chrome.css 的实色布局；CSS 另有 `@supports not` 与媒体查询兜底（各层 100%、模糊 0、主按钮实色）。`prefers-contrast: more`：各层实底，边缘高光环换成 60% 正文色描边，去掉镜面与指针光。`prefers-reduced-motion`：去掉按压缩放、流光与呼吸（全局规则另把动画与过渡缩到 0.01ms），指针光不再转动高光。
- **`GlassSurface`**（`@zeokeel/ui`）：`<GlassSurface as size lens pressable condense focusGlow>`，渲染 `.zk-glass[data-glass-size]`，透镜参数可用 `lens={{scale,bezel}}` 覆盖，底色可用内联 `--zk-glass-fill` 覆盖。只用于导航 / 控件层；不要给它或它的祖先做 opacity 动画。
- **外壳**：沉浸外观下的玻璃外壳样式随主题注入（`glassCss`，首屏）：`<html data-zk-bg="image">` 时背景层固定在最底层（`features/appearance/ShellBackdrop.tsx`，随外壳按需加载；纯色时不加载背景层）；宽 ≥ 900 时侧栏（玻璃，大面积元素：底色固定为侧栏色、不随背景明暗翻转，saturate 带出背后彩色内容的溢光）与内容板为四周留 10px 的浮动圆角板（圆角 22），< 900 时内容层铺满、侧栏为抽屉（抽屉是 overlay 玻璃）。默认实底时不加载背景层，外壳为平铺实色布局，内容板不加圆角与边距。
- **两类页面**：AI 首页与对话页（`data-full="true"`）不铺内容板，外壳透明、只叠很淡的页面色 `--zk-glass-open`（只让直接压在背景上的正文、次要文字、链接 ≥ 4.5:1，无模糊；纯色背景为 0）；输入框是玻璃，待办数字块、下一步卡与对话正文是实底内容卡。管理后台与业务应用的列表、表单、详情在 sheet 内容板上，卡片 / 区块实底。侧栏与敞开区域内辅助说明色改用次要文字色（`surfaceTexts`）。
- **背景**：纯色（默认；沉浸外观下显示环境光）/ 6 张内置矢量背景（柔光、远山、水波、晨雾、几何、纸感，浅深两版，`public/backgrounds/<id>-<light|dark>.svg`，独立文件按需加载，每张 ≤ 10 KB，低饱和）/ 自定义图片（服务端校验与缩放，见第 10.13 节 `platform.ui.background.*`、第 4.5.1 节 `ui_appearance`）。每张内置背景声明颜色界限，自动测试检查文件里的颜色都在界限内且各层上文字 ≥ 4.5:1、侧栏 ≤ 72%、敞开区域 ≤ 45%。自定义图片按服务端亮度统计计算（模糊 < 8px 按纯黑与纯白），"淡化" 0–80%、"模糊" 0–40px；图片明暗变化大时侧栏与内容层自动更不透明。
- **偏好**：`appearance = {background, blur, dim, reduceTransparency, immersive, customVersion}`（个人偏好，跨设备同步）；明暗仍为 `theme`。`immersive` 默认 false；旧偏好没有该键时，选了非纯色背景视为 true，显式 false 则强制纯色实底。管理员可设全站默认背景（`platform.ui.appearance.default.set`，随 `preferences.get` 的 `defaults.appearance` 返回），本人没选过背景时使用；管理员设了非纯色默认背景时，未显式关闭沉浸外观的成员以沉浸外观看到它。偏好到达前用 `localStorage['zeokeel.appearance']` 缓存的明暗与外观渲染，避免首屏闪烁；自定义图片缓存在 `zeokeel.appearance.image`。
- **入口**：个人设置 "外观"（`/me/appearance`：主题、界面效果 "沉浸玻璃" 开关（默认关闭）、开启后才显示背景卡片（带玻璃缩略图）、我的图片（上传、换一张、移除、模糊、淡化）、减少透明度、实时预览；平台管理员另有 "全站默认背景"）；个人菜单 "外观" 子菜单的浅色 / 深色 / 跟随系统下方有 "外观设置…"；`/me/preferences` 不再重复主题下拉，给一句说明与 "前往外观设置" 链接。
- **移动端**：同一偏好与运行时（分档、触点光、按压弹性）；默认实底，不铺环境光；开启沉浸外观后纯色时页面背后是环境光，有背景图时背景之上整屏叠页面底色（按文字对比度计算的遮罩），顶栏、底部标签栏为导航层玻璃（`--zk-glass-blur-nav`，标签栏顶部 1px 高光、阴影随滚动加深），弹层为浮层玻璃（`--zk-glass-blur-overlay`）；"我的 · 通用" 有 "沉浸玻璃" 开关，开启后显示 "背景" 与 "减少透明度"，"我的图片" 在电脑上上传。
- **首屏与预算**：玻璃材质与外壳样式位于随主题注入的 `glassCss`（约 21 KB，gzip 约 3.4 KB；`glass.test.ts` 检查原始体积 < 24 KB），运行时（glassRuntime）随 `@zeokeel/ui` 进入口，受首屏体积用例约束；有背景图时的背景层与外观页样式仍在按需加载的 `appearance.css`。AI 首页脚本总量上限不变（3,434,184 字节）。
- **共存**：应用站点的 `branding.primaryColor` 不受影响（主按钮着色用当前主色）；`bgContainer` / `bgLayout` 未改，PWA 的 theme-color 不变（第 12.14 节）。

## 12.11 控制台信息架构（v2）

### 12.11.1 外壳

- 产品显示名与标语（ADR-047、ADR-447、ADR-449）：品牌名、标语、图标与品牌提示的唯一来源是仓库根目录 `brands/<brand>/`（`brand.json` 的 `i18n` 文案；见 `brands/README.md`）；`@zeokeel/i18n` 的 `brandCopy` 把它们映射到 `app.title/tagline/subTagline`、登录页品牌区、`shell.product`、公开表单 `poweredBy` 与浏览器扩展提示。控制台的品牌名为 **ZeoKeel**（i18n `shell.product`；移动端 `app.title`），浏览器标签名为 "<页面> · ZeoKeel"，`index.html` 的初始标题同为 ZeoKeel（控制台与移动端）。主标语 "按你的流程长出来的系统"（`app.tagline`），副标语 "懂业务就够了。说清你想要什么，剩下的交给内置 AI。"（`app.subTagline`）。应用站点（`/a`、`/t`、`/m/a`）只用应用自己的 `branding`，不出现产品名与标语（12.12.4）。
- 登录页（`/login`）：左侧品牌区依次为产品名、主标语（大标题）、副标语与三条要点（贴合现有流程、测试版先试后发、私有化部署），只用平台文案，不暴露应用信息（12.12.1）；右侧登录表单。窄屏只显示表单区。移动端登录页标题为产品名，下方一行主标语。**液态玻璃登录场景**（`features/auth/auth.css`、`AuthScene.tsx`、`GlassCard.tsx`，确认页 / 授权页共用 `AuthPage`；该场景不随个人外观偏好关闭，仍受减少透明度、系统设置与性能降级约束，ADR-553）：整页微渐变底 + 缓慢漂移的环境光斑，卡片背后锚定两块品牌色块供玻璃透出；卡片是 `GlassSurface`（12.10.7，ADR-478）：轻模糊（8px，深色 9px）、强边缘透镜（位移 44px / 位移带 26px，Chromium）、沿边高光环、指针光，外沿底色 16%（深色 30%）、文字区再叠一层很薄的 vibrancy 填充使合成不透明度为 60%（深色 67%），卡片背后的色块透过中部清晰可见、只轻微发柔；背景光斑缓慢呼吸；主按钮为着色玻璃；颜色全部由 token 混合；动效为凝结进场、依次进场、聚焦光晕、按钮按压弹性、提交中边缘流光与进度条、失败抖动、成功时玻璃消散并上浮后约 360ms 跳转。`prefers-reduced-motion` 关闭全部位移与漂移并立即跳转；不支持 `backdrop-filter` 或 `data-zk-glass="off"` 时为实底。玻璃上的正文、次要文字、链接与错误提示对比度 ≥ 4.5:1（`authScene.test.ts` 校验）。登录页本身仍固定浅色（ADR-129/147/438），确认页与授权页跟随明暗。
- 外壳结构（ADR-424，第八轮取代 ADR-351 的 "侧栏 + 顶栏" 与两套外壳）：**全站只有一套外壳、一套左侧栏，没有顶部 header**。AI 对话、我的应用、模板库、新建向导、构建工作室、管理后台、个人设置与业务应用（`/a/*`、`/t/*`）都在这一外壳内（`shell/ShellFrame.tsx`；布局路由 `features/assistant/AiShell.tsx` 按需加载，业务应用由 `features/site/SiteShell.tsx` 套同一 `ShellFrame`）。**整高侧栏**（宽 260，`tokens.layout.siderWidth`，吸顶、底色随内容拉伸）自上而下：品牌区（平台 Logo 与站点名称、部署环境标识、"收起侧栏"，高 56）→ **全局搜索**（品牌下方，按 "/" 聚焦）：应用名、模板名由前端过滤 `platform.app.list` / `platform.template.list`；功能页（ADR-489）：当前用户可见的主导航、个人设置与管理后台导航项，按名称与入口说明包含匹配（名称命中在前），单独一组 "功能"，最多 5 条，管理后台与个人设置的项右侧标注所属，选中直接打开该页，回车时排在应用之后；输入 ≥ 2 个字时（防抖 300 毫秒）另调用 `platform.search` 检索记录，结果按应用分组（分组标题为应用名，每项为记录标题、对象名与命中片段，命中词高亮），选中进入记录详情；有应用未返回结果时末尾提示 "部分应用未返回结果"（第 13.2.4 节，ADR-094）；能用个人助理时另按标题搜本人对话（1 个字起，单独一组 "对话"，最多 5 条，排在应用之后；侧栏不再另有 "搜索对话"），末尾 "问助理：<输入>" → **中部**（随位置切换，见下）→ **底部**：头像与姓名（点开个人菜单）、有管理项时 "管理后台" 图标（进入第一个可见管理分组的第一项，在管理后台时高亮）、任务中心（能用个人助理时，第 21.3.10 节，ADR-353）、通知铃，后两者为图标加角标。通知铃的未读数与最近通知请求各限时 15 秒（`CallOptions.timeoutMs`），列表失败自动重试一次，仍失败时弹层显示 "通知加载失败"、原因与 "重试"，不再一直停在骨架屏（ADR-545）。个人菜单（ADR-351）：账户信息 · 设置（`/me`）· 技能与连接、用量（有权限时）· 外观（浅色 / 深色 / 跟随系统，改动即保存）· 安装到桌面（PWA，12.14）· 退出；`UserMenu` 的 `extraItems` / `onExtra` / `beforeLogout` 是外壳与功能追加菜单项的扩展点（业务应用追加本应用个人设置、切换应用、进入构建工作室 / 应用设置）。侧栏中部：**AI**（默认，第 21.3.3 节：新对话与搜索对话、两行功能图标、"应用（N）" 九宫格、对话列表、助理身份与设置）；**管理后台**（`/admin/*`：顶部 "← 返回 AI"，下面是管理分组导航）；**个人设置**（`/me/*`）与**构建工作室**（`/studio/:app`）同样顶部 "← 返回 AI"；**业务应用**（"← 返回 AI"、应用图标与名称、问数据 / 检索 / 待办图标、应用 Navigation，12.12.2）。不能用个人助理的用户在 AI 位置看到 "我的应用、待办、模板库" 主导航。对话页的内容区顶部有一条**页面工具条**（不是顶栏：只放 "本对话"，ADR-425；连接器图标在输入框下侧工具行，ADR-444）；侧栏收起或窄屏时，这条工具条左侧是 "展开侧栏"（带待处理角标）与 Logo，其他页面只在这时出现。导航选中态为中性灰底（`fillActive`）+ 正文色，行高 34（ADR-352）。宽度 < 900 时侧栏改为左侧抽屉，抽屉里同样有搜索、中部导航与底部（头像、管理后台、任务、通知）；触屏窄屏访问有手机版的平台页面时跳到 `/m`（12.12.5，ADR-354）。
- 部署环境标识（ADR-097）：平台设置了 `deployment.env_label` 时，左侧栏品牌区 Logo 右侧（侧栏收起或窄屏时在页面工具条 Logo 右侧）显示该标识，业务应用同一位置（ADR-424）（标签，颜色取 `deployment.env_color`，默认橙色；悬停提示 "当前环境：<标识>"），数据来自 `platform.deployment.info`，每次会话读取一次；未设置时不显示。它标识的是**部署**（开发 / 测试 / 正式），与应用的 "测试版" 徽标无关。
- 通知（ADR-093）：铃铛徽标为 `platform.notification.count` 的未读数，弹层列出最近 5 条与 "全部已读"，底部进入通知中心（`/me/notifications`）。通知中心按类别分页签（全部、审批、提及、自动化、系统、时限、助理在等你、助理任务，页签带未读数），每条通知**整行可点**（第八轮 r8notify，ADR-428）：有去处的整行是一个链接（标题、正文、时间都在里面，悬停整行高亮、键盘可聚焦），点开直达并自动标为已读，在顶栏弹层里点开同时关闭弹层；没有去处的未读通知整行点一下即标为已读（不跳转）；未读项另有 "标为已读" 按钮（只标记不打开）。移动端 `/m/notifications` 同样整行点开、自动已读：手机上有的页面直达（对话、确认、待我处理、应用记录 / 审批、工作区文件；只带任务、没有会话的助理链接打开助理首页，移动端没有任务详情页），只有电脑上有的页面（用量、令牌、管理端、定时任务）轻提示 "这条通知需要在电脑上打开处理，已标为已读"。去处规则（ADR-245）：应用链接 → 应用站点；平台页面链接 `{page}` → 对应页面（`assistant` → `/assistant/c/<会话>?task=<任务>`、`confirm` → `/confirm/<id>`、`todo`、`me_usage`、`me_tokens`、`admin_billing`（`?tab=`）、`admin_handover`、`admin_clients`（服务账号密钥到期）、`assistant_files`、`assistant_routines`（定时任务被管理员暂停，ADR-255）），与后端 IM 链接共用 `test/fixtures/notification_links.json`；没有链接的旧通知按类别推断（`agent_task` / `agent_waiting` → 助理，`approval` / `sla` → `/todo`，计费、令牌到期、工作区清理、离职交接等系统通知按标题），仍无法推断时不显示为链接。可只看未读、按当前类别 "全部已读"（`platform.notification.mark_all_read`）、加载更多；右上角 "通知设置" 进入 `/me/notification-settings`：类别 × 渠道（站内总是开启、邮件、IM 工作通知）的开关矩阵，改动即保存（`platform.notification.preferences.set`），未设置过的类别标注 "默认"。
- 导航入口（ADR-424 起没有 "工作台" 导航项）：**我的应用**（`/apps`，AI 侧栏 "应用（N）" 弹层底部 "全部应用"）、**新建应用**与**模板库**（弹层底部，分别要求 `app.create` 与权限集 `build`：平台管理员、应用构建者，ADR-229）；**管理后台**（底部入口，图标加文字 "管理"，ADR-487；进入后左侧栏为管理分组，ADR-421，七组，用户追加 3 定稿）：**成员与权限**（成员、部门、公司、岗位与职级、用户组、平台角色、离职交接）；**业务应用**；**登录方式**（`/admin/login-methods`：列出全部登录方式，每种都能开关——账号密码、飞书、钉钉、企业微信、单点登录（OIDC / OAuth）、LDAP（OIDC 与 LDAP 用结构化表单填写，不再手写 JSON；OIDC 保存后显示要在 IdP 登记的回调地址；两者都可粘贴内部 CA 证书、设置账号关联规则，ADR-550）；飞书 / 钉钉 / 企业微信一行展开即填应用凭据，下方 "这份凭据还用于" 是通讯录同步与消息通知两个开关，并显示员工连接器、企业机器人的使用情况，"更多设置" 打开消息类别、同步范围等完整设置；最后一种可用的登录方式不能关，ADR-423；关闭账号密码登录前至少要有一位设了本地密码的平台管理员，关闭后登录页保留 "平台管理员登录"，ADR-551）；**连接器与机器人**（连接器目录、外部服务、企业机器人；企业微信智能机器人与微信服务号的凭据在企业机器人的渠道设置里填写）；**开放接口**（第三方系统授权（原 OAuth 客户端，含服务账号密钥）、在其他 AI 工具中使用（原 MCP 访问限制）；"API 令牌" 预留分组位置，暂无平台级页面，个人 API 令牌仍在个人设置）；**AI 助理**（**模型与计费** `/admin/models`：一个入口三个页签——模型与用途 `/admin/models`、计费与用量 `/admin/models/billing`（概览、用量、预算与账户、价目）、部门用量 `/admin/models/usage`，按平台权限集显示页签，只有一个可见页签时不显示页签条，没有 `admin.ai` 时入口跳到第一个可见页签；助理设置、技能分发、运行环境、浏览器插件、员工定时任务）；**审计与系统**（审计查询、平台任务、平台设置、发送公告、工作日历、系统状态）。组内顺序按分组定义，不按各功能的 `order`。`auditor` 只读可见审计与系统下的审计、模型与计费下的计费与用量；分级管理员只看到其范围内的成员与权限、技能与模型与计费下的计费、部门用量；某分组只有一个可见项时侧栏直接显示该项名称。**侧栏平铺**（ADR-490）：顶部为 "概览"（`/admin`）与只有一个可见项的分组（直接显示该项），其后每个多项分组是不可折叠的分组标题，入口全部直接可见（带各自图标，与入口页同一映射），不再有折叠子菜单。旧地址全部保留为跳转（查询参数与锚点不变）：`/admin/idp`、`/admin/integrations/apps`、`/admin/enterprise-apps` → `/admin/login-methods`；`/admin/ai` → `/admin/models`；`/admin/billing` → `/admin/models/billing`；`/admin/usage` → `/admin/models/usage`。跳转页、模型页签逻辑与登录方式页都按需加载；随首屏加载的 `adminPaths.ts` 只放字符串常量（sourceGuards 检查）。分组只在 `shell/consoleNav.ts` 的 `ADMIN_SECTION_DEFS`（纯数据：`{section, label, items: 导航键[]}`）定义一处，统一外壳在"管理后台"模式下用 `adminNavSections(可见导航项)` 得到 `{section, label, items}` 渲染左侧栏，入口页 `/admin` 用同一份分组。入口页 `/admin` 顶部是**管理概览**（ADR-487）：关键数字（已上线应用 / 全部应用、今日 AI 用量、进行中的助理任务，各带 "查看"）与 "需要处理" 列表（就绪清单中待处理 / 需要注意的项、没有负责人的应用、运维检查的警告与错误、近 24 小时失败的平台任务；影响使用的排在前面，每行一个 "去处理" 直达对应页面；没有待办时显示 "一切正常"），下面是全部管理入口。每份数据只在有对应权限集（`admin.ai` / `admin.system` / `admin.apps`）时读取，读不到的部分不显示。导航图标统一为 `@ant-design/icons` 线框风格、每项一个语义图标（ADR-127）：个人设置各项（通知、安全、偏好、通知设置、授权、连接 AI 助手、外部连接、委托、API 令牌、保存的视图、我的任务）图标互不相同，侧栏与用户菜单共用同一映射；平台管理 "应用" 与 "我的应用" 图标不同。
- 进入构建工作室后，左侧栏中部替换为该应用的二级导航（12.11.3），顶部显示 "← 返回 AI"（ADR-424）。

### 12.11.2 首页（`/`）：工作台已取消，进入 AI 首页（ADR-440、441）

**第八轮起取消工作台**（ADR-440，取代 ADR-047 的工作台排版、ADR-203 的首页判定与 ADR-221 / 288 的 "原工作台"）：任何身份登录后与访问 `/` 都 `replace` 跳到 `/assistant`，即 AI 首页（新对话空状态，第 21.3.3.1 节）；旧地址 `/?view=workbench` 同样跳到 AI 首页，其余查询参数（如 `?ask=`）原样带上。原工作台的功能全部迁到 AI 首页：快速新建 → 输入框的 "构建应用" 模式；我的待办 → 待办大数字条；平台状态与 AI 配置提示 → 下一步建议；最近访问 → 最近；我的应用卡片墙 → 左侧栏 "应用（N）" 九宫格与 `/apps`。个人偏好 `defaultHome` 不再生效（保留键，不再读取）。`/apps`（全部应用）、`/todo`（待我处理）保留。

入口包只保留跳转（`features/workbench/HomePage.tsx` 与 `homeLogic.ts`），首页的界面全部在按需加载的 AI 工作台模块中（第 12.2 节）。

### 12.11.3 构建工作室（`/studio/:app`）

- 顶部条：应用图标与名称、状态（构建中 / 已上线 vN）、环境入口 "打开测试版 ↗"（`colorEnvTest` 描边按钮，打开 `/t/<key>/`）与 "打开正式版 ↗"（已上线时）、主操作 "发布到正式版"（草稿存在时可用，带变更数徽标）。顶部条不换行：宽度不足 900（如 AI 助手停靠后）时 "继续向导"、测试版与正式版入口收进 "⋯" 溢出菜单，不足 600 时同步状态也隐藏；"发布到正式版" 始终在同一行（ADR-139）。
- 二级导航分两组（ADR-555）：主组是 概览、AI 构建、测试版、发布与版本；其余 数据模型、流程与审批、页面与导航、角色与权限、设置、高级 收进默认折叠的 "手动编辑" 子菜单，当前位于这些页面时自动展开（用户可主动收起）。每项按 `/api/capabilities` 判定可见（例如数据模型需要 `{app}.dsl.get`），业务管理员只看到 "角色与成员" 与 "运行记录"（平铺），标题为 "应用设置"；直接输入地址进入不可见的页面时由路由守卫显示 "无权访问"（12.11.5）。运行记录（`/studio/:app/runs`，ADR-124）高亮 "流程与审批"。
- 概览页：应用描述；"下一步建议"（按状态生成：草稿有错误 → "修复 N 个问题"；测试版无数据 → "生成示例数据"；测试版已试用且有变更 → "发布到正式版"；已上线无成员 → "邀请使用者"）；草稿变更清单（`ChangeList`，按资源，带逐项 "撤销" = `<app>.dsl.draft.revert`）；测试版状态卡（`testenv.get`）；正式版版本与最近迁移。
- 概览页 "使用情况"（ADR-291，`platform.app.usage`）：已上线应用在草稿变更之下显示四个数字卡（活跃用户 7 / 30 天与较上周升降、待处理审批与超时数、近 30 天新增记录、助理调用与失败率）与近 30 天活跃人数迷你柱图，其下 "审批卡在哪"（最久未处理 5 条，点进审批详情）、"数据增长"（主要对象记录数与近 30 天新增）、"角色人数"（链接角色与成员页）、"最近错误"（业务化操作名、"系统问题 / 使用问题"、次数与最近时间，错误码折叠）。分区按调用者角色裁剪（业务管理员只有业务分区、开发者只有技术分区），返回中没有的分区不显示；未上线时显示 "上线后这里会显示使用情况"。业务管理员的应用设置首页（角色与成员页上方）显示同一区块。
- 所有设计器页（数据模型、流程、页面、角色）编辑的都是草稿，保存即触发测试版同步；页面右上角显示同步状态。

### 12.11.4 模板库（`/templates`）

- 左侧分类（全部、按部门的 8 个分类，第 14.8.1 节），顶部搜索与 "行业" 筛选；主区 `TemplateCard` 网格。
- 模板详情（`/templates/:name`）：截图轮播（截图位）、说明、"包含什么"（对象、角色、审批、流程、视图、报表清单，来自 `platform.template.get` 的 `scopeDetail`）、对象关系图预览（由 `sources` 在前端绘制）、主操作 "使用此模板"（→ `/new?template=<名>`）。


### 12.11.5 权限来源、路由守卫与角色成员页（ADR-229～232、236、238、239）

**统一权限来源。** 控制台与站点的入口、页面、按钮的可见性只读两处：`platform.me.permissions`（平台权限集 `abilities`、`billing`、`mcpAccess`、每个应用的 `apps[]` 摘要，第 8.11 节）与 `/api/capabilities`（能力级）。前端不得以平台角色名（`platform_admin`、`org_admin`、`auditor`、`app_creator`）或应用角色名（`admin` 等）判断可见性，也不得用 "能否调用 `role.list`" 推断 "是否应用管理员"；源码守卫 `web/scripts/check-role-literals.mjs`（`pnpm lint` 的一部分）拦截新增的角色名字面量（显示 "我的身份" 的文案映射除外，白名单列在脚本中）。`platform.me.permissions` 在会话内缓存，角色变化后下次加载生效。

**路由守卫。** 路由表中的每个受限页面声明 `requires`（与导航项同一结构：`ability`、`capability`、`appAbility`）；导航与路由共用同一判定函数。权限集加载中显示页面骨架；不满足时显示业务化的 "无权访问" 页：标题 "你没有权限访问这个页面"，说明这是什么页面、通常由谁使用（"这里是平台管理员管理用户与组织的地方"），并给出 "回到首页" 与 "需要权限？请联系平台管理员"（应用内页面为 "请联系该应用的负责人"）；**不挂载页面组件、不发出该页的管理类请求**。

**全局构建入口（ADR-229）。** 模板库、构建者工作台首页、新建应用向导只对权限集含 `build` 的用户（平台管理员、应用构建者）出现；某应用的负责人 / 开发者 / 业务管理员的全局界面与普通员工相同，只在自己的应用上多出 "构建工作室" 或 "应用设置" 入口。

**角色与成员页（`/studio/:app/roles`，ADR-230、231、239）。**

- 角色列表按 "内置角色"（负责人、开发者、业务管理员，每个带一句能力说明与红 / 橙色等级标记）与 "业务角色"（DSL 顺序）两组显示，说明取自 `role.list` 的 `summary`。
- 默认选中 DSL 标记 `default` 的业务角色；没有时**不选中任何角色**，右侧提示 "先在左侧选择要添加成员的角色"。
- "添加成员" 弹窗标题写明目标角色："添加成员到「员工」"。目标是内置角色时弹窗顶部显示红色警示，内容是 `role.impact` 返回的服务端中文影响说明（"他将能修改应用结构、管理全部成员、查看和修改全部数据"），选择部门 / 用户组后显示 "将影响约 N 人"，必须勾选 "我了解这会授予高权限" 才能确定；确定后仍走人工确认（确认卡第一段为同一说明，`role.bind` 的 DryRun）。业务管理员看不到内置角色的 "添加成员" 按钮（服务端同样拒绝）。
- "按人查看" 页签：选择一个人，调用 `role.explain` 显示他在本应用的有效角色与来源（"直接授予"、"经用户组「销售组」"、"经部门「华东销售部」（含下级）"、"测试版：由正式版负责人身份获得"），没有角色时显示 "他不在本应用的任何角色中，因此看不到这个应用"，并可直接 "添加到角色"。
- 测试版 · 成员页：角色下拉只列业务角色（内置角色在测试版中来自正式版，ADR-231）；"复制成员到正式版" 默认跳过高权限角色（理论上测试版不存在，作为防御；有旧数据时列为 "已跳过 N 条高权限成员，需在正式版角色页单独授予"）。

**登录设备（ADR-292）。** `/me/security` 顶部 "登录设备" 卡片：`platform.me.session.list`，每行 "浏览器 · 系统"、IP（内网 / 公网）、登录方式、登录时间、最近活动；当前设备带 "当前设备" 标签且不能下线；其他行 "下线"，卡片右上 "退出其他所有设备"（危险确认）。`/admin/users` 行菜单 "强制下线" 改为 "登录设备"：抽屉列出该员工的会话，逐个 "下线" 或 "全部下线"（`platform.user.revoke_sessions`）。

**管理端人员 "应用与角色"（ADR-239）。** `/admin/users` 每行菜单 "应用与角色" 打开抽屉：调用 `platform.user.app_access` 列出此人在各应用的有效角色与来源；平台管理员可在此对无负责人的应用 "接管应用"（`platform.app.assign_owner`，最高风险确认，见 `/admin/apps` 行操作）。

**统一的应用页（ADR-486）：** `/apps`（我的应用）与 `/admin/apps`（管理后台 "业务应用"）是同一个页面、同一套筛选与操作，只是默认视图不同：`/apps` 默认卡片，`/admin/apps` 默认列表；有 `admin.apps` 的人在页内可切换卡片 / 列表（`?view=cards|list`，可分享），并多出 "导入应用"、"按标识创建"（`platform.app.create` 对话框）、"已停用" 筛选与每个应用的管理菜单（卡片右上角 "⋯"、列表行 "⋯"：停用 / 启用、导出、删除、接管应用）。其他人只有卡片视图与 "打开 / 构建 / 应用设置"，`?view=` 被忽略。标题按身份：管理员为 "应用"（平台上的全部应用），其他人为 "我的应用"。已停用的应用卡片不显示 "打开"。

**平台 "应用" 管理（`/admin/apps` 列表视图）：** 每行显示负责人（人数为 0 时标红 "无负责人"），行操作 "接管应用"：选择人员（默认自己）并填写原因，确认卡显示服务端摘要，需要重新认证（ADR-235）。

**字段可写缺省（ADR-238）。** 列表、详情、表单、提交共用 `fieldAccess(schema)`：读取 `x-zeokeel-access`；缺省时一律为 `read`（后端总是标注，缺省说明数据不完整，保守处理）；设计器预览等没有用户上下文的场景显式传入 `write`。

**个人设置中的 AI 连接页（ADR-236）。** `/me/mcp`（连接 AI 助手）、`/me/connections`（外部服务授权）、`/me/browser`、`/me/skills`、`/me/usage` 对所有员工保留。每页首屏用业务语言回答 "这是什么、我需要做什么"：例如外部服务授权页 "管理员接入了这些外部服务；需要用你自己的账号授权一次，助理和应用才能代你访问"，未授权的服务显示 "去授权" 主按钮（`platform.federation.connect` → 外部 OAuth → `/federation/callback` → 回到本页显示 "已授权"），授权失败 / 过期显示原因与 "重新授权"；技术细节（接入地址、客户端配置）折叠在 "给技术人员" 区块中。助理调用外部工具遇到未授权时，工具结果事件 `tool_result` 带 `connectUrl`（只接受站内 `/me/connections?connect=<服务 ID>`），对话步骤行与折叠摘要显示 "去授权这个外部服务" 链接，打开后该服务高亮并在顶部提示 "助理需要使用「X」"；授权完成回到 `?connected=<服务 ID>` 显示 "已授权「X」"；回调失败显示原因（外部页面点拒绝为 "你在外部服务的页面上取消了授权"）与 "重新授权"（第 10.14.4 节）。

## 12.12 应用站点（v2）

### 12.12.1 地址与入口

- 正式版 `/a/<key>/`，测试版 `/t/<key>/`；同一 SPA 的 `SiteShell`，路由见 12.2。地址可直接分享、收藏，可配置为企业微信 / 钉钉 / 飞书工作台应用的首页（移动端见 12.12.5）。
- 站点启动：调用 `<app>.ui.manifest`（测试版带 `ZeoKeel-Env: test`）。结果决定外壳：`app.branding` → 标题、Logo、主色、导航布局、密度；`document.title` = `branding.title`；favicon = `branding.logo`（无 Logo 时用 `icon` 与主色生成的 SVG）。
- **登录跳转：** 未登录（任何能力返回 `unauthenticated`）时跳到 `/login?returnTo=<当前站点路径>`；登录页使用平台的站点名称与 Logo（不在登录前暴露应用信息），OIDC 登录同样带 `returnTo`（第 9.2 节）。登录成功后回到 `returnTo`（只接受以 `/` 开头的站内路径）。
- 状态页（ADR-133）：无权限（`forbidden`）→ "你没有访问该应用的权限" + 回到 "我的应用"；应用不存在（`not_found`）→ "找不到这个应用"；应用停用 / 迁移中按第 12.3.4 节；**构建中**（`app.launched = false`）且用户不是应用管理员 → "应用尚未发布"；测试版中不是测试成员（`forbidden`）→ "你不是该应用测试版的成员"；测试版能力不存在（`not_found`）时，应用管理员（`platform.app.list` 的 `myAccess.admin`）看到 "测试版尚未创建" + "去创建测试版"（构建工作室测试版页），其他人看到 "这个应用的测试版不可用"。
- 加载中先渲染外壳（顶栏的应用名与图标取自已缓存的应用列表，侧栏为骨架），只有内容区显示骨架，不整屏骨架。
- 首页没有可访问的页面：应用管理员看到 "这个应用还没有页面" + "去设计页面"（构建工作室）；使用者看到 "请联系应用管理员为你分配角色"。

### 12.12.2 外壳

| 区域 | `navLayout: sidebar`（默认） | `navLayout: top` |
|---|---|---|
| 外壳 | 统一外壳（12.11.1，ADR-424）：没有顶栏；左侧栏中部为 "← 返回 AI"、应用图标 + `branding.title`（测试版带徽标）与右侧问数据 / 检索（有 `<app>.search` 时）/ 待办（本应用待审批数角标）图标；底部为平台的头像与个人菜单、管理后台、任务、通知 | 同左（第八轮起 `top` 不再把菜单放顶栏，同样在左侧栏） |
| 菜单 | 左侧栏中的 Navigation（每项带图标：DSL `icon` 优先，缺省时分组为文件夹、对象为列表、视图按类型、内置页按用途，ADR-136），底部 "我的待办" | 同左 |
| 内容区 | 页面内边距 24；列表页铺满宽度 | 同左 |
| 页脚 | `branding.footer`（有时） | 同左 |

- 用户菜单（侧栏底部头像，平台个人菜单之后追加本应用的项，ADR-424）：个人设置（`/a/:app/me`：偏好、保存的视图、本应用的我的任务，其后按权限列出审批委托、通知设置、导入导出与后台任务、API 令牌、外部连接等平台级个人设置，最后是账号与安全，均链接到 `/me/*`，ADR-121）、通知、"切换应用"（用户可访问的应用 ≥ 2 时，列出 `platform.app.list` 并直接跳到对方站点）、"进入构建工作室"（负责人 / 开发者）或 "应用设置"（业务管理员）、退出。
- 站点内不出现平台控制台的导航；平台级个人设置（安全、授权）通过用户菜单链接到 `/me/*`（控制台外壳）。
- 首页（`branding.home`）：`auto` → Navigation 第一项（无 Navigation 时为第一个可读对象的列表）；`todo` → 我的待办；视图名 → 该视图。

### 12.12.3 测试版标识

- 测试版站点顶部 4px `colorEnvTest` 色带；标题旁 "测试版" 徽标；顶栏下方一条可折叠提示条："这是 <应用名> 的测试版，数据仅用于试用，不会进入正式版。外部通知与集成不会真实发送。"
- 应用管理员在提示条中可见：**角色视角切换**（下拉列出草稿中的角色；选择后请求带 `ZeoKeel-Act-As`，第 6.20.3 节；页面显示 "正以『销售』视角查看"）、"生成示例数据"、"回到构建工作室"。
- 测试版的通知、邮件中的链接一律指向 `/t/<key>/…`。

### 12.12.4 品牌应用规则

- `branding` 只影响站点外壳与主色；表单、表格、详情的布局与组件规范不随应用变化（12.10）。
- 构建工作室 "设置 · 外观" 提供实时预览（在页面内渲染一个缩小的站点外壳），Logo 上传在前端读取为 data URI 并检查类型与大小（第 5.4 节），保存即写草稿。

### 12.12.5 移动端

- 移动设备访问 `/a/*`、`/t/*` 时后端 302 到 `/m/a/*`、`/m/t/*`（第 10.12 节）；H5 使用同一 `branding`（12.6）。
- 手机上选择桌面版：地址带 `?desktop=1` 时后端不跳转、直接返回桌面端，并写入会话 Cookie `zeokeel_desktop=1`（`Path=/`、`HttpOnly`、`SameSite=Lax`，无过期时间，只影响界面选择），本次会话内此后的 `/a/*`、`/t/*` 都不再跳转；`?desktop=0` 清除该 Cookie 并照常跳转（跳转地址去掉 `desktop` 参数）。移动端 "打开桌面版"（仪表盘等不在移动端提供的页面，`DesktopOnlyView`）的链接带 `desktop=1`；"复制链接" 给出的地址不带。站点响应带 `Vary: User-Agent, Cookie`（ADR-049）。
- 平台页面（ADR-354）：触屏且宽度 < 768 时，首页、我的应用、AI 工作台、待办、通知与手机版已有的个人设置页由前端跳到 `/m` 下的同一页面（任务记录、定时任务等回到手机版助理）；没有手机版的页面不跳。ADR-370 起知识库（`/assistant/knowledge[/:id]` → `/m/assistant/knowledge[/:id]`，保留 `?page=`）、记忆（`/assistant/memory` → `/m/me/memory`）、我的技能（`/assistant/skills` → `/m/me/skills`）、我的 MCP 连接（`/me/mcp-connections` → `/m/me/mcp`）也用手机版页面；手机 "我的" 页按能力显示 "知识库"（`platform.kb.list`）与 "我的 MCP 连接"（`platform.federation.mine.list`）入口。会话列表上进行中任务的状态显示业务文字（"等你回答""等你确认"等，`mobile.assistant.taskState.*`），返回裸枚举值的函数（`taskStateKey` 等）不得直接交给 `t()`，由源码守卫检查（ADR-369）。手机版 "打开桌面版" 链接为 `/?desktop=1`，本次会话（`sessionStorage zeokeel.preferDesktop`）不再跳回。
- 桌面站点支持 ≥ 768 px 宽度（平板横竖屏）：≥ 900 侧栏常驻（260，与统一外壳相同，ADR-424 取代 ADR-136 的 200 宽与图标栏）；< 900 时侧栏改为左侧抽屉（内容区顶部工具条左侧为 "展开侧栏"），抽屉里是完整菜单、搜索、头像与通知，选择后关闭。< 768 时（ADR-042）另在内容区顶部显示醒目的手机版建议（说明 + 主按钮 "打开手机版"，链接到 `/m/` 下的同一页面 + "继续使用电脑版"，本次会话内不再提示）。不强制跳转（用户可能在桌面缩窄窗口）。


## 12.13 公开表单页（M4，ADR-086）

外部人员（访客、外包人员、客户）打开的匿名页面，接口见第 11.11 节。由移动端产物（`web/apps/mobile`，`src/public/`）提供，与移动端共用组件与表单渲染器，但不加载会话、不显示平台外壳。

- 地址：`/p/<app>/<name>`（表单）、`/p/s/<token>`（进度）。后端对任何 User-Agent 都返回同一页面（不跳转），`Cache-Control: no-store`（第 10.12 节）。页面响应式：手机全宽，桌面居中卡片（最大宽度 640px）。
- 品牌：页头显示应用品牌（`branding.logo`、`branding.title`，没有时为应用标题）；主色取 `branding.primaryColor`；页脚显示 `branding.footer` 与 "由 ZeoKeel 提供"。不出现平台内部术语（对象、能力、DSL 等）。
- 表单：标题、说明（`intro`）、按 UI Schema（或字段顺序）渲染白名单字段；必填字段标记；字段错误显示在字段下方，页首汇总；文件字段上传后显示文件名与进度，可移除。蜜罐字段对用户不可见（屏幕阅读器也跳过）。
- 邮箱验证（`identity.mode = email`）：邮箱字段旁 "获取验证码" 按钮（60 秒倒计时），验证码输入框在提交按钮上方。
- 提交：工作量证明在 Web Worker 中计算，页面打开后即开始，用户无感；未完成时提交按钮显示 "正在准备…"。提交中按钮禁用并显示进度。限流、过期等错误以业务语言提示（如 "页面已过期，请刷新后重新填写"，并提供 "刷新" 按钮）。
- 成功页：对勾图标、成功提示（`success` 替换后的文本）；有进度页时显示进度链接、"复制链接" 与 "查看进度" 按钮，并提示保存链接；"再填一份" 重新加载表单。
- 已停止收集（`open = false`）或表单不存在：显示说明页（"该表单已停止收集" / "表单不存在或已下线"），不显示表单。
- 进度页：标题、提交时间、最近更新时间，`status.fields` 的字段以 "标题 — 值" 列表显示（状态类枚举显示为标签）；链接无效或过期时显示说明页。
- 语言：随浏览器语言（中文 / 英文）；表单内容（标题、说明、字段标题）按 DSL 原样显示。

## 12.14 可安装应用（PWA，ADR-433、ADR-434）

桌面端与移动端都可以安装成独立应用（桌面图标、独立窗口、启动页）。**不做离线**：Service Worker 不拦截请求、不缓存任何内容，断网时与普通网页相同。

- **manifest**：桌面端 `/manifest.webmanifest`（`id`、`scope`、`start_url` 均为 `/`），移动端 `/m/manifest.webmanifest`（均为 `/m/`）；由 Vite 品牌插件（`web/scripts/build/brand.ts`）按品牌源 `brands/<brand>/brand.json` 生成，名称/标语/图标不再在 app `public/` 保存副本，入口页标题用 `%BRAND_NAME%` 占位由插件替换。两者 `name`/`short_name` 取品牌名（默认 ZeoKeel）、`description` 取品牌主标语（默认 "按你的流程长出来的系统"）、`display: standalone`；`theme_color` = 设计 token `bgContainer`（标题栏与页面顶栏同色），`background_color` = `bgLayout`（启动页底色），深色另在 `user_preferences.color_scheme.dark` 给出 `darkTokens` 的同名取值（支持的浏览器使用，其余忽略）。图标：`/icons/icon.svg`（any）、`icon-192.png`、`icon-512.png`（any，均由 `logo.svg` 派生）、`maskable-512.png`（maskable，满版白底 + 标记缩到 0.78 留出 80% 安全区），两端共用；入口页另声明浅/深两条 favicon（`/favicon.svg` 取 `logo.svg`、`/favicon-dark.svg` 取 `logo-dark.svg`）。
- **两端的关系**：桌面端作用域是整站，包含 `/m/`；手机打开桌面地址时入口先跳到 `/m`（ADR-354），因此手机上安装的总是移动端（作用域更具体，`/m/*` 的链接在移动端应用中打开）。公开表单页 `/p/*` 用移动端产物，但不注册 Service Worker、不提供安装入口。
- **入口页（`index.html`）**：`<title>` 与 `apple-mobile-web-app-title` 写 `%BRAND_NAME%`（品牌插件替换为 `brand.name`）；`<link rel="manifest">`；两条按 `prefers-color-scheme` 的 `<meta name="theme-color">`（浅色 `bgContainer`、深色 `darkTokens.bgContainer`），界面明暗确定后（`<html data-zk-scheme>`，个人偏好可能与系统不同）由脚本同步两条的取值；`<link rel="icon">` 两条（浅色 `/favicon.svg`、`media="(prefers-color-scheme: dark)"` 的 `/favicon-dark.svg`）、`apple-touch-icon`（180×180，满版不透明白底 + 彩色标记，由 `logo.svg` 派生）、`mobile-web-app-capable`、`apple-mobile-web-app-capable`、`apple-mobile-web-app-title`（"ZeoKeel"）、`apple-mobile-web-app-status-bar-style: default`。移动端另有 iOS 启动图 `apple-touch-startup-image`：iPhone SE 到 17 系列共 10 种竖屏尺寸 × 浅 / 深色（`media` 含 `device-width`、`device-height`、`-webkit-device-pixel-ratio` 与 `prefers-color-scheme`），底色为 `bgLayout`，中央为对应明暗的方块 logo（112 CSS px：浅色用 `logo.svg`、深色用 `logo-dark.svg`）。
- **Logo 与图标/启动图的生成（ADR-448、ADR-449）**：唯一图形事实源是 `brands/<brand>/logo.svg`（浅色：白底圆角方块 + 彩色渐变标记）与 `brands/<brand>/logo-dark.svg`（暗色：黑底 + 同一份标记；只允许方块底色不同），来自品牌仓库；禁止在其他地方手绘/维护 logo 图形。`tools/brandassets`（原 `tools/pwaicons`）只用 Go 标准库的 SVG 光栅化器（4×/8× 超采样，非零环绕填充、线性渐变）在 CMake 配置/编译期从两张源派生到构建产物目录 `build/brand/<brand>/`（不入库）：`logo-mark.svg`（去掉方块底的透明彩色标记，供侧栏 `Logo`）、`icons/favicon.svg`/`favicon-dark.svg`/`icon.svg`/`icon-192.png`/`icon-512.png`/`maskable-512.png`/`apple-touch-icon.png`、`splash/*.png`（浅/暗分别用对应源）、`extension-icons/icon{16,32,48,128}.png`（popup 品牌角标用 `icon48.png`，构建时复制到 `browser-extension/icons/`，该目录不入库）。改图形只改两张源 logo 后重新运行 CMake 配置/构建即可；`go test ./tools/brandassets` 检查源规则（底色不同、标记一致、非单色/currentColor）、生成器输出与 maskable 安全区、启动图浅/暗来源正确、入口页声明每张启动图、扩展 manifest 引用的图标均为生成器产物。前端 `Logo.tsx` 用 `brandLogos.mark`（`/logo-mark.svg`）、登录页 `LoginLayout.tsx` 用 `brandLogos.light`（`/logo.svg`）；Vite 品牌插件提供 `/logo.svg`、`/logo-dark.svg`、`/logo-mark.svg`、`/favicon.svg`、`/favicon-dark.svg`、`/icons/*`、`/splash/*`。
- **Service Worker**（ADR-433）：构建时由 `web/scripts/build/pwa.ts` 生成 `sw.js`（桌面端 `/sw.js`，移动端 `/m/sw.js`，作用域即本端）。内容只有三件事：`install` 时 `skipWaiting`、`activate` 时 `clients.claim`、收到 `'version'` 消息时经 `MessageChannel` 回复构建版本 `VERSION`；没有 `fetch` 处理器，不使用 Cache Storage。`VERSION` = 入口脚本地址（`base + assets/index-<哈希>.js`，与入口页 `<script src>` 相同），任何代码改动都会改变它，因此每次发布 `sw.js` 的内容都不同。
- **注册与新版本提示**：入口只调用 `startPwa(sw, scope)`（`@zeokeel/ui`）：记下 `beforeinstallprompt`（拦下 Chromium 自带的安装小横幅）；页面 `load` 后 3 秒再按需下载 `register.ts`：判断是否已安装（`display-mode: standalone`、iOS 的 `navigator.standalone`）与手工安装步骤、监听 `appinstalled`、同步标题栏颜色，并注册 Service Worker（`updateViaCache: 'none'`）、页面回到前台与每 30 分钟 `registration.update()`。新的 Service Worker 接管本页（`controllerchange`）时询问其版本，与本页入口脚本地址不同即提示：桌面端右下角、移动端顶部（让出刘海与底部标签栏）一张小卡片 "有新版本 · 刷新页面即可使用"，按钮 "刷新"（`location.reload()`）与 "稍后"（关闭本次提示）；不自动刷新（可能正在填写表单）。首次安装、或页面本身已是新版本时版本相同，不提示。开发服务器没有 `sw.js`，注册失败时静默放弃。
- **安装入口**：桌面端个人菜单（`UserMenu`，两套外壳共用）在 "外观" 之后、"退出" 之前；移动端 "我的 · 通用" 在 "打开桌面版" 之后。只在可以安装且尚未安装（不是 `display-mode: standalone`）时出现：
  - 浏览器发出过 `beforeinstallprompt`（Chrome、Edge 等）：桌面端 "安装到桌面"、移动端 "添加到主屏幕"，点击调起浏览器自己的安装对话框；
  - iPhone / iPad（含 iPad 的桌面模式：Mac 的 User-Agent + 触屏）：菜单项 "添加到主屏幕"，点击打开步骤说明 "点浏览器工具栏里的「分享」按钮（附图标）→ 在菜单里选「添加到主屏幕」→ 点「添加」"；微信、企业微信、钉钉、飞书的内置浏览器不能添加，不显示；
  - Mac 上的 Safari 17 起："安装到桌面"，步骤为 "文件 → 添加到程序坞"；
  - 其他浏览器（Firefox 等）不显示。
- **首屏预算**：入口只含安装状态（`pwa.ts`：状态、`beforeinstallprompt`、`requestInstall`，约 0.6 KB）、菜单项与挂载点；注册与版本检查、提示卡片、步骤说明（及其文案，桌面端 `features/pwa/i18n.lazy.ts`）都按需加载。可安装应用的文案在 `@zeokeel/i18n` 的 `pwa.ts`，不并入通用资源：桌面端菜单项文案随入口（`features/pwa/i18n.ts`），移动端由 `createMobileI18n` 一并加入。
- **服务端**（第 10.12 节、第 16.2 节）：`*.webmanifest` 的 `Content-Type` 固定为 `application/manifest+json`（不依赖系统 mime 表）；`sw.js`、manifest、图标不带内容哈希，`Cache-Control: no-cache` + `ETag`（`sw.js` 绝不 `immutable`）；缺失时返回 404，不回退到入口页。CSP 不变：manifest 由 `default-src 'self'` 覆盖，Service Worker 由 `worker-src 'self'` 覆盖，页面无内联脚本。安装要求 HTTPS（或 `localhost`），即 `server.public_url` 为 https（第 15.1.2 节）。
