status: done

# @deepseek-ai/dsh-desktop-host → apps/desktop-host

DSH 的 Desktop Host 是 Electron 主进程私有的 Node 模式子进程（`src/` 887 行，含 spec 约
2.2k 行）：它通过 `child_process` IPC 收启动凭据，启动 Desktop profile 的 Web 宿主，回报
`ready {url, injections}`，并承载文件拖放、退出检查、更新前任务检查、平台会话与插件操作
诊断。ZeoKeel 的宿主与壳同进程（PLAN.md §2.1），所以"子进程通道"变成 Go API：消息形状与
校验在 `protocol.go`，每个能力一个文件，全部可测。

## 文件映射

| DSH | Go | 验证 |
| --- | --- | --- |
| `src/index.ts`（启动、消息分发、停止） | `host.go`（`Start`/`Host.Handle`/`Stop`） | 编译 + `Handle` 的分支逻辑（经 `protocol_test.go` 与各能力测试） |
| `src/authentication.ts` | `authentication.go`（`ReceiveSecret` 状态机） | `authentication_test.go`（对照 spec 逐例） |
| `src/authentication.ts` 的私有通道 + `apps/desktop/src/parent-authentication.ts`（父进程半边） | `credential.go`（`DesktopCredential`/`NewDesktopCredential`/`Deliver`/`Cookie`/`Clear`，`Channel` 的内存实现） | `credential_test.go`（一次性投递、缓冲先投、清理、不打印）；`credential_e2e_test.go`（真 HTTP 回环：`dsh-desktop-session` 准入 200 / 无 Cookie 401 / 伪造 401、无 token URL、不落盘不进日志） |
| `src/protocol`（index.ts 内的字段校验）+ `src/types.ts` | `protocol.go`（`ParseRequest`、回复类型、安全整数校验） | `protocol_test.go` |
| `src/fatal-diagnostic.ts` | `fatal_diagnostic.go`（64 KiB/8 KiB/8 KiB 三段预算） | `fatal_diagnostic_test.go` |
| `src/operation-diagnostics.ts` | `operation_diagnostics.go`（有界投递、白名单校验） | `operation_diagnostics_test.go` |
| `src/update-tasks.ts` | `update_tasks.go`（`HasDesktopActiveTasks`、`AdmissionLock`） | `update_tasks_test.go` |
| `src/quit-inspection.ts` | `quit_inspection.go`（`QuitInspection`） | `update_tasks_test.go`（quit 用例） |
| `src/file-drag.ts` | `file_drag.go`（`ResolveLocalDragResource`） | `file_drag_test.go`（真实 fs-local + 真实摘要） |
| `src/platform-session.ts` | `platform_session.go`（`PublishPlatformSessions`） | `platform_session_test.go` |
| `src/cli.ts` | `cli.go`（`RunDesktopCLI`、`RuntimeArchivePath`） | 编译；CLI 行为由 `apps/cli` 覆盖 |
| `src/shared-texture.ts` | `shared_texture.go`（能力面，返回不可用） | 编译 + `Capabilities()` |
| `src/windows-cli-signals.ts` | 由 Go 运行时的信号处理覆盖同一需求（见偏差 7） | `cmd/zeokeel` 的 `signal.Notify` |
| `package.json` | `package.go`（`PackageName`、`RunID`） | — |

## 对外 Go API

- `Start(Options) (*Host, error)` / `(*Host).Stop() error` / `(*Host).URL() string`
- `(*Host).DesktopCookie() string`（凭证模式下 `dsh-desktop-session=<secret>`；无凭证时为空）
- `NewDesktopCredential() (*DesktopCredential, error)`、`(*DesktopCredential).Channel()/Deliver()/Secret()/Cookie()/Clear()`
- `(*Host).Handle(ctx, []byte) (any, error)`：`file-drag-resource`、`file-drag-cancel`、
  `quit-inspection`、`update-tasks`、`shutdown`、`shared-texture`
- `(*Host).InspectQuit(ctx) (DesktopQuitInspection, error)`、`(*Host).UpdateTasks(ctx, action) (bool, error)`
- `ReceiveSecret(Channel) *SecretReceipt`（`Wait`/`Done`/`Resolved`/`Err`/`Aborted`/`Dispose`）
- `FormatFatalDiagnostic(error) string`、`ParsePluginOperationRecord`、`MarshalPluginOperationRecord`
- `HasDesktopActiveTasks([]agent.Agent, jobs.JobRegistry) bool`、`NewAdmissionLock() *AdmissionLock`
- `ResolveLocalDragResource(fs.FileSystem, ScopeLookup, address, ctx) (*LocalDragResource, error)`
- `PublishPlatformSessions(PlatformAccount, publish, warn) (stop func())`
- `ParseRequest([]byte) (Request, error)`、`NewRunID() RunID`
- `RunDesktopCLI(args, stdout, stderr, signals) int`、`RuntimeArchivePath(dir) string`

## 全量判定（DSH `apps/desktop-host/src` 12 个文件）

2026-12-03 逐文件复核（**已移植 9 · 平台差异 1 · DSH 特有形态 2**），未发现新的遗漏项：

| 判定 | DSH 文件 | 依据 / 理由 |
| --- | --- | --- |
| 已移植 | `index.ts` | `host.go`（`Start`/`Handle`/`Stop`）：`file-drag-resource`、`file-drag-cancel`、`quit-inspection`、`update-tasks`、`shutdown`、`shared-texture`、私有凭据启动、`ready` 自证准入全部对应；`Handle` 对未知/畸形请求返回 `ErrRequestInvalid`（DSH 静默忽略的请求形状在这里显式报错，见偏差 2） |
| 已移植 | `authentication.ts` | `authentication.go`（状态机 + 私有通道） |
| 已移植 | `fatal-diagnostic.ts` | `fatal_diagnostic.go`（三段预算） |
| 已移植 | `file-drag.ts` | `file_drag.go`（真实 fs-local + 真实摘要） |
| 已移植 | `operation-diagnostics.ts` | `operation_diagnostics.go`（有界投递、白名单校验） |
| 已移植 | `platform-session.ts` | `platform_session.go` |
| 已移植 | `quit-inspection.ts` | `quit_inspection.go`（含 `workspace/session-activity` 的 `schedule` 家族） |
| 已移植 | `types.ts` | `protocol.go` 的回复/请求类型 |
| 已移植 | `update-tasks.ts` | `update_tasks.go`（`HasDesktopActiveTasks` + `AdmissionLock`，锁定期回 503、放行后在途请求排空再复查） |
| 平台差异 | `windows-cli-signals.ts` | koffi 注册 `SetConsoleCtrlHandler` 把 Ctrl+C/Break 转给 Node 信号；Go 运行时已处理同一需求（`cmd/zeokeel` 的 `signal.Notify`） |
| DSH 特有形态 | `cli.ts` | `manageDesktopProfile` 与 pnpm/Node 启动器属 Desktop 运行树（D6）；`RunDesktopCLI` 直接转交 `apps/cli` |
| DSH 特有形态 | `shared-texture.ts` | 原生 hop addon 代理；Wails 无 Chromium 合成器，控制面只保留「不可用」答复 |

## 用户可见能力对照表（四类判定）

DSH 的 Desktop Host 是 Electron 主进程私有的 Node 子进程，用户看不见它本身；它的**用户可见
后果**是：登录不需要 URL token、退出前会问"有任务在跑"、拖进窗口的文件只有被授权的才变成路径、
启动失败给一份可读诊断、更新前会检查在跑的任务。逐条判定：**已对齐** / **形态差异** /
**按决策不做** / **真实缺口**。

| 用户可见后果（用户实际感受到的） | DSH（`apps/desktop-host/src`） | 本包（Go，同进程） | 判定 | 证据 |
| --- | --- | --- | --- | --- |
| 桌面登录不打印/不暴露 token，页面地址里没有凭据 | `parent-authentication.ts` 的 32 字节私有凭据经 IPC `desktop-auth` 一次性投递；`dsh-desktop-session` cookie 只在内存 | `credential.go` + `authentication.go`：一次性投递、重复/畸形即失败、退出清理 | 已对齐 | `credential_test.go`、`credential_e2e_test.go`（真 HTTP 回环 200/401）、`shell_credential_test.go` |
| 退出前提示"有任务在跑 / 有定时提醒" | `quit-inspection.ts`：`hasDesktopActiveTasks` + `workspace/session-activity` 的 `schedule` 家族 | `quit_inspection.go` + `Host.InspectQuit`；壳用它决定确认文案 | 已对齐 | `update_tasks_test.go`（quit 用例）；壳侧 `TestQuitConfirmer*` |
| 更新前停止在跑的任务需要二次确认 | `update-tasks.ts`：`hasDesktopActiveTasks` + `AdmissionLock`（锁定期回 503、放行后排空再复查） | 同（`update_tasks.go`） | 已对齐 | `update_tasks_test.go` |
| 拖进窗口的文件变成可读的本地路径（只对被授权的文件） | `file-drag.ts`：按 Session 资源解析 → `lstat` → 解析往返 → 流式 SHA-256 → 版本/大小复核 → 10 s 超时 | `file_drag.go`（`ResolveLocalDragResource`）同链路 | 已对齐 | `file_drag_test.go`（真实 fs-local + 真实摘要） |
| 启动失败时给一段可读诊断（而不是一坨堆栈） | `fatal-diagnostic.ts`：64 KiB / 8 KiB / 8 KiB 三段预算 | `fatal_diagnostic.go` 同预算；错误渲染用确定性"类型: 消息 → cause 链" | 形态差异 | 偏差 3；用户可见后果：诊断里没有 Node 的 `util.inspect` 内部属性与堆栈帧，长度与段落结构相同 |
| 插件操作失败时有诊断记录 | `operation-diagnostics.ts`（有界投递、白名单） | `operation_diagnostics.go` 同 | 已对齐 | `operation_diagnostics_test.go` |
| Platform 会话（登录态）在宿主侧发布 | `platform-session.ts` | `platform_session.go` | 已对齐 | `platform_session_test.go` |
| 共享纹理预览（把宿主窗口画面交给渲染层） | `shared-texture.ts` 代理原生 hop addon | 控制面只回"不可用" | 按决策不做 | 未移植/平台限制节 |
| Windows 控制台 Ctrl+C/Ctrl+Break 转成信号 | `windows-cli-signals.ts`（koffi） | Go 运行时 `signal.Notify` 覆盖同一需求 | 形态差异 | 偏差 7；用户可见后果：无（Ctrl+C 仍能中断） |
| 宿主子进程的启动参数（runtime/project 目录、`--frame-receiver-path`、pnpm/node 路径） | `cli.ts` + argv 契约 | 无（同进程启动，无帧接收器/无 Node 运行时） | 按决策不做 | 平台限制节；用户可见后果：没有可配置的宿主子进程/帧通道，等价能力经 Go API 提供 |
| `ready`/`shutdown` 生命周期（壳据此决定何时显示窗口、退出要不要等） | IPC 消息 `starting`/`ready`/`shutdown-complete` | `Start` 返回即就绪、`Stop` 排空后返回 | 形态差异 | 用户可见后果：没有"宿主启动中"的中间态，窗口在宿主就绪后才建（与 DSH 的 ready 语义一致） |

结论：**已对齐 7 · 形态差异 3 · 按决策不做 2 · 真实缺口 0**。

## 偏差

1. **没有独立的 Desktop profile，所以 Desktop 登录不是一条 Loader 行**：DSH 的 Host 启动
   `profiles/desktop`（Desktop 专属 bundle + 私有插件管理），随后用
   `ctx.plugin(DesktopAuthentication, { readSecret })` 在工作树上挂
   `host-authentication-desktop`。ZeoKeel 只有编译期源码插件（HANDOFF D6），`Start` 启动
   内建的 `web` profile（其中仍有 `host-authentication-token`，与 DSH 的
   `WEB_PROFILE.bundles` 一致），由本包的 `installDesktopAuthentication` 用收到的凭据
   **程序化挂载**同一个 Go 插件 —— 与 DSH 的做法逐点对应，因此**不需要**新增 profile 行。
   决议与理由：ZeoKeel 没有"桌面专属 bundle"（D6），把该行写进 web profile 会让
   `zeokeel web` 也要求私有凭据，破坏浏览器形态；写成独立 profile 又需要 DSH 的 profile
   包管理（不做）。所以按 DSH 的 in-process 挂载形态实现，插件本体仍是
   `packages/host/authentication-desktop`（其 PARITY 标 done）。
   凭证模式的完整通路：壳生成 32 字节（base64url，43 字符）→ `Deliver()` 在私有通道上
   **一次性**投递 `{type:'desktop-auth', secret}` → Host 的 `ReceiveSecret` 收下（
   重复/畸形即失败）→ 挂载校验器 → 用 `dsh-desktop-session` 自证准入（DSH 在发布
   `ready` 前的同一断言）→ 壳的每个转发请求带该 Cookie。凭据不落盘、不进日志（e2e 扫描
   家目录与 stderr）、`Clear()`/`Stop()` 时丢弃；`desktop-auth` 的请求消息形态仍然拒绝
   （凭据只走私有通道）。没有凭证时仍走启动 token（`zeokeel web` 与旧测试路径不变）。
2. **IPC 变 Go API**：`process.send`/`message` 换成 `Host.Handle` 与回调；消息形状、
   请求 id 的安全整数校验、回复的"有且只有一个结果"都保留在 `protocol.go` 并测试。
3. **`FormatFatalDiagnostic` 的错误渲染**：DSH 用 `util.inspect`（depth 4、50 项）。Go 的
   error 没有堆栈也没有可枚举自有属性，所以原文部分按"类型: 消息 → cause 链"确定性渲染；
   启动条目与 composition 两段的结构、字段与三段预算（64 KiB/8 KiB/8 KiB）与 DSH 相同。
4. **`operation-diagnostics` 的预算**用 Go 计数器而不是 `Set` 长度（`sync.WaitGroup`
   不暴露长度），语义（超出即计数并丢弃、dispose 时排空在途投递）与 spec 相同。
5. **`quit-inspection` 的 activity 查询**：DSH 直接 `ctx.waterfall(...)` 读数组；Go 的
   dispatch 结果类型未导出，因此在 `packages/workspace/workspace` 增加了
   `SessionActivityOf`（范围外改动，见本包报告）后复用同一 waterfall。
6. **fs 与 workspaceFiles 以窄接口注入**（`fs.FileSystem` + `ScopeLookup`），因为
   `workspaceFiles.Key` 是具体类型指针，无法在测试里替换；生产路径仍从 ctx 取真实服务。
7. **`windows-cli-signals.ts` 换成运行时信号**：DSH 用 koffi 注册 `SetConsoleCtrlHandler`，
   把控制台 Ctrl+C/Ctrl+Break 转成 Node 的 SIGINT/SIGBREAK。Go 进程由运行时默认处理同一事件
   （`cmd/zeokeel` 已 `signal.Notify`：SIGINT → dispose 后 exit 130，SIGTERM → dispose 后 exit 0），
   没有"注册控制台处理器"这一步，也没有等价的可卸载句柄；断言在 `apps/cli` 的关机用例里。

## 未移植

无。宿主行为已全部移植：`src/` 的 12 个文件里 9 个逐文件对应、1 个由 Go 运行时覆盖同一需求
（记入偏差 7）、2 个属 Electron/Node 形态（D6，见下面两节）。

## 平台或环境限制（B 类）

- **`src/shared-texture.ts`（共享纹理控制面）。** DSH 的 Host 加载原生 hop addon 并代理
  `capabilities` / `adapter-luid` 控制消息。Wails 的 WebView 没有 Chromium 合成器，`sharedTexture`
  服务在 ZeoKeel 里本就是 no-op seam（`packages/shared-texture`），因此控制面只保留类型与
  "不可用"答复（`shared_texture.go`）。**用户可见后果**：桌面端没有"把宿主窗口画面以共享纹理
  交给渲染层"的预览通路（原生帧转发/预览的前端包在本移植里一并列为 `skip`，见
  `PARTIAL-CAPABILITY-AUDIT.md` §2.2 与各前端包 PARITY），页面里的窗口预览走普通图像/无预览；
  不影响会话、工具与账号面。
- **`profile` / `runtimeDir` / `projectDir` / `pnpm` / `nodeBin` / `--frame-receiver-path` 等 argv。**
  这是 Electron 打包布局的契约（Host 是 Electron 主进程拉起的 Node 子进程，帧接收器是 Electron
  的原生窗口）。Wails 没有帧接收器、也没有独立 Node 运行时，`Start` 只接受宿主自己的参数。
  **用户可见后果**：壳与宿主同进程启动，没有"宿主子进程 + 帧通道"可配置；等价能力（窗口、
  拖放、退出检查、更新前任务检查）都在 `started` 后经 Go API 提供，行为对用户一致。

## 按产品决定不做（C 类）

- **Desktop profile 的运行时树与 pnpm/Node 启动器**（`src/cli.ts` 的 `manageDesktopProfile`）。
  ZeoKeel 没有 npm 安装、也没有第二个 profile（HANDOFF §7 D6），`RunDesktopCLI` 直接转交
  `apps/cli`。**用户可见后果**：没有"修复/重建桌面运行时""用 pnpm 装桌面插件"这类命令，
  桌面形态随安装包一起升级；`zeokeel --profile desktop …` 仍按 DSH 原文案拒绝。

## 未移植（非宿主行为）

- `apps/desktop-host/tests/*.spec.ts` 里依赖真实 Cordis 树 + webserver + WebSocket 的用例
  （`authentication.spec.ts` 最后一个 HTTP 用例、`shared-texture.spec.ts`）：前者由
  `packages/host/authentication-desktop` 的 `plugin_test.go` 覆盖（同一 Cookie 校验器），
  并在 `credential_e2e_test.go` 里以**真 HTTP 回环**再验一次（真 profile、真 Cookie 准入）；
  后者随共享纹理一并标为不可用。其余用例逐个移植成 Go 测试。