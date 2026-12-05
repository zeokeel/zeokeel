# 隐私与出站流量（PRIVACY）

这份文档回答三个问题，并且只回答这三个问题：

1. **ZeoKeel 会把东西发到哪里？**（逐条出站路径，含触发条件与默认值）
2. **默认状态下会不会有东西出去？**（遥测、分析、更新、连接器）
3. **怎么让它彻底离线？**（开关、配置片段、可执行的验证脚本）

判定基线是产品硬性要求：**不向 DeepSeek 或任何第三方发送遥测；用户内容不外发，除非用户显式配置了那个服务。**
仓库层的依据是 [PORTING.md](PORTING.md) §7（产品决策：遥测默认端点为空即不发送）与
[HANDOFF.md](HANDOFF.md) D15/D16（`DSH_*` 开关改名、更新源改为本仓库 GitHub Releases）。

本文的每条结论都可以复现：路径清单是读代码得到的（行号可点），"默认不发"由
[`tools/privacy/egress-check.sh`](../tools/privacy/egress-check.sh) 在网络命名空间里实测（见 §7）。

---

## 1. 三类判定

| 代号 | 含义 | 处置 |
| --- | --- | --- |
| **①** | **只连用户显式配置的端点**（用户填了 baseURL / API key / MCP server / 远端主机） | 允许。没有配置时该路径**不可用**（不是"可用但发到默认地址"） |
| **②** | **连固定第三方主机** | 必须逐个列出域名与用途；不得携带用户内容；尽量可关闭 |
| **③** | **仅本地回环**（127.0.0.1 / `::1` / Unix socket / 子进程 stdio） | 允许，且是默认形态 |

判定口径：**默认配置下（全新 home、没有任何凭据、没装连接器）只允许出现 ③ 和"未配置即不可用"的 ①**。
② 里唯一会**自动**发生的是桌面壳的更新检查（§5.1，已可关闭）；其余 ② 全部由用户动作触发（点安装、点登录、
点插件详情、点"检查更新"）。

---

## 2. 数据流图

```mermaid
flowchart LR
  subgraph host["ZeoKeel 宿主进程（单个 Go 二进制）"]
    direction TB
    agent["Agent 循环 / 工具"]
    ws["webserver<br/>（默认 127.0.0.1，拒绝通配地址）"]
    tele["遥测<br/>session-telemetry-otel<br/>product-telemetry-otel"]
    upd["桌面壳更新检查<br/>（10 分钟周期）"]
    mcp["MCP client"]
    web["web 工具<br/>search / fetch"]
    llm["LLM 适配器<br/>llm-deepseek / llm-pi-ai"]
  end

  subgraph loop["仅本地（③）"]
    browser["浏览器 / WebView 页面"]
    node["node 子进程（PTC 运行时）"]
    mcps["MCP stdio 子进程"]
    sh["ssh / 终端 PTY 子进程"]
  end

  subgraph cfg["用户显式配置的端点（①）"]
    userllm["用户填的模型服务<br/>（含本地 ollama / vLLM）"]
    usermcp["用户填的 MCP server"]
    usertel["用户填的 OTLP collector"]
    remote["用户自己的远端 ZeoKeel Host"]
  end

  subgraph fixed["固定第三方（②）"]
    gh["api.github.com<br/>codeload.github.com"]
    npm["registry.npmjs.org / npmmirror.com<br/>cdn.jsdelivr.net / unpkg.com"]
    ds["api.deepseek.com / platform.deepseek.com<br/>harness.deepseek.com"]
    oauth["claude.ai / auth.openai.com / auth.x.ai<br/>auth.meta.com / oauth2.googleapis.com"]
    vendor["mcp.notion.com / mcp.linear.app / docs.qq.com<br/>gitee.com（钉钉 CLI 镜像）"]
    any["web_fetch 的目标站点<br/>（模型选的任意公网 URL）"]
  end

  browser <-->|"HTTP/WS 回环 + 一次性 token"| ws
  agent --> node
  agent --> mcps
  agent --> sh
  agent --> llm
  agent --> web
  agent --> mcp
  ws --> tele
  upd --> gh
  tele -.->|"默认端点为空：不发"| usertel
  tele -.->|"DSH collector 地址视为未配置"| ds
  llm --> userllm
  llm -.->|"选了 DeepSeek 路由"| ds
  llm -.->|"OAuth 登录"| oauth
  mcp --> usermcp
  web -.->|"搜索需凭据，否则工具不可用"| ds
  web -.->|"抓取默认开启"| any
  ws -.-> remote
```

读图要点：

- 实线是**用户动作或本地子进程**，虚线是**有前置条件的出站**（要么默认关闭，要么需要凭据，要么是固定第三方）。
- 三处"默认不发"的虚线是本轮审计的核心结论：遥测的两条默认路径（空端点、DSH collector 地址）都
  **不会产生连接**，见 §4。
- 宿主**只监听回环**：`packages/host/webserver` 明确拒绝 `0.0.0.0`/`::`（通配绑定等于把远程代码执行暴露到网络），
  `zeokeel web --host 0.0.0.0` 直接报错退出。

---

## 3. 出站路径清单

### 3.1 ① 只连用户配置的端点

| 路径 | 位置 | 目标 | 启用条件 | 备注 |
| --- | --- | --- | --- | --- |
| 模型对话（Messages 协议） | [adapter.go](../packages/llm/llm-deepseek/adapter.go) | 用户填的 `baseURL`（默认值仅在该 provider 被选中时生效：`https://api.deepseek.com/anthropic`） | 用户配置了模型路由与凭据 | 请求头带 `x-deepseek-harness-user-id` / `-session-id`（发给用户选的 provider） |
| 多厂商 provider 目录（~40 家） | [pi_http.go](../packages/llm/llm-pi-ai/pi_http.go)、[provider_data_generated.go](../packages/llm/llm-pi-ai/provider_data_generated.go) | 用户选中的那一家 | 同上 | 目录里是厂商官方 baseURL，不是隐藏上报点 |
| 模型列表 / 文件 API | [listing.go](../packages/llm/llm-deepseek/listing.go)、[files_api.go](../packages/llm/llm-deepseek/files_api.go) | 同一 `baseURL` | 同一路由 | 文件上传只发往该路由 |
| MCP server（HTTP/stdio） | [transport_http.go](../packages/mcp/mcp-client/transport_http.go)、[transport_stdio.go](../packages/mcp/mcp-client/transport_stdio.go) | 用户填的 server URL 或命令 | 用户在设置里加了 server | `servers` 默认 `{}`；OAuth 凭证按 server 走 |
| 远端 ZeoKeel Host | [index.go](../packages/client/remote-connection/index.go) | 用户填的远端地址 | 用户主动"连接远程" | 未配置时不发起任何请求 |
| 遥测 exporter（两条） | [transport.go](../packages/telemetry/otel/transport.go) | `exporter.url`（用户/部署方配置） | **必须**配置；空值 = 不发 | 见 §4 |
| 插件文件下载 | [files.go](../packages/util/plugin-detail/files.go) | 插件所在 npm registry / git 主机 | 用户打开某插件的文件页 | 固定回退主机见 ② |
| 连接器 CLI 安装 | [release.go](../packages/connector/dingtalk/release.go)、[archive.go](../packages/connector/upstream-skills/archive.go) | 厂商 release 主机（②） | 用户在连接器页点"安装" | 未安装则永不联网 |
| 插件安装（pnpm） | [events.go](../packages/boot/plugin-manager/events.go) | 无 | — | **不构成出站**：本构建拒绝 npm 安装（D6），`pnpm add …` 只作为被拒命令的名字回显，不执行 |

### 3.2 ② 固定第三方（按用途）

| 主机 | 用途 | 触发 | 携带的数据 | 默认 |
| --- | --- | --- | --- | --- |
| `api.github.com` | 桌面壳检查新版本（`/repos/zeokeel/zeokeel/releases/latest`） | **自动**（启动一次 + 每 10 分钟 + 窗口获焦） | 产品版本号、User-Agent（无用户内容） | 开；可用 `ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED` 关闭（见 §5.1） |
| `registry.npmjs.org`、`registry.npmmirror.com` | 插件页探测"哪个 registry 更快"（两个 `/-/ping` 竞速） | 打开插件管理对话框 | 无 | 开（`registryProbeEnabled`，进程内缓存 5 分钟） |
| `cdn.jsdelivr.net`、`unpkg.com`、`registry.npmmirror.com` | 插件详情读取 README/文件 | 用户打开插件详情 | 包名+版本+路径 | 回退链，按需 |
| `api.deepseek.com`、`platform.deepseek.com`、`harness.deepseek.com` | DeepSeek 账号登录、通知、模型路由、Web 搜索 | 用户选 DeepSeek 路由或登录 | 会话内容（仅对模型路由）、账号 token | 未配置凭据即不可用 |
| `claude.ai`、`auth.openai.com`、`auth.x.ai`、`auth.meta.com`、`oauth2.googleapis.com`、`bedrock-runtime.*.amazonaws.com`、`api.individual.githubcopilot.com` | 各厂商 OAuth / Bedrock / Copilot 登录与调用 | 用户点"登录该 provider" | 授权码、token | 未登录即不可用 |
| `mcp.notion.com`、`mcp.linear.app`、`docs.qq.com` | 官方连接器的默认 MCP 端点 | 用户安装并启用该连接器 | 用户交给该 MCP 的内容 | 连接器默认不装 |
| `github.com`/`gitee.com`（release 下载）、`codeload.github.com`（技能包） | 钉钉/企微/腾讯会议/飞书 CLI 与技能资产 | 用户点安装 | 无（只下载） | 不安装即不联网 |
| `169.254.169.254`、`169.254.170.2` | AWS 实例元数据（Bedrock 凭据，链路本地地址） | 用户选用 bedrock provider 且未提供静态密钥 | 无 | 未选 bedrock 即不访问 |
| `trtgsjkv6r.feishu.cn`（意见反馈表单） | "联系我们"入口 | 用户点击后交给系统浏览器 | URL 自带 `hide_uid=1&hide_device_info=1&hide_harness_version=1` | 仅用户点击 |
| `web_fetch` 的目标站点 | 抓取用户/模型给出的任意公网 URL | **默认开启**（见 §6.2） | URL、User-Agent（匿名，无 cookie） | 开 |

### 3.3 ③ 仅本地回环 / 子进程

| 面 | 位置 | 绑定 | 说明 |
| --- | --- | --- | --- |
| Web 宿主 | [webserver/index.go](../packages/host/webserver/index.go) | 默认 `127.0.0.1`，**拒绝**通配地址 | 首次访问需 URL 里的 `?token=`（一次性，打印在 stdout），换取 `SameSite=Strict` cookie |
| 桌面壳自有 origin | [shell.go](../apps/desktop/shell.go) | `127.0.0.1:0`（随机端口） | 壳把宿主文档转发到自己的 origin，cookie 只在壳内存里 |
| OAuth 回调 | [pi_oauth.go](../packages/llm/llm-pi-ai/pi_oauth.go) | `127.0.0.1:<port>` | 单次回调 + `state` 校验 |
| 远端登录 token | [browser_auth.go](../packages/host/authentication-token/browser_auth.go) | 回环 | 浏览器授权后回投 |
| ssh helper | [helper_processes.go](../packages/ssh/ssh/helper_processes.go) | Unix socket | 与 `ssh` 子进程通信；远端连接由用户配置 |
| PTC / MCP stdio / 终端 | [bootstrap.go](../packages/ptc-runtime/ptc-runtime-node/bootstrap.go) 等 | 子进程 stdio / PTY | **本地 node / 命令，不走网络**；文档与图像处理（`document/office-kit`）同样只调本地 Kit CLI |

---

## 4. 遥测

### 4.1 组件与默认值

| 组件 | 位置 | 默认 | 默认是否发数据 |
| --- | --- | --- | --- |
| `session-telemetry-otel`（会话日志上报） | [index.go](../packages/session/session-telemetry-otel/index.go) | `mode: FEEDBACK_ONLY`；`exporter.url` 表达式回退到 DSH 生产 collector | **否**：`endpointConfigured()` 把"空"和**DSH 的 collector 地址**都判为未配置 → 不建传输、不发请求；只有用户显式提交反馈时才可能触发，而触发时也没有端点 |
| `product-telemetry-otel`（产品分析导出器） | [index.go](../packages/host/product-telemetry-otel/index.go) | `endpoint: ""`（**ZeoKeel 产品决策**：DSH 默认指向 collector，这里改为空） | **否**：空端点安装的是"不发任何记录"的 channel |
| `product-analytics`（桌面事件收集） | [index.go](../packages/client/product-analytics/index.go) | `enabled: true`，但仅在 profile 名为 `desktop` 时挂载，且只把事件交给 `productTelemetry` | **否**：上一层的空端点把它变成 no-op |
| `otel` 传输层 | [transport.go](../packages/telemetry/otel/transport.go) | 无端点不构造请求 | **否** |

结论：**默认不发送任何遥测**。这三条是逐层独立的"不发"（端点空 → channel 空 → 事件 no-op），
任一层被改错也不会立刻变成外发，但改回 DSH 的 collector 默认值就等于打开了上报——因此
`endpointConfigured` 把 DSH collector 地址硬编码为"未配置"，见下一条。

### 4.2 开关语义（与 DSH 对照）

| 变量 | 语义 | 与 DSH 对应物 | 一致性 |
| --- | --- | --- | --- |
| `ZEOKEEL_TELEMETRY_DISABLED` | **任何非空值**（含 `0`、`false`）都把 `session-telemetry-otel` 行 patch 成 `disabled: true` | `DSH_TELEMETRY_DISABLED`（[profile-context.ts 的 `resolveTelemetryPatch`](../packages/boot/app-boot/profile_context.go) 逐行对照） | **一致**：同为"任何非空值即关"，同为"组合里没有该行时不需要 patch"；已实测 `1`/`false`/`0` 三种取值都不再挂载该行 |
| `ZEOKEEL_TELEMETRY_MODE` | `FEEDBACK_ONLY` \| `DISABLED` | `DSH_TELEMETRY_MODE` | 一致（本构建读 `ZEOKEEL_` 名，见下） |
| `ZEOKEEL_TELEMETRY_OTLP_URL` | 你自己的 OTLP logs 端点；**只有配了它才可能上报** | `DSH_TELEMETRY_OTLP_URL` | 一致，且**DSH 名不再被读**（本轮修，见 §5.2） |
| `ZEOKEEL_PRODUCT_ANALYTICS_OTLP_URL` | 桌面产品分析的端点 | `DSH_PRODUCT_ANALYTICS_OTLP_URL` | 同上 |
| `ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED` | 自动更新检查总开关（**Go-only**） | DSH 无对应物 | 新增，见 §5.1 |

`ZEOKEEL_TELEMETRY_DISABLED` 只关会话遥测行；产品分析那一行由端点（空）与 profile 名（非 `desktop`）双重挡住，
因此**一条开关就够**——这与 DSH 的行为一致（DSH 的开关也只指向 `session-telemetry-otel`），不是缺口。

---

## 5. 本轮发现与处置

### 5.1 已修：桌面自动更新检查没有关闭开关（真实缺陷）

- **问题**：`apps/desktop` 每 10 分钟（另有启动与窗口获焦触发）向 `api.github.com` 查一次新版本，
  只暴露"周期/退避/抖动"，没有任何关闭方式。这是产品里**唯一自动发生**的对外连接。
- **为什么算缺陷**：硬性要求是"不外发，除用户显式配置的服务"。GitHub Releases 不是用户配置的服务，
  用户无法拒绝；它虽然不携带用户内容，但会暴露"某 IP 在用 ZeoKeel"与运行版本。
- **修法**（[update_schedule.go](../apps/desktop/update_schedule.go)、[app.go](../apps/desktop/app.go)）：
  新增 `ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED`，**任何非空值**关掉全部自动检查——不装定时器、不挂焦点触发、
  启动时不检查，只在 stderr 留一行提示；"Check for Updates…" 菜单项不受影响（它是用户动作）。
  语义与 `ZEOKEEL_TELEMETRY_DISABLED` 同一口径（隐私开关宁可误关）。测试：
  `TestResolveUpdateScheduleConfigDisablesOnAnyNonEmptyValue`；偏差已写进
  [apps/desktop/PARITY.md](../apps/desktop/PARITY.md) 第 16 条。

### 5.2 已修：组合层仍在读 `DSH_` 命名的遥测变量（真实缺陷）

- **问题**：组合是 DSH 原样的 `cordis.patch.yml`，其中 `session-telemetry-otel` 的
  `exporter.url: !!js process.env.DSH_TELEMETRY_OTLP_URL ?? '<DSH collector>'`，
  `dsh-web-app` 的 `desktop-product-telemetry` 也一样读 `DSH_PRODUCT_ANALYTICS_OTLP_URL`。
  D15 承诺"`DSH_` 名不再被读"，但这两处仍会被读：**用户环境里残留的 DSH 变量会静默改变 ZeoKeel 的上报目标**。
- **修法**（[profile_context.go](../packages/boot/app-boot/profile_context.go) 的 `LoaderEnvLookup`）：
  Loader 的 `process.env` 读口对这三个名字做**重定向**——组合里写 `DSH_TELEMETRY_OTLP_URL` 时，
  取的是 `ZEOKEEL_TELEMETRY_OTLP_URL` 的值；`DSH_` 名本身永远不被读。实测：
  - 只设 `DSH_TELEMETRY_OTLP_URL=http://127.0.0.1:9/dsh` → 行内仍是 DSH collector（视为未配置，不发）
  - 只设 `ZEOKEEL_TELEMETRY_OTLP_URL=http://127.0.0.1:9/zeo` → 行内就是该端点
  测试：`TestLoaderEnvLookupRenamesTelemetrySwitches`。

### 5.3 未修（需要产品决定）：`web_fetch` 默认开启，且本地抓取器不拦内网地址

- **现状**：`tool-web` 的 `fetch` 默认 `true`、`search` 默认 `true`；搜索需要 DeepSeek 凭据（否则工具根本不可见），
  但**抓取不需要任何配置**：`web-fetch-http` 是匿名本地抓取器，模型给出任何公网 URL 就会连出去。
- **为什么列为缺口**：与"用户内容不外发（除用户显式配置的服务）"有张力——URL 由模型决定，
  可以把用户内容塞进查询串；且 [policy.go](../packages/web/web-fetch-http/policy.go) 只校验"绝对 HTTP(S) URL、
  不带凭据、同源重定向"，**不拦私有网段/链路本地地址**（这是 DSH 的原有形状，不是移植引入）。
- **建议**（任一）：
  1. 产品级组合补丁把 `tool-web` 的 `fetch` 默认改 `false`，把"联网抓取"变成显式开启的能力（与搜索对齐）；
  2. 给 `web-fetch-http` 加目标地址策略（拒绝 RFC1918 / 链路本地 / 回环），并在 `PARITY.md` 记为偏差。
- **今天就能关**，但两个 profile 的着力点不同：
  - **web / desktop profile**：`web_fetch` 来自 **agent preset**（宿主 `tool-web` 行在 web 里是 `disabled: true`，
    由 preset 逐条重述 `fetch: true`），所以关掉的是**抓取提供方**这一行——没有 provider 就没有任何请求能出去
    （工具仍在目录里，调用时按 DSH 的"provider 不可用"结构化报错）：
    ```yaml
    - id: web-fetch-http      # 匿名本地抓取器；关掉它 = 没有 web_fetch 能联网
      disabled: true
    ```
  - **base / headless profile**：宿主 `tool-web` 行是活的，直接关工具注册：
    ```yaml
    - id: tool-web
      config:
        fetch: false
        search: false
    ```

### 5.4 记录（非缺陷）：品牌字符串出现在对外请求里

`web-fetch-http` 的 User-Agent 是 `deepseek-harness/0.0.1 (+https://github.com/deepseek-ai)`，
搜索/抓取 API 的 UA 是 `deepseek-harness/0.0.1`，模型请求的 UA 是
`deepseek-harness/0.2.3-alpha.3 (+https://github.com/deepseek-ai/deepseek-harness)`。
这些是**发给用户所选服务（或用户要求抓取的站点）**的报文头，不是遥测；按 PORTING §7 品牌替换留到 M6，
此处仅登记为可被第三方用于识别"客户端是 DSH 系"的指纹。

---

## 6. 用户内容外发路径逐条

### 6.1 Web 搜索（需显式配置）

`web-search-deepseek` 的 `Available()` 要求"有 API key 或已登录账号 + 可用的 baseURL"
（[provider.go](../packages/web/web-search-deepseek/provider.go)）。没有凭据时工具不注册给 Agent，
不会退化成"发到默认地址"。配了凭据后查询词发往 DeepSeek（`api.deepseek.com/anthropic/v1`，可用
`DEEPSEEK_SEARCH_BASE_URL` 改）。`web-deepseek-api` 同理，走 `api.deepseek.com/v1/tools`。

### 6.2 Web 抓取（默认开启，见 §5.3）

匿名 GET，无 cookie、无 Referer；只跟随同源重定向；响应体有字节/字符上限；正文打成
"External web content follows…" 交给模型（不可信数据）。**唯一主动发出的是 URL 与 UA。**

### 6.3 文档 / 图像处理（本地）

`document/office-kit` 调本机 Kit CLI，`attachment-local` 读写本地文件，图像解码是纯 Go。
**不经网络**。

### 6.4 PTC / JS 工作流（本地 node）

`ptc-runtime-node` 用**用户机器上的 `node`** 跑内嵌的 DSH 运行时脚本，走 stdio；没有 node 时报
`PTC_RUNTIME_UNAVAILABLE`，**不下载 node**。

### 6.5 MCP（用户配置的 server）

`mcp-manager` 的 `servers` 默认 `{}`。用户加一个 server 才会连它；HTTP 走用户给的 URL，stdio 走用户给的命令。
官方连接器（Notion/Linear/腾讯文档/钉钉/飞书/企微/腾讯会议）默认不安装，安装动作由用户在插件页发起。

### 6.6 账号 / 登录（用户主动）

DeepSeek 账号登录走 `platform.deepseek.com` → `harness.deepseek.com` 回跳，cookie 由宿主捕获；
其他厂商走各自 OAuth（回环回调 + `state`）。**没有后台静默登录或续期轮询**：资料/余额是"页面要才算"的按需查询。
登录交换时带 `device_id` / `device_model` / `os_version`，其中 `device_id` 是**首次登录时本地生成的随机 UUID**
（`randomUUID`，存在凭据库 `device` 键下），**不是硬件指纹**，也不随机器换硬件变化。

---

## 7. 如何验证

### 7.1 一键跑（推荐）

```sh
make privacy      # = make build + tools/privacy/egress-check.sh
# egress-check.sh: running isolated: unshare -nm, loopback only, dummy default route
# egress-check.sh: ok: no socket left loopback (N snapshot lines)
# egress-check.sh: PASS: first screen + one conversation used loopback only
```

直接调用脚本等价：`tools/privacy/egress-check.sh`（先 `make build`）。

脚本做四件事：

1. `unshare -nm` 起一个**没有对外路由**的命名空间（默认路由挂到一个 dummy 网卡），并把
   `/etc/resolv.conf` 指向一个不可达 DNS——任何外部连接会停在 `SYN-SENT`、任何解析会留下已连接的 UDP socket；
2. 在 `127.0.0.1` 起一个只回一帧的 Messages mock，用 `DEEPSEEK_BASE_URL` 把对话指过去，
   于是"一轮对话"走的是**真实的传输/工具循环/会话落盘**，只是对端在回环；
3. 跑首屏：`zeokeel web --host 127.0.0.1` → 用 stdout 打印的一次性 token 换 cookie → 取
   `index.html` + `manifest.webmanifest` + 首页脚本；再跑 `zeokeel headless "say hi"`；
4. 全程每 200 ms 采一次 `ss -tanp` / `ss -uanp`，最后断言：**没有任何非回环 peer、没有非回环监听**，
   且**自检**（一条故意打到 `192.0.2.1` 的连接）必须被同一套判定抓到——否则"干净"只说明采样器没工作。

已验证的判定强度：把对话指向 `192.0.2.9:port` 时脚本报
`peer SYN-SENT 10.255.255.1:xxxxx 192.0.2.9:xxxxx` 并退出 1；指向回环时 PASS（本次 19 行快照、0 条违规）。

选项：`--binary PATH`、`--keep`（保留证据目录）、`--timeout SEC`、`--no-netns`（无命名空间权限时退化为
"旁观模式"：只看本产品自己的进程，但连接可能在被采样到之前就已成功，所以结论按 advisory 读）。

### 7.2 手工最小复现

```sh
unshare -nm -- sh -c '
  ip link set lo up
  ip link add dummy0 type dummy && ip addr add 10.255.255.1/24 dev dummy0 && ip link set dummy0 up
  ip route add default dev dummy0
  ( while : ; do ss -tanp; sleep 0.2; done ) > /tmp/sockets.log &   # 采样
  ZEOKEEL_HOME=$(mktemp -d) bin/zeokeel headless "say hi"
  kill %1 2>/dev/null || true'
grep -vE "127\.0\.0\.1|\[::1\]|0\.0\.0\.0|:::" /tmp/sockets.log | grep -v "^State" || echo "000 no off-loopback socket"
```

---

## 8. 完全离线运行

按"必须彻底离线"的场景，做齐下面四步即可保证**零外连**（`egress-check.sh` 的 PASS 就是这个状态）：

```sh
# 1) 关掉两条唯一可能"自己动"的路径
export ZEOKEEL_TELEMETRY_DISABLED=1              # 会话遥测行整行 disabled
export ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED=1   # 桌面壳不再查 GitHub Releases

# 2) 模型指向本机：默认路由说 Anthropic Messages 协议，所以给它一个本机兼容端点
#    （vLLM / llama.cpp server / 本地网关都可以；OpenAI 兼容服务则改在设置里选
#    openai 系 provider 并把它自己的 baseURL 填成本机地址）
export DEEPSEEK_BASE_URL=http://127.0.0.1:8000

# 3) 不装连接器、不加 MCP server（都是默认状态）；插件页不要点"安装"
```

再在 profile 的 `~/.zeokeel/profiles/<name>/cordis.patch.yml` 里加两层保险
（`web` profile 的写法；行 id 与 `zeokeel --profile web --dump-config` 的输出一一对应）：

```yaml
# 检索：web_search 需凭据本来就用不了；web_fetch 通过关掉抓取提供方来封死
- id: web-fetch-http
  disabled: true

# 会话遥测整行关闭（等价于 ZEOKEEL_TELEMETRY_DISABLED，写在这里便于审计配置）
- id: session-telemetry-otel
  disabled: true

# 桌面产品分析（仅 desktop profile 会挂载）也不留余地
- id: desktop-product-telemetry
  disabled: true
- id: product-analytics
  disabled: true
```

`headless` profile 没有 `web-fetch-http`/`desktop-product-telemetry` 这些行，只写存在的行即可；
它关 `web_fetch` 的方式是 `- id: tool-web` + `config: {fetch: false, search: false}`。
**行 id 不存在时 patch 会报错**，所以按 profile 抄对应的那几条（`--dump-config` 一眼能看出有哪些行）。

验证：`tools/privacy/egress-check.sh`（默认跑 `web` 与 `headless`），或在 `unshare -n` 里直接跑
`zeokeel web`。离线状态下 `web`/`headless` 都能正常工作（对话对象是本机服务）；
上面这份 `web` 配方已实测：`--dump-config` 里三行都是 `disabled: true`，且 `zeokeel web` 正常起服务。

> 注意：`DEEPSEEK_BASE_URL` / `DEEPSEEK_SEARCH_BASE_URL` / 代理变量属于"引导级"名字，
> `.env` 层只能由 **Harness home 的 `.env`** 设置（项目目录的 `.env` 会被拒绝），
> 见 [app-boot/env.go](../packages/boot/app-boot/env.go)。

---

## 9. 未覆盖 / 前提

- **桌面壳、连接器 CLI、插件安装**这三类需要 GUI/外部程序，未纳入自动脚本；它们的外连点已在 §3 列出，
  且都需要用户动作（安装/登录/检查更新）。
- **固定第三方主机清单**是按代码常量整理的；若 DSH 上游新增 provider，清单要随 `provider_data_generated.go` 更新。
- 审计基线：分支 `master`，`21f5207c`（2026-12-04），对照 DSH `v0.2.3-alpha.3`。