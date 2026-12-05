# 包级覆盖：444 个 DSH 包 → ZeoKeel 的三种落法

> 判据只有一个：**任何一个 DSH 包，在 ZeoKeel 里要么有同路径的 Go 实现，要么有明确的 Go 侧等价物，
> 要么有所有者的书面决定。** 不存在"没想过"的包。
>
> 生成物与门槛是唯一事实来源：`docs/PARITY.md`（逐包状态）、`docs/CAPABILITY-AUDIT.md`（能力面配对）、
> `docs/WIRE-AUDIT.md`（线协议）。本文件解释**为什么**某些包不写 Go 代码，以及那些包的等价物是什么。
> 与本文件冲突时，以生成物与 `tools/dshinv -check` / `tools/capaudit` / `tools/wireaudit` 的输出为准。

## 1. 三种落法

| 落法 | 含义 | 计数方式 |
| --- | --- | --- |
| **A. 同路径移植** | `packages/<group>/<pkg>` 下有同名 Go 包，`PackageName` = DSH `package.json` 的 `name`，PARITY `status: done|partial` | `docs/PARITY.md` 的「已移植/部分」 |
| **B. Go 原生等价物**（基础能力替换） | DSH 依赖 Node / 原生 npm SDK / JS 运行时的**底层能力**，Go 用原生实现替换；宿主契约（配置 schema、服务键、工具名、错误码、文案、独占与回收语义）照 DSH | 见 §2，PARITY 里逐条写偏差 |
| **C. 不写 Go 代码** | 形态本身在 ZeoKeel 不存在（浏览器半边、构建期工具、被 Go 内核取代），或需要 JS 求值器 | 见 §3，每条给出 DSH 侧用途、ZeoKeel 侧等价物、**用户可见后果** |

## 2. B 类：DSH 依赖 Node/原生库、Go 用原生能力替换

| DSH 包 | DSH 的底层依赖 | ZeoKeel 的 Go 原生底座 | 偏差（用户可见） |
| --- | --- | --- | --- |
| `experimental/browser-use-runtime` + `-chrome-devtools-mcp` + `-playwright-mcp` | pinned npm MCP 服务端（`chrome-devtools-mcp`、`@playwright/mcp`）+ 每 Session 一个 Node 子进程 | `internal/browsermcp`：纯 Go MCP stdio 服务端 + CDP 客户端（`coder/websocket`），chromium launch/attach、上游同名工具子集、无障碍快照近似、PNG 截图；CLI 隐藏子命令 `__browser-mcp` | 未装 Node 包时工具集是上游**子集**（不含 fill/drag/network/console 等），`take_snapshot` 是近似格式；契约（schema/独占/串行/回收/错误码）一致 |
| `experimental/browser-use-stagehand-native` | Stagehand（JS worker + JSON-RPC 隧道），act/extract/observe 由 Stagehand 内部推理 | 同上的 CDP 底座 + `packages/core/llm` 跑 act/extract/observe 循环 | 模型调用经本机 llm provider、提示词与上游 Stagehand 不同、元素定位精度取决于快照近似 |
| `experimental/computer-use-cua-driver-mcp` | 已安装的 Cua Driver MCP 可执行文件 | 配置化 MCP provider（命令解析走配置/PATH），契约照 DSH | 命令解析方式（Go 无 npm 解析器） |
| `experimental/computer-use-cua-driver-native` | 内嵌 Cua Driver 原生 npm SDK | Go 原生输入/截图：Linux X11（`xdotool` + ImageMagick `import`）、Windows `user32`/`gdi32`（`SendInput`/`PrintWindow`/`BitBlt`）、macOS 零 cgo 显式不可用 | 工具目录由 Go 静态拥有（8 个工具，无法与上游 schema 逐字节比对）；`elements` 恒空、`element_token` 回报 DSH 自己的 `facility_unavailable`；macOS 不可用（DSH 需原生库） |
| `experimental/environment` / `-local` / `-ssh` / `-ssh-config` | `node:vm` 执行 JS 源、受管理的 Node daemon 进程 | 定义以 Go 实现承载（`Source()` 作身份）；`apps/environment-daemon` 原生制品（自解压 sh stub），真实回环 sshd 端到端 | 远端 daemon 能服务的函数集合在启动时固定（`node:vm` 求值按 C 类不做，见该包 PARITY）；协议/帧/限额/取消/失败分类逐字一致。四包均 `status: done` |
| `experimental/speech-to-text-sensevoice` | `sherpa-onnx-node`（原生 ONNX Runtime） | 云端 `deepseek-asr`（D40 所有者决定） | 无本地转写；宿主侧行为全部移植 |
| `experimental/subagent-oar` / `tool-subagent-oar` | 外部 `@botiverse/oar` JS 库 | **C 类处理**（见 §3）：等价能力由 `subagent-codex` / `subagent-claude-code` 提供 | 见 §3 |

**B 类的验收口径**：宿主契约（配置字段与默认值、服务键、工具名与参数、错误码与文案、独占与回收顺序）
必须与 DSH 一致；底层替换的差异逐条写进该包 `PARITY.md` 的 `## 偏差`，每条带**用户可见后果**。

## 3. C 类：不写 Go 代码的 16 个包（+2 个技能资产目录）

| DSH 包 | DSH 侧用途 | ZeoKeel 侧 | 用户可见后果 |
| --- | --- | --- | --- |
| `apps/web` | 前端源码与构建 | 已发布 npm 产物原样内嵌（`frontend/dist`，D17） | 无：页面即 DSH 前端 |
| `packages/client/web` | 浏览器启动垫片 | 同上（产物内） | 无 |
| `packages/client/store` | 浏览器侧 store | 同上（产物内） | 无 |
| `packages/client/ui-*`（浏览器半边，`status: done` 转述） | React UI | 同上（产物内） | 无 |
| `packages/test-support/client-runtime` | Node 版浏览器测试运行时 | Go e2e 走真实 Chromium（`tools/e2e/*.mjs`） | 无（仅测试基建） |
| `packages/typert/generator` | 从 TS `@Remote` 装饰器生成线协议类型与 zod | 手写 `gateway.Register` + `tools/wireaudit` 静态核对（拦截项 0） | 无：线形状由审计守住 |
| `packages/util/lazy-require` | Node 调用方相对的懒加载 | Go 编译期依赖 | 无 |
| `experimental/webworker-runtime` | 把插件树放进浏览器 Web Worker（内存 VFS + CJS loader） | 不存在该形态（宿主在进程内） | 无该形态，插件路径不经过浏览器 |
| `experimental/webworker-packer` | 构建期打包器（产出 worker 的 VFS 镜像） | 同上 | 无该形态 |
| `experimental/claude-code-mods` | 跑用户写的 Claude Code JS mod（`register(on, options)`） | 无 JS 求值器；等价能力：`hooks-claude-code` 支持既有 hooks 配置 | **用户不能用 JS 写 mod**；hooks 配置这条路仍在 |
| `experimental/client-ui-claude-code-mods` | 上述的浏览器半边 | 前端产物 | 无 |
| `experimental/client-ui-sidechat` | 右侧栏 Sidechat 标签页 | 前端产物 | 无 |
| `experimental/subagent-oar` | 用 OAR 运行时把任务委托给外部 coding agent（OAR 为 JS 库） | `subagent-codex` / `subagent-claude-code` 适配器 | **不能用 OAR 运行时别名**；等价能力存在 |
| `experimental/tool-subagent-oar` | 模型侧 `subagent_oar` 工具 | 同上 | 无 `subagent_oar` 工具；等价工具存在 |
| `apps/desktop-publisher` | Electron 三平台打包与签名 | Wails 壳 + Linux tar.gz/deb + macOS `rcodesign`/notary + Windows `osslsigncode`（`RELEASE.md`） | **安装包形态不同**（Wails 而非 Electron） |
| `apps/plugin-market-generator` | 插件市场索引生成器 | 市场服务已移植（`boot/plugin-market`），生成器不产（D6） | 不产出市场索引 |
| `third_party/cordis` | Cordis 内核（Context/fiber/服务/事件） | `github.com/zeokeel/zeokeel-kernel`（同一内核的 Go 实现） | 无 |
| `packages/preset/agent-preset/skills/**` 的 2 个模板目录 | 技能内示例模板资产 | 随技能原样内嵌（不写 PARITY） | 无 |

## 4. IM（Satori）家族：9 个包，所有者决定不做

`vendor/im/{element,core,markdown,adapter-lark,adapter-qq}`、`experimental/{im,im-bundle,im-session-commands}`、
`third_party/element` —— 规模 ≈ 32,000 行 TS / ≈1,250 个 spec 用例（飞书/QQ 群 ↔ agent 会话）。

**决定**：2026-12-04 所有者明确「IM 接入不做」，D4 保持原判。移植尝试中确认了三个 Go 侧障碍（供将来重开时参考）：

1. `Element.attrs` 在 DSH 是 JS 对象，`toString()`/golden **逐字节依赖插入序** —— Go 必须用有序结构
   （`session-format` 的 `Object`）。
2. `im/core` 依赖外部 npm `path-to-regexp-typed`（`satori:` 内部路由）—— Go 需自写同语义路由引擎。
3. `Element(RenderFunction)` 与 `parse(source, ctx)` 的 `{}` 模板走 **`eval`** —— 与 D5 同类，零 cgo 不可达。

## 5. 如何复核本文件的每个声明

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zk-tmp TMPDIR=/root/.cache/zk-tmp GOCACHE=/data/zeokeel/.gocache
cd /data/zeokeel
go run ./tools/dshinv -check     # 标 done 却列未移植项即失败（D22）
go run ./tools/capaudit          # 能力面配对；门槛面「仅 DSH 有」必须 0 包
go run ./tools/wireaudit         # 线协议；拦截项必须 0
grep -rl '^status: skip' --include=PARITY.md packages apps third_party | wc -l   # 应等于 §3+§4 的行数
```

`grep` 出来的每个路径，都必须能在 §3 或 §4 里找到一行；§2 里每个包都必须有 `status: done`（或 `partial`
且 `## 未移植` 写明剩余依赖）。**这条双向核对是本文件的验收标准。**