status: done

# @deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp → `packages/experimental/browser-use-chrome-devtools-mcp`

借一个 `chrome-devtools-mcp` 服务器驱动 Chromium，让每个存活 Session 各自拥有一套浏览器状态，
提供导航、点击、快照一类工具（DSH 只有 43 行薄封装；真正的宿主逻辑在
`browser-use-runtime`，工具在 npm 侧的 `chrome-devtools-mcp@1.9.0`）。

## 文件对照

| DSH | Go | 内容 |
| --- | --- | --- |
| `src/index.ts`(43) | `index.go` | `Name`、`Inject`、`Config`(=`BrowserMcpConfig`)、`ConfigSchema`、`Apply`、`UpstreamArgs`（逐字 argv） |
| `package.json` | `package.go` | `PackageName` + `registry.Register`（Loader 行名 `experimental-browser-use-chrome-devtools-mcp`） |
| `tests/provider.spec.ts` | `index_test.go` | launch/attach 的 argv、`--ws-endpoint` 与 `--browser-url` 选择、endpoint 拒绝、后端选择 |
| `tests/upstream.e2e.ts`（真浏览器） | 未翻译（B 类环境限制） | 需要真实 Chromium；内置服务端的等价真机旅程见 `internal/browsermcp` 的 `TestRealChromiumJourney`（`ZEOKEEL_CHROMIUM` 门控） |

## Loader 行

- 行名（`PackageName`）：`@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp`
- 插件 `Name()`：`experimental-browser-use-chrome-devtools-mcp`
- `Inject()`：`["browserUse", "agents", "tools", "systemPrompt", "workingDirectory"]`（与 DSH `inject` 一致）
- 配置：`Config = browseruseruntime.BrowserMcpConfig`（联合 schema 逐字复用，`mode` 必填，`headless` 默认 true，
  `attach.endpoint` 正则与 `toolCallTimeoutMs.min(1)` 同 DSH）
- 接线：`apps/cli/plugins.go` 需要加一行 `_ "github.com/zeokeel/zeokeel/packages/experimental/browser-use-chrome-devtools-mcp"`
  （按任务要求本次未改该文件）

## 已对齐的上游 argv

- launch：`[<入口>, --no-usage-statistics, --isolated, --headless=<true|false>, (--executable-path <p>)]`
- attach：`[<入口>, --no-usage-statistics, (--ws-endpoint|--browser-url), <endpoint>]`；`wss?:` 走 `--ws-endpoint`，否则 `--browser-url`
- MCP 服务器名与工具命名空间：`chrome-devtools-mcp`（工具名 `mcp__chrome-devtools-mcp__*`）
- `exclusive`：仅 `attach` 为 true，`launch` 每 Session 一个
- 未设 `toolCallTimeoutMs` 时不传给 MCP 客户端（沿用其默认）

## 偏差

- **入口解析（Node → Go）。** DSH 用 `process.execPath` 跑 `import.meta.resolve('chrome-devtools-mcp/build/src/bin/chrome-devtools-mcp.js')`；
  Go 没有内存内模块解析器。为什么只能这样：Go 是静态二进制，运行时既没有 `node_modules` 解析也没有
  内嵌 ESM loader（HANDOFF D9：不随包附带 Node）。用户可见后果——启动决策分三层：
  1. `ZEOKEEL_BROWSER_MCP_COMMAND`（+可选 `ZEOKEEL_BROWSER_MCP_ENTRY`）由用户指定启动器与脚本；
  2. 否则在 PATH 找 `node`，并按 pinned 包名在 `node_modules` 根里找本地安装的入口
     （`ZEOKEEL_BROWSER_MCP_MODULES`、`<cwd>/node_modules`、`<exe 目录>/node_modules`、
     `~/.zeokeel/browser-mcp/node_modules`、`~/.npm-global/lib/node_modules`、`/usr/local/lib/node_modules`、`/usr/lib/node_modules`）；
  3. 都找不到 → **回落到内置 Go 服务端**（本可执行文件的 `__browser-mcp --dialect chrome-devtools`），
     不再像 DSH 那样直接失败。三层都不可用（例如可执行文件路径不可解析）时给出可操作错误：
     `chrome-devtools-mcp: no browser MCP server to start: … Install chrome-devtools-mcp@1.9.0 next to ZeoKeel
     (npm install …), set ZEOKEEL_BROWSER_MCP_COMMAND …, or set ZEOKEEL_BROWSER_MCP_COMMAND and ZEOKEEL_BROWSER_MCP_ENTRY to run your own`。
- **内置后端是上游工具集的子集。** 为什么：Node 包无法随附（D9），Go 侧要自己实现 CDP 驱动。用户可见后果：
  不装 Node 包时，`mcp__chrome-devtools-mcp__*` 只有 14 个工具——`navigate_page`、`reload`、`go_back`、
  `go_forward`、`list_pages`、`select_page`、`new_page`、`close_page`、`take_snapshot`、`click`、`type_text`、
  `evaluate_script`、`take_screenshot`、`wait_for`；上游还有而内置后端没有的：`fill`、`fill_form`、`hover`、
  `press_key`、`drag`、`upload_file`、`handle_dialog`、`list_console_messages`、`get_console_message`、
  `list_network_requests`、`get_network_request`、`emulate_cpu`、`emulate_network`、`performance_start_trace`、
  `performance_stop_trace`、`performance_analyze_insight` 以及 usage statistics/实验特性。
  用真实 npm 包时工具集回到上游全集（那是 Node 包自己的目录）。
- **`take_snapshot` 的文本形状是近似的。** 内置后端用 CDP `Accessibility.getFullAXTree` 渲染
  `uid=<n> <role> "<name>"` 的树，`uid` 供 `click`/`type_text` 解析；上游的 YAML 细节（`level=`、
  `checked=` 等属性、`url=` 行）不是逐字一致。用户可见后果：模型看到的是同一棵树的可读近似，
  而不是上游的精确行格式。
- **`--no-usage-statistics` 仍然传。** 为什么保留：argv 与 DSH 逐字一致，便于对照；内置后端忽略该标志
  并**永不**上报 usage statistics。用户可见后果：无（内置后端没有任何遥测）。
- **配置 schema 的 Go 形状。** `Config` 是单结构体（`Mode` 判别）而不是 TS 联合；`ConfigSchema` 仍是
  两分支 union，跨分支字段仍被拒绝。用户可见后果：设置页/line 校验行为不变。

## 未移植（非宿主行为）

- `tests/upstream.e2e.ts`：真实 Chromium 的端到端（B 类环境限制：本机/CI 无 chromium、无 `$DISPLAY`）。
  门控等价用例：`internal/browsermcp` 的 `TestRealChromiumJourney`（`ZEOKEEL_CHROMIUM` 或
  `ZEOKEEL_BROWSER_EXECUTABLE` 存在才跑）。
- `vitest` 的 `vi.mock('…/mcp')` 注入：Go 不能替换包级函数，改为直接断言 `UpstreamArgs`，挂载契约由
  `browser-use-runtime` 的测试固定。
- 前端 `locale/*.json` 与 README：非宿主行为，Go 不用前端产物。