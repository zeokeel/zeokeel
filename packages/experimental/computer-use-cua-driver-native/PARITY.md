status: done

# PARITY — packages/experimental/computer-use-cua-driver-native

DSH: `packages/experimental/computer-use-cua-driver-native`
(`@deepseek-ai/dsh-experimental-computer-use-cua-driver-native` v0.2.3-alpha.3)。
Loader 行名 `@deepseek-ai/dsh-experimental-computer-use-cua-driver-native` → `&Plugin{}`，
`inject = ['computerUse','tools','systemPrompt']`（`Inject()` 返回三个 DSH 服务名），配置为空对象
（`schemastery.Object()`，对应 DSH `Schema.object({})`），独占注册名 `cua-driver-native`，
工具公开名 `cua_driver_native__<rawName>`，提示词节 `computer-use:cua-driver-native`
（order = `TOOL_COMPUTER_USE`，退休文案 `The instructions for computer-use:cua-driver-native no longer apply.`）。

**替换方案**：DSH 在宿主进程内嵌入 Cua Driver 的原生 npm SDK（Rust + uniffi）。ZeoKeel 不随包
附带 Node、全局禁 cgo（HANDOFF §7 D9/D24），所以**宿主逻辑照 DSH 移植，底座换成 Go 原生实现**：
平台无关的决策层（目录、工具语义、参数/目标解析、MCP 结果、截图接入、取消、生命周期）与三个
平台的 `Backend` 实现分离，决策层用假底座完整覆盖。

## 文件对照

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（`name`、`inject`、`Config`、`apply`、GUIDANCE、`mountRuntime`） | `index.go`（`Name`、`Inject`、`ConfigSchema`、`Guidance`、`Plugin.Activate`、`runtime.mount`/`call`/`teardown`、`fuseSignals`） |
| `src/error.ts`（`CuaDriverError`、`CUA_DRIVER_ERROR_CODES`） | `error.go`（`CuaDriverError`、`CodeDriverFailed`/`CodeDriverInvalidResult`、`Codes`） |
| `@trycua/cua-driver` 的 `CuaDriver.create`/`listToolsJson`/`callTool`/`shutdown`/`uniffiDestroy` | `backend.go`（`Backend` 接口、平台无关类型、可用性错误分类）、`backend_linux.go`、`backend_windows.go`、`backend_darwin.go`、`backend_other.go` |
| SDK 的 `listToolsJson()` 目录 | `tool_catalog.go`（`Catalog`、`ToolNamePrefix`、`validateCatalog`）——Go 侧静态目录 |
| SDK 的工具实现（截图/点击/输入/权限） | `tools.go`（`driver.call` 与每个工具的语义、MCP 结果构造、错误分类） |
| `@deepseek-ai/dsh-mcp-client` 的 `createMcpToolDefinition` | 复用 `packages/mcp/mcp-client`（本包新增导出 `CreateMcpToolDefinition`，见下） |
| `tests/provider.spec.ts` | `provider_test.go`：目录注册与原始名调用、独占拒绝、构造失败回滚、目录校验、入带拒绝、`CUA_DRIVER_FAILED`、`CUA_DRIVER_INVALID_RESULT`、取消优先、无关工具不受卸载影响、卸载期间保持独占、重启顺序、shutdown 失败、参数解析、不可用平台、真实桌面门控用例 |
| `tests/cancellation.spec.ts` | `provider_test.go` 的 `TestAbortsInFlightScreenshotsAndRestoresTheCallerSignal`（卸载中断截图采集并还原调用方 signal） |
| `tests/loader-composition.spec.ts` | `composition_test.go`：真实 AgentLoop（`agent-loop-testkit` 的 `MountDependencies`/`MountHarness`）+ 脚本模型 + 真实附件存储：首个请求带 guidance 与目录 schema、工具调用产出持久截图、第二个请求带图片引用而非原始 base64、会话里的 tool/result 不含 base64 |
| `tests/native.e2e.ts` | `TestRealDesktopE2E`（`ZEOKEEL_COMPUTER_USE_NATIVE_E2E=1` 门控；只读权限+列窗口，不发输入） |
| `tests/fixtures/cua-driver.ts` | `provider_test.go` 的 `fakeBackend`（`newBackend` 是包级 seam，等价 DSH 的 `vi.mock('@trycua/cua-driver')`） |

## 平台底座边界

| 平台 | 实现 | 能做什么 | 不能做什么（用户可见行为） |
| --- | --- | --- | --- |
| Linux/X11 | `xdotool`（窗口枚举、指针/键盘投递，`--window` 定向投递=背景投递）+ ImageMagick `import`（PNG 截图） | 列窗口、窗口截图、点击/移动/滚轮/输入文本/按键、读权限 | 无 `xdotool` → **激活被拒**，错误给出安装指引；无 `import` → 截图工具返回 `facility_unavailable`（其余工具可用）；无 `DISPLAY` → 每次调用返回“no X display is available”；隐藏窗口不可枚举（`facility_unavailable`） |
| Windows | `golang.org/x/sys/windows` + user32/gdi32 lazy proc：`EnumWindows`/`GetWindowTextW`/`GetWindowRect`、`PrintWindow`+`BitBlt`+`CreateDIBSection`、`SetCursorPos`/`mouse_event`、`SendInput`（`KEYEVENTF_UNICODE` 打字、虚拟键码组合键） | 同左（投递=前台，指针会移动） | UAC Secure Desktop 不可达；真实执行属 Windows 真机验证项（D24：Linux 上只做交叉编译/交叉 vet） |
| macOS | 无（`x/sys/unix` 够不到 AppKit/CoreGraphics 的 `CGEventPost`/`CGWindowListCreateImage`，那些需要 cgo 跳板） | — | **激活被拒**，错误文案给出替代方案（安装 Cua Driver MCP provider 或 `@deepseek-ai/dsh-cua-macos`） |
| 其他 GOOS | 无 | — | 同 macOS（不可用错误 + 替代方案） |

截图编码：Go 标准库 `image/png`；尺寸即窗口像素尺寸（1:1，不缩放、不做 DPI 换算），
与上游 SDK 直接把窗口位图交回的行为一致（无缩放规则需要复现）。

## 偏差

1. **工具目录由 Go 静态拥有（最大的可观察差异）**：DSH 调 `CuaDriver.listToolsJson()` 拿上游目录，
   注册“上游报什么就有什么”；Go 没有 SDK，`tool_catalog.go` 是本地目录
   （`check_permissions`、`list_windows`、`get_window_state`、`click`、`move_mouse`、`scroll`、
   `type_text`、`key_press`）。工具名、`cua_driver_native__` 前缀、参数命名（`target` 与
   legacy `pid`/`window_id`、`element_token`）、MCP 结果形状（`content` + `structuredContent`）
   按 DSH 的 guidance 与 MCP 适配层语义对齐，但**上游 `inputSchema`/`outputSchema` 的逐字节形状
   无法比对**（SDK 不随包）。用户可见后果：模型看到的工具描述/参数由本仓库维护，升级 SDK 不会
   自动带来新工具；上游新增工具需同步改 `Catalog`。
2. **无无障碍元素树（`elements` 恒为空，`element_token` 返回 `facility_unavailable`）**：
   上游 SDK 的窗口快照含 AX/UIA 元素与 token，Go 侧零 cgo 拿不到平台无障碍 API。
   为什么只能这样：AXUIElement/IAccessible 都是 COM/ObjC 接口。用户可见后果：模型只能按
   `get_window_state` 的像素坐标点击；使用 `element_token` 的调用得到 DSH 已存在的
   `facility_unavailable` 记号（macOS 上 DSH 自己也这么报），guidance 文本仍原文保留。
3. **无“入带拒绝”通道**：DSH 的上游工具可以返回 `isError: true` 的 MCP 结果（适配层转成工具错误，
   码为 MCP 工具错误）。Go 的 `Backend` 只用 `error` 表示失败，因此同类拒绝变成
   `CuaDriverError`/`CUA_DRIVER_FAILED`（文案仍是后端原文）。用户可见后果：错误码从
   MCP 工具错误变为 `CUA_DRIVER_FAILED`；模型看到的错误文案不变。
4. **`CUA_DRIVER_INVALID_RESULT` 的触发点**：DSH 解析 SDK 返回的 `rawJson` 字符串，解析失败即该类错误。
   Go 侧结果的等价“原始 JSON”由 `json.Marshal` 产生，因此该分类由包级 seam `marshalResult`
   触发（真实后端不会产生非法 JSON）。用户可见后果：错误码/文案与 DSH 相同，但只会在
   编码失败（例如后端交回不可编码值）时出现。
5. **激活是同步事务，没有“原生导入/发现”的异步窗口**：DSH 在 `apply` 里 `await import()`、`create`、
   `listToolsJson`，期间可被卸载打断（其 `interrupts discovery when unloaded during startup` 用例）。
   Go 的 `Activate` 同步做完保留→构造→注册，失败由内核按逆序回滚。用户可见后果：不存在
   “已占位但工具尚未注册”的中间态；启动中卸载的用例不可表达（本包以“卸载中断在飞调用”覆盖）。
6. **shutdown 失败后仍释放独占注册**：DSH 在原生 shutdown 无法证明完成时**保留**注册
   （要求重启宿主才能换 provider）。内核卸载会执行全部 effect，因此本包在报告错误的同时释放了
   槽位。用户可见后果：`Fiber.Dispose` 返回 shutdown 错误，但随后可以重新挂载/换 provider，
   不必重启宿主；这与 DSH 的“必须重启”不同（`TestFailedNativeShutdownStillReleasesTheReservation` 固定当前行为）。
7. **取消用 `context` 表达**：DSH 用 `AbortSignal.any([execution.signal, lifetime.signal])` 并
   在调用前后 `throwIfAborted()`。Go 用派生 context（`fuseSignals`）替换 `exec.Signal` 并在
   调用前后读 `context.Cause`；卸载时先 abort lifetime，因此已投递的输入不会回滚（与 DSH 相同）。
   用户可见后果：撤销后的错误码是 `ABORTED`、文案是调用方的取消原因（测试钉住 `Stop clicking`）。
8. **后台/前台投递由平台决定**：DSH 的 SDK 在 macOS/Windows 上以背景投递为主；Go 的 X11 用
   `xdotool --window`（背景），Windows 用 `SetCursorPos`+`mouse_event`（前台，指针会移动）。
   用户可见后果：Windows 上工具结果 `delivered` 为 `foreground`，且会移动用户指针；guidance 里
   “Prefer background delivery.” 的措辞保持不变，模型不能据此假设一定没有指针移动。
9. **测试替身下移一层**：DSH 用 `vi.mock('@trycua/cua-driver')` 替换 SDK；Go 用包级
   `var newBackend = newPlatformBackend` seam（PARITY 惯例的 mock/seam 类偏差）。
10. **`shutdown` 的等待有界**：卸载时等待在飞工具结算最多 2 分钟（PORTING §7.1 规则 10），
    超时以错误报告而不是静默吞掉；DSH 是 `await Promise.allSettled` 无上限。

## 未移植（非宿主行为）

- `locale/*.json`、`README.md`/`README.zh.md`/`README.i18n.yaml`、`tsconfig.json`、`package.json`
  的 npm 依赖声明（`@trycua/cua-driver`、`zod`）：文档与打包资产，不是宿主行为。
- DSH 的 `zod` 目录校验（`ToolCatalog.parse`）：Go 用 `validateCatalog` + `encoding/json`
  做同一组拒绝（函数名超长、重复名），错误文案保持 DSH 原文。