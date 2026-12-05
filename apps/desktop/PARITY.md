status: done

# @deepseek-ai/dsh-desktop → apps/desktop

DSH 的 `apps/desktop` 是 Electron 壳（主进程 12.8k 行 + preload + 打包脚本）。这里是
**Wails 3.1.0** 的对应物：同一组**用户可见能力**，不是逐文件移植（壳不含产品逻辑，
PLAN.md §2.1）。逐项对照见下表；每项都指明 DSH 的源文件与 Go 的实现/验证方式。

## 文件映射

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/main.ts`（窗口、菜单、托盘、单实例、深链接、退出、更新入口） | `app.go`（Wails 装配）、`menu.go`、`quit.go`、`messages.go` | 装配层只做接线，判定逻辑都在可测的纯函数里 |
| `src/single-instance.ts` | `deeplink.go`（`ClassifyLaunch`）+ `application.SingleInstanceOptions` | 锁由 Wails 持有，启动参数分类在本包 |
| `src/tray.ts` | `menu.go`（`TrayMenu`）+ `tray.go`（`ProbeTray`/`ClassifyTrayError`/`TrayFallbackMenu`/诊断记录）+ `tray_wiring.go` + `app.go`（`installTray`） | 打开/退出两个入口，退出走同一确认；无托盘宿主时降级并把两个入口移进应用菜单 |
| `src/web-document.ts`（壳自有文档 + 鉴权转发） | `shell.go`、`brand.go` | 壳自有 origin；宿主 cookie 只在壳内存里 |
| `src/parent-authentication.ts`（父进程持有并投递私有凭据） | `apps/desktop-host` 的 `credential.go`（`NewDesktopCredential`/`Deliver`/`Clear`）+ `app.go` 的接线 | `credential_test.go`、`credential_e2e_test.go`（真 HTTP 回环）、`shell_credential_test.go`（壳 origin 用私有凭据取到文档） |
| `src/quit-confirmation.ts` | `quit.go` | 一次只开一个确认，未知状态按"有任务"处理 |
| `src/background-notice.ts` | `background_notice.go` | Windows 关闭窗口驻留托盘的一次性确认 |
| `src/file-drag.ts`（壳半边） | `filedrop.go` + Wails `WindowFilesDropped` | 路径校验后作为 `zeokeel:file-drop` 事件交给页面 |
| 渲染层收 drop（DSH 直接读 Chromium `File`） | `assets/zeokeel-file-drop.js`（品牌覆盖层注入的桥） | `filedrop_page_test.go`（注入位置/幂等/被 Shell 服务 + Node DOM 夹具执行真实脚本） |
| `src/updates/electron-updater/*` | `update.go`（检查：版本比较、平台产物与摘要文件选择）、`update_download.go`（下载 + SHA-256 校验，文件系统与 HTTP 可注入）、`update_install.go`（三种安装策略的数据与执行）、`update_flow.go`（检查→征询→下载→校验→征询→安装的编排） | 更新源改为 GitHub Releases（D16）；不访问 DeepSeek 的更新服务 |
| `src/update-coordinator.ts` | `update_flow.go`（`RunUpdate`）、`messages.go`（DSH 的 update-* 文案） | 提问与进度都经接缝注入；活动任务检查复用 Host 的 `InspectQuit` |
| `package.json` 的协议注册片段（`setAsDefaultProtocolClient`）与三平台打包声明 | `protocol.go`（生成 Linux 桌面入口行、macOS `CFBundleURLTypes`、Windows `HKCU` 注册表片段）+ `packaging/protocol/`（入库产物） | 系统级注册属打包步骤；生成片段与入库文件由测试逐字节比对 |
| `src/locale.ts` | `messages.go` | 壳渲染的原生文案；渲染层仍用 DSH 包自带 locale |
| `src/main.ts` 的 `shell.openExternal` 调用点 | `external.go`、`navigation.go` | 只放行 http(s) |
| `package.json` / 打包脚本 | `package.go`、`Makefile` 的 `desktop` 目标 | 打包签名不在本阶段（见"按产品决定不做"第 1 条） |
| `src/crash-report.ts` | `crash_report.go` | 崩溃报告文件（头部事实、错误段预算、渲染层控制台尾巴、保留 10 份） |
| `src/fatal-recovery.ts`、`src/startup-error.ts` | `fatal_recovery.go` | 报告状态机、对话框预算与按钮、`-1s` 等待上限 |
| `src/login-shell-environment.ts`、`src/duration-env.ts` | `login_shell_environment.go`、`update_schedule.go`（`ResolveDurationMs`） | 登录 shell 环境探针（`-ilc`、进程组、超时/取消）与毫秒设置校验 |
| `src/update-schedule.ts` | `update_schedule.go` | 共享更新检查期限（周期 / 前台 / 手动）、失败退避、抖动 |
| `src/main.ts` 的 `close` 处理器 | `window_close.go` + `app.go` | 关闭窗口 = 隐藏，不退出（hook 才能取消 toolkit 的关闭监听） |

## 能力 ↔ 实现

| 用户可见能力 | DSH（Electron） | Go（Wails） | 验证 |
| --- | --- | --- | --- |
| 主窗口（1280×820，最小 520×600，标题） | `createWindow` | `app.go` 的 `WebviewWindowOptions` | 2026-12-03 xvfb 实测：`xwininfo` 见 `"ZeoKeel" 1280x820` |
| 第二实例 → 聚焦已有窗口 | `requestSingleInstanceLock` + `second-instance` | `SingleInstanceOptions{UniqueID: com.zeokeel.ZeoKeel}` + `focusPrimaryWindow` | 2026-12-03 xvfb 实测：第二实例即时退出（exit 0），第一实例日志 `forwarded launch focused the window`（锁本身走 D-Bus，必须在同一 session bus 里） |
| 深链接 `zeokeel://open` 聚焦 | `setAsDefaultProtocolClient('dsh')` + `open-url` | `ParseDeepLink` / `ClassifyLaunch` + 第二实例参数转发；系统级注册由 `protocol.go` 生成、`packaging/protocol/` 随包分发（Linux 桌面入口 `MimeType` / macOS `CFBundleURLTypes` / Windows `HKCU` `.reg`） | Go 测试 `TestParseDeepLink*`、`TestClassifyLaunch*`；xvfb 实测第二实例带 `zeokeel://open` → 聚焦；协议片段：`TestProtocolRegistration*`、`TestLinuxDesktopEntryFragment*`、`TestMacURLTypesFragment*`、`TestWindowsRegistryFragment*`（生成字节 == `packaging/protocol/*`，且 `zeokeel.desktop.in` / `Info.plist.in` 含同一段）；`make -n package-linux` / `make -n package-cross` 可看到片段被安装 |
| 原生菜单（平台模板、Settings 可用性、开发项、Edit 菜单标题、F12 隐藏项） | `refreshApplicationMenu` | `BuildMenu` + `installMenu`（角色映射到 Wails `Role`；隐藏项改绑窗口键绑定） | Go 测试 `TestApplicationMenu*`、`TestEveryMenuTitleIsVisible`、`TestEditMenuIsReachableFromTheMenuBar`、`TestHiddenAcceleratorsCarryTheInvisibleShortcuts`、`TestShellMenuStateEntersTheWorkspace`；2026-12-04 xvfb 截图：菜单栏 `Application  Edit`、Application 菜单无空白行 |
| 托盘（Windows 常驻、打开/退出） | `DesktopTray` | `installTray`（`SystemTray`）；`ProbeTray` 先判定会话（显示 + D-Bus session bus，`ZEOKEEL_DESKTOP_TRAY=on/off` 可覆盖）；工具包注册失败经 `application.Options.ErrorHandler` 由 `ClassifyTrayError` 识别，`degradeTray` 销毁图标并把打开/退出移进应用菜单，同时写 `<shell data>/diagnostics/tray.json` | Go 测试 `TestProbeTray*`、`TestClassifyTrayError*`、`TestTrayFallbackMenu*`、`TestWithTrayFallback*`、`TestWriteTrayDiagnostics*`；xvfb 裸 X 无 StatusNotifier 宿主：实测报 `systray error: failed to register` 后继续运行（不致命）。**真实托盘**需要带托盘宿主的桌面会话手工验证 |
| 关闭窗口驻留托盘（一次性确认 + 标记文件） | `DesktopBackgroundNotice` | `BackgroundNotice` | Go 测试 `TestBackgroundNotice*` |
| 退出前任务检查（活动任务/已武装提醒） | `DesktopQuitConfirmation` + Host `inspectQuit` | `QuitConfirmer` + `desktophost.Host.InspectQuit` | Go 测试 `TestQuitConfirmer*`、`TestResolveQuitPrompt` |
| 文件拖放（路径校验 → 页面事件） | `installDesktopFileDrag` + Host `localDragResource` | `NormalizeDropPaths` + `WindowFilesDropped` → `zeokeel:file-drop`；页面半边由品牌覆盖层注入 `zeokeel-file-drop.js`，把应用事件转成 `window` 上的 DOM `CustomEvent('zeokeel:file-drop')`（`detail.files=[{path,name}]`） | Go 测试 `TestNormalizeDropPaths*`、`TestRewriteIndexDocumentInjectsTheFileDropBridge`、`TestShellServesTheFileDropBridge`、`TestFileDropBridgeDispatchesTheWindowEvent`（Node 夹具执行真实脚本，构造器与 legacy 初始化器两条路径）、`TestFileDropPayloadMatchesTheBridgeContract`（Go 发出的事件形状与桥读的键一致）；2026-12-03 xvfb 实跑：壳文档含 `<script src="/zeokeel-file-drop.js"></script>`，该路径 200 + `text/javascript; charset=utf-8` + `no-store`；宿主侧见 `apps/desktop-host/file_drag.go` |
| 系统通知 | 渲染层的 Web Notification API；壳自己只有 `DesktopBackgroundNotice` | 壳侧 `BackgroundNotice` 已实现；渲染层通知由 WebView 的 Notification 权限决定（见偏差 6） | Go 测试 `TestBackgroundNotice*`；渲染层通知需桌面会话手工验证 |
| 外链在系统浏览器打开 | `shell.openExternal`（两处） | `ExternalOpener` + `DecideNavigation` | Go 测试 `TestExternalOpener*`、`TestDecideNavigation*` |
| 外壳 index.html / favicon 品牌覆盖 | Electron 自有 `dsh-app://app/` 文档 | `shell.go` 取宿主渲染的 index 后 `RewriteIndexDocument` + 自有 favicon/manifest | Go 测试 `TestRewriteIndexDocument*`、`TestShellServes*`；2026-12-03 xvfb 实跑进程实测：壳端口返回 `<title>ZeoKeel</title>`、`/zeokeel-favicon.svg` 与 `/zeokeel.webmanifest` 200、`/assets/*` 经壳转发 200，宿主端口对未授权请求 401 |
| 鉴权 cookie 不出现在页面里 | `forwardWebRequest` 丢掉 `set-cookie` | `Shell` 转发时同样丢弃，cookie 只在壳内存 | Go 测试 `TestShellForwardsOtherRequestsWithTheHostCookie`、`TestShellServesTheHostThroughTheDesktopCredential`（文档里不含凭据） |
| 桌面私有凭据登录（壳 → 宿主一次性投递） | `DesktopParentAuthentication`（随机 32 字节 → IPC `desktop-auth` → `dsh-desktop-session`） | `desktophost.NewDesktopCredential` + `Deliver()`（一次性）→ Host `ReceiveSecret` → 挂载 `host-authentication-desktop` → `Host.DesktopCookie()`；壳用它取文档与转发（不再做启动 token 交换） | `credential_test.go`、`credential_e2e_test.go`（真 profile + 真 HTTP 回环 200/401）、`shell_credential_test.go`；凭据不落盘、不进日志、退出清理。2026-12-03 xvfb 实跑 `bin` 进程：壳端口 `/` 返回 `<title>ZeoKeel</title>`+`__DSH_BOOT__`+drop 桥引用、宿主端口匿名请求 401、`/assets/index-*.js` 经壳 200（709 KB）、stderr 无 `dsh-desktop-session`/43 字符凭据 |
| 自动更新（检查 → 下载 → 校验 → 安装，GitHub Releases，不访问 DeepSeek） | electron-updater + 渠道 feed | `CheckForUpdate`（可注入 client/API 根）→ `DownloadUpdate`（HTTPS-only、`SHA256SUMS` 校验、先写 `.part` 再改名、2 GiB 上限）→ `PlanInstall`/`ExecuteInstall`（Windows 换 exe、Linux deb 走 dpkg/pkexec、macOS dmg 与 tarball 交给桌面）→ `RunUpdate` 编排提问与安装 | Go 测试 `TestCheckForUpdate*`、`TestCompareVersions`、`TestSelectAssets*`、`TestDownloadUpdate*`（httptest 假 Release API + 假资产 + 真文件系统）、`TestParseChecksumManifest*`、`TestPlanInstall*`、`TestExecuteInstall*`（真 fs 换 exe、假 fs 断言回滚顺序）、`TestRunUpdate*`（整条流程：征询顺序、活动任务、拒绝后保留文件、手动资产） |
| 关闭窗口 = 隐藏（不退出应用） | `window.on('close')`（`createMainWindow`） | `WindowCloseHides` + `window.RegisterHook(WindowClosing)`：hook 能取消 toolkit 自己的关闭监听，监听器只能在关闭后跑；**没有托盘时回到窗口的唯一办法是再次启动**（DSH 的 Linux 根本没有托盘，行为一致） | Go 测试 `TestWindowCloseHidesUntilTheQuitIsDecided`；2026-12-03 xvfb + openbox 实测：Alt+F4 后窗口 `IsUnMapped`、**进程存活**、无退出确认；再启动带 `zeokeel://open` 的实例回到前台；SIGTERM 干净退出 |
| 单实例在**任何 profile 工作之前**取得锁 | `claimDesktopSingleInstance`（模块顶层） | `application.New` 提前到凭据/宿主/文档服务器之前：第二实例在此直接转发参数并 `exit`，不会启动宿主 | 2026-12-03 xvfb 实测：第二实例 330 ms 内退出并写下 `forwarded launch focused the window`，首实例窗口恢复 `IsViewable` |
| 崩溃报告文件 + 启动期清理 | `crash-report.ts` | `crash_report.go`：`crash-<ISO>-<source>.log`（0600、`O_EXCL`）、头部事实、错误段 256 KiB 预算、保留 10 份、只删自己写的文件名 | Go 测试 `TestCrashReportFileName*`、`TestRenderCrashReportKeepsDSHsSections`、`TestBoundedErrorSectionCutsOnRuneBoundaries`、`TestWriteCrashReportCreatesTheFileOnce`、`TestPruneCrashReports*`、`TestRendererConsoleTail*`；2026-12-03 xvfb 实测（`ZEOKEEL_HOME` 的父路径是普通文件 → 宿主启动失败）：进程 exit 1，`<shell data>/logs/crash-2026-12-03T14-53-24-055Z-main.log` 0600 生成，头部含 `source/phase/app/platform/runtime/shell pid`，错误段是 `*fs.PathError … [cause]: syscall.Errno` |
| 崩溃恢复对话框 | `fatal-recovery.ts` | `fatal_recovery.go`：先写报告（1 s 上限）再开对话框；1200 字符预算、8 行错误尾巴、`EADDRINUSE` 换成专门说明；「退出」「获取诊断报告」两个动作 | Go 测试 `TestRecoveryButtons*`、`TestRecoveryDetailKeepsOnlyTheErrorTail`、`TestFatalRecovery*`（8 例，含慢报告等待上限与 presenter 挂/摘）；对话框只在 toolkit 运行后挂上（窗口 show 事件），启动期致命错误只写报告并退出 |
| 登录 shell 环境（GUI 启动的 PATH） | `login-shell-environment.ts` | `login_shell_environment.go`：读账户记录的登录 shell → `/bin/zsh,/bin/bash,/bin/sh`，`-ilc` 探针 + 双分隔符、独立进程组、按候选超时、取消即杀组；合并时丢掉会话变量与 `ZEOKEEL_*`/`DSH_*`/`ELECTRON_*`，宿主启动前写入进程环境 | Go 测试 `TestParseLoginShellOutput*`、`TestMergeLoginShellEnvironment*`、`TestLoginShellCandidates*`、`TestAccountLoginShell*`、`TestReadLoginShellEnvironment*`（真脚本：成功/exit 3/unparsed/timeout/aborted/Windows 跳读）；2026-12-03 xvfb 实测：`~/.zprofile` 里 `sleep 30` → stderr `login shell /usr/bin/zsh failed (timeout)`、`/bin/zsh failed (timeout)`，之后 `/bin/bash` 成功、窗口照常打开（启动 7.3 s）；正常 profile 时 0 条失败、启动 3.7 s |
| 周期更新检查（共享期限） | `update-schedule.ts` | `update_schedule.go`：10 min 默认间隔、1 h 退避上限、0.2 抖动、失败翻倍、手动绕过、同刻并发合并、`Dispose`；菜单「Check for Updates…」仍是弹窗路径，自动检查只记录（无页面状态指示器，见偏差 13） | Go 测试 `TestResolveUpdateScheduleConfig*`、`TestUpdateScheduler*`（6 例）；2026-12-03 xvfb 实测启动即有一次自动检查：stderr `ZeoKeel: update check: desktop update: no published release` |
| macOS Edit 菜单：Paste and Match Style + 语音 | `macEditMenu` | `menu.go` 的 `darwinEditMenu`（`Shift+Command+V` 显式加速器 + `Speech` 子菜单） | Go 测试 `TestDarwinEditMenuBindsPasteAndMatchStyleAndSpeech` |
| 退出时清理（宿主树、文档服务器、确认框） | `finishQuit` | `run` 的 defer + `OnShutdown` | 2026-12-03 xvfb 实测：SIGTERM → `Quitting application...` → 进程干净退出，无宿主/文档服务器残留 |

## 用户可见能力对照表（四类判定）

逐条对照 DSH `apps/desktop/src` 里**用户能看到/用到**的面（菜单项与快捷键、右键菜单、窗口标题
与最小尺寸、任务栏/坞、通知与点击、拖放、深链接与多实例、更新提示、崩溃恢复、日志目录、托盘、
外链、设置入口、语言）。四种判定：**已对齐** / **形态差异**（写清用户可见后果，不是内部实现
差异）/ **按决策不做**（HANDOFF 决定项） / **真实缺口**（要修；本轮修掉的在下一节列出）。

| 用户可见能力 | DSH（Electron） | 本包（Wails 3.1.0） | 判定 | 证据 |
| --- | --- | --- | --- | --- |
| 窗口标题 | 页面标题即窗口标题（`DeepSeek Harness`） | 静态 `ZeoKeel`，与壳文档 `<title>` 相同 | 形态差异 | 产品名替换（D15）；用户可见后果：标题始终是 ZeoKeel，即使页面内切换会话也不变 |
| 初始尺寸 1280×820 / 最小 520×600 | `createWindow` | `WebviewWindowOptions{Width/Height/MinWidth/MinHeight}` | 已对齐 | xvfb 实测 `xwininfo`：`"ZeoKeel" 1280x820`；选项见 `app.go` 的 `WebviewWindowOptions` |
| 应用菜单：Application/File/Edit/Window | `platformMenus()` + `applicationItems()` | `BuildMenu` 同结构；**本轮补上 Edit 菜单标题** | 已对齐（本轮修复） | `TestEveryMenuTitleIsVisible`、`TestEditMenuIsReachableFromTheMenuBar`；xvfb 截图菜单栏 `Application  Edit` |
| 菜单快捷键（Undo/Redo/Cut/Copy/Paste/Delete/Select All、F12） | Electron 角色项自带原生加速器 | Wails 角色项在非 macOS 走 `webkit_web_view_execute_editing_command`；F12 改为窗口键绑定（**本轮修复**，此前模板里的隐藏项会渲染成空白行） | 已对齐（本轮修复） | Wails `menuitem_roles.go` + `webview_window_linux_editing.go`；`TestHiddenAcceleratorsCarryTheInvisibleShortcuts`；xvfb 截图确认空白 F12 行消失 |
| Settings… 菜单项 | 进入工作区后可点，向渲染层发 `settings` 命令 | **本轮修复**为可点；因为没有 preload 命令通道，点击只把窗口带到前台，设置面板由页内账号菜单打开 | 形态差异 | `TestShellMenuStateEntersTheWorkspace`；用户可见后果：菜单项不再永久置灰，但不会直接弹出设置面板 |
| 右键菜单 | 壳自绘：可编辑区 Undo/Redo/Cut/Copy/Paste/Select All（按 `editFlags` 置灰），选区只有 Copy，空白处不弹 | WebView 原生菜单：可编辑区/选区弹出（条件与 DSH 相同），空白处不弹；项集合/文案/置灰是 WebKit 的 | 形态差异 | Wails runtime 的 context-menu 默认策略 + 偏差 3；用户可见后果：能复制粘贴，但菜单项与 DSH 英文模板不同、无置灰 |
| 关闭窗口 = 隐藏，不退出 | `window.on('close')` + `preventDefault` | `WindowCloseHides` + `Closing` hook；Windows 首次隐藏前一次性确认 | 已对齐 | `TestWindowCloseHidesUntilTheQuitIsDecided`、`TestBackgroundNotice*`；xvfb：Alt+F4 后窗口 UnMapped、进程存活 |
| 托盘：打开/退出 | 仅 Windows 建托盘；其它平台无托盘 | Windows 建托盘；Linux 也尝试（无宿主时降级并把入口移进应用菜单 + 写诊断） | 形态差异 | 偏差 8；用户可见后果：Linux 多了"托盘能出现就出现"的尝试与 `tray.json` 证据，Windows 行为与 DSH 一致 |
| 单实例 + 深链接 | `requestSingleInstanceLock` + `setAsDefaultProtocolClient('dsh')` | `SingleInstanceOptions` + `ClassifyLaunch`/`ParseDeepLink`；系统注册是打包期片段 | 已对齐 | `deeplink_test.go`、`protocol_test.go`；xvfb 实测第二实例转发并聚焦；协议名 `zeokeel://`（重命名） |
| 文件拖入 | `file-drag.ts` + 渲染层 `File` 路径 | `NormalizeDropPaths` + 注入桥转 `zeokeel:file-drop` DOM 事件 | 已对齐 | `filedrop_page_test.go`（Node 夹具执行真实脚本） |
| 文件拖出（把消息里的文件拖到桌面） | `file-drag-files.ts` + `startDrag` + 临时导出 | 无（Wails 无公开拖出入口） | 形态差异 | 用户可见后果：只能"另存/复制路径"，不能把文件从界面拖到文件管理器 |
| 系统通知（会话完成等） | 渲染层 Web Notification；壳只管更新提醒 | WebView 权限由各平台 webview 决定，壳不拦截也不额外授权；壳侧原生通知只有背景驻留确认 | 形态差异 | 偏差 7；用户可见后果：真机上通知是否弹出取决于 WebKitGTK/WebView2 的权限策略，需桌面会话手工验证 |
| 通知点击回到更新确认 | `update-attention.ts`：通知 click → `returnToConfirmation()` | 无通知；更新征询是阻塞对话框 | 形态差异 | 偏差 13；用户可见后果：更新就绪时没有"点通知回到确认"的入口 |
| 任务栏/坞提示 | Windows `flashFrame`、macOS `dock.bounce` | 无 | 形态差异 | 偏差 13；用户可见后果：窗后台时不会闪任务栏/弹坞（Linux 无对应实现，DSH 自身在 Linux 也是 no-op） |
| 外链用系统浏览器打开 | `shell.openExternal`（`setWindowOpenHandler`/`will-navigate` 两处） | `ExternalOpener` + `DecideNavigation`；渲染层请求走宿主 `open-in-app` | 已对齐 | `external_test.go`、`navigation_test.go` |
| 页面内跨站导航的拦截 | `will-navigate` 阻断并改开系统浏览器 | Wails 无该钩子；靠渲染层 `open-in-app`（raw `<a href>` 未拦截） | 形态差异 | 偏差 3；用户可见后果：若前端出现裸跨站链接，WebView 会整页导航离开应用（DSH 会改开浏览器）；当前 DSH 前端不产生这种链接 |
| 更新提示文案与安装语义 | electron-updater：下载/校验/`quitAndInstall` 自动重启 | 自建流程：GitHub Releases、`SHA256SUMS` 校验、按平台安装、**不自我重启**（提示重启） | 形态差异 | 偏差 4；用户可见后果：按钮/说明文案不同（`Install update` / `Restart ZeoKeel…`），安装后需手动再启动 |
| 周期更新检查 | `update-schedule.ts`（10 min、退避、抖动） | `update_schedule.go` 同参数；自动检查只写 stderr | 已对齐 | `TestUpdateScheduler*`；无页面状态指示器（偏差 13） |
| 更新渠道设置 / 强制更新 | 渠道设置、服务端强制更新窗口 | 无（只有 GitHub Releases 一个渠道，D16） | 按决策不做 | 未移植节；用户可见后果：没有渠道切换、没有"必须更新才能继续"的窗口 |
| 崩溃报告文件 | `crash-report.ts`：`crash-<ISO>-<source>.log`、0600、保留 10 份、启动期清理 | `crash_report.go` 同 | 已对齐 | `TestCrashReportFileName*`、`TestPruneCrashReports*`；xvfb 实测生成 0600 报告 |
| 崩溃恢复对话框 | 「退出」「重启」「禁用插件并重启」「获取诊断报告」 | 「退出」「获取诊断报告」（重启需 `app.relaunch()`；插件管理是 D6） | 形态差异 | 偏差 14；用户可见后果：少两个按钮，报告状态机/预算/错误尾巴与 DSH 相同 |
| 日志目录 | `app.getPath('logs')`：macOS `~/Library/Logs/<name>`，其它 `<userData>/logs` | **本轮修复**同一约定（此前 macOS 落在 Application Support 下） | 已对齐（本轮修复） | `TestCrashLogDirFollowsThePlatformConvention` |
| 登录 shell 环境（GUI 启动的 PATH） | `login-shell-environment.ts` | `login_shell_environment.go`（`-ilc` 探针、候选顺序、超时/取消/进程组） | 已对齐 | `login_shell_environment_test.go`；xvfb 实测 `sleep 30` 用例 |
| 桌面私有凭据登录（无 URL token） | `parent-authentication.ts` + 私有通道 | `desktop-host` 的凭据 + 壳内存 cookie | 已对齐 | `credential_e2e_test.go`、`shell_credential_test.go` |
| 原生欢迎/登录窗口、Platform 视图 | `welcome-*.ts`、`platform-view.ts` | 无；用宿主账号与前端登录页 | 按决策不做 | 未移植节 |
| 命令管理（安装/修复 `dsh` 命令） | `command-*.ts` | 无（本构建没有 npm 运行时布局）；菜单里 macOS/Windows 的入口只聚焦窗口 | 按决策不做 | 未移植节；用户可见后果：没有"管理 dsh 命令"对话框 |
| 语言 | 壳文案跟随系统语言（en/zh…） | 壳只有英文；渲染层仍用 DSH 包自己的 locale | 按决策不做 | 偏差 6；用户可见后果：中文系统上原生对话框是英文，页面正文仍是中文 |
| 麦克风等权限 | `setPermissionRequestHandler` 授权 | 无权限回调，壳不拦截不授权 | 形态差异 | 偏差见全量表；用户可见后果：语音输入是否可用取决于 WebView 默认策略 |
| 页面下载 | Chromium 下载管理器（进度/另存对话框） | 交给 WebView 自身处理，壳没有下载管理器或进度面板 | 形态差异 | 全量表「平台差异」行；用户可见后果：下载没有应用内的进度/取消入口，真机行为需桌面会话验证 |
| 共享纹理预览、浏览器租约、窗口材质 | Chromium/Electron 专属 | 无 | 按决策不做 | 未移植节 |
| 全屏状态 IPC、缩放系数 | `windowFullscreen`、`zoomFactor` 换算 | 无（页面自适应） | 形态差异 | 用户可见后果：自绘标题栏的留白/缩放补偿不存在，Wails 用系统标题栏 |
| 开发项：Reload / Restart App and Host / DevTools | `!app.isPackaged` 才出现 | 同条件（`ZEOKEEL_DESKTOP_DEV=1`）；Restart 只提示重启进程 | 形态差异 | `TestDevelopmentMenuAddsReloadAndRestart`；用户可见后果：开发构建里"重启宿主"不会真的重启 |

结论：32 行 = **已对齐 12 · 形态差异 15 · 按决策不做 5 · 真实缺口 4（本轮全部修完）**。DSH 全量 94 个 `src` 文件的逐文件判定见下一节。

## 本轮修掉的真实缺口（2026-12-04）

四条都是"用户能看见"的缺陷，根因各自最小化，修复都在模板/纯函数层并补了测试：

1. **Edit 菜单在菜单栏不可见。** DSH 用 `{ role: 'editMenu' }` 让 Electron 自己给标题；模板照搬
   后 `appendMenuItem` 的"有子菜单"分支只读 `Label`，于是 `AddSubmenu("")` 建了一个没有标题的
   菜单，Undo/Redo/Cut/Copy/Paste/Delete/Select All 全部点不到。修：`Messages.Edit = "Edit"`，
   macOS 与 Linux 的 Edit 项都带标题；`appendMenuItem` 对"角色 + 无标题子菜单"回退到工具包角色项，
   模板写错时退化为本地化菜单而不是消失。测试 `TestEveryMenuTitleIsVisible`、
   `TestEditMenuIsReachableFromTheMenuBar`。xvfb 截图前后对照：`Application` → `Application  Edit`。
2. **F12 开发者工具项渲染成空白菜单行。** DSH 的 `visible: false` 加速器载体在 GTK 上没有"隐藏项"，
   Wails 的 GTK3 `setHidden` 还把可见性参数传反，于是菜单底部出现一条空行（只剩 `F12` 字样）。
   修：渲染时跳过隐藏项，改把它们的加速器绑到窗口键绑定（`HiddenAccelerators` +
   `bindHiddenAccelerator`），F12 仍能开 DevTools。测试
   `TestHiddenAcceleratorsCarryTheInvisibleShortcuts`；xvfb 截图确认空行消失。
3. **Settings… 永久置灰。** `MenuState.EnteredWorkspace` 从未被赋值，DSH 的"进入工作区后可用"
   这条在 ZeoKeel 永远不成立。修：`shellMenuState()` 显式返回 `EnteredWorkspace: true`（壳直接
   启动工作区文档，没有原生欢迎窗口）。测试 `TestShellMenuStateEntersTheWorkspace`。
4. **macOS 的日志/崩溃报告目录不遵循平台约定。** 此前一律落在 `<userData>/logs`；DSH 用
   `app.getPath('logs')`，macOS 是 `~/Library/Logs/<name>`。修：`CrashLogDir(data, home, goos)`
   按平台取目录，恢复对话框显示的路径随之正确。测试 `TestCrashLogDirFollowsThePlatformConvention`。

已关闭（2026-12-04）：**xvfb 下窗口页面区空白**。根因不在 WebKitGTK，而在本包的文档源
`shell.go`：① 反向代理删掉宿主的 `Content-Encoding` 却原样转发压缩体，页面把 gzip 流当 JS 解析
（`SyntaxError: Invalid character '\u001f'`），一个脚本都没执行；② 同一代理把 101 响应的
`Upgrade`/`Connection` 也删了，WebSocket 永远停在「重新连接中…」。两处修法与证据写在
[docs/DESKTOP.md](../../docs/DESKTOP.md)。修复后 Xvfb（有/无 openbox）真跑出首屏并可交互，
WebKitGTK 2.54.3 直连宿主渲染正常 —— 不需要换渲染后端或加 polyfill。

## 偏差

1. **技术栈**：Wails 3.1.0（WebKitGTK / WebView2 / WKWebView）而不是 Electron/Chromium，
   这是 PLAN.md §0 的产品决定。窗口内容与通信完全走宿主 HTTP/WS，行为对齐的是
   `zeokeel web`，所以本包永远不会有与 Electron 主进程逐文件对应的 Go 文件。
2. **壳自有 origin 用 HTTP 回环服务器实现**（`shell.go`），而不是 Electron 的
   `dsh-app://app/` 自定义协议：WebView 对自定义协议的处理各平台不同，回环 HTTP 在三个
   平台行为一致，且同样能做到"宿主只监听回环 + cookie 不进页面"。
3. **导航与右键菜单没有 DSH 那套钩子**：Wails 3.1.0 不暴露 `will-navigate` /
   `setWindowOpenHandler`，也不把 `context-menu` 事件的 `editFlags` 交给应用。导航判定
   写成纯函数（`DecideNavigation`、`ShouldOpenWindowTarget`）并由测试固定，渲染层的
   "在系统浏览器打开"由宿主已移植的 `open-in-app` 包承担。右键菜单：Wails 确实有自绘
   菜单通道（`ContextMenu` + 页面 `--custom-contextmenu`），但它拿不到 `canUndo/canCut/…`
   这类实时编辑状态，DSH 的按状态置灰菜单因此无法等价复刻；本包保留 WebView 自己的原生
   菜单（可编辑区/选区弹出，与 DSH 的弹出条件相同，空白处同样不弹），`ContextMenuItems`
   只作为 DSH 模板的模型与测试夹具存在。**用户可见后果**：右键菜单可用（复制/粘贴/全选
   走 WebKit 原生实现），但菜单项集合与文案是 WebKit 的，不是 DSH 的英文模板，也没有
   DSH 的置灰状态。
4. **自动更新的安装语义由本包自己定义**（2026-12-03 补齐下载/安装）：DSH 把下载、
   校验与原地安装交给 electron-updater（签名由安装器校验）。Go 侧没有对应库，因此：
   ① 校验用发布的 `SHA256SUMS`（缺失即拒绝，绝不安装未校验文件）；② 安装按平台三种策略
   ——Windows 便携 exe 把运行中的镜像改名成 `.old` 再换入新文件（Windows 允许重命名
   运行中的镜像，失败则回滚；下次启动生效）、Linux deb 用 `dpkg -i`（非 root 且有 `pkexec`
   时经它提权，否则只把包和命令交给用户）、macOS dmg / tarball / MSIX 交给桌面完成
   （`ExternalOpener.OpenPath` = DSH 的 `shell.openPath`）；③ 壳**不会自我重启**：
   安装完成后提示用户重新启动（DSH 的 electron-updater 会自动重启），
   因此 `UpdateReadyDetail` / `UpdateRestartNote` 的英文文案与 DSH 同键文案有差异，
   列为本条偏差。
5. **文件拖放的页面半边（已补齐，2026-12-03）**：DSH 的渲染层从 Chromium 的 drop 事件
   拿到 `File`，再经 `webUtils.getPathForFile` 取路径。Wails 的 WebView 不提供该 API，所以
   壳把原生 drop 的路径校验后作为 `zeokeel:file-drop` 应用事件发出；DSH 前端包不听
   Wails 事件、也不能改，于是**品牌覆盖层**（`brand.go` 的 `InjectFileDropBridge`）在壳服务的
   index 里注入 `zeokeel-file-drop.js`（外链 classic script，`<script src>`，无内联；DSH 自己的
   `script-src` 注入行也是这个形状，因此不需要放宽任何 CSP），由它把应用事件转成 `window`
   上的 DOM `CustomEvent('zeokeel:file-drop')`，`detail.files` 为 `[{path, name}]`。
   与 DSH 的差异：页面拿到的是壳已校验的绝对路径，而不是 `File` 对象（Wails 无法给出
   `File`）；空 drop 不派发。
6. **文案语言**：壳的原生文案只有英文（`messages.go`），DSH 提供完整 locale 表（1614 行）。
   渲染层文案不受影响（继续用 DSH 包的 locale 文件）。
7. **渲染层通知**：DSH 的会话完成等通知由渲染层调用 Web Notification API，Electron 默认放行。
   Wails 的 WebView 是否放行由各平台 webview 决定（WebKitGTK 需要权限回调），壳没有拦截也没有
   额外授权钩子；壳自己的原生通知只有"关闭窗口驻留托盘"那一次确认
   （`BackgroundNotice`，与 DSH 同名能力一致）。真机行为（通知是否弹出）标"需桌面会话手工验证"。
8. **托盘降级（2026-12-03）**：DSH 没有对应能力——Electron 的 `Tray` 要么出现，要么被
   桌面静默丢掉，没有受支持的"降级模式"，也没有诊断记录。Wails 与 Electron 一样依赖
   Linux 的 StatusNotifier/AppIndicator 宿主，因此壳把这件事做成显式能力：`ProbeTray`
   先按会话判定（`DISPLAY`/`WAYLAND_DISPLAY` + D-Bus session bus，`ZEOKEEL_DESKTOP_TRAY`
   可覆盖），工具包注册失败则由 `ClassifyTrayError` 识别并**降级为"仅窗口 + 应用菜单"**
   （`TrayFallbackMenu` 把打开/退出放进应用菜单），同时写
   `<shell data>/diagnostics/tray.json`（平台、原因码、显示/总线事实、是否已启用菜单回退）。
   这是平台差异不是行为偏差：能注册托盘的会话里行为与 DSH 一致，降级只在 Electron 会
   静默失败的会话里发生，且比 DSH 多做两件事（保住入口、留下证据）。
   Windows 关闭窗口驻留托盘的行为在降级时**关闭**（无托盘可回，隐藏窗口等于把窗口弄丢）。
9. **协议注册的产物形状（2026-12-03）**：DSH 在运行时调用
   `app.setAsDefaultProtocolClient('dsh')` 让 Electron 自己写注册（mac 由 bundle 声明，
   Win 由 Electron 写注册表）。ZeoKeel 把注册做成**打包期的生成片段**：`protocol.go`
   产出 Linux 桌面入口的 `MimeType` 行、macOS 的 `CFBundleURLTypes`、Windows 的
   `HKCU\Software\Classes\zeokeel` `.reg` 模板，入库在 `packaging/protocol/`，测试断言
   生成字节与入库文件一致。Windows 便携 exe **不自我注册**（写注册表要提权，而 manifest 是
   `asInvoker`），`.reg` 是每用户的可选步骤；Linux 的默认处理程序由用户
   `xdg-mime default` 决定，deb 只负责发布关联（`postinst` 的 `update-desktop-database`）。

10. **macOS Edit 菜单的两个子项（2026-12-03）**：DSH 复制 Electron 的 macOS Edit 菜单，把
    Paste and Match Style 绑到 `Shift+Command+V`，并用 `visible:false` +
    `acceleratorWorksWhenHidden` 保留 `Option+Shift+Command+V` 别名，再加 Substitutions 与
    Speech 两个子菜单。Wails 的角色表里只有 Paste and Match Style / Start Speaking / Stop
    Speaking，**没有** Show Substitutions、smart quotes/dashes、text replacement 角色，也没有
    「隐藏时仍响应加速器」的开关，因此：Paste and Match Style（含 DSH 的加速器）与 Speech 子菜单
    已移植，**隐藏别名与 Substitutions 子菜单不可移植**。另外角色项默认自带 toolkit 的加速器，
    所以带自定义加速器的角色项改成「建项 + `SetRole` + `SetAccelerator`」构造。
11. **OS 会话结束（关机/注销）不跳过退出确认**：DSH 在 Windows `session-end` 与非 Windows 的
    `powerMonitor('shutdown')` 上把 `sessionEnding` 置真，从而跳过退出确认。Wails 两者都不暴露，
    也没有 `logind` 的 D-Bus 依赖可用（`godbus` 在 go.mod 里只是间接依赖，不能直接用），因此
    Go 壳拿不到这个信号：系统关机走 SIGTERM，和 DSH 里「没有归为会话结束的 SIGTERM」一样要确认。
    取消确认时进程会保留到会话管理器强杀（Wails 的 `ShouldQuit` 语义与 Electron `before-quit` 相同）。
12. **渲染层仍是 web 形态**：`preload-platform.ts` 用 `<html data-platform>` 标记桌面形态，DSH 的
    客户端据此启用原生键盘桥（`keyboard.ts` 的 `before-input-event` 拦截、菜单加速器反射、
    `keybindings.json` 持久化、录制期屏蔽菜单快捷键）。ZeoKeel 没有 preload，标记不存在，
    客户端走浏览器路径：DOM 键盘分发 + `localStorage` 偏好。**因此「菜单快捷键随用户绑定变化」
    这一项不存在**（DSH 的菜单加速器来自客户端下发的定义），而不是「映射错了」。
13. **自动更新没有被动表面**：DSH 的自动检查把状态发布给页面（页内状态指示器），只在用户发起时
    弹对话框。ZeoKeel 没有该页面表面，弹窗只出现在菜单项；自动检查因此只写 stderr 记录，不打扰
    用户。`update-attention.ts` 的注意力机制（taskbar flash / dock 弹跳 / 通知点击回确认）随之为
    平台差异（`Flash` 在 Linux 是 no-op，且没有「已下载待确认」驻留态：征询是阻塞对话框）。
14. **崩溃恢复对话框的动作子集**：DSH 的恢复对话框有「退出」「重启」「禁用第三方插件、备份 profile
    patch 并重启」「获取诊断报告」；Go 壳只能做「退出」与「获取诊断报告」——重启需要
    `app.relaunch()`（与偏差 4 的「壳不自我重启」同一限制），插件菜单需要 Desktop profile 的插件
    管理（HANDOFF D6）。报告状态机、预算、转述与按钮顺序仍按 DSH。渲染层控制台尾巴（
    `console-message`）在 Wails 没有钩子，报告里该段固定为空并注明。
15. **桌面登录的载荷语义（形状差异，行为等价）**：DSH 的 `ready {url, injections}` 由 Host 把 index
    注入表交给 Electron 壳（壳自己渲染文档）。ZeoKeel 的壳直接转发宿主渲染好的 index，注入表由
    `frontend-static` 在请求时按被准入的 Peer 渲染，因此 `Host` 不再收集/传递 `injections`。
    页面拿到的文档已含同一张注入表，**用户可见行为相同**；差别只在 `ready` 消息少一个字段。
16. **自动更新检查可以整体关掉（Go-only，隐私）**：DSH 没有关闭自动检查的开关——它只暴露
    周期/退避/抖动三个 `DSH_DESKTOP_UPDATE_CHECK_*` 毫秒设置，最短也是 1 秒一次。ZeoKeel 增加
    `$ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED`：**任何非空值**（含 `0`/`false`）关掉全部自动检查
    ——不装定时器、不挂窗口焦点触发、启动时也不检查，只在 stderr 留一行提示。语义与
    `$ZEOKEEL_TELEMETRY_DISABLED` 一致（隐私开关宁可误关）。这是本产品唯一的**自动**对外连接
    （`api.github.com` 的 Releases 查询，不含任何用户内容），关掉后只有「Check for Updates…」
    菜单项会联网，且必须由用户点击。见 [docs/PRIVACY.md](../../docs/PRIVACY.md)。

## 全量判定（DSH `apps/desktop/src` 94 个文件）

2026-12-03 逐文件过了一遍：**已移植 23 · 平台差异 7 · DSH 特有形态不可移植 64**。
「本批新补」是 2026-12-03 这一轮新写的（前面 6 项与 `main.ts` 的两处）；「平台差异」是
能力存在但平台没有钩子的；「DSH 特有形态」是 Electron 进程模型 / Desktop profile /
原生欢迎页 / 强制更新 / 命令管理 / 插件操作诊断 / 共享纹理带来的、移植后没有对应物的。

| 判定 | DSH 文件 | 依据 / 理由 |
| --- | --- | --- |
| DSH 特有形态 | `account-backend.ts` | Desktop profile 的平台账户命令与 Gateway 流（原生欢迎窗口用）；ZeoKeel 用宿主 `deepseek-account` |
| DSH 特有形态 | `backend-controller.ts` | Desktop backend 的生命周期与静默拆除；壳与宿主同进程，没有独立 backend |
| 已移植 | `background-notice.ts` | `BackgroundNotice`（一次性确认 + 标记文件） |
| DSH 特有形态 | `browser-guests.ts` | Chromium `webviewTag` 侧栏浏览器租约（隔离分区、输入拦截） |
| DSH 特有形态 | `client-metadata.ts` | Electron 进程信息作为客户端身份；由 host `client-metadata` 承担 |
| DSH 特有形态 | `client/styles.d.ts` | 原生欢迎页样式声明 |
| DSH 特有形态 | `client/WelcomePage.tsx` | 原生欢迎页渲染层（独立文档） |
| DSH 特有形态 | `client/welcome.tsx` | 原生欢迎页入口 |
| DSH 特有形态 | `command-installation.ts` | `dsh` 命令链接的可逆安装/修复/提权 |
| DSH 特有形态 | `command-management.ts` | 原生命令管理对话框（只允许固定安装位置） |
| DSH 特有形态 | `command-manager-entry.ts` | 命令管理私有 worker（macOS 提权前固定目标） |
| DSH 特有形态 | `core-package-set.ts` | 提供 Desktop 运行时的签名 npm 包集 |
| 已移植 | `crash-report.ts` | **本批新补**：`crash_report.go`（文件名/渲染/写入/保留 10 份/控制台字节尾巴） |
| DSH 特有形态 | `device-info.ts` | 反馈问卷的设备信息（preload 桥） |
| DSH 特有形态 | `directory-picker.ts` | Electron 目录对话框 IPC；**能力已在宿主侧**由 `host/directory-picker-native`（Linux zenity/kdialog）承担 |
| 已移植 | `duration-env.ts` | `ResolveDurationMs`（update_schedule.go；1000…2147483647 校验与 DSH 同文案） |
| 已移植 | `fatal-recovery.ts` | **本批新补**：`fatal_recovery.go`（报告状态机、1200 字符预算、8 行尾巴、报告按钮） |
| 平台差异 | `file-actions.ts` | **平台差异**：Chromium 下载管理器 + 剪贴板回退；Wails 无下载管理器，页面回退到浏览器下载路径（WebKitGTK 下另存行为需手工验证） |
| 平台差异 | `file-drag-files.ts` | **平台差异**：拖**出**（`startDrag` + 临时导出文件）；Wails 无公开的拖出入口（拖**入**已移植） |
| 已移植 | `file-drag.ts` | `filedrop.go` + `brand.go` 注入的页面桥（丢弃路径已校验） |
| DSH 特有形态 | `host-process.ts` | Node 模式 Host 子进程生命周期；宿主同进程，等价物是 `apps/desktop-host` 的 Go API |
| DSH 特有形态 | `host-protocol.ts` | Host 生命周期协议版本号 |
| DSH 特有形态 | `ipc.ts` | preload 通道名与发送方断言 |
| DSH 特有形态 | `keybindings.ts` | `keybindings.json` 单写者协调（设备本地快捷键偏好） |
| DSH 特有形态 | `keyboard.ts` | `before-input-event` 拦截 + 菜单加速器反射 + 录制期 `setIgnoreMenuShortcuts`（依赖 preload；ZeoKeel 渲染层走 web 形态） |
| DSH 特有形态 | `locale-cache.ts` | 宿主未启动前的最后语言（壳只有英文目录，偏差 6） |
| 已移植 | `locale.ts` | `messages.go`（壳渲染的原生文案；多语言表未移植，见偏差 6） |
| 已移植 | `login-shell-environment.ts` | **本批新补**：`login_shell_environment.go`（`-ilc` 探针、候选顺序、合并规则、超时/取消/进程组） |
| 已移植 | `main.ts` | 装配层：窗口/菜单/托盘/单实例/深链接/退出/拖放（app.go、menu.go、quit.go、background_notice.go、window_close.go） |
| DSH 特有形态 | `mandatory-update-ipc.ts` | 强制更新 preload 通道名 |
| DSH 特有形态 | `mandatory-update-policy.ts` | 强制更新策略（来自 DeepSeek 服务端，D16） |
| DSH 特有形态 | `mandatory-update-window.ts` | 壳自有强制更新模态窗口 |
| 平台差异 | `microphone-permissions.ts` | **平台差异**：Electron 的 `setPermissionRequestHandler` 授麦；Wails 不暴露权限回调，壳不拦截也不额外授权（WebKitGTK 由 webview 决定），真机行为需手工验证 |
| DSH 特有形态 | `node-environment.ts` | Electron Node 模式启动环境（私有启动器） |
| DSH 特有形态 | `operation-history.ts` | 插件操作历史的有界读取 |
| DSH 特有形态 | `operation-journal.ts` | 插件操作诊断的单壳持久化 |
| DSH 特有形态 | `operation-report-job.ts` | 辅助报告的 worker 生命周期 |
| DSH 特有形态 | `operation-report.ts` | 尽力而为的操作历史追加 |
| DSH 特有形态 | `operation-report-worker.ts` | 隔离的辅助报告 I/O |
| DSH 特有形态 | `owned-directory.ts` | Desktop 事务目录清理（不跟随符号链接） |
| 已移植 | `parent-authentication.ts` | `apps/desktop-host/credential.go` + `app.go` 接线（一次性私有凭据） |
| DSH 特有形态 | `paths.ts` | Electron 安装目录布局（userData/resources/runtime） |
| DSH 特有形态 | `platform-ipc.ts` | Platform 桥通道名 |
| DSH 特有形态 | `platform-view.ts` | `WebContentsView` 隔离的 Platform 文档（登录页） |
| DSH 特有形态 | `policy-test-auth.ts` | 测试策略的飞书 cookie 隔离 |
| DSH 特有形态 | `preload-app.ts` | 产品窗口 preload 桥（boot/目录选择/主机路径/文件操作） |
| DSH 特有形态 | `preload-browser.ts` | 浏览器租约的 preload 桥 |
| DSH 特有形态 | `preload-mandatory-overlay.ts` | 强制更新文档挂载桥 |
| DSH 特有形态 | `preload-mandatory.ts` | 强制更新窗口隔离桥 |
| DSH 特有形态 | `preload-menu.ts` | Windows 标题栏菜单标签与原生弹出锚点 |
| DSH 特有形态 | `preload-platform-account.ts` | Platform 账户凭据的一次性拷贝桥 |
| 平台差异 | `preload-platform.ts` | **平台差异**：preload 给 `<html data-platform>` 打桌面标记；无 preload 时渲染层按 **web 形态**运行（快捷键、命令面板都走浏览器路径，见偏差 12） |
| 平台差异 | `preload-theme.ts` | **平台差异**：把页面主题镜像到 Electron `nativeTheme`；Wails 无原生主题钩子（GTK 跟随桌面主题） |
| DSH 特有形态 | `preload-update-dialog.ts` | 更新对话框的响应桥 |
| DSH 特有形态 | `preload-welcome.ts` | 欢迎窗口桥（写凭据、语言、账户视图） |
| DSH 特有形态 | `preload-windows.ts` | Windows 标题栏颜色/菜单同步桥 |
| DSH 特有形态 | `project-manager.ts` | Desktop profile 初始化与原生修复 |
| 已移植 | `quit-confirmation.ts` | `QuitConfirmer` + `ResolveQuitPrompt`（未知状态按有任务） |
| 已移植 | `release.ts` | `version.go`（`ProductVersion`） |
| DSH 特有形态 | `runtime-tree.ts` | 可重定位且有完整性记录的运行时包集 |
| DSH 特有形态 | `settings-file.ts` | 壳设置文件（更新渠道/测试弹窗） |
| DSH 特有形态 | `settings.ts` | 壳启动期偏好（`allowTestAuthPopupWindow`） |
| DSH 特有形态 | `shared-texture/channel.ts` | 共享纹理控制通道 |
| DSH 特有形态 | `shared-texture/ingress.ts` | 共享纹理导入 |
| DSH 特有形态 | `shared-texture/main.ts` | 共享纹理主进程实现 |
| DSH 特有形态 | `shared-texture/preload.ts` | 共享纹理 preload |
| DSH 特有形态 | `shared-texture/presenter.ts` | 共享纹理呈现 |
| DSH 特有形态 | `shared-texture/probe.ts` | 共享纹理能力探测 |
| DSH 特有形态 | `shared-texture/transfer.ts` | 共享纹理传输 |
| 已移植 | `single-instance.ts` | `ClassifyLaunch` + `application.SingleInstanceOptions`（锁在宿主启动前取得） |
| 已移植 | `startup-error.ts` | **本批新补**：并入 `fatal_recovery.go`（`fatalDiagnostic` = 宿主有界诊断） |
| 已移植 | `tray.ts` | `TrayMenu` + `tray.go`（`ProbeTray`/`ClassifyTrayError`/降级与诊断） |
| 平台差异 | `update-attention.ts` | **平台差异**：更新就绪的注意力（Windows `flashFrame`、macOS dock 弹跳、通知点击回确认）；Wails 的 `Flash` 在 Linux 是 no-op、且无通知 API 与「已下载待确认」驻留态（征询是阻塞对话框） |
| DSH 特有形态 | `update-channel.ts` | 更新渠道标识 |
| DSH 特有形态 | `update-cleanup-log.ts` | 无法删除的旧更新文件诊断 |
| DSH 特有形态 | `update-configuration.ts` | 渠道设置失败的用户可见分类 |
| 已移植 | `update-coordinator.ts` | `update_flow.go`（检查→征询→下载→校验→征询→安装） |
| 已移植 | `update-dialog.ts` | 壳自有原生对话框（`askQuit`/`confirmUpdate`/`showInfo`/`askRecovery`） |
| 已移植 | `update-error.ts` | `messages.go` 的 update-* 文案 + `isUpdateSourceGap` |
| DSH 特有形态 | `update-journal.ts` | 资格证据日志（opt-in） |
| DSH 特有形态 | `update-overlay.ts` | 更新文档的独立视图与输入生命周期 |
| DSH 特有形态 | `update-presentation.ts` | 页面状态指示器的语义内容 |
| 已移植 | `update-schedule.ts` | **本批新补**：`update_schedule.go`（共享期限、失败退避、抖动、处置） |
| 已移植 | `updates/electron-updater/channel.ts` | `update.go` 的版本比较与渠道产物选择 |
| 已移植 | `updates/electron-updater/discard.ts` | `update_download.go` 的 `.part` 清理与上限 |
| 已移植 | `updates/electron-updater/http-executor.ts` | `update_download.go`（HTTPS-only、SHA-256 校验） |
| 已移植 | `updates/electron-updater/provider.ts` | `CheckForUpdate` + `SelectAssets`（GitHub Releases，D16） |
| DSH 特有形态 | `update-settings.ts` | 渠道解锁/默认值/失败策略 |
| DSH 特有形态 | `update-window.ts` | 更新确认前的原生窗口准备 |
| 已移植 | `web-document.ts` | `shell.go`（壳自有 origin + 鉴权转发，cookie 不进页面） |
| DSH 特有形态 | `welcome-api.ts` | 欢迎窗口可用的操作 |
| DSH 特有形态 | `welcome-backend.ts` | 原生欢迎操作（共享 Web 认证后端） |
| DSH 特有形态 | `welcome-window.ts` | 原生欢迎窗口与呈现渲染层 |
| 平台差异 | `windows-layout.ts` | **平台差异**：Windows 标题栏高度常量，配套 `titleBarOverlay`（Wails 无 Overlay API，见偏差 2/13） |

## 未移植

无。宿主行为（同一组用户可见能力）已全部移植，逐项对应见上面的文件映射与"能力 ↔ 实现"表；
`src/` 的 94 个文件逐个判定过（已移植 23 · 平台差异 7 · Electron 特有形态 64）。余项只有
"Electron→Wails 的应用层形态差异"与 D6/D16 产品决定，分在下面三节，每条都写了用户可见后果。

## 应用层形态差异：Electron → Wails（B/C 类的总口径）

本包对标的是 DSH 的 **Electron 壳**，这里是 **Wails 3.1.0**（PLAN.md §0/§2.1 的产品决定）。
形态差异本身不是能力缺口，按条目分两类：

- **B（平台/环境限制）**：能力在 Electron 里靠 Chromium/Electron 私有 API 实现，Wails 的
  WebView 没有对应 API，也没有可替代的真机验证面；
- **C（按产品决定不做）**：依赖 Desktop profile / pnpm / DeepSeek 策略服务（D6、D16），或 DSH
  自己也没有的界面。

**用户看到的是"降级后的 Wails 壳"，不是"缺功能"**：窗口、菜单、托盘、单实例、深链接、私有凭据
登录、文件拖入、外链、自动更新、崩溃报告与恢复对话框、周期更新检查都在，且 2026-12-03 有 xvfb
实跑证据（见"能力 ↔ 实现"表的验证列）；降级只出现在下列具体点位上。

## 平台或环境限制（B 类）

1. **Electron 专属全局**（`dshDesktop`、`__DSH_DIRECTORY_PICKER__`、`__DSH_HOST_PATHS__`、
   `__DSH_LOCALE__`、`dshDesktop.textures`）：Wails 没有 preload 桥，这些全局不存在。
   **后果**：前端走自己的降级分支（PLAN.md §2.1）；目录选择改走 `host/directory-picker-*` 的
   回环 HTTP 路径（真原生对话框），不是"点了没反应"。
2. **共享纹理**（`shared-texture*`、`native/shared-texture/*`）：依赖 Chromium 合成器与
   macOS/Windows 原生 hop addon，Wails 的 WebView 没有该路径。
   **后果**：没有"把宿主画面以共享纹理交给渲染层"的预览通路（原生帧转发/预览的前端包一并列为 `skip`）；
   `apps/desktop-host` 的控制面回"不可用"，页面里的窗口预览退化为普通图像/无预览。
3. **更新后自我重启**：electron-updater 会 `quitAndInstall` 并重启，Wails 没有等价物。
   **后果**：安装完成后壳提示用户重新启动（`UpdateReadyDetail`/`UpdateRestartNote` 的英文文案
   与 DSH 同键文案有差异，见偏差 4），不会自己重启。
4. **Electron 专属窗口外观**（`titleBarStyle: hiddenInset`、`vibrancy`、Windows
   `titleBarOverlay`、全屏状态 IPC、缩放系数换算）：Wails 没有等价的窗口材质/标题栏 Overlay API。
   **后果**：窗口用系统原生标题栏与材质，没有 macOS 内嵌标题栏/半透明效果；窗口内容由前端自适应，
   桌面会话里用 xvfb 只能验证"能开、能关、能聚焦"。
5. **页面侧文件动作与拖出**（`file-actions.ts`、`file-drag-files.ts`）：Chromium 的下载管理器与
   `startDrag` 在 Wails 没有对应物。**后果**：页面里的"另存为"回落到 WebView/浏览器下载路径
   （WebKitGTK 下的另存行为需手工验证），把文件从窗口**拖出**到文件管理器不可用（拖**入**已移植，
   见能力表）。
6. **崩溃报告的渲染层控制台尾巴**：DSH 用 Electron 的 `console-message` 钩子抓渲染层输出。
   Wails 没有该钩子。**后果**：`crash-*.log` 的该段固定为空并注明（其余头部事实、预算、保留 10 份
   与恢复对话框的动作都按 DSH）。

## 按产品决定不做（C 类）

1. **安装器形态**（AppImage、dmg、MSIX/NSIS）与 Linux arm64：Linux 只出 deb/tar.gz，macOS 只出
   `.app` tar.gz，Windows 只出便携 exe（`packaging/`、`docs/RELEASE.md` §8）。**后果**：没有
   AppImage/MSIX 安装包，也没有 Linux arm64 资产；自动更新按现有资产（`.deb`/`.exe`/`.dmg`/`.tar.gz`）
   挑选，没有的平台资产退化成"下载 + 交给用户"。签名与公证在 Linux 侧完成（`afabe537`，D24）。
2. **强制更新策略**（`mandatory-update-policy.ts`、`mandatory-update-window.ts`、
   `mandatory-update-ipc.ts`）：策略来自 DeepSeek 的服务端 endpoint，ZeoKeel 不访问 DeepSeek 的
   更新/策略服务（D16）。**后果**：没有强制更新窗口，也没有"必须升级才能继续用"的拦截；
   只有用户发起的检查（菜单项）。
3. **DSH 桌面 profile 与插件管理**（`project-manager.ts`、`command-management.ts`、
   `host-process.ts` 的进程管理、`core-package-set.ts`）：只有编译期源码插件、没有包管理
   （HANDOFF §7 D6）。**后果**：没有 Desktop profile 的创建/修复/插件安装，也没有"禁用第三方
   插件并重启"的恢复动作（偏差 14）；壳直接启动内建 `web` profile（见 `apps/desktop-host`
   PARITY 偏差 1），插件面由 `zeokeel plugin` 的编译期行编辑承担；也没有插件操作历史/诊断日志
   （`operation-journal.ts`、`operation-report*.ts`）。
4. **原生欢迎/登录窗口、Platform 隔离视图、命令管理**（`welcome-*.ts`、`platform-view.ts`、
   `command-*.ts`）：属于 Desktop profile 与 DeepSeek 账号服务的形态。**后果**：登录走宿主
   `deepseek-account` + 前端自己的登录页（同一账号、同一凭据通路），没有独立的原生欢迎窗口与
   命令安装/修复对话框。
5. **更新渠道设置与资格证据**（`settings*.ts`、`update-channel.ts`、`update-settings.ts`、
   `update-journal.ts`、`update-cleanup-log.ts`、`update-configuration.ts`）：D16 只有 GitHub
   Releases 一个渠道。**后果**：没有渠道切换、渠道解锁与资格日志，也没有"无法删除的更新文件"
   诊断；更新失败按 `messages.go` 的 update-* 文案报告。
6. **任务栏进度、窗口状态持久化**：**DSH 本身也没有**这两项能力（`main.ts` 无
   `setProgressBar`/`setThumbarButtons`，也没有窗口位置尺寸的持久化模块）。**后果**：无——两边
   一致，不属于遗漏。

## 未移植（非宿主行为）

- `src/preload-*.ts`（preload 桥）、`src/client-metadata.ts` / `device-info.ts`
  （Electron 进程信息）由 Wails 绑定或前端降级替代，按 CONVENTIONS §3 不移植。
- `tests/*.spec.ts` 中依赖 Electron/Chromium 的用例（`shared-texture-native.e2e.ts`、
  `main-startup.spec.ts` 的窗口断言）无法在 CI 里真实执行：本包用等价的纯函数测试覆盖
  判定逻辑，窗口/托盘/菜单的实际渲染标"需桌面会话，用 xvfb 手工验证"。