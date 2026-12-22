# 23 连接器与企业机器人（第七轮）

> **状态：设计已于 2026-12-16 由用户批准（"都按照你推荐的来"），第七轮 §8 的 6 期均已实现；飞书流式卡片与钉钉 AI 卡片已于 2026-12-19 实现（§6.3.1，ADR-477）。** 第 10 节待定事项全部按"建议"定案。各工作包实现时在本章对应小节补充细节，并在第 19 章登记 ADR-377～412。
> 调研来源（每条附链接）：`r7-research-connectors.md`、`r7-research-capabilities.md`。标 **未核实** 的条目，开发到对应分期时先实测或对照原文核实。

---

## 1. 目标与原则

### 1.1 要解决的问题

1. 员工的个人助理要能操作钉钉、飞书、企业微信（查日程、读文档、发消息等）。厂商提供的是命令行工具（CLI），不是 MCP。
2. 企业要有公共的答疑机器人，挂在钉钉、飞书、企业微信、网页、公众号上，回答员工或客户的问题。
3. 现在微信、"我的 MCP"、钉钉 / 飞书 / 企业微信的登录配置各自独立，入口分散。

### 1.2 设计原则（用户 2026-12-16 确认）

| # | 原则 | 推论 |
|---|---|---|
| P1 | 员工有什么权限，他的 AI 就有什么权限 | 个人侧不额外限权 |
| P2 | 只有本人能指挥自己的 AI | 不存在"别人通过某入口调动某员工的 AI"；企业机器人不按提问人身份执行，也不做个人助理的通道 |
| P3 | 企业机器人是公共的、不可控的一端，靠**限定它能接触的内容**来管控 | 机器人只读管理员绑定的知识库；不给机密内容；不审查输出 |
| P4 | 尽量免打扰 | 读取不问；对外动作汇总后**整体确认一次** |
| P5 | 微信是个人扫码绑定的，对面就是本人 | **所有类型的确认都可以在微信里完成** |
| P6 | 不过度安全（ADR-027） | 不做域名白名单、不做输出审查、凭据用环境变量注入 |

### 1.3 不做的事

- 在钉钉 / 飞书 / 企业微信机器人里和"我的个人助理"对话。
- 企业机器人办事（写数据、调连接器、开沙箱）。第一版只做知识库问答，留扩展位。
- 企业机器人识别提问人身份并映射到平台用户。
- 把个人微信迁移到新的渠道层（保持现有专用实现）。

---

## 2. 概念

| 概念 | 一句话 | 归属 | 方向 |
|---|---|---|---|
| **企业应用** | 公司在钉钉 / 飞书 / 企业微信 / 公众号后台注册的应用和密钥 | 企业（管理员配置一次） | 基础设施 |
| **连接器** | 把"我的助理"接到一个外部系统 | 员工个人 | 助理 → 外部（微信另含 外部 → 助理） |
| **企业机器人** | 公司的公共答疑窗口 | 企业 / 部门 | 外部 → 机器人 |
| **渠道** | 机器人收发消息的地方 | 企业机器人的属性 | — |

连接器有三种实现类型，员工看到的是同一种卡片：

| 类型 | 例子 | 运行位置 |
|---|---|---|
| `mcp` | 员工自己添加的远程 MCP 服务（现有"我的 MCP 连接"） | 平台进程（现有实现） |
| `cli` | 飞书、钉钉、企业微信命令行工具 | 员工沙箱内 |
| `channel` | 个人微信（在微信里和助理对话、接收提醒、完成确认） | 平台进程（现有实现） |

---

## 3. 外部能力盘点

### 3.1 三家命令行工具总览

| | 飞书 `lark-cli` | 钉钉 `dws` | 企业微信 `wecom-cli` |
|---|---|---|---|
| 仓库 | larksuite/cli | DingTalk-Real-AI/dingtalk-workspace-cli | WecomTeam/wecom-cli |
| 许可证 | MIT | Apache-2.0 | MIT |
| 语言 / 分发 | Go；Release 有 linux amd64 / arm64 压缩包 | Go；单文件二进制 | Rust；只在 npm 发布 |
| 离线安装 | 可以（不能用 npm 安装方式，postinstall 要联网） | 可以 | 可以（把 npm 包整体带入） |
| 运行时联网 | 必须连飞书公有云 | 必须连钉钉公有云 | 必须连企业微信公有云；命令目录也由云端下发 |
| 身份 | 企业应用（bot）和员工个人（user）都支持，`--as user\|bot`，**默认 bot** | 主路径是员工个人 OAuth；管理员须在钉钉后台开通「CLI 访问管理」；`dws api` 只用企业应用 token | 只有"智能机器人"身份（BotID + Secret）；没有员工个人身份 |
| 无浏览器登录 | 设备码：`auth login --no-wait --json` 返回链接，授权后 `auth login --device-code` | `auth login --device`（输出字段未核实） | 扫码：`auth init --noninteractive --no-browser --output-qrcode <路径>`，5 分钟超时 |
| 凭据环境变量 | `LARKSUITE_CLI_APP_ID` / `_APP_SECRET` / `_USER_ACCESS_TOKEN` / `_TENANT_ACCESS_TOKEN` / `_DEFAULT_AS` | `DWS_CONFIG_DIR` + `DWS_KEYCHAIN_DIR`（两者同设才隔离）、`DWS_CLIENT_ID` / `_SECRET` | `WECOM_CLI_ACCESS_TOKEN`（注入的 token 不参与自动刷新） |
| token 有效期 | user token 约 2 小时，refresh token 约 7 天且一次性；应用需开启"刷新 user_access_token" | access token 约 2 小时，自动刷新；refresh 有效期未核实 | 未核实；失效时静默刷新 |
| 预演 | `--dry-run` | `--dry-run` | `--dry-run` |
| 输出 | JSON；成功在 stdout，失败在 stderr；看 `ok` 或退出码 | JSON；退出码 0–6 分类明确 | JSON；**错误也写 stdout**；退出码 0 / 1 / 2 |
| 命令自带风险标注 | `read` / `write` / `high-risk-write`，可用 `lark-cli schema` 查 | schema 里有 `confirmation` 字段 | 无 |
| 工具自身的发送把关 | 发消息**不拦**；邮件默认只存草稿，`--confirm-send` 才发；高风险写缺 `--yes` 返回退出码 10 | 非交互环境写命令不带 `--yes` 即失败（`confirmation_required`）；发消息这一条的取值未核实 | **不拦**；自带说明写"直接执行，不追问" |
| 一条命令多个目标 | 消息：否；邮件：是 | 消息：仅 bot 身份（群 ≤100、单聊 ≤20）；DING：是 | 消息：否；邮件：是 |
| 发送目标的写法 | ID（`oc_xxx` / `ou_xxx`），给人看要反查姓名 | 姓名、群名或 ID；按名称时 CLI 先解析，多候选会停 | 不透明 `chat_id`，要对照 `sessions list` 的 `chat_name` |
| 发送范围 | 任意群或人（受身份权限约束） | 任意群或人 | **只能发给授权人或机器人最近 10 个会话** |
| 幂等 | `--idempotency-key`（1 小时） | 本人身份支持 | 未见 |
| 其他 | 自带 SKILL.md；有官方 MCP | 自带 SKILL.md；本人身份发的消息带 AI 标识，且**不能撤回** | 自带 SKILL.md；无官方 MCP；无审批能力 |
| 已知风险 | 端点写死 feishu.cn / larksuite.com，私有化飞书未核实 | token 加密绑定 MAC 地址，沙箱重建后可能失效（未实测） | 自定义端点是编译期特性，预编译包是否带未核实 |

### 3.2 命令清单与分类

分类口径（平台统一使用）：

- **只读**：查询、列表、读取、搜索、下载。
- **对内写**：只改员工自己的东西（自己的日程、文档、待办、草稿、已读标记）。
- **对外**：别人会收到、看到或被影响（发消息、发邮件、邀请、审批、改他人权限、建群拉人）。

#### 3.2.1 飞书 `lark-cli`

| 业务域 | 只读 | 对内写 | 对外 |
|---|---|---|---|
| 消息 `im` | `+chat-list`、`+chat-search`、`+chat-members-list`、`+chat-messages-list`、`+threads-messages-list`、`+messages-mget`、`+messages-search`、`+messages-read-status`、`+message-read-users`、`+messages-resources-download`、`+flag-list`、`+feed-*-list`、`chats get/link`、`reactions list`、`pins list` | `+flag-create/cancel`、`+feed-shortcut-create/remove`、`images create`、`files create`（上传） | `+messages-send`、`+messages-reply`、`messages forward / merge_forward`、`threads forward`、`messages urgent_*`（加急）、`+messages-edit`、`messages patch / delete`、`reactions create/delete`、`pins create/delete`、`+chat-create`、`chat.members create/delete`、`+chat-update`、`chat.managers *` |
| 邮件 `mail` | `+triage`、`+message`、`+messages`、`+thread`、`+signature`、`+watch` | `+draft-create/edit`、模板、标签、已读、移动；`+send / +reply / +reply-all / +forward` **不带** `--confirm-send`（只存草稿）；`+message-trash` | 上述四条**带** `--confirm-send`、`drafts.send`、`+send-receipt`、`+share-to-chat` |
| 日历 `calendar` | `+agenda`、`+meeting`、`+freebusy`、`+room-find`、`+suggestion`、`+list-attendees` | `+delete`、`+rsvp`、`+join-event` | `+create`（带参会人）、`+update`（增减参会人）、`+transfer` |
| 审批 `approval` | `approvals search/get`、`tasks query`、`instances get / initiated` | — | `instances create / cancel / cc`、`tasks approve / reject / transfer / add_sign / rollback / remind` |
| 文档、云盘、多维表格、电子表格、幻灯片、任务、知识库、通讯录、会议、考勤、OKR | 读取类 | 新建、编辑自己的内容 | 权限与分享、给他人分配任务（**逐条未核实**） |
| 通用 `api <METHOD> <path>` | — | — | 直调任意 OpenAPI，**无法从命令名判断**，一律按对外处理 |

#### 3.2.2 钉钉 `dws`

| 产品 | 只读 | 对内写 | 对外 |
|---|---|---|---|
| `chat` | `message list / list-all / list-by-sender / list-mentions / search`、`conversation-info`、`group members`、`bot search`、`thread list`、`+chat-messages`、`+search-msg`、`+at-me`、`+conversation-list` | `emotion favorite`、`conversation-file upload`、`+conversation-mark-read` | `message send`（本人）、`message send-by-bot`、`message send-by-webhook`、`emotion send`、`thread send`、`+dm`、`+send-to-group`、`+messages-send` |
| `ding` | — | — | `message send`（应用内 / 短信 / 电话 DING）、`message recall` |
| `calendar` | `event list / get / suggest`、`busy search`、`participant list`、`room search` | `event delete`、`room add / delete` | `event create`（带参会人）、`event update`、`participant add / delete` |
| `oa` 审批 | `list-forms / list-initiated / list-pending`、`detail`、`records`、`tasks`、`form-schema` | — | `approval create-instance`、`approve`、`reject`、`revoke` |
| `report` 日志 | `list`、`sent`、`detail`、`stats`、`template list` | `scheduled cancel` | `create`、`entry submit` |
| `todo` | `task list / get` | `task done / delete`；`task create / update` 只给自己 | `task create / update` 带他人 `--executors` |
| `contact` | `user search / get / get-self`、`dept search / list-members` | — | `user invite`；**管理员级**：`org apply-approve / reject / block / remove`、`account create`、`exclusive-account enable / disable`、`org create` |
| `doc` | `read`、`list`、`search`、`info`、`block list`、`comment list`、`download` | `create`、`update`、`block *`、`copy`、`move`、`rename`、`upload` | `comment create / reply` |
| `drive` | `list`、`info`、`download`、`quota` | `mkdir`、上传、`export` | — |
| `minutes` 听记 | `get *`、`list *` | 改标题 / 摘要、替换文本、上传 | — |
| `attendance` | 全部 | — | — |
| `aitable` | `get / list / search / inspect / ask` | 建表、改字段和记录、删除 | `chart share update`（开公开分享）；其余未核实 |
| `mail` | `+triage`、`message search` | — | `message send / reply / reply-all / forward` |
| `api` | — | — | 直调 OpenAPI，按对外处理 |

#### 3.2.3 企业微信 `wecom-cli`

命令目录由云端下发，仓库文档只能确认到"服务 + 能力"一级，具体方法名需要有凭据的环境执行 `wecom-cli <service> --help`。

| 服务 | 只读 | 对内写 | 对外 |
|---|---|---|---|
| `identity` | `whoami` | — | — |
| `message` | `aibot sessions list` | — | `aibot send`（Markdown、图片、文件、语音、视频） |
| `mail` | 搜索、读详情 | — | `send`（新邮件、回复、转发、日程邀约、会议邮件） |
| `contact` | 按姓名 / 拼音 / 别名搜索成员 | — | — |
| `calendar` | 查询、搜索、忙闲、会议室 | 创建 / 更新 / 取消自己的日程、订会议室 | 带参与人的创建和更新 |
| `meeting` | 列表、详情、纪要、转写 | — | 创建预约会议、更新参会人、取消 |
| `todo` | 查询 | 创建、更新、完成、删除 | 分派给他人 |
| `doc` / `sheet` / `smartsheet` / `smartpage` | 读取、搜索 | 新建、导入、追加、覆盖、改名 | 成员权限、加入规则 |
| `disk` / `media` | 列出、搜索、下载 | 上传、重命名、新建文件夹 | — |

### 3.3 个人微信渠道（iLink）

| 项 | 能力 |
|---|---|
| 会话 | 只有单聊，不能进群 |
| 收 | 文本、图片、语音（可带转写）、文件、视频；引用回复能带 `ref_msg` |
| 发 | 文本、图片、文件、视频；语音未核实；带说明的媒体拆成两条 |
| 交互控件 | **没有**按钮、卡片、快捷回复 |
| Markdown | 插件侧做过滤后发送；链接是否可点未核实。平台现状是转成纯文本（`wechatPlainText`） |
| 主动发消息 | 可以，前提是该用户发过消息、平台保存了他最近一次的 `context_token`；有效期未核实 |
| 输入状态 | `sendtyping`（已实现） |
| 长度 | 官方插件按 4000 字符切块；平台现状按 1800 字切、最多 3 条 |
| 给别人发消息 | **不能**。微信渠道只在助理和绑定人之间收发 |

### 3.4 企业机器人渠道

| | 钉钉 Stream | 飞书长连接 | 企业微信智能机器人 | 网页嵌入 | 微信服务号 |
|---|---|---|---|---|---|
| 公网 IP | 不需要（主动连出） | 不需要（只限企业自建应用） | 不需要 | 不需要 | **需要**公网回调 |
| 最少权限 | 开启机器人、接收方式选 Stream | `im:message.p2p_msg:readonly`、`im:message.group_at_msg:readonly`、`im:message:send_as_bot`；流式加 `cardkit:card:write` | 开启 API 模式（长连接），拿 BotID / Secret | — | 服务号；"正在输入"仅认证号 |
| 群聊触发 | 只收 @ 机器人（官方开发者百科 `learn/bot/appbot/receive.md`；另看 `isInAtList`） | 由权限决定，上面这组只收 @ | @ 或单聊才触发 | — | 无群聊 |
| 回复上限 | 未核实（按 6000 字节保守分条，6.3.1） | 文本 150 KB；卡片 30 KB；流式 100000 字符 | 20480 字节 | 自定义 | 被动回复 5 秒内；之后用客服消息 |
| Markdown | 支持，语法范围未核实 | 卡片内最全（表格、代码块） | 常见 Markdown | 完整 | **不支持** |
| 流式 | AI 卡片（需卡片模板和权限） | CardKit 流式卡片 | 原生 `stream` 消息，最简单；10 分钟内必须结束 | SSE | 不支持 |
| 链接可点击 | 未核实 | 能 | 未核实 | 能 | 文本里的链接可点（未核实） |
| 官方 Go SDK | 有（MIT） | 有（MIT） | **没有** | — | 没有 |

---

## 4. 我们用到的功能

### 4.1 采用 / 不采用

| 外部能力 | 是否采用 | 说明 |
|---|---|---|
| 三家 CLI 的只读、对内写命令 | 采用 | 直接执行，不确认 |
| 三家 CLI 的对外命令 | 采用 | 经"对外发送闸门"（第 5.4 节） |
| CLI 的 `--dry-run` | 采用 | 用来生成确认摘要 |
| 飞书的风险标注 / 钉钉的 `confirmation` 字段 | 采用，作参考 | 生成分类表的输入；最终以平台分类表为准 |
| 厂商自带的 SKILL.md | **不直接采用** | 三家对"发送前是否确认"的约定互相矛盾（企业微信要求直接发）。平台为每个连接器写自己的使用说明，命令用法参考厂商文档 |
| 钉钉 `contact` 下的管理员级命令 | 屏蔽 | 创建账号、审批入企、创建组织等，与个人助理无关 |
| 通用 `api` 直调命令 | 采用，按对外处理 | 每次都要确认 |
| 钉钉 bot 身份的多目标群发 | 暂不采用 | 个人连接器用本人身份；群发由平台拆成多次调用后整体确认 |
| 飞书官方 MCP | 不采用 | 已有 CLI，避免两套 |
| 飞书 sidecar（凭据不进沙箱） | 不采用 | 需要自行编译；按 P6 用环境变量注入 |
| 官方 Go SDK（钉钉 Stream、飞书 ws） | **不引入** | 不新增依赖，长连接协议自己实现；企业微信本来也没有 Go SDK |
| 企业微信自建应用回调模式 | 不采用 | 需要公网；用智能机器人长连接代替 |
| 微信服务号 | 采用，排最后 | 需要公网，纯文本，不流式 |
| 个人微信文字回复 | 采用 | 用于回答提问和**完成所有确认** |

### 4.2 各连接器第一版开放的业务域

| 连接器 | 第一版开放 | 暂不开放 |
|---|---|---|
| 飞书 | 消息、邮件、日历、审批、文档 / 云盘（读和对内写）、任务、通讯录查询 | 多维表格、幻灯片、考勤、OKR、妙搭；文档权限与分享（分类未核实前按对外处理） |
| 钉钉 | chat、ding、calendar、oa、todo、doc、drive、report、contact 查询 | contact 管理员级命令；aitable 分享；`dev`、`event consume` |
| 企业微信 | message、contact、calendar、meeting、todo、doc、disk | 视云端目录而定，联调时补全 |

---

## 5. 个人侧设计

### 5.1 连接器包与分发

- 连接器包 `zeokeel-connectors-<日期>.tar` 随本体镜像内置（`/app/connectors.tar`，ADR-492），`serve` 启动时自动导入；也可离线导入其他版本：`zeokeel connector import <tar>` 导入，落到 `connectors.dir/<名称>/<版本>/`；`zeokeel connector list` 查看；`zeokeel runtime doctor` 增加"连接器"检查项。
- 包内每个连接器一个目录：

  ```
  lark/
    connector.yaml      名称、版本、许可证、身份方式、需要的环境变量、厂商域名（用于连通性体检）
    bin/linux-amd64/lark-cli
    bin/linux-arm64/lark-cli
    guide.md            平台编写的使用总览（即技能 <名称>/overview，按需加载，系统提示里只放一行简介）
    commands.yaml       命令分类表（第 5.3 节）
    skills/<官方目录>/   厂商官方技能原文（SKILL.md、references/ 等，构建时按 sources.lock 下载，原样不改；5.3.2）
    skills.yaml         平台选用哪些官方技能、给员工看的中文名
    platform-overlay.md 平台附加说明（load_skill 时拼在官方原文之前）
    icon.svg
    LICENSE / NOTICE    第三方许可证原文
  ```

- 企业微信 CLI 是 npm 包：构建连接器包时把包和依赖一起打入，sandbox.img 已有 Node。
- 沙箱增加可配置的只读挂载（现状挂载点写死）：连接器目录以只读方式挂到 `/opt/zeokeel/connectors/`。连接器程序不进 sandbox.img（ADR-492）；离线升级连接器不需要重建 sandbox.img 或本体镜像。
- 构建脚本 `deploy/connectors/build-connectors.sh`：按固定版本和校验值下载官方发布物，构建时校验，缺一项即失败（与 rootfs 构建同一做法）。
- 第三方程序在规格第 2 章登记（名称、版本、许可证、来源）。

#### 5.1.1 连接器框架的实现（r7connfw，ADR-382～385，迁移 0051）

**目录与配置**：`connectors.dir`（默认 `/var/lib/zeokeel/connectors`，环境变量 `ZEOKEEL_CONNECTORS__DIR`）；`connectors.bundle`（默认 `/app/connectors.tar`，环境变量 `ZEOKEEL_CONNECTORS__BUNDLE`）是镜像内置的连接器包，`serve` 启动时导入 `connectors.dir`：同一个包（sha256 记在 `.imports/bundle.sha256`）只导入一次，已有更新的当前版本时不切换；同版本目录若由同名包文件（`connectors.tar`）导入而 sha256 不同（CLI 版本不变、平台侧文件变了），换成新内容，管理员用其他包文件导入的同版本不覆盖（ADR-495）；文件不存在时跳过，失败只记警告（ADR-492）。布局：

```
<connectors.dir>/
  <名称>/<版本>/            解压后的连接器目录（属主 root、目录 0755、文件去组/他人写，与 rootfs 构建的归一规则一致）
  <名称>/current            当前版本号（一行文本）；导入新版本即切换，旧版本目录保留，可手工删除
  .imports/<名称>@<版本>.json  导入记录：来源文件名、发布物 sha256、导入时间
```

**发布物**：`zeokeel-connectors-<日期>.tar`（或 .tar.gz），根下每个连接器一个目录（见上）。`zeokeel connector import <tar>` 导入：在 `.import-*` 临时目录内安全解压（拒绝 `..`、经符号链接写出、设备文件），逐个校验 `connector.yaml`，**任一连接器不合法则整包拒绝、不改动现有目录**；已存在的 `<名称>/<版本>` 不重复解压（提示"已导入过"）。`zeokeel connector list` 列出每个连接器的全部版本、当前版本与问题。导入不需要连数据库：平台库 `connector_package` 是磁盘的缓存，管理端打开连接器目录页时按磁盘同步。`zeokeel runtime doctor` 增加"连接器"检查：目录可读、每个当前版本的 `connector.yaml` 合法、本机架构的程序存在且可执行。

**connector.yaml**（未列出的字段报错，便于发现拼写错误）：

| 字段 | 必填 | 说明 |
|---|---|---|
| `name` | 是 | `^[a-z][a-z0-9-]{1,31}$`，必须与目录名一致 |
| `title` | 是 | 员工看到的名称，如"飞书" |
| `version` | 是 | 版本号，`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$` |
| `license` | 是 | 许可证（SPDX 标识，如 MIT） |
| `vendor` | 否 | 厂商名 |
| `description` | 否 | 一句话简介（≤ 200 字） |
| `identity.modes` | 是 | `org`（企业凭据，方式 A）、`personal`（员工个人授权，方式 B）之一或两者 |
| `identity.default` | 否 | 默认方式，必须在 `modes` 内；缺省取 `modes[0]` |
| `enterprise_app` | 否 | 需要的企业应用：`wecom`、`dingtalk`、`feishu`、`wecom_bot`、`wechat_mp` |
| `env` | 否 | 凭据环境变量名列表（`^[A-Z][A-Z0-9_]*$`），仅供说明与 r7cli 的凭据注入使用 |
| `domains` | 否 | 厂商域名（主机名，连通性检查用） |
| `bin` | 是 | 程序名；包内必须有 `bin/linux-amd64/<bin>` 或 `bin/linux-arm64/<bin>` 至少一个 |
| `abilities` | 否 | 能做的事，`[{name, kind}]`，kind 为 `read`、`self_write`、`outbound`；卡片与详情抽屉按 kind 分三组显示 |
| `guide` / `commands` / `icon` | 否 | 文件名，默认 `guide.md`、`commands.yaml`、`icon.svg`；`commands.yaml` 存在时必须是 `[{match: [..], kind: read\|self_write\|outbound\|blocked, ...}]`（其余字段由 r7cli 使用），`icon.svg` ≤ 32 KB |

**沙箱挂载（ADR-385）**：`sandbox.ExecRequest.ReadOnlyMounts` 是可配置的只读挂载列表（源为宿主绝对路径，目标必须在 `/opt/zeokeel/` 下）；init 在 pivot_root 之前把源目录 bind 到新根并重挂为 `ro,nosuid,nodev`（**允许执行**，连接器程序要能运行）。平台每次执行只挂"已导入当前版本 + 开放给本人 + 所需企业应用已配置"的连接器：`<connectors.dir>/<名称>/<当前版本>` → `/opt/zeokeel/connectors/<名称>`。没有开放给本人的连接器在沙箱内不可见。凭据不进普通 `bash` 的环境变量（第 5.2 节），只由 `connector_run`（r7cli）通过 `ConnectorExec` 取得。

**数据（迁移 0051）**：

| 表 | 说明 |
|---|---|
| `connector_package` | name、version、sha256、license、manifest（解析后的 JSON）、current、imported_at；主键 (name, version) |
| `connector_grant` | connector、subject_type（`all` / `department` / `group`）、subject_id；没有任何一行 = 全员可用（ADR-493，迁移 0071；此前为"未开通"） |
| `connector_option` | connector 主键；enabled（默认开，关闭后员工不能授权和使用，迁移 0071，ADR-493）、allow_personal_auth（默认关，D5；只对同时支持两种方式的连接器有意义）、allow_session_rule（默认开） |
| `connector_account` | (user_id, connector) 主键；mode（org / personal）、status（connected / expired / error）、token_cipher（个人凭据密文）、expires_at、last_error、enabled（员工开关）、last_used_at |
| `connector_session_off` | 本次对话关掉的连接器 (conversation_id, connector) |
| `connector_call` | 使用记录：user_id、connector、kind（read / self_write / outbound）、summary、ok、task_id、created_at；详情抽屉"最近 10 次"与目录页"近 7 天调用 / 对外发送次数"的来源 |

与第 7 节草案的差异：`allow_personal_auth` 不放在每一条开放范围上，而是每个连接器一个选项（`connector_option`），开放范围只管"给谁"。

**员工侧显示状态（ADR-384）**，由下表推导，文案固定：

| 条件（自上而下取第一条） | status | statusText | 主按钮 |
|---|---|---|---|
| 未导入，或所需企业应用未配置 | `not_enabled` | 管理员还没有开通 | 无 |
| 管理员关闭（`connector_option.enabled = false`，ADR-493） | `not_enabled` | 管理员已关闭 | 无 |
| 设置了开放范围但不包含本人 | `not_enabled` | 没有开放给你 | 无 |
| 方式 org，账号 status = error | `error` | 连接出错 | 重试 |
| 方式 org | `available` | 可用 | 详情 |
| 方式 personal，无账号 | `not_connected` | 未连接 | 授权 |
| 方式 personal，status = expired 或 expires_at 已过 | `expired` | 需要重新授权 | 重新授权 |
| 方式 personal，status = error | `error` | 连接出错 | 重试 |
| 方式 personal，status = connected | `available` | 已连接 | 详情 |

账号状态机（`connector_account.status`）：授权完成（authorized）→ connected；connected 遇到对方拒绝刷新或到期（expired）→ expired；connected / expired 以外的调用失败（failed）→ error；error 调用成功（recovered）→ connected；重新授权从任何状态 → connected；断开（disconnected）删除账号行（含个人凭据），回到"未连接"。非法转换（例如 expired 收到 recovered）返回错误、不改状态。

**连接器错误统一为四类**（`contract.Error.details.reason`）：`connector_not_enabled`（公司还没有开通××）、`connector_not_connected`（你还没有连接××）、`connector_expired`（××授权已过期）、`connector_unreachable`（暂时连不上××）。

**给 r7cli 的扩展点**：
- 授权能力：`platform.connector.auth.start` / `auth.poll` / `auth.cancel`（员工界面调用），委托给按连接器名登记的 `ConnectorAuthDriver`（`Service.RegisterConnectorDriver`，cmd/zeokeel 注入）；未登记时返回"这个连接器暂不支持在平台内授权"。方式 org 不需要驱动，直接完成。
- 凭据注入：`ConnectorDriver.Env(ctx, ConnectorEnvInput)` 返回执行该连接器命令时注入的环境变量；`Service.ConnectorExec(ctx, userID, conversationID, name)` 校验状态（四类错误）后返回清单、沙箱内路径与环境变量；`Service.ConnectorAccountEvent` 推进状态机；`Service.RecordConnectorCall` 写使用记录。

### 5.2 身份与凭据

| 连接器 | 员工看到的连接方式 | 凭据来源 | 存放 |
|---|---|---|---|
| 飞书 | "用我的飞书账号授权"（唯一方式，ADR-493）：第一步关联应用（`config init --new`，员工在飞书页面新建或选择自己的应用），第二步登录（`auth login`，设备码） | 员工自己关联的应用与登录得到的 user token | lark-cli 把配置与登录状态保存在员工工作区专用目录（`HOME` 指向它，ADR-402；平台只记"已授权"标记）；不使用 "登录方式" 里的应用凭据 |
| 钉钉 | "用钉钉账号授权"（唯一方式）；管理员未在钉钉后台开通时提示找管理员 | 员工设备码授权 | CLI 的配置和凭据目录放在员工工作区的专用目录（`DWS_CONFIG_DIR` + `DWS_KEYCHAIN_DIR`） |
| 企业微信 | "扫码授权"（唯一方式，ADR-493）：`auth init --noninteractive --no-browser` 打印 `work.weixin.qq.com` 上的扫码链接，员工用企业微信扫码绑定一个智能机器人 | 员工扫码得到的授权 | wecom-cli 把授权保存在员工工作区专用目录（`WECOM_CLI_CONFIG_DIR`）；不使用 "企业机器人" 里的问答机器人凭据 |
| 腾讯会议 | "用我的腾讯会议账号授权"（唯一方式，ADR-498）：`auth login --no-browser` 打印 `authorize url: <meeting.tencent.com 上的链接>`，员工打开链接登录确认（命令最多等 5 分钟） | 员工登录得到的凭据 | tmeet 把加密后的凭据保存在员工工作区专用目录（`TMEET_CLI_CONFIG_DIR`、`TMEET_CLI_DATA_DIR`，`HOME` 也指向它）；授权失效提示 `user config is empty` / `user identity expired` / `refresh token failed` 转 "需要重新授权"。tmeet 没有 `--dry-run`，驱动实现 `ConnectorWithoutDryRun`：`connector_send` 确认前不预演、不执行，只按分类表与参数生成确认卡 |

- 设备码 / 扫码授权由平台代为展示：助理或连接器页触发登录命令，平台把链接或二维码显示在卡片上，员工完成后平台轮询到结果自动完成（不需要点"我已授权"，ADR-404）。
- 三项功能互不依赖（ADR-493）：**连接器**是厂商官方命令行工具，员工各自授权后给助理用；**登录方式**（企业应用 / 服务号）用于扫码登录、通讯录同步与消息通知；**企业机器人**是问答机器人。连接器不读取后两者的任何凭据。
- 专用目录：员工工作区 `.zeokeel/connectors/<名称>/`。飞书、钉钉、企业微信、腾讯会议的个人凭据由厂商工具保存和续期，平台的 `connector_account` 只记状态与标记（与原设计"个人 token 加密存平台"不同：飞书刷新令牌一次性，平台另存一份会与工具冲突，ADR-402）。
- 凭据只在执行连接器命令时注入（第 5.3 节的专用工具），普通 `bash` 工具的环境里没有。这样平台能可靠地看到每一次连接器调用，不靠解析任意 shell 脚本。
- 钉钉 token 绑定 MAC 地址：第 2 期开头实测；若沙箱重建后失效，给每个员工的沙箱固定网卡地址。

### 5.3 助理如何调用连接器

新增两个 Agent 工具，替代"在 bash 里直接敲 CLI"：

| 工具 | 用途 | 行为 |
|---|---|---|
| `connector_run` | 执行**一条**连接器命令 | 入参 `{connector, argv[]}`。平台按分类表判定：只读、对内写直接在沙箱里执行并返回 JSON；对外命令不执行，返回"请改用 `connector_send`" |
| `connector_send` | 提交**一批**对外动作 | 入参 `{connector, items:[{argv[], note}]}`。平台对每项加 `--dry-run` 预演、解析目标和内容、汇总成一张确认卡；员工确认后按原 argv 逐条执行，返回逐项结果 |

`commands.yaml` 分类表：

```yaml
- match: ["im", "+messages-send"]       # argv 前缀匹配
  kind: outbound                         # read | self_write | outbound | blocked
  target: { flags: ["--chat-id", "--user-id"], resolve: lark_name }   # 从哪些参数取目标，如何换成名称
  content: { flags: ["--text", "--markdown", "--content", "--file", "--image"] }
  confirm_flag: null                     # 确认后需要追加的参数（钉钉为 --yes，飞书邮件为 --confirm-send）
- match: ["mail", "+send"]
  kind: outbound
  target: { flags: ["--to", "--cc", "--bcc"] }
  content: { flags: ["--subject", "--body", "--body-file", "--attach"] }
  confirm_flag: "--confirm-send"
```

- 表里没有的命令：**待定 D3**（建议按对外处理）。
- `blocked`：钉钉 contact 管理员级命令等，直接拒绝并说明。
- 飞书的分类表由其 `schema` 输出生成初稿后人工校对；钉钉、企业微信人工维护。
- 厂商工具自己的把关（飞书退出码 10、钉钉 `confirmation_required`）不再让模型处理：员工在平台确认后，平台按 `confirm_flag` 追加参数。

#### 5.3.1 `connector_run` 的实现（第七轮 r7cli，ADR-401～404，迁移 0055 为空占位）

- 分类（ADR-401）：命令词 = argv 开头到第一个 `-` 参数之前；`match` 前缀匹配、可选 `when_flags`，第一条命中为准；表里没有的、以选项开头的一律对外（定案 D3）；`--help` 只读。分类表在 `deploy/connectors/<名称>/commands.yaml`，`ClassifyConnectorCommand` 与 `connector_send`（r7gate）共用。
- 工具：~~`connector_guide(connector)` 读 `guide.md`~~（第七轮 r7pack 并入 `load_skill("<名称>/overview")`，旧名保留为兼容别名、不再下发，ADR-420）；`connector_run(connector, argv[], description?)`。系统提示【连接器】小节每个连接器一行（名称、简介、状态备注），沙箱未启用或没有可见连接器时不下发；没有发送闸门时不下发 `connector_send`，提示把对外内容交给员工。
- 执行：只读、对内写在员工的对话运行时里执行 `<程序> argv…`（对内写自动补 `confirm_flag`），挂载连接器目录、注入驱动给出的凭据（ADR-403），60 秒超时；返回 `{ok, exitCode, data|output, stderr, error?}`，stdout 是 JSON 时原样放进 `data`。对外不执行，返回 `use_connector_send`；屏蔽返回原因；表外命令说明"按对外处理"。
- 结果判定由驱动按厂商格式给出（ADR-402），推进账号状态；只读成功的结果属外部内容，任务来源追加 `external_tool`；每次调用记一条使用记录（"在飞书查看日程"）。
- 未连接 / 授权过期：任务转 `waiting_user`（问题 `connect_<名称>`，kind `connector_connect` / `connector_reauth`），授权完成后自动继续；公司没开通：说明、无按钮；微信对话里的任务只提示（ADR-404）。

#### 5.3.2 随连接器提供的技能（第七轮 r7pack，ADR-419、420，无迁移）

- **官方原文原样使用。** 三家的官方技能目录（与程序同一版本的官方源码归档；企业微信仓库无标签，固定到 1.3.6 的构建提交 `e65c6a0`；`sources.lock` 登记地址与 sha256）在构建时原样放进包内 `skills/`，正文不做任何修改，随官方版本一起升级；许可证与程序相同（飞书、企业微信 MIT；钉钉 Apache-2.0，随包 LICENSE / NOTICE）。
- **平台只写两份短文件。** `skills.yaml`：选用哪些官方目录（与分类表覆盖的业务域一致；安装登录类的 `*-shared`、开发者用途的不选）与中文名；`platform-overlay.md`：平台附加说明——所有命令经 `connector_run`、对外动作经 `connector_send` 一批提交；不要在 bash 里直接调用（bash 里没有凭据）、不安装程序、不运行官方脚本；忽略官方原文里"加 `--yes` / `--confirm-send`""直接发送、不追问""预览后不等确认"；登录授权由平台完成，不执行 `auth login`；引用文件用 `load_skill("<连接器>/<技能>/<相对路径>")` 读取。官方正文与平台规则冲突时以平台规则为准。
- **结构性约束。** 即使模型照官方原文操作也绕不过确认：凭据只在 `connector_run` 里注入（ADR-403），分类表按命令词判定、模型自带的确认参数只会让分类更严，对外命令一律转 `connector_send` 由员工确认（ADR-401、405），登录、升级命令屏蔽。测试用真实官方原文里提取的 4249 条命令写法逐条核对（`deploy/testdata/official-skill-commands.txt`），并在集成测试里模拟模型按官方原文带 `--yes` 发送、`auth login`。
- **注册与注入。** 技能随连接器包导入、随当前版本切换，不进 `platform.skill`；标识 `<连接器>/<名称>`（总览为 `<连接器>/overview`，即 `guide.md`）。连接器开放给本人（含企业应用已配置）、员工没有关掉（全局与本次对话）、连接状态可用（`available`，上次出错 `error` 仍算已授权）时，系统提示【连接器技能】每个技能一行；未开通、关掉、未授权、授权过期都不注入。`load_skill` 加载时按同样条件校验，返回"附加说明 + 官方原文"，不记 `used.skills`、不占技能名额、不降级任务来源（平台随包提供，与 `guide.md` 同等可信）。
- **企业微信分类表。** 企业微信的命令目录由云端下发、离线拿不到，分类表按官方技能原文里的命令名补齐（`calendar schedules …`、`doc contents …`、`sheet …`、`smartsheet …`、`disk files …` 等）；日程参与人写在 `--json` 里看不出，`calendar schedules create/update/cancel` 一律按对外处理。
- **界面。** 员工"我的技能"（桌面、手机）按连接器分组只读显示"随飞书连接器提供"，已生效 / 暂未生效（附"去授权"）；连接器卡片说明带几项技能；管理员技能页列出已导入连接器的全部技能。全文查看走 `platform.connector.skill.get {key}`（员工只能看开放给自己的，管理员看全部）。

### 5.4 对外发送闸门

```
助理 connector_send(一批)
   → 平台逐项 --dry-run，取目标和内容；目标 ID 换成姓名 / 群名（飞书反查、企业微信对照 sessions list）
   → 生成一张确认卡：
        通过飞书发送 12 条消息
        发给：张三、李四、王五 … 共 12 人（可展开）
        内容：<正文，可展开；每人不同时列出差异>
        [全部发送] [不发送] [这次对话里发给这些人不用再问]
   → 员工确认一次
   → 平台按确认时冻结的 argv 逐条执行；与冻结内容不一致的不执行
   → 结果回给助理：成功 N 条、失败 M 条及原因
```

- 一批只确认一次（P4）。预演失败的项（收件人不存在、多候选）在确认前就返回给助理去修正，不进确认卡。
- "这次对话里发给这些人不用再问"：键为"连接器 + 目标集合"，只在当前对话有效；发给已允许目标的子集直接执行，有新目标仍要确认。实现改用批量确认的会话规则 `assistant_conversation.batch_rules`，不用命令审批的 `command_rule`（ADR-388、407，见 5.4.2）。
- 确认有效期沿用 Agent 确认的 8 小时。
- 数据模型：现有 `pending_confirmation` 一行只冻结一次调用。新增一种"批量"确认，`args` 里冻结整批 `items`，执行器逐项执行并把逐项结果写回。不为每一项建一行。
- 审计：每条实际发出的对外动作记一条，带连接器、目标、确认来源（平台 / 微信）。

#### 5.4.1 批量确认的实现（第七轮 r7confirm，ADR-387、388，迁移 0052）

通用机制，不限于连接器发送；r7gate 只注册 "连接器对外发送" 一个执行器。

**数据。** `pending_confirmation` 新增 `kind`（`single` 默认 / `batch`）、`decided_via`（`ui` / `wechat` / `rule`）、`item_results jsonb`（逐项结果）、`progress_at`（最近一项完成的时间）。批量确认：`capability_id = platform.batch.<执行器>`（平台能力命名空间，不进幂等表），`channel = agent`、`client_id = agent:<任务>`（与单项 Agent 确认一致，任务以 `waiting_for.type = confirmation` 等待），`args` 冻结整批：

```json
{"executor":"connector_send","title":"通过飞书发送 12 条消息","action":"发送","identity":"以你本人的名义发送",
 "note":"钉钉以本人身份发出的消息不能撤回","ruleKey":"lark|<目标集合哈希>","ruleLabel":"飞书 · 张三等 12 人",
 "items":[{"target":"张三","content":"各位好……","diff":"","payload":{"argv":["im","+messages-send","--user-id","ou_1","--text","…"]}}]}
```

`args_hash` 是 `args` 的 SHA-256；执行前重新计算，不一致的不执行（"与冻结内容不一致的不执行"）。`preview` 第一段是标题（"待我处理"、通知与微信摘要用它）。`item_results = [{"index":0,"status":"done|failed","error":"…","at":"…"}]`，没有条目的项视为未执行。

**接口（`internal/platform/confirm_batch.go`）。**

| 方法 | 说明 |
|---|---|
| `RegisterBatchExecutor(name, BatchExecutor)` | 由 `cmd/zeokeel` 或领域代码在启动时注册；`BatchExecutor.ExecuteBatchItem(ctx, BatchRun, BatchItem) error` 逐项执行，返回的错误消息即该项失败原因（业务语言） |
| `CreateBatchConfirmation(ctx, BatchConfirmationInput)` | 校验（1～200 项、执行器已注册、任务属于本人且未结束），冻结并创建，有效期 8 小时；所在对话已有相同 `ruleKey` 的免确认规则时直接以 `decided_via = rule` 执行并同步返回逐项结果（`Ruled = true`），否则返回确认 ID，调用方以 `BatchConfirmationRequired(id)`（`confirmation_required` 错误，`details.confirmationId`）结束本次工具调用，任务进入等待 |
| `BatchConfirmationResults(ctx, id)` | 查询状态与逐项结果 |

**决定与执行。** 同意（平台 `platform.confirmation.decide`，或微信）后状态 `pending → approved`，立即返回；后台（`internal/run`）在任务执行占位内逐项调用执行器（每项 2 分钟超时），每项完成即写 `item_results` 与 `progress_at`，界面轮询显示 "已发送 7 / 12"。全部结束：有成功项为 `executed`，全部失败为 `failed`；`result = {"total","succeeded","failed"}`；把 `{"total","succeeded","failed","items":[{"target","status","error"}]}` 回灌任务（全部失败时按错误结果）。决定来自微信时另向微信发一条结果。进程中断：`approved` 且 `progress_at`（无则 `decided_at`）超过 5 分钟、任务也不再持有新鲜执行占位的批量确认，未执行的项记 "执行中断"，按上面的规则结束。

**重试失败的。** `platform.confirmation.retry_failed`（仅界面，本人）：批量确认已结束且有失败项时，按冻结内容只重试失败项（`executed/failed → approved → …`），不再回灌任务（任务已继续），审计照记。

**修改。** `platform.confirmation.decide` 增加 `decision = modify` 与 `instruction`（≤ 2000 字）：确认置为 `rejected`，回灌 "员工没有同意，给了新的指示：<原文>"，助理据此重新生成一张卡（旧卡作废）。界面上点 "修改" 在卡片内展开输入框并聚焦（偏离 5.7.4 "焦点放回对话输入框"：对话输入框会新起一轮任务，旧任务仍在等待，两张卡并存；放在卡片内与微信 "直接说怎么改" 是同一语义）。

**会话内免确认（ADR-388）。** 同意时勾选 "这次对话里，再发给这些人不用问我"（仅当 `ruleKey` 非空时出现），在 `assistant_conversation.batch_rules`（迁移 0052）追加 `{key, label, at}`；之后同一对话里 `ruleKey` 相同的批量确认直接执行（`decided_via = rule`），对话里该步骤照常显示逐项结果。键由执行器一方计算（连接器 + 排序后的目标集合）；规则只在该对话有效，不跨对话；管理员在连接器目录关闭 "允许会话内免确认" 时由调用方不传 `ruleKey`。

**审计。** 每一项实际执行写一条 `platform.confirmation.batch.execute`（`args`：确认、执行器、序号、目标、`via` = 平台 / 微信 / 规则、结果、失败原因；不含内容正文）；决定本身照常记 `platform.confirmation.decide`（微信决定写 `channel = wechat` 的同名审计）。

#### 5.4.2 `connector_send` 的实现（第七轮 r7gate，ADR-405～408，迁移 0056 为空占位）

代码：`internal/platform/connector_send.go`（工具与执行器 `connector_send`，`EnableConnectorSend` 由 `cmd/zeokeel` 在登记三个连接器驱动时调用）。

**提交（ADR-405）。** 入参 `{connector, items:[{argv[], note}]}`，一批 1～100 项。逐项：

| 步骤 | 规则 |
|---|---|
| 分类 | 只读、对内写 → "请改用 connector_run"；屏蔽 → 原因；表外 → 按对外处理（D3） |
| 预演 | 员工对话沙箱里执行 `argv + --dry-run`；驱动判定失败（零命中、多候选、参数错）即该项不通过；授权过期 → 重新授权卡（ADR-404）；连不上 → 整批返回 |
| 取目标与内容 | `target.flags` / `content.flags`；`--json` 按键名；正文文件读出展示（≤4000 字），附件列文件名，文件都记 SHA-256；没有内容参数时展示"将执行：<命令>" |
| 换成名称 | `lark_id`：`contact +get-user --user-id` / `im chats get --chat-id`；`lark_message`：`im +messages-mget`；`dws_dry_run`：预演输出里的名称字段；`wecom_sessions`：每批查一次 `message aibot sessions list`；没有 `resolve` 的（邮箱）原样显示；查不到即不通过 |

**任何一项不通过，整批不提交**：返回 `send_precheck_failed` 与逐项 `{index, ok, target | error}`，助理修正后整批重交（员工只看到一张完整的卡）。全部通过后调用 `CreateBatchConfirmation`：

| 卡片字段 | 取值 |
|---|---|
| 标题 / 动作词 | 都是消息："通过飞书发送 12 条消息"；都是邮件："…发送 3 封邮件"；同一种操作："通过钉钉邀请参会人（2 项）"；混合："…执行 N 项对外操作"；动作词"发送 / 执行" |
| 身份 | `identity_flag` 的值；没写时飞书公司凭据 = 公司飞书应用、个人授权 = 本人；钉钉 = 本人；企业微信 = 公司企业微信机器人 |
| 底部提示 | 钉钉有本人身份的项时固定："钉钉以你本人身份发出的消息不能撤回，请确认无误再发送" |
| 会话规则 | 见下方 ADR-407 |

工具结果：等待确认时 `{status: waiting_confirmation, confirmationId}`，任务转 `waiting_approval`，Agent 循环记录未决调用（与能力确认一致），对话里出批量确认卡（`ConfirmPanel` → `BatchConfirmView`）；步骤标题"通过飞书发送"。

**执行（ADR-406）。** 冻结的 `payload = {connector, argv, confirmFlag, targets, files, audit}`。逐项：重新取连接器执行信息 → 用冻结的 argv 重新取内容、重算文件指纹，与卡上内容或冻结指纹不一致的**不执行** → 追加 `confirm_flag`（已有不重复）→ 执行、驱动判定。结果由批量确认回灌助理（成功 N 条、失败 M 条及原因）；卡片显示进度与"重试失败的"（任务已结束时重试不再绑定任务 ID）。

**会话内免确认（ADR-407）。** 键 `connector_send|<连接器>|<排序去重的目标原始值>`；提交时在本对话规则里找覆盖全部目标的一条，找到即按规则直接执行（`decided_via = rule`，工具同步返回逐项结果并说明"没有再问"）；超集整批出卡；有看不出对象的项、或管理员关闭"允许会话内免确认"时不提供该选项。

**审计与记录（ADR-408）。** 每条执行一条 `platform.confirmation.batch.execute`（目标名称、`via` = ui / wechat / rule、结果；`detail` = 连接器与命令词，不含正文）；每条写使用记录（"通过飞书发消息：张三"，计入"对外发送次数"）。微信摘要只发要点与数量（标题、前 3 人与总数、正文 60 字、差异数、身份、不能撤回提示、回复说明、平台链接），不出现 ID 与命令。

**助理说明。** 系统提示【连接器】小节与三家 `guide.md` 都写明：同一批对外动作合成一次 `connector_send`，不要逐条提交；预演没通过按原因修正后整批重交；拒绝 / 修改后按员工要求改好再提交一次。

### 5.5 在微信里确认（改 ADR-304）

现状：规格第 21 章和 ADR-304 规定"确认一律回到平台完成，微信里不能批准任何确认或命令审批"；代码中确认决定只接受界面通道。

改为：**绑定的个人微信里可以完成所有类型的确认**——能力确认、命令审批、对外发送批量确认。理由是 P5：微信只能个人扫码绑定，对面就是本人，等同于本人在平台操作。

| 项 | 规则 |
|---|---|
| 推送 | 任务进入等待确认时，给绑定的微信发一条摘要：做什么、对象、内容要点，以及怎么回复。不论任务在微信、网页还是手机上发起都推（网页 / 手机发起的在员工开启 "在微信里提醒我" 时推，默认开）；这是网页发起的对话唯一会推到微信的内容（第八轮 r8notify，ADR-429，第 21.12.5 节） |
| 同意 | 整条消息是"同意 / 确认 / 可以 / 发送 / 好 / ok"之一（去空白和标点后精确匹配） |
| 拒绝 | 整条消息是"不同意 / 取消 / 不发 / 拒绝"之一 |
| 其他回复 | 当作给助理的新指示：原确认作废，内容交给助理继续（例如"去掉王五再发"） |
| 多个待确认 | 摘要带编号；回复"同意"只作用于最近一条；"同意 2"指定某一条；"全部同意"作用于全部 |
| 有效期 | 与平台内确认相同；过期后回复"同意"得到提示"这项已过期" |
| 两边同步 | 平台和微信任意一处决定即生效，另一处显示"已在微信 / 平台处理" |
| 长内容 | 微信里只发要点和数量，附"在平台查看完整内容"；仍可直接回复同意 |

实现要点：确认决定新增一个来源"绑定的个人微信"，与界面通道并列；其余通道（MCP、流程、服务账号）仍不能决定。入站处理里，"有待确认"优先于"有待回答的提问"。

规格变更：改 21.12（微信）、10.6.1（确认原则）、ADR-304；待定问题 Q6（IM 里能否批准）关闭。

**实现（第七轮 r7confirm，ADR-389、390）**：规则细节见第 21.12.5 节 "在微信里确认"。要点：
- 决定来源新增 `wechat`（`pending_confirmation.decided_via`），与界面通道并列；MCP、流程、服务账号仍不能决定（第 10.6.1 节）。只能决定**已推送到该微信**的项（登记在 `agent_wechat_pending`），不能在微信里处理 MCP 客户端发起的确认。
- 需要重新认证的确认仍回平台。
- 微信里 "同意" 后的确认卡在平台显示 "已在微信处理"；平台先处理的，微信里回复得到 "这项已在平台处理过了"。

### 5.6 接入方式盘点：哪些要登录、哪些要 OAuth、MCP 支持到哪

连接一个外部系统，员工要做的事只有下面六种之一。界面按"员工要做什么"来设计，不按技术协议分类。

| # | 接入方式 | 员工要做的事 | 适用 | 平台现状 |
|---|---|---|---|---|
| A | 企业凭据，无需个人授权 | 什么都不用做，管理员开通即可用 | 企业微信 CLI（机器人身份）；飞书 CLI 的 bot 身份 | 凭据存储已有（`platform.idp`），连接器侧新建 |
| B | 设备码授权 | 点"授权"→ 平台显示链接和二维码 → 在手机或浏览器里同意 → 自动完成 | 飞书 CLI 个人身份；钉钉 CLI | 新建 |
| C | 扫码绑定 | 点"绑定"→ 用 App 扫平台显示的二维码 → 手机上确认 | 个人微信 | 已实现（微信） |
| D | 浏览器 OAuth 跳转（授权码 + PKCE） | 点"授权"→ 新窗口打开对方登录页 → 同意 → 自动回到平台 | 支持 OAuth 的 MCP 服务 | **部分**：管理员登记的外部服务已支持（手工填授权地址、令牌地址、Client ID，每人各自授权，`internal/federation/oauth.go`）；**个人 MCP 不支持** |
| E | 令牌 / 请求头 | 粘贴对方系统给的访问令牌 | 内网自建 MCP、只发 API Key 的服务 | 已实现（个人 MCP） |
| F | 账号密码登录的网页系统 | 在自己浏览器里登录，助理通过浏览器桥操作 | 没有 API 的老系统 | 已实现（BrowserBridge）；**不属于连接器，平台不保存密码** |

**MCP 的授权支持现状与缺口**

| 能力 | 管理员登记的外部服务 | 个人 MCP 连接 |
|---|---|---|
| 无鉴权 | 支持 | 支持 |
| Bearer 令牌 / 自定义请求头 | 支持（apikey） | 支持 |
| OAuth 授权码 + PKCE，每人各自授权 | 支持，但授权地址等要管理员手工填 | **不支持** |
| 按 MCP 规范自动发现授权服务器（服务端返回 401 + `WWW-Authenticate`，读取受保护资源元数据和授权服务器元数据） | **不支持** | **不支持** |
| 动态客户端注册（不用事先去对方后台申请 Client ID） | **不支持** | **不支持** |
| 令牌到期自动刷新 | 支持 | 不涉及 |

影响：现在主流的公开 MCP 服务（各类 SaaS 提供的远程 MCP）大多只接受 OAuth 并要求自动发现或动态注册，员工在"我的 MCP 连接"里**连不上**，只能连内网自建或发静态令牌的服务。

本设计补上这一块（并入第 1 期）：

1. 添加 MCP 连接时只填名称和地址。平台先探测：能直接连 → 完成；返回 401 且带授权元数据 → 走方式 D；否则提示填令牌（方式 E）。
2. 自动发现授权服务器；对方支持动态注册时自动注册客户端，不支持时让员工填 Client ID（高级选项）。
3. 复用管理员侧已有的授权码 + PKCE、令牌交换与刷新逻辑（`internal/federation/oauth.go`），回调地址是平台自己的 `<public_url>/federation/mcp-callback`，所以**员工的浏览器要能同时访问平台和对方服务**；平台服务器要能访问对方的元数据、注册和令牌地址。
4. MCP 授权规范已于 2026-12-16 对照原文核实（见 5.6.1），按 2025-11-25 版实现，兼容 2025-03-26 版的旧服务。

#### 5.6.1 自定义连接（MCP）的授权实现（r7mcpauth，ADR-377～380，迁移 0050）

**规范核实结果**（原文：modelcontextprotocol.io/specification/2025-11-25/basic/authorization 与 2025-03-26 版同名页，2026-12-16 阅读）：

| 项目 | 规范原文要求（2025-11-25） | 平台实现 |
|---|---|---|
| 受保护资源元数据（RFC 9728）发现 | 服务端 401 的 `WWW-Authenticate` 带 `resource_metadata` 时用它；没有时客户端**必须**按顺序尝试：① `https://<主机>/.well-known/oauth-protected-resource/<MCP 地址的路径>` ② `https://<主机>/.well-known/oauth-protected-resource` | 同左。元数据必须含非空 `authorization_servers`，取第一个 |
| 授权服务器元数据发现 | 签发者地址**带路径**（如 `https://auth.example.com/tenant1`）时按序尝试：① `/.well-known/oauth-authorization-server/tenant1` ② `/.well-known/openid-configuration/tenant1` ③ `/tenant1/.well-known/openid-configuration`；**不带路径**时：① `/.well-known/oauth-authorization-server` ② `/.well-known/openid-configuration` | 同左，第一个返回 200 且有授权、令牌地址的为准 |
| 旧版服务（2025-03-26） | 没有资源元数据；授权服务器就是 MCP 地址去掉路径后的根地址，元数据在 `<根>/.well-known/oauth-authorization-server` | 受保护资源元数据两处都取不到时，再试这一处；取到即按授权服务器使用。旧版"元数据也没有时用默认 `/authorize`、`/token`"**不采用**——会把只发静态令牌的服务误判为要跳转授权 |
| PKCE | 必须用 S256；授权服务器元数据缺 `code_challenge_methods_supported` 时**必须拒绝** | 列表存在但不含 `S256` → 不支持；字段缺失时：经资源元数据发现的拒绝，旧版服务放行（旧版规范要求 PKCE 但没有该字段的约定）。不支持时按"需要令牌"处理 |
| `resource` 参数（RFC 8707） | 授权请求和令牌请求**都必须**带，取 MCP 服务的规范地址（小写协议与主机、无片段、通常不带结尾 `/`） | 资源元数据给出 `resource` 时用它，否则用规范化后的 MCP 地址；授权、换令牌、刷新都带 |
| 权限范围（scope） | ① 401 的 `WWW-Authenticate` 里的 `scope` ② 没有时用资源元数据的 `scopes_supported` 全部 ③ 都没有就不带 | 同左 |
| 客户端登记 | 建议顺序：预先登记的 Client ID → Client ID 元数据文档（`client_id_metadata_document_supported`）→ 动态注册（RFC 7591，`registration_endpoint`）→ 让用户手填 | 员工在高级选项填的 Client ID → 动态注册 → 让员工填。**不做** Client ID 元数据文档：它要求对方授权服务器能从公网取到平台的 HTTPS 地址，内网部署通常做不到（ADR-378） |
| state | 客户端应使用并校验 `state`，不匹配的结果丢弃 | 每次授权随机 32 字节，库里只存哈希；回调时按"哈希 + 本人 + 未过期 + 仍在等待"消费，一次有效 |
| 令牌使用 | 每个请求都带 `Authorization: Bearer`；不得放在查询串；无效或过期返回 401 | 同左；调用时收到 401 先强制刷新一次再重试 |

**探测结果**（`platform.federation.mine.connect`，不保存连接）：

| 结果 | 条件 | 员工看到 |
|---|---|---|
| `ready` | 不带凭据（或带员工填的令牌、请求头）能列出工具 | 工具列表 + [完成]（完成时才保存） |
| `authorize` | 401，发现到授权服务器且支持 PKCE，已有 Client ID（手填或动态注册成功） | "这个服务需要你登录授权" [去授权] |
| `need_client_id` | 发现到授权服务器，但不支持动态注册（或注册被拒），员工也没填 Client ID | "这个服务需要先在对方后台登记应用"，展开高级选项，显示要登记的回调地址（可复制）；也可以改填令牌 |
| `need_token` | 401 / 403 但没有授权元数据，或授权服务器不支持 PKCE | 令牌输入框（方式 E） |
| `unreachable` | 其他连接失败 | 业务化原因 + [重试] |

**授权流程（不留半成品，ADR-379）**：探测为 `authorize` 时只创建一条"授权流程"记录（`fed_personal_oauth_flow`：名称、地址、发现结果、加密的 PKCE verifier、请求头与应用密钥，10 分钟有效），**授权成功后才创建连接**。

```
[连接] → connect → {result: authorize, flowId, authorizeUrl}
[去授权] → 浏览器新窗口打开 authorizeUrl（被拦截时显示"点这里打开授权页"链接）
对方同意 → 跳回 <public_url>/federation/mcp-callback?state&code
回调页 → mine.auth.finish {state, code}：消费 state → 换令牌（带 code_verifier、redirect_uri、resource）→ 加密保存 → 读取工具 → 创建连接
       → 通知原页面（postMessage）并自动关闭窗口；没有原页面时显示"授权完成，可以关闭这个页面"
原页面 → 每 2 秒查 mine.auth.status {flowId}；同时检测授权窗口是否被关闭
       → done：显示"已授权，读取到 N 个工具" [完成]
       → 窗口关了仍是 waiting：停在"还没有完成授权" [重新打开授权页]
       → failed：显示原因（拒绝授权、对方没有完成授权）[重试]
[取消] → mine.auth.cancel 删除流程记录，不留下任何连接
```

**令牌与过期（ADR-380）**：访问令牌、刷新令牌、动态注册得到的应用密钥都以平台 DEK 加密存在 `fed_personal_server`；到期前 60 秒自动刷新（带 `resource`），刷新得到新的刷新令牌时替换。刷新被拒（`invalid_grant`）、没有刷新令牌而访问令牌已过期、或刷新后对方仍返回 401 → 连接标记"需要重新授权"（`needsReauth = true`）：

- 卡片显示橙点"需要重新授权"和 [重新授权] 按钮（`mine.reauthorize {id}` 沿用保存的授权服务器和 Client ID，授权完成后更新凭据、清除标记、刷新工具）。
- 助理调用该连接的工具时，工具结果为 `{"error": {"code": "reauth_required", "message": "「<连接>」的授权已过期，需要你重新授权", "hint": …}}`；时间线事件 `tool_result` 额外带 `reauth = {kind: "mcp", connectionId, connection, url}` 和 `connectUrl = url`，`url` 为 `/me/mcp-connections?reauthorize=<id>`（连接器页上线后由 r7connfw 改指向"我的连接器"）。前端据此显示重新授权入口；通用的对话卡片与"授权后自动继续"由 r7cli 实现。
- 对方服务连不上、令牌地址超时等不是授权问题的失败，不标记过期，按"对方服务连不上"处理。

**能力（新增，均仅界面、已登录本人）**：

| 能力 | Kind | 输入 → 输出 |
|---|---|---|
| `platform.federation.mine.connect` | mutation | `{title, url, transport?, token?, headers?, clientId?, clientSecret?}` → `{result, tools?, toolCount?, error?, flowId?, authorizeUrl?, expiresAt?, callbackUrl}` |
| `platform.federation.mine.reauthorize` | mutation | `{id}` → `{flowId, authorizeUrl, expiresAt}` |
| `platform.federation.mine.auth.finish` | mutation | `{state, code?, error?}` → `{status: done \| failed, connection?, error?}`；state 无效或过期时返回校验错误 |
| `platform.federation.mine.auth.status` | query | `{flowId}` → `{status: waiting \| done \| failed \| expired, connection?, error?}` |
| `platform.federation.mine.auth.cancel` | mutation | `{flowId}` → `{flowId, cancelled}` |

`token`、`headers`、`clientSecret`、`code` 为一次性密钥输入。连接视图新增 `authKind`（`static` 令牌 / 请求头或无，`oauth` 登录授权）与 `needsReauth`。已授权（`oauth`）的连接不能改地址（改地址等于换一个服务，请删除后重新添加），也不能再填令牌。

**表（迁移 `0050_personal_mcp_oauth`）**：`fed_personal_server` 增加 `auth_kind`、`oauth_config`（发现结果与 Client ID，非机密）、`oauth_client_secret`、`oauth_access`、`oauth_refresh`（密文）、`oauth_expires_at`、`oauth_expired`；新表 `fed_personal_oauth_flow`（见迁移文件）。

#### 5.6.3 内置推荐连接（ADR-497）

平台内置三个厂商官方托管的远程 MCP 服务，默认对所有员工显示在 "自定义连接" 组的 "推荐连接" 里（管理员关闭个人 MCP 连接时不显示）：

| 键 | 名称 | 地址 |
|---|---|---|
| `notion` | Notion | `https://mcp.notion.com/mcp` |
| `tencent-docs` | 腾讯文档 | `https://docs.qq.com/openapi/mcp` |
| `linear` | Linear | `https://mcp.linear.app/mcp` |

- 列表来自 `internal/federation/presets.go`（`MCPPresets`），由 `platform.federation.mine.list` 的 `presets` 返回；员工已有同地址（忽略大小写与末尾 `/`）的连接时，界面不再推荐这一项。
- 点 "连接" 打开添加向导，名称与地址已填好；之后与员工自己添加的连接完全一样：`mine.connect` 探测 → 自动发现授权服务器、动态注册客户端 → 员工用自己的账号授权 → 创建个人连接（第 5.6.1 节）。三家都返回 401 + `resource_metadata`，都支持动态注册与 PKCE S256（2026-12-21 从演示服务器实测）。
- 来源：DeepSeek dsh 0.3.0-rc.4 内置连接器 `@deepseek-ai/dsh-notion`、`-tencent-docs`、`-linear`（同样只注册托管 MCP 地址，由 MCP 管理器负责 OAuth）。dsh 的另一个连接器腾讯会议是命令行工具（`@tencentcloud/tmeet`），按命令行连接器接入（第 5.2 节，ADR-498）。

#### 5.6.2 命令型自定义连接：在员工电脑环境里按需启动（r7stdio，ADR-413～416，迁移 0058）

很多 MCP 服务的说明只给一条启动命令（`npx -y …`、`uvx …`、`python -m …`），没有网络地址。这类服务在员工自己的电脑环境（第 20 章的沙箱）里运行：用员工自己的身份、工作区、HOME 与环境变量，平台经进程的标准输入输出与它说 MCP。

**添加（界面）**：自定义连接的添加向导顶部切换"网络地址 / 在我的电脑环境里运行"。后者填名称（可选，默认取包名）、启动命令或粘贴的配置片段（`{"command","args","env"}`，可带外层 `mcpServers` / `servers`，或 `"名称": {...}` 片段；多个服务时选一个；片段是 `url` 时提示切回网络地址）、环境变量（值加密保存、不回显，修改时留空表示保留原值）；"更多设置"里是离线安装包与每次调用的等待时间（5～600 秒，默认 60）。边输入边识别（`stdio.parse`），显示"识别为：npm 包 xxx · 第一次会安装到你的工作区 .zeokeel/mcp/…"。点"安装并连接"后后台安装，界面轮询；装好显示工具列表；失败显示业务化原因与"查看日志"。员工侧文案不出现 stdio、沙箱、token 等技术词。

**识别规则（ADR-413）**：只解析为参数数组（支持单双引号与反斜杠，不经 shell；开头的 `KEY=VAL` 当环境变量）。

| 写法 | 类型 | 安装（工作区 `.zeokeel/mcp/<短名>/`） | 启动 |
|---|---|---|---|
| `npx [-y] [-p 包] 包[@版本] 参数…` | npm | `npm install --prefix <目录>/npm 包`（离线：本地 .tgz） | `npm exec --prefix <目录>/npm --offline --yes -- 包名 参数…`，PATH 前置 `<目录>/npm/node_modules/.bin` |
| `uvx [--from 包] [--with x] [--python v] 命令 参数…`、`uv tool run …` | uv | `uv tool install`，工具目录、命令目录、缓存、Python 都在 `<目录>/uv`（离线：`--no-index --find-links`） | `<目录>/uv/bin/<命令> 参数…` |
| `python[3] -m 模块 参数…` | python | `python3 -m venv <目录>/venv` + `pip install 包`（包名默认由模块名推出；`PIP_USER=0`） | `<目录>/venv/bin/python -m 模块 参数…` |
| `node 脚本 参数…` | node | 不安装（脚本相对路径按工作区解析） | 原样 |
| 其他命令 | command | 不安装（管理员预装或员工自己装好的程序） | 原样 |

安装只做一次（改了命令或离线包、或点"重新安装"才重装）；装好后启动一次读取工具列表，存入 `fed_personal_server.tools`。软件源不写死：沙箱执行时平台注入的 `NPM_CONFIG_REGISTRY`、`PIP_INDEX_URL`、`UV_DEFAULT_INDEX` 等（ADR-418）照常生效，连接自己的同名环境变量优先。

**运行（ADR-414）**：每个员工最多一个 MCP 运行时（`user_runtime.purpose = 'mcp'`，会话 ID 由员工 ID 确定性派生），与员工对话的运行时同一 uid、同一工作区与 HOME、同一镜像，改动层独立；这个员工所有命令型连接的长驻进程都在这个运行时里**并发**运行，只在真正使用时才占资源。长驻进程不取运行时的执行锁（沙箱层只在准备会话目录时短暂持锁），每个进程用自己的一套出网接入（veth/nft 按会话命名，共用会冲突），进程结束即释放；每个进程用**执行级私有改动层**（overlayfs 不允许多个挂载共用同一 upper，共用时第二个进程偶发起不来——集成验证中由 TestIntegrationConcurrentProcs 发现），它对根文件系统的改动随进程结束丢弃，需要持久的数据一律写工作区；安装、删除安装目录这类短命令照常排队取锁，所以进程运行期间安装别的连接不受影响。一个进程崩溃只影响它自己的连接。进程由 `ExecRuntime` 的长驻模式拉起（stdin 为管道，stdout / stderr 流式转出），平台用 MCP 官方 Go SDK 的 `IOTransport` 建会话。助理第一次调用这个连接的工具时才启动；运行时已被回收则自动重建；时间线先显示"正在启动「xx」…"，结果到达后换成工具标题。登录状态等数据写在 HOME（工作区），重启后保留。

**回收（ADR-415）**：MCP 运行时照常空闲回收与 8 小时 TTL：所有进程都没有在途调用、并且超过空闲时长（30 分钟，从任一连接的最后一次调用算起）时整个运行时回收，进程一起关闭；之后哪个连接先被调用就先拉起哪个（运行时随之重建），其它连接等到被调用时再启动；不参与"每员工至多一个空闲运行时"的取代规则。长驻进程本身不算"在途命令"；进程里有调用在途时算，不做空闲回收。TTL 是硬上限：到期时在途的调用失败，按下面的崩溃规则处理。

**不取消沙箱时间限制的理由**：沙箱的 8 小时 TTL 与空闲回收是平台资源与隔离的底线（防止员工离开后进程无限占用内存、限制泄露面、保证镜像与安全更新能落到每个运行时）。MCP 服务基本是无状态的请求—应答，需要保存的状态（登录、缓存）都在工作区里，重启的代价只是一次几秒的冷启动；为它开"永不回收"的口子收益小、风险大，也会让运维无法预期资源占用。

**崩溃与超时（ADR-416）**：进程意外退出时自动重启一次：只读工具（`readOnlyHint`）重试，成功即返回；有副作用的工具不重试，提示"这次操作可能没有完成，请先确认结果再决定是否重试"；重启后仍失败给业务化错误（附 stderr 最后一行）。每次调用单独计时（连接设置，默认 60 秒），不受 bash 超时影响；超时只放弃这次调用，进程保留。启动 + 握手最长 90 秒。启动失败区分：找不到命令（提示检查命令或请管理员预装）、启动后马上退出（附 stderr 最后一行，例如缺少密钥）、迟迟没有响应。安装失败按日志归纳：找不到这个包、连不上软件源、安装超时、电脑环境里没有 npm/uv 命令、空间不够。

**日志**：每个连接保留最近 64 KB 运行日志（stderr 与启动 / 结束记录，平台实例内存），进程结束时尾部 16 KB 写入 `run_log`；最近一次安装日志写入 `install_log`。"查看最近日志"只给连接的主人（能力按 owner 过滤）。卡片显示命令、运行中（启动时间）/ 未运行（上次启动与结束原因，如"电脑环境空闲回收时关闭"）、安装中、安装失败，操作有"修改""重新安装""查看最近日志""删除"。卡片上的状态与日志按连接分别显示。删除时停这个连接的进程、在员工电脑环境里删除安装目录；员工已没有别的连接进程在运行时顺手停掉 MCP 运行时，否则保留。

**能力（仅界面，`RequireLoggedIn`，handler 以 owner_id = 调用者过滤）**：

| 能力 | 类型 | 说明 |
|---|---|---|
| `platform.federation.mine.stdio.parse` | query | `{input, pick?}` → `{kind, commandLine, package, needsInstall, installDir, title, env, choices, remoteUrl}`，不保存 |
| `platform.federation.mine.stdio.add` | mutation | `{title?, input, pick?, env?, offline?, timeoutSec?}` → 连接视图（`stdio.installState = installing`），后台安装 |
| `platform.federation.mine.stdio.update` | mutation | `{id, title?, input?, pick?, env?(值为 null 保留原值), offline?, timeoutSec?}`；命令或离线包变化时重新安装，只改环境变量时下次调用重启 |
| `platform.federation.mine.stdio.reinstall` | mutation | `{id}`：停进程、重新安装、读工具 |
| `platform.federation.mine.stdio.restart` | mutation | `{id}`：重新启动没能启动的连接（不需要安装的 command / node），停进程后重新读工具，不重新安装；需要安装的连接返回 `invalid_argument`，提示重新安装 |
| `platform.federation.mine.stdio.logs` | query | `{id}` → `{installLog, runLog, live}` |

`env`、`input` 为一次性密钥输入。连接视图的 `transport` 为 `stdio`，`url` 为空串，新增 `stdio = {kind, commandLine, package, envNames, installState, installedAt, lastStartedAt, running, lastExit, lastExitAt, installDir, offline, timeoutSec, needsInstall}`。员工未启用电脑环境（管理员没开沙箱或自检禁用）时不能添加，已有的命令型连接不提供给助理。

**启动失败与安装失败**：不需要安装的连接（`needsInstall = false`）处于 `failed` 只可能是没能启动。这类连接在以下三种情况下都会重新尝试启动，不需要重新安装：员工重新打开开关（`mine.update enabled: false → true`，状态先回到 `installing`）、员工点「重新启动」（`stdio.restart`）、助理下一次调用（调用前同步重试一次，仍失败时返回 unavailable，提示重新启动）。需要安装的连接 `failed` 时，界面主操作仍是「重新安装」。

**表（迁移 `0058_personal_mcp_stdio`）**：`fed_personal_server` 的传输方式加 `stdio`，新增 `stdio`（定义 jsonb，不含环境变量的值）、`stdio_env`（密文）、`stdio_env_names`、`install_state`、`install_log`、`installed_at`、`last_started_at`、`last_exit_at`、`last_exit`、`run_log`；`user_runtime` 新增 `purpose`（`session` / `mcp`）。

**离线环境（管理员操作）**：

1. 员工上传：在可以上网的电脑上 `npm pack <包>@<版本>`（得到 `.tgz`；包有依赖时需要用 `npm pack` 打出依赖或使用企业私有源）或 `pip download <包> -d dir`（得到 `.whl`，含全部依赖），在"我的文件"上传，添加连接时在"更多设置 → 离线安装包"填路径（如 `uploads/server.tgz`，一行一个）。npm 安装本地 tgz；uv / pip 用 `--no-index --find-links <所在目录>`，依赖必须一起上传。
2. 企业私有源：在管理端"运行环境 → 软件源"把 npm 源 / PyPI 源改成内网 Nexus / Artifactory（ADR-418），员工照常写 `npx -y 包`。
3. 管理员预装：把服务装进沙箱基础镜像（`deploy/rootfs` 的 `ROOTFS_EXTRA_PACKAGES` / `ROOTFS_EXTRA_PIP_PACKAGES`，或在构建脚本里 `npm install -g`），员工写命令名（类型为"其他命令"，不安装）。

### 5.7 界面规划

#### 5.7.1 入口与信息结构

| 位置 | 内容 |
|---|---|
| 员工侧栏"连接器"（原"我的 MCP 连接"改名、上移到技能旁边） | 我的连接器页 |
| 侧栏底部微信状态 | ~~保留"已绑定 / 未绑定"~~ 第八轮起侧栏不再单独显示微信（ADR-424），绑定状态只在连接器页的微信卡片 |
| 对话输入框下侧工具行（第九轮 ADR-444，WorkBuddy 方式；撤销 ADR-426、443 的顶栏入口） | "本次对话使用的连接器"：输入框下侧、附件按钮旁显示本对话在用的连接器小图标（最多 3 个、不叠放，多出 "+N"；全部关闭时连接器图标 + 小红点；有待授权的在图标后警示色提示 "待授权"）；点开在菜单里看每个系统的图标与名称、逐个开关（只作用于本对话）、对失败的连接 "去查看"、对待授权的 "去授权" / "重新授权" 与 "管理连接器" **修订（ADR-502）**：只显示已授权、本对话在用的连接器与授权未过期的自定义连接，不再提示 "待授权"、菜单里不再给 "去授权"（授权在连接器页）；只有没授权的连接器时不显示入口。 |
| 对话正文 | 需要连接时的内嵌卡片、对外发送确认卡（见 5.7.3、5.7.4） |
| 手机"我的" | 连接器入口：能看状态、开关、完成授权和绑定；添加自定义 MCP 只在桌面做 |
| 管理后台"集成"分组（新） | 企业应用、连接器目录、企业机器人三页；原"身份源"页保留登录相关设置，凭据区改为引用企业应用 |

#### 5.7.2 我的连接器页

分三组，每个连接器一张卡片：

```
我的连接器

在哪里找助理
┌ 微信 ──────────────────────────────── ● 已绑定 ┐
│ 在微信里和助理对话、接收提醒、回复"同意"完成确认   │
│ 提醒：开 ▣    [解除绑定]                          │
└────────────────────────────────────────────────┘

助理能去办事的地方
┌ 飞书 ──────────── ● 已连接 ┐ ┌ 钉钉 ─────────── ○ 未连接 ┐ ┌ 企业微信 ──── ● 可用 ┐
│ 通过公司飞书               │ │ 需要你用钉钉账号授权一次   │ │ 管理员已开通，无需授权 │
│ 消息 · 邮件 · 日历 · 审批   │ │ [授权]                     │ │ 消息 · 日程 · 文档     │
│ 最近使用：今天 10:32        │ └────────────────────────────┘ └───────────────────────┘
│ [详情]                     │
└────────────────────────────┘

自定义连接（MCP）
┌ 工单系统 ──────── ● 已连接 ┐   [＋ 添加连接]
│ 8 个工具  [详情]           │
└────────────────────────────┘
```

卡片状态统一为五种，文案固定：

| 状态 | 显示 | 主按钮 |
|---|---|---|
| 可用 / 已连接 | 绿点 | 详情 |
| 未连接 | 灰点 + 一句"需要你做什么" | 授权 / 绑定 |
| 授权已过期 | 橙点"需要重新授权" | 重新授权 |
| 连接出错 | 红点 + 业务化原因（连不上、被对方拒绝） | 重试 / 查看原因 |
| 管理员未开通 | 灰色卡片"管理员还没有开通" | 无按钮 |

卡片详情（右侧抽屉）：连接方式、能做的事（按"只读 / 改我的东西 / 对外发送"三组列出，对外发送标注"发送前会让你确认"）、最近 10 次使用记录、本连接器的免确认规则（可撤销）、断开连接。

#### 5.7.3 各接入方式的交互

**A 企业凭据**：没有交互。卡片直接是"可用"。

**B 设备码授权（飞书个人身份、钉钉）**

```
点 [授权]
 → 弹窗：
     用钉钉账号授权
     ┌─────────┐   1. 用手机钉钉扫码，或在浏览器打开下面的链接
     │ 二维码   │   2. 确认授权
     └─────────┘   https://…   [复制链接] [在新窗口打开]
     正在等待你授权…（9:42 后过期）            [取消]
 → 平台每 3 秒查一次结果；成功后弹窗变为"已连接"，2 秒后自动关闭
 → 过期：按钮变"重新获取"；对方拒绝：显示原因
```

- 钉钉组织未开通 CLI 访问：弹窗直接说明"公司钉钉还没有开通，需要管理员在钉钉后台开启"，并给出"通知管理员"按钮（发站内通知）。
- 手机上：不显示二维码，只给"打开钉钉授权"按钮。

**C 扫码绑定（微信）**：沿用现有流程，位置移到微信卡片。

**D 浏览器 OAuth（MCP）**

```
[＋ 添加连接] → 只填名称和地址 → [连接]
 → 平台探测
     · 直接可用        → 显示工具列表 → [完成]
     · 需要登录授权    → "这个服务需要你登录授权" [去授权]
                         → 新窗口打开对方登录页 → 同意 → 窗口自动关闭
                         → 原页面显示"已授权，读取到 N 个工具" → [完成]
     · 需要令牌        → 显示令牌输入框（方式 E）
     · 连不上          → 业务化原因 + [重试]
```

- 弹窗被浏览器拦截时，显示"点这里打开授权页"的链接。
- 授权窗口关闭但没完成：原页面停在"还没有完成授权"，可再点。
- 高级选项（默认折叠）：传输方式、Client ID、自定义请求头。

**E 令牌**：沿用现有表单，作为 D 的后备分支。

**授权过期的处理**（所有方式通用）：
- 助理用到时发现过期：对话里出内嵌卡片"飞书授权已过期 [重新授权]"，任务进入等待；授权完成后自动继续，不用重新提问。
- 连接器页卡片变橙点；到期前不做提前提醒，避免打扰。
- 微信里：发一条"飞书授权已过期，请到平台重新授权"（微信里不能完成第三方授权）。

#### 5.7.4 对话里的交互

**用到一个没连接的连接器**

```
员工：帮我看下明天飞书上有什么会
助理：┌ 需要连接飞书 ──────────────────────────┐
      │ 助理要查看你的飞书日历                  │
      │ [授权飞书]   [这次不用]                 │
      └────────────────────────────────────────┘
授权完成后任务自动继续；点"这次不用"，助理说明做不了并给出替代办法。
```

管理员未开通时，卡片写"公司还没有开通飞书连接器"，不出现按钮。

**读取**：不打扰。处理过程里显示一步"在飞书查看明天的日程"。

**对外发送确认卡**（一批一张）

```
┌ 通过飞书发送 12 条消息 ──────────────────────────┐
│ 发给   张三、李四、王五 等 12 人        [展开名单] │
│ 内容   "各位好，周五 15:00 的评审会改到……"  [全文] │
│        其中 2 人的内容不同               [查看差异] │
│ 身份   以你本人的名义发送                         │
│ □ 这次对话里，再发给这些人不用问我                │
│ [全部发送]   [不发送]   [修改]                    │
└──────────────────────────────────────────────────┘
```

- [修改]：把焦点放回输入框，员工说"去掉王五"，助理重新生成一张卡，旧卡作废。
- 执行中：卡片变为进度"已发送 7 / 12"；完成后"12 条已发送"，失败的逐条列出原因和 [重试失败的]。
- 钉钉本人身份发出的消息不能撤回：卡片底部固定一行小字提示。
- 确认卡同时出现在右侧"需要你处理"栏和"待我处理"列表，行为与现有确认卡一致。
- **实现（r7confirm，ADR-388）**：确认卡组件 `BatchConfirmView`（`web/apps/console/src/confirm/`），由 `ConfirmPanel` 按 `platform.confirmation.view` 返回的 `kind = batch` 选用，因此对话卡片、确认页 `/confirm/<id>`、手机端都是同一组件。名单默认显示前 3 人，"展开名单" 列出全部；内容取出现最多的一份作为正文（超过 80 字折叠，"全文" 展开），与正文不同的项计 "其中 N 人的内容不同"，"查看差异" 逐人列出并标出不同的部分；进度条 "已发送 7 / 12"；完成后 "12 条已发送" 或 "已发送 10 条，2 条没发出去" 并逐条列出失败原因与 "重试失败的"；被拒 / 过期 / 已修改各有一行状态；决定来自微信时显示 "已在微信处理"。按钮文案按执行器给的动作词（"发送"）生成："全部发送 / 不发送 / 修改"。375 宽时按钮纵向排满宽度，深色模式只用设计令牌。

**微信里的同一件事**

```
助理：要通过飞书发 12 条消息
      发给：张三、李四、王五 等 12 人
      内容：各位好，周五 15:00 的评审会改到……
      回复"同意"发送，回复"取消"不发；想改就直接说。
员工：同意
助理：已发送 12 条。
```

#### 5.7.5 管理端

**企业应用**：每个应用一张卡，列出凭据状态和"用于"清单（登录 ✓、通讯录 ✓、通知 ✓、连接器 ○、机器人 ○），每项可单独开关并显示各自需要的权限点是否齐全；提供"检查连通性"。

**连接器目录**：

| 列 | 内容 |
|---|---|
| 连接器 | 名称、版本、许可证 |
| 状态 | 已导入 / 未导入（给出导入命令）；到厂商的连通性 |
| 需要的企业应用 | 已配置 / 去配置 |
| 开放给 | 全员 / 部门 / 用户组 |
| 选项 | 飞书：是否允许员工个人授权；全部：是否允许"会话内免确认" |
| 使用情况 | 已连接人数、近 7 天调用次数、对外发送次数 |

自定义 MCP 的总开关（现有"允许员工添加个人 MCP"）移到这一页。

**企业机器人**：列表 + 新建向导（基本信息 → 绑定知识库 → 渠道 → 试用）。渠道一步按"要在对方后台做的事"给出分步说明和所需权限点，填完凭据后显示连接状态。详情页四个页签：配置、试用（网页对话）、对话记录、没答上来的问题。实现见 6.2.1（r7bot）：第二步结束时保存机器人（未启用），渠道与试用都在已保存的机器人上进行，最后一步"启用并完成"；详情页另有"用量"页签（赞踩、按天用量）。

**界面实现（r7connfw，ADR-386）**：员工侧栏"连接器"（路由 `/me/connectors`，旧 `/me/mcp-connections` 跳转过来）紧跟"技能"；侧栏底部微信状态点击进入 `/me/connectors#wechat`（第八轮起侧栏不再单独显示微信，ADR-424）；助理设置里的微信区迁到连接器页（设置里只留跳转）。管理后台导航新增"集成"分组：企业应用（`/admin/integrations/apps`）、连接器目录（`/admin/integrations/connectors`）；r7bot 在同一分组追加"企业机器人"。**第八轮重组（ADR-421，用户追加 3 定稿）**：企业应用页取消，飞书、钉钉、企业微信的凭据并入"登录方式"分组（`/admin/login-methods`，与原身份源页合并；`/admin/integrations/apps`、`/admin/enterprise-apps`、`/admin/idp` 跳转过来），智能机器人与服务号凭据移到企业机器人渠道设置；"集成"分组改名"连接器与机器人"，包含连接器目录、外部服务、企业机器人；OAuth 客户端（第三方系统授权）与 MCP 访问限制（在其他 AI 工具中使用）归入"开放接口"分组。"允许员工添加自定义连接"开关移到连接器目录页顶部。

#### 5.7.6 通用体验规则

- 所有授权弹窗都能取消，取消不留下半成品状态。
- 状态文案用业务语言，不出现 token、OAuth、scope、CLI 这些词；技术细节放在"详情 → 技术信息"里。
- 断开连接要二次点击，并说明后果（"助理将不能再查看你的飞书"）；断开后清除平台保存的个人凭据。
- 深色模式、375 宽度都要覆盖；二维码弹窗在手机上改为按钮跳转。
- 连接器相关的错误统一成四类：公司没开通、你还没授权、授权过期、对方服务连不上。

## 6. 企业侧设计

### 6.1 企业应用

把现有 `platform.idp`（kind = wecom / dingtalk / feishu）里的应用凭据提升为"企业应用"：登录、通讯录同步、工作通知、连接器、机器人共用一份凭据。现有加密存储和 token 缓存（`internal/…/imapi`）直接复用；企业微信智能机器人的 BotID / Secret、公众号的 AppID / Secret 作为新的凭据项加入。

#### 6.1.1 企业应用的实现（r7connfw，ADR-381，迁移 0051）

- 固定四张卡：企业微信、钉钉、飞书、微信公众号。前三者取同类型的第一条身份源（启用的优先，其次按名称）作为该企业应用；公众号没有身份源。
- 新凭据项存 `platform.enterprise_app_credential`（item = `wecom_bot` / `wechat_mp`，app_id 明文、secret 用与身份源相同的信封加密，用途 `idp`）。`platform.idp` 不改结构。
- 能力（仅平台管理员）：`platform.enterprise_app.list`、`save`（IM 类型没有身份源时新建一条**未启用**的身份源，只保存凭据；已有时合并更新 clientId / agentId / corpId / domain 与 Secret，登录相关设置不动）、`clear`（清除智能机器人或公众号凭据）、`check`（检查连通性：IM 类型用应用凭据换取访问令牌；公众号与智能机器人只检查网络——公众号的 access_token 全局唯一，检查时换取会让正在用的令牌失效）。
- "用于"五项（state = on / off / na）：扫码登录 = 身份源已启用且 `qrLogin` / `inAppLogin` 任一开启；通讯录同步 = 已启用且组织同步开启；消息通知 = 已启用且工作通知开启；员工连接器 = 有已导入并已开放的连接器需要这个应用；企业机器人 = 由 r7bot 提供的统计（未提供时 na）。~~登录、通讯录、通知在"身份源"页开关~~（第八轮起在卡片上直接开关，见下）。
- "身份源"页的 IM 类型：凭据区改为引用企业应用（显示应用 ID 与修改位置），登录相关设置保留。第八轮起（ADR-421，用户追加 3）身份源页与企业应用页合并为**"登录方式"页**（`/admin/login-methods`）：飞书、钉钉、企业微信各占一行，完整设置（消息类别、同步范围与时间、账号关联等）从该行展开后的"更多设置"打开；OIDC、LDAP 列在同页"单点登录与 LDAP"。企业微信智能机器人与微信公众号**不在登录方式页**：它们的凭据在企业机器人的渠道设置里填写（见 6.1.3）。

#### 6.1.2 登录方式页与用途开关（r8admin，ADR-421～423，用户追加 3）

- 登录方式页列出全部登录方式，每种都能开关：账号密码（第 9.1.3 节）、飞书、钉钉、企业微信、单点登录（OIDC / OAuth）、LDAP。飞书 / 钉钉 / 企业微信一行：右侧是扫码登录开关与"设置"；展开后先是**应用凭据**（应用 ID、Secret、AgentId / corpId / 站点 / 通讯录 Secret，内嵌表单，保存后可"检查连通性"），下方**"这份凭据还用于"**是通讯录同步、消息通知两个开关，再下方显示员工连接器、企业机器人的使用情况（只显示与"去设置"，不是开关）。
- 能力 `platform.enterprise_app.set_use {kind ∈ wecom|dingtalk|feishu, use ∈ login|directory|notify, on}`（仅平台管理员、只在界面暴露、高风险免确认，与 `save` 一致），返回更新后的企业应用视图。员工连接器与企业机器人不是开关：一个应用可被多个连接器、机器人使用，在连接器目录与企业机器人页逐个开放。
- 三项落在同一条身份源上：登录 = `qrLogin`、`inAppLogin`（打开时两者都开；已只开免登时补开扫码；关闭时两者都关）；通讯录 = `sync.enabled`（没有同步设置时按同名提供方新建，默认时间）；通知 = `config.messaging`。身份源 `enabled` = 三项任一开启，三项都关时停用。身份源未启用时其中保存的扫码、同步、通知设置都视为关闭——开一项不会顺带打开另外两项。
- 开启前检查：没有应用凭据（应用 ID 与 Secret）时拒绝（`validation_failed`，"请先填写…的应用凭据"），界面上开关不可用并提示"填写凭据后即可开启"；钉钉开启通知缺 AgentId 时提示去凭据里填写。界面开启扫码登录前弹出确认：说明开启后登录页立即出现"<应用>扫码登录"，并给出回调地址 `<站点>/auth/im/<身份源 ID>/callback`（可复制）与可信域名。开启后 `GET /auth/idps` 立即列出该入口（登录页每次打开都读取）。
- 关闭扫码登录、账号密码或单点登录 / LDAP 前检查"最后一个可用的登录方式"（第 9.1.3 节）：会被拒绝时界面用对话框说明原因与下一步。

#### 6.1.3 凭据的来源说明（用户追加 3，ADR-421）

- **企业微信智能机器人、微信服务号**的凭据（BotID / Secret、AppID / AppSecret）在企业机器人的对应渠道里填写（渠道卡片上方"应用凭据"，已填写时显示 ID 与"修改"），经 `platform.enterprise_app.save`（`{kind: wecom, botId, botSecret}` / `{kind: wechat_mp, appId, secret}`）保存；全平台一份、所有机器人共用。渠道层与服务号回调的错误提示同样指向渠道设置。
- **飞书、钉钉渠道**与**连接器目录**需要飞书 / 钉钉 / 企业微信应用时，显示"使用<应用>登录的应用凭据"；没配置时给出"去登录方式配置"（`/admin/login-methods`）。连接器需要智能机器人或服务号凭据而未配置时给出"去企业机器人填写"。


### 6.2 企业机器人：轻量问答通道（待定 D1）

不进员工的 Agent 任务循环。原因：任务、会话、计费、工作区、知识库判定都假定"属于某个员工"（代码中 137 处），而机器人只需要问答。

```
渠道收到消息 → 机器人问答服务
   1. 取该"机器人 + 渠道 + 对方（人或群）"最近几轮上下文
   2. 模型在绑定的知识库范围内检索（kb_search / kb_read_page，访问判定按机器人主体）
   3. 生成带页面引用的回答；检索不到 → 机器人配置的"查不到时的提示语"
   4. 记对话、用量（计到机器人所属部门）
   → 渠道回复（支持流式的渠道流式输出）
```

- 没有沙箱、没有记忆、没有连接器、没有写能力。"只能查 wiki"由结构保证（P3）。
- 工具循环有轮数上限（例如 4 轮检索），避免空转。
- 不识别提问人。"谁能问"由渠道侧控制（机器人拉进哪个群、对谁可见）。
- 扩展位：机器人配置里预留"附加能力"列表，第一版为空；以后由管理员逐项勾选。

**机器人配置**

| 项 | 说明 |
|---|---|
| 名称、头像、一句话介绍、开场白 | 展示用 |
| 人设提示词 | 可选，限定语气和范围 |
| 模型 | 从平台已配置的模型里选 |
| 绑定的知识库 | 一个或多个；绑定时提示"这些内容对所有能找到这个机器人的人可见" |
| 查不到时的提示语 | 例如"这个问题我没查到，可以联系人事部 xxx" |
| 渠道 | 钉钉 / 飞书 / 企业微信 / 网页 / 公众号，各自的启用状态与连接状态 |
| 所属部门 | 用量归属 |
| 面向 | 内部 / 外部（外部机器人绑定内部知识库时再次提示） |

**知识库授权**：`kb_grant.subject_type` 现有 user / group / department / all，新增 `bot`；访问判定函数增加按机器人主体判定的入口。

**运营页**：对话记录、赞踩、没答上来的问题清单（可一键转为知识库待补充项）、按天用量。

#### 6.2.1 实现（r7bot，ADR-391～396，迁移 0053）

**数据**（ADR-391）：`bot`、`bot_channel`、`bot_conversation`、`bot_message` 见第 7 节；渠道只引用企业应用（飞书 / 钉钉为 `platform.idp` 的身份源，企业微信智能机器人 / 服务号为企业应用页的单项凭据），渠道自己只存专属配置与机密（钉钉 robotCode、服务号回调令牌与加解密密钥）。同一个企业应用只能接一个机器人。

**问答服务**（ADR-392，`internal/platform/bot_answer.go`）：

```go
type BotQuestion struct { BotID uuid.UUID; Channel, PeerKey string; IsGroup bool; Text, MessageID string }
type BotReplySink interface { Delta(text string); Done(final string, citations []BotCitation) }
type BotAnswerIDSink interface { Answered(messageID uuid.UUID) } // 可选：拿到回答的消息 ID（赞踩用）
func (s *Service) BotAnswer(ctx, BotQuestion, BotReplySink) error   // 重复的 MessageID → ErrBotDuplicateMessage
type BotCitation struct { KBID uuid.UUID; KBName, Path, Title, Link string } // Link 为站内相对地址
```

- 上下文：同一"机器人 + 渠道 + 对方"2 小时内最近 6 条消息；问题最长 2000 字。
- 工具只有 `kb_search`、`kb_read_page`（判定按机器人主体，每次调用重新判定）；最多 4 轮检索，之后不再给工具、要求直接作答；单次输出最多 2000 tokens。
- 查不到：模型只输出 `[[NO_ANSWER]]`，流式输出先压住可能的标记前缀；回复 `fallback_text` 并记为没答上来。没有绑定知识库时不调用模型，直接回复提示语。
- 模型：`model_key` 为空用平台默认模型；指定的模型被删或配置不全时回落默认模型。模型不可用、预算不足时回复"抱歉，我暂时无法回答，请稍后再试"并记录错误。
- 机器人停用时渠道不回答（返回不可用），管理后台试用不受影响。

**计费**（ADR-395）：每次模型调用走平台计费，用途 `bot`，记到机器人所属部门（不选部门则只走平台层），`user_id` 为系统用户，不经过个人账户与个人每日上限。

**知识库授权**（ADR-393）：`kb_grant(subject_type='bot')`；知识库侧"设置与授权"的整体保存不影响机器人绑定；`platform.kb.get` 对库管理员另返回 `bots`，在"设置与授权"里只读显示。

**管理能力**（ADR-394，只给管理界面，平台管理员；`admin.bots`）：

| 能力 | 说明 |
|---|---|
| `platform.bot.list / get` | 列表（知识库数、渠道、近 7 天提问与没答上、待处理问题数）；详情另含绑定的库、渠道、渠道定义、可用企业应用、可选模型 |
| `platform.bot.create / update / delete` | `kbIds` 整体替换绑定（≤20）；删除时一并删绑定与对话 |
| `platform.bot.channel.save` | 渠道配置与开关；机密只写不读、留空不改；开启时校验必填项与企业应用 |
| `platform.bot.trial` | 管理后台试用，与渠道同一问答服务；`Accept: text/event-stream` 时 `event: delta`（`{text}`）流式，最后 `result` |
| `platform.bot.conversation.list / get` | 对话记录：按渠道筛选、按问题搜索、向前翻页；详情含每条回答的引用、赞踩、tokens、费用、耗时 |
| `platform.bot.feedback` | 赞踩（-1 / 0 / 1）；渠道里的赞踩由渠道层调 `BotFeedback` |
| `platform.bot.gap.list / convert / ignore` | 没答上来的问题（ADR-396）：平台管理员按机器人、知识库管理员按库；补进知识库 = 导入一份问答资料并触发整理 |
| `platform.bot.stats` | 近 7 / 30 天按天：提问、答上、没答上、赞、踩、模型调用、tokens、费用（平台时区） |

**界面**：`/admin/integrations/bots`（列表）、`/admin/integrations/bots/new`（向导）、`/admin/integrations/bots/:id`（详情：配置 / 试用 / 对话记录 / 没答上来的问题 / 用量）；知识库页对库管理员多一个"待补充的问题"页签（绑定了机器人时）。

### 6.3 渠道层

新建通用接口（定义在调用方包内，由 `cmd/zeokeel` 注入）：

| 方法 | 说明 |
|---|---|
| 启动 / 停止 | 建立长连接，断线重连 |
| 收消息 | 统一成 `{渠道, 会话标识, 是否群聊, 是否 @ 机器人, 文本, 消息标识}`；去重 |
| 发回复 | 文本或 Markdown；长内容按渠道上限分条 |
| 流式回复 | 可选能力；不支持的渠道一次性回复 |

| 渠道 | 实现要点 |
|---|---|
| 企业微信智能机器人 | 自己实现 WebSocket 协议；原生流式；先做（最简单） |
| 飞书长连接 | 自己实现；回复用流式卡片（CardKit，已实现，ADR-477）；创建卡片失败时降级为普通卡片消息一次性回复 |
| 钉钉 Stream | 自己实现；配置了 AI 卡片模板时用 AI 卡片流式回复（已实现，ADR-477）；没配置或投放失败时用 Markdown 一次性回复 |
| 网页嵌入 | 平台自己的页面 + SSE；提供嵌入链接和 `<iframe>` 代码；每个机器人一个访问密钥 |
| 微信服务号 | 公网回调；5 秒内先回"正在查询"，再用客服消息发答案；Markdown 转纯文本 |

群聊只响应 @；单聊全部响应。个人微信不迁入这一层。

#### 6.3.1 实现（r7channel，ADR-397～400，迁移 0054）

**分层**（ADR-397）：

| 位置 | 层 | 内容 |
|---|---|---|
| `internal/outbound` 的 `DialWebSocket` | 5 | WebSocket 客户端：复用已有依赖 `golang.org/x/net/websocket`，TCP 经出站客户端的拨号与 TLS 配置；记录最近一次收到数据的时间（任何帧，含 pong），供存活检测 |
| `internal/outbound/imbot` | 5 | 三家协议客户端 `WeCom`、`Feishu`、`DingTalk`，都实现 `Bot.Run(ctx, onReady, handler)`；入站消息已映射为 `imbot.Message`；`imbot/imbottest` 是三家的本地 mock 服务器（测试与端到端用） |
| `internal/botchannel` | 3 | 渠道管理器：认领、启停、退避重连、状态回写、去重、群聊 @ 过滤、分条、流式、调用问答服务；管理能力 `platform.bot.channel.connection.status / test` |
| `cmd/zeokeel/wire_botchannel.go` | — | 注入（botchannel → platform，第 3.3 节）：`ChannelSource` = `platform.Service.BotChannelsForKind`（r7bot 的 `bot_channel`）、`CredentialSource` = `BotChannelAppCredentials`（飞书 / 钉钉取企业应用的 App ID / Secret，企业微信取智能机器人 BotID / Secret；与身份源是否启用无关）、`StatusSink` = `SetBotChannelStatus`、`BotAnswerer` = `BotAnswer`（`ErrBotDuplicateMessage` 映射为 `botchannel.ErrDuplicate`）。租约与状态查询由包内 `botchannel.sql`（`PGStore`）读写 |

调用方接口（`internal/botchannel`）：

```go
type BotQuestion struct { BotID uuid.UUID; Channel, PeerKey string; IsGroup bool; Text, MessageID string }
type BotReplySink interface { Delta(text string); Done(final string, citations []Citation) }
type BotAnswerer interface { BotAnswer(ctx, BotQuestion, BotReplySink) error }
type CredentialSource interface { Credentials(ctx, Channel) (Credentials, error) }
```

`PeerKey`：群聊为 `group:<群 ID>`，单聊为 `user:<对方 ID>`（企业微信为 userid，飞书为 open_id，钉钉为 senderStaffId，没有时用 senderId）。`MessageID` 为渠道的消息 ID，问答服务据此（`bot_message.external_id`）跨重启去重。

**运行**（ADR-398）：

- 只在含 worker 角色的实例上运行。每 15 秒同步一次：启用的机器人（`bot.enabled`）下启用的钉钉 / 飞书 / 企业微信渠道，按租约（`bot_channel.lease_owner / lease_until`，60 秒，每次同步续约）认领后建立连接；渠道停用、机器人停用、配置或凭据变化时断开并按新配置重连。多实例同时运行时一个渠道只有一条连接（企业微信同一机器人新连接会踢掉旧连接，飞书 / 钉钉多连接只随机推给其中一条）。
- 状态回写 `bot_channel.status`：`pending` 连接中、`connected` 已连接、`error` 出错（`last_error` 为业务化原因）、`off` 未启用。原因只分几类：凭据不对（"机器人 ID 或 Secret 不对" / "应用 ID 或 Secret 不对"）、还没配置凭据、连不上对方服务（网络）、对方关闭了连接、在别处建立了连接（企业微信被踢下线）。
- 断线重连：退避 1、2、4 … 60 秒，带 20% 抖动；连接成功并保持 1 分钟以上后退避归零；凭据错误直接按 60 秒重试（管理员改好凭据后下一次同步立即重连）。
- 存活检测：按各家心跳间隔发送心跳；超过 2 个心跳间隔 + 5 秒没有收到任何数据即判定断线并重连。
- "测试连接"：渠道由本实例运行时立即断开重连，最多等 10 秒返回结果；不在本实例运行时用当前凭据单独握手一次（企业微信会让正在运行的连接被踢一次，随后自动重连）。
- 管理能力（只暴露给管理界面，`Expose.UI`，不进 MCP；默认平台管理员）：`platform.bot.channel.connection.status {botId}` 返回该机器人钉钉 / 飞书 / 企业微信渠道的 `status / lastError / statusAt / running`（`running` = 租约未过期，即有实例在维持连接；本实例维持的用内存里的最新状态）；`platform.bot.channel.connection.test {channelId}` 返回 `{ok, status, message}`。"测试连接"不改数据，按 query 声明（不走 mutation 的幂等与审计）；每个实例都注册，非 worker 实例走"单独握手"。

**入站**（ADR-399）：

- 统一成 `imbot.Message{ID, ChatID, SenderID, IsGroup, Mentioned, Text}`。去重：每个渠道在内存里记最近 2000 条 / 24 小时的消息 ID；问答服务另按 `external_id` 去重。
- 群聊只响应 @ 机器人：企业微信、钉钉的群消息只在 @ 时推送（钉钉另看 `isInAtList`）；飞书按 `mentions[].id.open_id` 是否为机器人自己（启动时 `GET /open-apis/bot/v3/info` 取得；取不到时有 @ 就算）。单聊全部响应。
- 文本：去掉开头的 @ 提及（飞书把 `@_user_N` 占位符按 mentions 换成名字，机器人自己的去掉）；企业微信 `mixed` 取其中文字、`voice` 取转写；其他类型（图片、文件）回一句"目前只能回答文字问题"。空文本不回答。
- 并发：每个渠道同时最多回答 8 个问题，超出时直接回复"现在提问的人有点多，请稍后再问"。单次回答最长 9 分钟（企业微信流式 10 分钟内必须结束）。

**出站**（ADR-400）：

- 分条：按渠道上限（字节）切分，优先在空行、换行处断开，不切断 UTF-8 字符；代码块被切开时在前一条末尾补 ```、后一条开头补回。上限：企业微信 20480 字节（官方）；飞书卡片 30 KB，按 20000 字节分（留出 JSON 转义余量）；钉钉 **未核实**，按 6000 字节保守分条。
- 引用：回答后附"参考："编号列表，有链接时写成 Markdown 链接。
- 企业微信流式：收到问题立即开流显示"正在查找资料…"，之后最多每秒刷新一次全量内容，结束时 `finish=true`；内容超过 20480 字节时结束当前流、同一 `req_id` 下开新流续写（**未核实**：同一回调下多个 stream 是否都显示，联调时确认）。出错或超时时结束流并附"（回答中断，请重新提问）"。
- **飞书流式卡片（ADR-477，已实现）**：`POST /open-apis/cardkit/v1/cards` 创建卡片实体（`type=card_json`，卡片 JSON 2.0，`config.streaming_mode=true`，一个 `element_id="answer"` 的 `markdown` 组件，初始 "正在查找资料…"）→ 用 `msg_type=interactive`、`content={"type":"card","data":{"card_id"}}` 回复原消息 → 最多每秒 `PUT /open-apis/cardkit/v1/cards/{card_id}/elements/answer/content` 更新全量文本（`{uuid, content, sequence}`，sequence 严格递增，内容没变不发）→ 结束时写最终文本并 `PATCH …/settings` 关闭 `streaming_mode`（摘要为回答首行）。超过 20000 字节时结束当前卡片、开新卡片续写。创建卡片失败（多为未开通 `cardkit:card:write`，错误码 99991672）时本条改为一次性回复，该连接 10 分钟内不再尝试。
- **钉钉 AI 卡片（ADR-477，已实现）**：渠道配置 `aiCardTemplateId`（可选）非空时启用。`POST /v1.0/card/instances/createAndDeliver`（请求头 `x-acs-dingtalk-access-token`，`callbackType=STREAM`，模板变量 `content`；单聊投放到 `dtv1.card//IM_ROBOT.<senderStaffId>`，群聊 `dtv1.card//IM_GROUP.<conversationId>`；robotCode 依次取消息、配置 `robotCode`、Client ID）→ `PUT /v1.0/card/streaming` 全量更新（`{outTrackId, guid, key:"content", content, isFull:true, isFinalize}`），结束时 `isFinalize=true`。单聊没有 senderStaffId 或投放失败时降级为 sessionWebhook 的 Markdown。不更新 `flowStatus`（各模板变量不同）。
- **降级通则（ADR-477）**：开流失败时一次性分条发完整回答；结束流失败时把还没定格的内容另发一条一次性消息（可能与卡片上已显示的部分重复）。
- 飞书一次性回复（降级时）：`POST /open-apis/im/v1/messages/{message_id}/reply`，`msg_type=interactive`，卡片 JSON 2.0 的一个 `markdown` 组件。
- 钉钉一次性回复（未配置 AI 卡片或降级时）：`POST sessionWebhook`，`msgtype=markdown`，标题取回答首行（最多 20 字）。`sessionWebhook` 过期（`sessionWebhookExpiredTime`）时放弃并记错误。
- 回答失败时回复"抱歉，暂时没能回答，请稍后再试"。

**协议核实**（对照官方 SDK 源码，2026-12-16；mock 服务器按此实现）：

| | 企业微信智能机器人 | 飞书长连接 | 钉钉 Stream |
|---|---|---|---|
| 来源 | `WecomTeam/aibot-node-sdk` `src/ws.ts`、`src/types/api.ts`、`src/types/message.ts` | `larksuite/oapi-sdk-go` `ws/*.go`（v3_main） | `open-dingtalk/dingtalk-stream-sdk-go` `client/client.go`、`payload/*.go`、`chatbot/*.go` |
| 建连 | 连 `wss://openws.work.weixin.qq.com`，发 `{"cmd":"aibot_subscribe","headers":{"req_id"},"body":{"bot_id","secret"}}`；回执 `{"headers":{"req_id"},"errcode":0,"errmsg":"ok"}`，errcode 非 0 为认证失败 | `POST https://open.feishu.cn/callback/ws/endpoint`（请求头 `locale: zh`）`{"AppID","AppSecret"}` → `{"code":0,"data":{"URL","ClientConfig":{"ReconnectCount","ReconnectInterval","ReconnectNonce","PingInterval"}}}`；连 `URL`（查询参数含 `device_id`、`service_id`）；握手失败时响应头 `Handshake-Status` / `Handshake-Msg` | `POST https://api.dingtalk.com/v1.0/gateway/connections/open` `{"clientId","clientSecret","subscriptions":[{"type","topic"}],"ua","localIp"}` → `{"endpoint","ticket"}`；连 `endpoint?ticket=…` |
| 帧格式 | JSON 文本帧 `{cmd, headers:{req_id}, body}` | protobuf 二进制帧 `Frame{SeqID=1, LogID=2, service=3, method=4（0 控制 / 1 数据）, headers=5（key=1,value=2）, payload_encoding=6, payload_type=7, payload=8, LogIDNew=9}`；自己编解码，不引入 protobuf 依赖 | JSON 文本帧 `{specVersion, type: SYSTEM/EVENT/CALLBACK, headers:{topic, messageId, contentType, time}, data: 字符串}` |
| 心跳 | 每 30 秒 `{"cmd":"ping","headers":{"req_id":"ping_…"}}`，回执同 req_id；连续 2 次没有回执视为断线 | 每 `PingInterval`（默认 120 秒）发控制帧 `headers.type=ping`（service 取 `service_id`）；服务端回 `type=pong`，payload 为新的 ClientConfig | 服务端发 `SYSTEM` / `ping`，原样回 `{code:200, headers:{contentType, messageId}, message:"ok", data:同 data}`；客户端空闲 120 秒发 WebSocket ping |
| 收消息 | `cmd=aibot_msg_callback`，body：`msgid, aibotid, chatid（群）, chattype: single/group, from.userid, msgtype, text.content / mixed.msg_item / voice.content` | 数据帧 `headers.type=event`，`sum>1` 时按 `message_id`+`seq` 拼包；payload 为事件 JSON 2.0，`header.event_type=im.message.receive_v1`，`event.message{message_id, chat_id, chat_type: p2p/group, message_type, content, mentions[]}`、`event.sender.sender_id.open_id` | `CALLBACK` / `topic=/v1.0/im/bot/messages/get`，data 为 `{msgId, conversationId, conversationType: "1" 单聊 / "2" 群聊, isInAtList, senderId, senderStaffId, sessionWebhook, sessionWebhookExpiredTime, msgtype, text.content}` |
| 应答 | 无需逐条应答；回复帧的回执 `{headers:{req_id}, errcode}`，同一 req_id 的回复串行（等上一条回执，5 秒超时） | 必须回同一帧：headers 追加 `biz_rt`，payload 为 `{"code":200,"headers":null,"data":null}`（3 秒内，否则重推）——我们收到即应答，再异步回答 | 回 `{code:200, headers:{contentType:"application/json", messageId}, message:"ok", data:""}`——收到即应答 |
| 回复 | `{"cmd":"aibot_respond_msg","headers":{"req_id":回调的 req_id},"body":{"msgtype":"stream","stream":{"id","finish","content"}}}`，同一 id 全量覆盖 | REST：`POST /open-apis/im/v1/messages/{message_id}/reply`（`tenant_access_token`） | REST：`POST sessionWebhook` `{"msgtype":"markdown","markdown":{"title","text"}}`（HTTP 200 即成功） |
| 被踢 / 断开 | `cmd=aibot_event_callback` 且 `body.event.eventtype=disconnected_event`：别处建立了新连接，本连接即将关闭 | — | `SYSTEM` / `disconnect`：应答后关闭并重连 |

流式回复（ADR-477）：飞书 CardKit 与钉钉 AI 卡片的接口路径、字段与权限名称按官方文档实现，**未核实**（没有对照官方 SDK 源码或联调），mock 服务器（`imbottest`）按上文实现；钉钉 `IM_ROBOT` 的 openSpaceId 用 staffId 也待联调确认。

仍**未核实**（需要真实测试应用）：钉钉 sessionWebhook 回复的长度上限与 Markdown 范围；企业微信同一回调多个 stream 的显示效果、群消息正文是否带"@机器人名"前缀（实现按带前缀处理，去掉开头的 @ 提及）；飞书卡片 30 KB 是否按转义后的请求体计算。

**管理端**：机器人向导的"渠道"一步与详情页"配置"页签引用独立组件 `BotChannelConnection`（props：`botId`、`channelId`、`kind`；状态标签 已连接 / 连接中 / 出错 / 等待后台服务 / 未启用 + 出错原因 + "测试连接"；连接中 3 秒、出错 15 秒、已连接 30 秒刷新；读不到状态时显示原因而不是"未启用"）和 `BotChannelGuide`（props：`kind`、可选 `steps` 替换默认步骤；在对方后台要做的事、需要的权限点），位于 `web/apps/console/src/features/bot-channel/`（`index.ts` 导出）。

| 渠道 | 在对方后台要做的事 | 需要的权限点 / 凭据 |
|---|---|---|
| 企业微信 | 管理后台 → 应用管理 → 智能机器人 → 创建机器人；"API 模式"选"长连接"；复制 BotID 与 Secret 填到"企业应用"；把机器人加到群或让员工单聊 | BotID、Secret；无其他权限点。想拿到明文 userid 需由超级管理员创建 |
| 飞书 | 开发者后台 → 企业自建应用 → 添加"机器人"能力；事件与回调 → 订阅方式选"使用长连接接收事件"，添加 `im.message.receive_v1`；开通权限后**发布版本**；把机器人拉进群 | `im:message.p2p_msg:readonly`、`im:message.group_at_msg:readonly`、`im:message:send_as_bot`；流式卡片另需 `cardkit:card:write`（可选，没开通时一次性回复，ADR-477）；App ID、App Secret |
| 钉钉 | 开发者后台 → 企业内部应用 → 添加"机器人"能力；消息接收模式选"Stream 模式"；发布；把机器人加到群 | Client ID（AppKey）、Client Secret（AppSecret）；用 sessionWebhook 回复不需要额外权限点（未核实）；要逐字显示时在卡片平台建 AI 卡片模板（变量 `content`），把模板 ID 填到渠道配置 "AI 卡片模板 ID"（`aiCardTemplateId`），并开通卡片相关权限（权限名未核实，ADR-477） |

#### 6.3.2 网页嵌入与微信服务号的实现（r7embed，ADR-409～412，迁移 0057）

**分层**（ADR-409）：

| 位置 | 层 | 内容 |
|---|---|---|
| `internal/botweb` | 1 | 公网入口 `/bot/*`（第 10.12 节）：网页嵌入页、静态文件（`assets/`，`embed` 打包）、访客问答 SSE、赞踩；服务号回调（验签、解密、被动回复、客服消息）；限流 |
| `internal/outbound/wxmp` | 5 | 服务号协议：签名、消息加解密、XML 解析与被动回复、`stable_token` 与客服消息客户端（`APIError` 带业务化原因）；`wxmp/wxmptest` 为本地 mock（令牌与客服消息接口、模拟微信服务器推送） |
| `internal/platform/bot_embed.go` | 3 | 访问密钥、公网地址检查、服务号令牌与密钥格式校验、Markdown 转纯文本分条；能力 `platform.bot.embed.get / reset`、`platform.bot.mp.get`（只给管理界面，平台管理员） |
| `cmd/zeokeel/wire_botweb.go` | — | 注入（botweb → platform）：`botweb.Bots` = `BotWebByKey` / `BotMPChannel` / `BotAnswer` / `BotFeedback` / `SetBotChannelStatus`，`PlainText` = `BotPlainTextParts`，`MPSender` = `wxmp.Client`（走出站客户端）；在 API 角色挂载 `/bot/` |

**网页嵌入**（ADR-409）：

- 每个机器人的网页渠道一个访问密钥（`bot_channel.access_key`，32 位 URL 安全字符，唯一）。首次启用网页渠道并保存时生成，启用即"已连接"；"重置访问密钥"生成新密钥，旧链接立即失效。
- 访问链接 `{server.public_url}/bot/web/{密钥}`；没有设置对外地址时管理端用当前站点补全。嵌入代码：`<iframe src="…" title="机器人名" style="width:100%;height:600px;border:0;border-radius:12px" allow="clipboard-write"></iframe>`。
- 嵌入页是平台自己的轻量页面（不加载控制台前端）：开场白、SSE 流式输出、引用（面向内部的机器人带知识库链接，面向外部的只给标题）、赞踩、新对话；适配手机宽度与深色模式（跟随系统，或 `?theme=light|dark`）。CSP 覆盖为 `frame-ancestors *`，不允许内联脚本。
- 访客不登录、不识别身份：浏览器本地生成访客标识（`localStorage`，不可用时退回会话内标识），对话的 `peer_key` 为 `web:<访客标识>`；页面里的对话记录只存在 `sessionStorage`。
- 接口：`GET /bot/web/{密钥}/info`（名称、头像、简介、开场白）、`POST …/chat`（`{visitor, text}`，SSE：`delta` / `done {text, citations, messageId}` / `error`）、`POST …/feedback`（`{visitor, messageId, value}`，只能评价自己这位访客的回答）。
- 限流（ADR-027，不做重防护）：每个访客每分钟 10 次、每个 IP 每分钟 60 次（固定窗口，按可信代理取真实 IP），超出返回 429 与 `Retry-After`；同时进行的回答最多 16 个；问题最长 2000 字；单次回答最长 3 分钟，SSE 每 15 秒心跳。
- 友好提示：密钥不存在 → "这个链接已经失效"；机器人或网页渠道停用 → "暂时停用"；频率超限 → "提问太频繁，请 N 秒后再试"。都不出现技术词。

**微信服务号**（ADR-410、411）：

- 回调地址 `{server.public_url}/bot/mp/{机器人 ID}`。`GET` 为服务器配置校验：按令牌校验 `signature` 后原样回 `echostr`；`POST` 收消息：明文模式校验 `signature`，安全 / 兼容模式另校验 `msg_signature` 并用 EncodingAESKey 解密（AES-256-CBC，密钥为 Base64 解码后的 32 字节，IV 取前 16 字节，PKCS#7 按 32 字节补位；明文 = 16 字节随机串 + 4 字节网络序长度 + 消息 + AppID，AppID 必须与企业应用一致）。回复时按收到的模式加密。
- 凭据：AppID / AppSecret 从企业应用（微信服务号，第 6.1.1 节）读取；令牌（3–32 位英文或数字）与 EncodingAESKey（43 位）是渠道机密，保存时校验格式。访问令牌用 `stable_token` 接口（不会让其他系统正在用的令牌失效），按 AppID 缓存，提前 5 分钟刷新；令牌失效（40001 / 42001 / 40014）时强制刷新重试一次。
- 5 秒规则：收到文本（或语音识别结果）后在后台开始回答，最多等 3.5 秒：答案已出来 → 被动回复第一条，其余用客服消息；没出来 → 被动回复"正在查询，请稍候…"，答案出来后用客服消息发出。重复推送（同一 MsgId，30 分钟内）直接回 `success`，不重复回答；问答服务另按 `external_id` 去重。关注事件回开场白；图片等其他类型回"目前只能回答文字问题"。
- 纯文本：Markdown 转纯文本（复用个人微信渠道的转换：去掉标记，标题、列表、表格改写成易读的纯文本），按 600 字分条、最多 5 条（超出时最后一条注明"内容较长，后面的部分没有发出"）；回答后附"参考："（面向内部的机器人带链接）。
- 48 小时：客服消息只能在用户最近一次互动后 48 小时内发送（45015），我们总在用户提问后立即发送，超出窗口只记日志、不改渠道状态。
- 状态：签名通过的请求把渠道置为"已连通"（10 分钟内只写一次）；令牌、签名、密钥、AppID 不符或客服消息因凭据 / IP 白名单 / 接口权限失败时置为"出错"并写业务化原因（如"服务号的 AppSecret 不对"、"平台服务器的 IP 不在公众平台的 IP 白名单里"、"服务号没有客服消息接口权限（需要认证服务号）"），下次成功后恢复。
- 公网检查（`platform.bot.mp.get` 的 `problem`）：没有设置对外地址、对外地址是内网 / 本机地址或不带域名后缀的主机名、端口不是 80（http）/ 443（https）。看得出问题时管理端显示"未连通"并说明原因；看不出问题时按渠道状态显示"等待微信验证 / 已连通 / 出错"。

**管理端**（ADR-412）：`web/apps/console/src/features/bot-embed/`（`index.ts` 导出），在机器人"渠道"卡片中挂载：

- `BotEmbedPanel`（`botId`、`botName`、`channelUpdatedAt`）：访问链接与嵌入代码（各带复制）、预览（弹窗内嵌入页，可切换手机 / 电脑宽度）、重置访问密钥（二次确认"旧链接立即失效"）；渠道或机器人停用时提示访客会看到"暂时停用"。
- `BotMpPanel`（`botId`、`channel`）：醒目提示"需要公网可访问的地址"、连通状态与原因、服务器地址（复制）、URL / Token / EncodingAESKey / 加解密方式 / IP 白名单的填写说明。

仍**未核实**（需要真实服务号与公网环境）：被动回复与客服消息文本的长度上限（按 600 字保守分条）；客服消息在一次互动后可发送的条数（按最多 5 条）；兼容模式下 `echostr` 是否加密（按明文处理）。

---

## 7. 数据模型草案

| 表 | 主要字段 | 说明 |
|---|---|---|
| `connector_package` | name、version、sha256、license、manifest | 已导入的连接器包 |
| `connector_grant` | connector、subject_type、subject_id、allow_personal_auth | 管理员开放范围 |
| `connector_account` | user_id、connector、mode（org / personal）、status、token_cipher、expires_at | 员工的连接状态与个人凭据 |
| `fed_personal_server` / `fed_personal_oauth_flow` | 新增 auth_kind（static / oauth）、oauth_config（发现结果与 Client ID）、应用密钥与令牌密文、到期时间、需要重新授权标记；授权流程表（迁移 0050，5.6.1） | 个人 MCP 的 OAuth |
| `pending_confirmation` | 新增批量类型，`args` 冻结 `items[]`；新增决定来源字段 | 批量确认、微信确认 |
| `bot` | name、avatar、intro、greeting、persona、model_key、fallback_text、department_id、audience、enabled、extras | 企业机器人（迁移 0053） |
| `bot_channel` | bot_id、kind、enabled、enterprise_app_id、config、secret_cipher、secret_keys、status、last_error、status_at、access_key | 机器人的渠道（迁移 0053；租约列见 0054；网页嵌入访问密钥 `access_key` 见 0057） |
| `bot_conversation` / `bot_message` | bot_id、channel（含 trial）、peer_key、role、content、question、citations、answered、error、feedback、gap_status、gap_kb_id、external_id、model_id、tokens、cost、latency_ms | 对话与运营（迁移 0053） |
| `kb_grant` | subject_type 增加 `bot` | 知识库授权给机器人 |

`platform.idp` 不改结构，企业应用是它的展示与复用层；新增的凭据项沿用同一加密方式。

---

## 8. 分期

| 期 | 工作包 | 内容 | 依赖 |
|---|---|---|---|
| 1 | 企业应用与连接器框架 | 企业应用页；"我的连接器"页（微信、MCP 迁入，五种状态）；连接器目录与开放范围；沙箱只读挂载；`connector import / list`；**个人 MCP 支持 OAuth（自动发现、动态注册、浏览器跳转授权）** | — |
| 2 | 命令行连接器 | 连接器包构建脚本；飞书、钉钉、企业微信三个连接器；设备码授权弹窗；对话里的"需要连接"卡片与过期重新授权；`connector_run`；分类表；使用说明 | 1 |
| 3 | 对外发送闸门 | `connector_send`；预演汇总；批量确认卡；会话内免打扰；微信里完成所有确认 | 2（微信确认部分可先做） |
| 4 | 企业机器人 | 问答通道；机器人配置；知识库授权给机器人；网页试用；运营页 | — |
| 5 | 机器人渠道 | 渠道层；企业微信、飞书、钉钉机器人 | 4 |
| 6 | 对外入口 | 网页嵌入；微信服务号 | 4 |

1–3 与 4–6 可并行。每个工作包按 TDD 实现，并以员工、管理员两种身份走查。

---

## 9. 风险与未核实

| # | 事项 | 影响 | 处理 |
|---|---|---|---|
| R1 | 所有 CLI 运行时必须连厂商公有云 | 完全不出网的客户用不了 CLI 连接器 | 连接器目录页做连通性检查并明确提示 |
| R2 | 钉钉 token 绑定 MAC 地址 | 沙箱重建后可能要重新授权 | 第 2 期开头实测；必要时固定沙箱网卡地址 |
| R3 | 钉钉"发消息"是否需要 `--yes`、机器人回复长度与 Markdown 范围 | 影响分类表和分条 | 联调时实测 |
| R4 | 企业微信 CLI 命令目录由云端下发 | 分类表无法离线写全 | 需要一个测试用的智能机器人；未知命令按 D3 处理 |
| R5 | 飞书、企业微信 CLI 能否对接私有化版本 | 私有化 IM 客户 | 未核实；有客户需求时再查 |
| R6 | 个人微信接入能否企业商用 | 对外宣传口径 | 官方条款未找到，建议商务确认 |
| R7 | 钉钉 `dws auth login --device` 的输出格式、组织未开通时的提示文字 | 授权链接、用户码与"公司没开通"靠关键词识别（r7cli） | 真实联调时按实际输出修订 `DingTalkConnectorDriver` |
| R8 | 企业微信 `get_cli_config` 的 HTTP 方法（按 POST 实现）、`time` 类型与 `bind_source` 取值 | 令牌换取失败则企业微信连接器"连不上" | 用测试机器人联调确认 |
| R9 | 飞书命令名称（快捷命令 `+xxx` 与资源命令）随版本变化 | 分类表命中率 | 锁定版本后用 `lark-cli schema` 输出核对 `commands.yaml` |
| R7 | 飞书文档 / 多维表格等业务域的"对外"命令未逐条核对 | 分类表可能漏判 | 第一版这些域的权限、分享类命令按对外处理 |
| R8 | 命令清单来自文档而非实际运行 | 可能与发布的二进制有出入 | 第 2 期在沙箱内用 `--help` / `schema` 逐条核对后定稿 |
| R9 | 真实联调需要三家的测试应用 | 没有测试应用的只能做到模拟测试通过 | 待定 D4 |
| R10 | MCP 授权规范的元数据路径、客户端标识方式各版本有差异 | 自动发现可能对部分服务不生效 | **已核实**（5.6.1）：按 2025-11-25 版实现并兼容 2025-03-26 版；保留手填 Client ID 和令牌两条后备路径；Client ID 元数据文档不做 |
| R11 | 浏览器 OAuth 要求员工浏览器能同时访问平台和对方服务，平台服务器能访问对方令牌地址 | 纯内网环境连不了公网 MCP | 探测失败时给出明确原因 |
| R12 | 发送闸门的名称反查与预演输出按文档实现：飞书 `contact +get-user --user-id`、`im chats get --chat-id`、`im +messages-mget` 的参数与返回字段；钉钉 `--dry-run` 输出里收件人名称的字段；企业微信 `sessions list` 的字段名（`chat_id` / `chat_name`） | 反查失败时该项预演不通过，员工发不出去 | 联调时按实际输出修订 `connector_send.go` 的解析（名称字段按常见键名宽松匹配） |

---

## 10. 定案（2026-12-16，原"待定事项"）

| # | 问题 | 定案 |
|---|---|---|
| D1 | 企业机器人走轻量问答通道，不进任务循环 | 是。以后要办事再扩展 |
| D2 | ~~微信里能确认哪些类型~~ | **已定：全部类型**（2026-12-16） |
| D3 | 分类表里没有的命令 | 按对外处理（多问一次），核对后补进表 |
| D4 | 三家测试应用由谁提供 | 用户提供；没有的先做到模拟测试通过 |
| D5 | 飞书是否默认允许员工个人授权 | 默认关闭，管理员可开 |
| D6 | 服务号是否纳入本轮 | 纳入，排最后；没有公网的环境跳过 |
| D7 | 个人 MCP 的 OAuth 是否纳入第 1 期 | 纳入：不做的话员工连不上大多数公开 MCP 服务 |
| D8 | 侧栏入口命名 | "连接器"；原"我的 MCP 连接"并入其中的"自定义连接" |
