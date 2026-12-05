# ZeoKeel 重建规划

> 日期：2026-12-02 · 对标：DeepSeek Harness（DSH）**v0.2.3-alpha.3**（commit `841f76d3`，MIT）
> 形态：桌面端工具 · 壳：**Wails 3.1.0** · 后端：**Go 1.27**，1:1 实现 DSH 宿主（host）

---

## 0. 目标与边界

**一句话**：DSH 的前端原样运行在 Wails 窗口里，后面换成一个 Go 写的宿主；协议、行为、**磁盘数据格式**与 DSH 一致。ZeoKeel 的数据目录是 `~/.zeokeel`（不占用 `~/.dsh`）；因为格式相同，DSH 用 `DSH_HOME=~/.zeokeel` 就能打开同一份数据，反之 ZeoKeel 也能指向一个 DSH 目录。

| 已定 | 内容 |
| --- | --- |
| 前端 | 直接使用 DSH 的 UI 组件包（`packages/client/*`、`client-ui-*`），**不改源码**；从锁定 tag 构建一次，产物内嵌进程序 |
| 品牌 | 换成 ZeoKeel（素材来自 `logo/`），保留 DSH 的 MIT 版权声明。注意：`dsh-brand` 只是 TS 类型工具；视觉品牌分散在 `client-ui-brand-official`（侧栏标志，不加载即可）、会话首屏的动画鱼标志、外壳 `index.html`/favicon、各包 locale 里的 "DeepSeek Harness" 文案——在 M6 用"品牌覆盖层"统一处理（替换外壳资源 + 一个 ZeoKeel 品牌前端包 + 文案覆盖），其余包不改 |
| 后端 | Go 1:1 实现 DSH 宿主：同样的 RPC 方法、事件、会话语义 |
| 数据 | 根目录 **`~/.zeokeel`**（可用 `ZEOKEEL_HOME` 覆盖），目录结构与文件格式**与 DSH 的 `~/.dsh` 完全一致、两边通用**：会话 v4（zstd 分帧 + 校验 + 代际不可变）、storage-json、settings、`.credentials.yaml`、profile/patch、flock 租约 |
| 插件 | **只有源码插件**：编译期决定装哪些，编译后不可增删；运行时只能启用/停用。不做 npm 安装、不做用户扩展（node:vm） |
| 版本 | 锁定 DSH v0.2.3-alpha.3；升级 DSH = 一次显式的迁移工程 |
| 交付 | **单个可执行文件**：前端产物经 `embed.FS` 内嵌；运行时无 Node、无 pnpm（Node 只在开发/CI 用于构建前端与跑参考宿主） |
| 沙箱 | 与 DSH **行为逐字一致**，详见 §7.1 |

**不做（v1）**：插件市场 / npm 安装、`extensions`（cordis-host-runner）、HMR、`experimental/*`（liveshare、inspector、IM、forge 等）。
**待定**：PTC（模型写 TS 执行）与 JS 工作流——它们需要 JS 运行时，见 §8。

---

## 1. 资产盘点

| 资产 | 是什么 | 在新项目里的角色 |
| --- | --- | --- |
| DSH v0.2.3-alpha.3 源码 | ~685k 行 TS（宿主 ~265k，experimental 另 ~98k，客户端 ~200k），~550 包 | 前端直接用；宿主是"规格书"，逐包对照实现；同时是契约测试的**参考实现** |
| `zeokeel-kernel` v0.1.1 | 纯 Go 的 Cordis 内核（Context 树、fiber、服务、事件、waterfall），零依赖，~10k 行，CORE-001…051 全覆盖 | 插件框架层，直接用 |
| `zeokeel-rig` v0.39.2 | 纯 Go agent SDK，~111k 行：ReAct 循环、压缩、85 个工具（~55 个与 DSH 同名）、DSH 对齐的权限预设与审批、沙箱（进程内 + osrunner）、MCP、LSP、终端、team、costmeter、DeepSeek 线格式 | agent 引擎层；缺口在 rig 里补，不在产品里绕 |
| `logo/` | ZeoKeel 品牌素材 | 替换 `dsh-brand` |

**rig 的缺口**（产品层或 rig 补齐）：DSH 的会话事件模型（rig 用自己的 NDJSON 事件）、工具参数/结果的逐字段对齐、~30 个 rig 独有工具名的去留、DSH 的盘面格式。

---

## 2. 总体架构

```
┌────────────────── Wails 3.1.0（Go 进程）──────────────────────┐
│ WebView ← DSH 前端（apps/web 壳 + 108 个 client.js 包，内嵌）     │
│   │  窗口直接打开 http://127.0.0.1:<端口>/（与 `dsh web` 相同）      │
│   │  HTTP  POST /api/<ns>/<method>  ·  WS /api/remote.mux($events) │
│   ▼                                                              │
│ ① host     启动图 + 注入行、/plugins 组合包、RPC 网关、流复用、事件  │
│ ② contract 从 DSH 生成的 Go 类型：297 个 @Remote（39 个流）、       │
│            65 种会话事件、31 个转发事件                            │
│ ③ runtime  zeokeel-kernel + loader（cordis.yml / patch 语义、     │
│            白名单 !!js 求值、schemastery 配置）                    │
│ ④ plugins  按 DSH 包一一对应的 Go 插件（源码插件，编译期注册）       │
│ ⑤ engine   zeokeel-rig：循环、工具、沙箱、MCP → 适配为 DSH 事件     │
│ ⑥ store    DSH 盘面格式：session v4 / storage-json / settings /   │
│            credentials / profiles，flock 租约与 DSH 互通           │
└──────────────────────────────────────────────────────────────────┘
```

### 2.1 前端如何原样跑起来

- **宿主 = DSH `dsh web` 的 Go 等价物**：在 127.0.0.1 上提供 HTTP + WebSocket，鉴权照搬 DSH 的 token 机制（`host/authentication-token`）。Wails 只是薄壳，窗口直接打开这个回环地址——相当于 DSH 桌面端里 Electron 的角色。同源，前端不需要任何传输钩子；同一个程序也能用 `zeokeel web` 在浏览器里打开，便于测试和与 DSH 逐帧对比。
- 壳：`dsh-web-frontend/dist`（npm 上的现成构建产物，不需要从源码构建 DSH）。
- 宿主必须注入（Go 生成，规则照 `packages/client/modules/src/index.ts` 的 `bootInjections()`）：
  `__DSH_BOOT_READY__` 闸门 → `__ModuleLoader__` 队列脚本（原文照发）→ 批次 preload / bootstrap script → `__DSH_BOOT__ = WebBootGraph{rev, entries, batches}` → 主题样式行。
- 启动图由**编译期插件清单**生成：只有"已编译进来且已启用"的插件出现在图里；没有实现的命名空间不进图（否则返回干净的 `gateway/*` 错误）。
- 路由：`GET /plugins/??a/client.js,b/client.js&rev=R`（顺序拼接、immutable、旧 rev 404）、`.map`、chunk、`/plugins/<pkg>/assets/*`。
- Electron 专属全局（`dshDesktop`、`__DSH_DIRECTORY_PICKER__`、`__DSH_HOST_PATHS__`、`__DSH_LOCALE__` 等）用 Wails 绑定提供；客户端对缺失都有降级，按需逐个补。

### 2.2 传输协议（照 `packages/client/connection`、`packages/api/gateway`）

- 一元调用：`POST /api/<ns>/<method>`，信封 `{type:"client-request", rpcId, method, payload:{args}}` → `{type:"server-response", rpcId, result:{ok, value|error}}`；二进制结果走 multipart。
- 流：`/api/remote.mux` 单 WebSocket 文本帧 `open/item/end/cancel/error`，2s ping。
- 事件：逻辑流 `$events`，首帧 `{type:"ready", clientId, host:{home}}`；`emit` / `waterfall`（审批、提问）/ `cancel`；回复走 `$events/result`。
- 鉴权：仅回环 + 每次启动随机 token（Origin/Host 校验），调用者即 owner。

---

## 3. 代码组织

```
zeokeel/
├── cmd/zeokeel/            main：Wails 应用 + 宿主装配
├── internal/
│   ├── host/               webserver、注入行、启动图、/plugins、鉴权、Wails 绑定
│   ├── gateway/            一元 RPC、remote.mux、$events、错误码、multipart
│   ├── contract/           【生成】DSH 类型与方法描述（不可手改）
│   ├── runtime/            kernel 装配、loader、patch、!!js 白名单、schemastery
│   ├── store/              session v4、storage-json、settings、credentials、flock
│   ├── engine/             rig 适配：rig 事件 → DSH SessionEvent / 投影
│   └── plugins/<group>/<pkg>/   与 DSH packages/<group>/<pkg> 一一对应
├── frontend/               DSH 前端构建脚本与锁定清单（产物内嵌，不入库或入 LFS 另定）
├── tools/
│   ├── dshsync/            拉 DSH tag → 构建客户端 → 抽取 typert/zod → JSON Schema → Go
│   └── conformance/        录制 DSH 参考宿主的流量与盘面 → 回放到 Go 宿主
├── testdata/dsh/           录制的会话流量、DSH 生成的盘面样本
└── logo/
```

**规则**：`internal/plugins` 下的包名、配置 schema、RPC 命名空间与 DSH 一致；插件之间不互相 import，只通过 kernel 服务键交互（与 Cordis 同构）。

---

## 4. 1:1 的验收办法（契约测试）

"1:1"不靠人眼，靠三类自动化测试：

1. **协议契约**：用真实 DSH v0.2.3-alpha.3 宿主作参考，录制典型旅程的全部 HTTP/WS 帧（脱敏、规整化 id 与时间），回放到 Go 宿主逐帧比对。
2. **盘面互通**：DSH 写 → ZeoKeel 读；ZeoKeel 写 → DSH 读（直接用 DSH 的 Node 代码校验），覆盖 v0→v4 迁移与 flock 并发。
3. **类型一致**：`contract/` 由生成器产出，CI 检查"重新生成无 diff"。

参考宿主与 Node 只在**开发/CI**中使用，不进安装包。

---

## 5. 里程碑

| 里程碑 | 内容 | 完成标志 |
| --- | --- | --- |
| **M0 骨架** | Wails 3.1.0 工程；dshsync 能构建 DSH 前端并生成 contract；host 注入行 + 启动图 + /plugins；一元 RPC + remote.mux + `$events` ready | 窗口打开 DSH 界面并显示"已连接"，会话列表为空不报错 |
| **M1 盘面** | `~/.zeokeel` 布局；session v4 读写（zstd、校验、代际、迁移 v0→v4）、storage-json、settings、credentials、profiles/patch、flock | DSH 以 `DSH_HOME=~/.zeokeel` 创建的会话能在 ZeoKeel 中完整显示，反之亦然；盘面互通测试通过 |
| **M2 最小循环** | core（session/agent/agent-loop/tools/system-prompt/scope）、llm + llm-deepseek、fs、shell/bash、subprocess、interaction（审批、权限预设）、session/workspace/settings 控制器，经 rig 驱动 | 发一句话 → 模型 → 工具调用（含审批）→ 落盘 → 界面流式显示；DSH 可继续这条会话 |
| **M3 体验完整** | compaction、spill、guard、todo、context、sandbox、subagent、team、plan、goal | 协议契约覆盖日常编码旅程 |
| **M4 能力面** | skill、web、MCP、document/office、deliverables、attachment、terminal(PTY)、jobs | |
| **M5 外延** | session-query、schedule、账号与凭据流程、多模型（替代 llm-pi-ai）、LSP、SSH、connector、ACP/SDK | |
| **M6 发布** | 三平台打包签名、自动更新、品牌替换验收、文档 | 安装包可交付 |

每个里程碑结束：契约测试全绿 + 盘面互通测试全绿，才进入下一个。

---

## 6. 插件模型（源码插件）

- 插件 = `internal/plugins/...` 下的 Go 包 + 对应的 DSH 前端包（若有），在一张**编译期清单**里登记。
- 构建时清单决定：哪些 Go 插件编译进来、哪些前端包内嵌进启动图。
- 运行时：只能按 DSH 的 `cordis.yml` / patch 语义**启用 / 停用 / 改配置**；插件管理界面里"安装/卸载/市场"入口隐藏或返回不支持。
- 与 DSH 共享 `~/.dsh/profiles/*` 时：遇到 ZeoKeel 没有编译进来的插件行，**保留原样、不执行、不改写**（保证 DSH 再打开不丢配置）。

---

## 7. 主要风险

| 风险 | 应对 |
| --- | --- |
| 体量：核心 RPC ~150–200 个、会话事件 65 种，语义工作量大（估 15–30k 行 Go 起步，全量远大于此） | 生成类型 + 契约录制驱动，按旅程而非按包推进 |
| 盘面互通的并发正确性（两个进程同时开同一 home） | flock 租约与 DSH 同语义；互通测试里专门做并发用例 |
| rig 事件模型与 DSH 不同 | engine 层做适配；必要时在 rig 内加 DSH 事件模式 |
| `!!js` YAML 表达式 | 白名单求值器，只支持 DSH 实际出现的有限集合，遇到未知表达式报错并点名 |
| Wails 自定义协议下的 WebSocket | 默认走 127.0.0.1 本地端口；M0 实测 Wails 3.1 自带 WS 传输能否直接承载 |
| DSH 是 alpha，版本会变 | 锁 v0.2.3-alpha.3；升级作为单独工程，重新录制契约 |

### 7.1 沙箱：与 DSH 一致

DSH 的沙箱**不是 Node 的能力**，而是 Node 去拉起操作系统机制：Linux 先 bwrap、再 Landlock（一个 C 写的 launcher），macOS 用 Seatbelt（`sandbox-exec` + 生成的 profile），Windows 用受限令牌 + ACL + Job Object。Go 拉起同样的机制，效果完全相同；Landlock 还能用纯 Go 系统调用实现，不需要原生插件。我们**不自己写 seccomp**，一律外包给这些 OS 机制。

做法与验收：
- 引擎用 `zeokeel-rig/sandbox/osrunner`，它已有 `conformance_dsh_*` 一致性测试：bwrap 参数、Landlock 授权、Seatbelt profile、Windows 授权形状与 DSH `sandbox-local` **逐 token / 逐字符**相等。
- 三档模式（`read-only` / `workspace-write` / `danger-full-access`）、逐调用策略、被拒后经用户批准的一次性升权、故障关闭（fail-closed）错误文案，全部按 DSH `docs/subsystems/sandbox.md` 对齐。
- 还要补的：① 文件工具走同一策略（DSH `fs/fs-sandbox`）；② Windows ACL 与 DSH `sandbox-windows-acl`（~2.2k 行）的逐项比对；③ **行为级**互测——同一批越权命令（写工作区外、写 /tmp 外、提权、网络）在 DSH 与 ZeoKeel 下跑，拒绝结果与错误码必须一致，三平台进 CI。

---

## 8. 待定问题

1. **PTC / JS 工作流**：需要 JS 运行时（DSH 用 Node 子进程 + node:vm + esbuild）。选项：v1 不做（界面隐藏）/ 依赖用户机器上已装的 Node / 随包附带 Node。
2. **多模型**：DSH 的 `llm-pi-ai` 是 JS 多厂商库；Go 侧用 rig 的 OpenAI 兼容 provider 覆盖到什么程度。
3. **平台优先级**：Windows / macOS / Linux 三平台同时，还是先做一个。
4. **前端产物入库方式**：每次由 dshsync 现构建，还是把构建产物提交进仓库（可复现 vs. 构建依赖 Node）。

---

## 9. 进度

> **最新进度、交接说明与后续执行计划见 [docs/HANDOFF.md](docs/HANDOFF.md)。** 下面是 M0 时的记录，保留作历史。注意：§3 里的 `internal/plugins` 布局与"用 zeokeel-rig 驱动/沙箱引擎"的设想已被实际做法取代——包与 DSH 同路径放在 `packages/`，沙箱直接移植 DSH 的 sandbox-local。

### M0 骨架 ✅（2026-12-02）

- `zeokeel web` 与 Wails 桌面壳（`apps/desktop`，单个 ~57MB 可执行文件，前端内嵌）都能打开 DSH v0.2.3-alpha.3 的完整界面，`$events` 握手与 `/api/remote.mux` 连通。
- 已移植（全部带测试）：loader / include / group、webserver、authentication-token、frontend-static、home-paths、client-modules（宿主半边）、app-boot（web profile）、client-connection（宿主半边）、api-gateway、api-remotes、credentials、credentials-local、web-app（startup / runtime）。
- web profile 组合出 217 行；前端启动图 86 个包与 DSH 一致；宿主侧尚有 100 行无 Go 实现（启动时列出）。
- 契约录制：`tools/dshrecord` + `tools/e2e/drive.mjs` + `tools/e2e/compare.py`；DSH 参考轨迹在 `testdata/dsh/boot-empty-home.ndjson`。

### 下一步：空数据目录下的首屏接口（M1/M2 的第一批）

对比 DSH 参考轨迹，首屏需要而我们尚未实现的接口（19 个）：

| 接口 | 归属 DSH 包（待确认） |
| --- | --- |
| `session/list`、`session/control`（流）、`session/modelCatalog` | api/session-controller、session/*、llm/* |
| `sessionStatus/follow`（流） | session 状态 |
| `workspace/follow`（流）、`workspace/initializeDefault` | api/workspace-controller、workspace |
| `settings/describe` | api/settings-controller、settings |
| `credentials/describe` | credentials |
| `agentPresets/list`、`permissionPresets/catalog` | preset/*、interaction/permission-presets |
| `web/listProviders` | web/* |
| `remoteConnection/status`、`remoteConnection/loginUrl` | client/remote-connection |
| `remoteAccess/follow`（流） | api/remote-access |
| `connectorAccounts/watch`、`account/watch`（流） | connector/*、account/* |
| `pluginEvents/follow`（流） | boot/plugin-manager |
| `dynamicCordisRunner/inventory`、`dynamicCordisRunner/syncInspectManifest` | extensions/cordis-host-runner（我们不做动态插件，返回空清单） |
| `GET /open-in-app/apps` | host/open-in-app |

### 构建注意

- Linux 上 Wails 3.1 默认 GTK4；只有 GTK3 的机器用 `make TAGS=gtk3`（Makefile 默认）。
- 无桌面会话的服务器上跑 GUI 测试：`xvfb-run -a dbus-run-session -- …`（复用常驻的会话总线会让 xdg-desktop-portal 卡住、窗口不出现）。
