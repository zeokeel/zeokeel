status: done

# @deepseek-ai/dsh-experimental-browser-use-playwright-mcp → `packages/experimental/browser-use-playwright-mcp`

同一套浏览器工具的另一个驱动——通过 `@playwright/mcp` 操作 Chromium，按 Session 隔离浏览器状态
（DSH 只有 51 行薄封装；宿主逻辑在 `browser-use-runtime`，工具在 npm 侧的 `@playwright/mcp`）。

## 文件对照

| DSH | Go | 内容 |
| --- | --- | --- |
| `src/index.ts`(51) | `index.go` | `Name`、`Inject`、`Config`(= `BrowserMcpConfig`)、`ConfigSchema`、`Apply`、`UpstreamArgs`、`ScrubEnvironment`（`PLAYWRIGHT_MCP_*` 全清空） |
| `package.json` | `package.go` | `PackageName` + `registry.Register`（Loader 行名 `experimental-browser-use-playwright-mcp`） |
| `tests/provider.spec.ts` | `index_test.go` | launch/attach argv、环境清洗、endpoint 拒绝、后端选择 |
| `tests/upstream.e2e.ts`（真浏览器） | 未翻译（B 类环境限制） | 需要真实 Chromium；门控等价见 `internal/browsermcp` 的 `TestRealChromiumJourney` |

## Loader 行

- 行名（`PackageName`）：`@deepseek-ai/dsh-experimental-browser-use-playwright-mcp`
- 插件 `Name()`：`experimental-browser-use-playwright-mcp`
- `Inject()`：`["browserUse", "agents", "tools", "systemPrompt", "workingDirectory"]`（与 DSH `inject` 一致）
- 配置：`Config = browseruseruntime.BrowserMcpConfig`（同一份联合 schema）
- 接线：`apps/cli/plugins.go` 需要加一行 `_ "github.com/zeokeel/zeokeel/packages/experimental/browser-use-playwright-mcp"`
  （按任务要求本次未改该文件）

## 已对齐的上游 argv 与环境

- launch：`[<入口>, --browser, chromium, --isolated, (--headless), (--executable-path <p>)]`
- attach：`[<入口>, --browser, chromium, --cdp-endpoint, <endpoint>]`
- 环境：继承环境里所有 `PLAYWRIGHT_MCP_*`（大小写不敏感）置空，避免上游环境变量改掉浏览器模式或引入无关 profile
- MCP 服务器名与工具命名空间：`playwright-mcp`（工具名 `mcp__playwright-mcp__*`）
- `exclusive`：仅 `attach` 为 true

## 偏差

- **入口解析（Node → Go）。** DSH 用 `process.execPath` + `import.meta.resolve('@playwright/mcp/package.json')`
  再拼 `cli.js`；Go 没有内存内模块解析器（D9：不随包附带 Node）。用户可见后果——三层启动决策：
  1. `ZEOKEEL_BROWSER_MCP_COMMAND`（+可选 `ZEOKEEL_BROWSER_MCP_ENTRY`）；
  2. PATH 上的 `node` + 本地 `node_modules` 里的 `@playwright/mcp/cli.js`（搜索根同 chrome-devtools 包，
     可用 `ZEOKEEL_BROWSER_MCP_MODULES` 指定）；
  3. 回落到内置 Go 服务端（`__browser-mcp --dialect playwright`）。都不可用时给出 DSH 风格的安装指引。
- **内置后端是 Playwright MCP 工具集的子集。** 为什么：`@playwright/mcp` 及其浏览器产物不能随包附带。用户可见后果：
  装 Node 包时是上游全集；不装时 `mcp__playwright-mcp__*` 提供 11 个同名工具——`browser_navigate`、
  `browser_navigate_back`、`browser_navigate_forward`、`browser_snapshot`、`browser_click`、`browser_type`、
  `browser_evaluate`、`browser_take_screenshot`、`browser_wait_for`、`browser_tabs`、`browser_close`
  （共 11 个，参数名照上游：`element`/`ref`/`text`/`url`/`action`/`index`/`fullPage`）。
  未提供：`browser_hover`、`browser_press_key`、`browser_drag`、`browser_select_option`、`browser_file_upload`、
  `browser_handle_dialog`、`browser_resize`、`browser_console_messages`、`browser_network_requests`、
  `browser_install`、`browser_verify_*` 与 trace/video 相关实验特性。
- **`browser_snapshot` 的文本形状是近似的。** 内置后端用 CDP 无障碍树渲染 `uid=` 节点，`ref` 参数即该 uid；
  上游的 Playwright 快照格式（含 `[ref=e12]` 与 YAML 属性）不是逐字一致。用户可见后果：模型看到同一棵树的可读近似。
- **`--browser chromium` 仍传。** 内置后端只支持 Chromium，忽略该标志（显式传其他引擎也不改变行为）。
  用户可见后果：无（DSH 的 provider 也固定 chromium）。

## 未移植（非宿主行为）

- `tests/upstream.e2e.ts`：真实 Chromium 的端到端（B 类环境限制：本机/CI 无 chromium）。
- `vitest` 的 `vi.mock('…/mcp')` 注入：Go 不能替换包级函数，改为直接断言 `UpstreamArgs` 与 `ScrubEnvironment`。
- 前端 `locale/*.json` 与 README：非宿主行为。