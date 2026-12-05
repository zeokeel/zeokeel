status: done

# PARITY — packages/lsp/tool-lsp

DSH: `packages/lsp/tool-lsp` (`@deepseek-ai/dsh-tool-lsp` v0.2.3-alpha.3)。Loader row
`@deepseek-ai/dsh-tool-lsp` → `&Plugin{}`（namespace 插件形状：无 default export）。inject
`tools`、`lsp`、`systemPrompt`、`workingDirectory`。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (246 行) | `index.go`（`Config`/`ConfigSchema`、`LSP_PROMPT_TEXT`、输出 `oneOf` schema、`apply`、`Plugin`） |
| `src/render.ts` (193 行) `parseLspArgs`/`formatLocations`/`formatHover`/`boundResult`/`presentLspCall` | `render.go` |
| `src/render.ts` 的 `renderUri` + Node 依赖（WHATWG `file:` URL、`fileURLToPath`、`path.posix`/`path.win32.relative`） | `render_uri.go` |
| `tests/render.spec.ts`（24 个 `it`） | `render_test.go`（`TestParseLspArgs*`、`TestRenderURI` 9 个子测、`TestFormatLocations`、`TestFormatHover`、`TestPresentLspCall`） |
| `tests/tool-lsp.spec.ts`（20 个 `it`，其中 1 个 `it.each` 展开 3 项） | `tool_lsp_test.go` |
| `tests/load-path.spec.ts`（1 例） | `TestLoaderShape` |
| `tests/integration.spec.ts`（3 例） | `TestIntegrationRoundTripsADefinitionQueryThroughTheRealProvider`、`TestIntegrationKeepsProviderFailureNamesAndCodesOnToolResults`、`TestIntegrationEnforcesTheToolTimeoutBudgetWhenTheServerHangs`（真实 `guard/timeout-policy` 行 + 挂死的 stdio server） |
| `package.json`、`locale/`、`README*.md` | 不移植（前端声明、文案与文档） |

## 逐条对照结论：行为等价

- **参数 schema**：`operation`（`required`，enum 恰好 `goToDefinition,findReferences,goToImplementation,hover`
  且顺序一致）、`file_path`、`line`、`character`（均 `required`，`number`）；描述文案照抄 DSH。
- **输出 schema**：`oneOf` 两支（`kind:"locations"` 带 `locations[]`+`resolvedWorkspaceUri`；
  `kind:"hover"` 带 `hover` 的 `null|object` 分支），`additionalProperties:false`、`required`、
  `range.start/end` 的 `line`/`character` 全部逐字一致，`const` 用 `Const`+`HasConst`。
- **坐标**：模型给 1-based，传 seam 时减一；`operation` 不在四值内、`file_path` 全空白
  （JS `trim()` 语义，含 BOM）、`line`/`character` 非正整数，都抛
  `ToolArgsError`/`INVALID_ARGS`，文案逐字一致（`operation must be one of …`、
  `file_path must be a non-empty string`、`line must be a positive integer (one-based)`）。
- **工作区**：`exec.agent === undefined` 或 `workingDirectory.ensure` 无结果时抛
  `LspError`/`LSP_WORKSPACE_REQUIRED`，文案 `the lsp tool requires a session workspace cwd`；
  有 agent 时把 cwd 作为 `workspaceRoot` 传给 seam。
- **渲染**：`formatLocations` 按文件首次出现顺序分组、`path:line:character` 1-based、
  `maxLocations` 截断后追加 `… N more location(s) omitted (limit M).`（单数/复数）、
  再套 `maxResultChars` 总长上限并把截断提示计入上限（`\n… locations truncated (limit N characters).`）；
  `formatHover` 的 `null` → `No hover information.`；`boundResult` 的长度按 UTF-16 code unit 计。
- **`renderUri`**：`file:` URI 在 provider 的 `resolvedWorkspaceUri` 之下 → workspace 相对路径
  （Windows 世界统一正斜杠）；之外 → URI 推得的绝对路径；跨执行世界（Windows ↔ POSIX）→ 目标绝对路径；
  非 `file:`、解析失败、`%2F`/`%00` 等畸形 URI 原样返回；`.name` 首段以点开头（`..generated`）仍是相对路径。
- **与 `lsp`/`lsp-stdio` 的交互**：`ctx.lsp.query({operation, filePath, position, workspaceRoot}, exec.signal)`
  原样转发（`TestForwardsExecSignalToTheSeamQuery`）；provider 的 `name`/`code` 原样留在工具结果上
  （`FsError/FS_NOT_FOUND`、`LspError/LSP_FILE_OUTSIDE_WORKSPACE`）；真实 `lsp-stdio` + `subprocess-local`
  的端到端定义查询渲染为 `a.ts:1:1`。
- **presentCall**：`generic` + `kind:"search"`，标题 `LSP <op> <file>:<line>:<character>`，
  `locations:[{path, line}]`，逐字节断言。
- **系统提示**：`tool:lsp` 段落、`order = getSectionOrder('TOOL_LSP')`、退休文案照抄。
- **配置**：`maxLocations`/`maxResultChars` 默认 100/16000，`timeoutMs` 默认 60000 且上限
  `MAX_TIMER_DELAY_MS`；三个值在 `apply` 时校验为正整数（`timeoutMs` 另含上限），错误文案
  `tool-lsp: <name> must be a positive integer[ no greater than N]` 一致。

## 偏差

1. **UTF-16 长度**。JS 的 `.length`/`slice` 按 UTF-16 code unit 计，Go 用 `utf16.Encode` 后计数与切片；
   极端情况下 JS 会保留半个代理对，Go 的 `utf16.Decode` 会替换为 U+FFFD（仅当 `maxResultChars`
   小于截断提示长度、且切片恰好落在代理对中间时可见；实测不可达，因为提示长度已占满上限）。
2. **`String.prototype.trim` / `String(number)`**。`jsTrim` 覆盖空白与 BOM；`jsNumber` 用
   `strconv.FormatFloat(v,'f',-1,64)`，对工具参数会出现的整数/小数与 JS `String()` 一致。
3. **`node:path` / `node:url` 的纯 Go 重写**（`render_uri.go`，587 行）。DSH 直接调用 Node 内建；
   Go 侧手工实现 WHATWG `file:` URL 解析、`fileURLToPath`（两个执行世界）、`path.posix` 与
   `path.win32` 的 `resolve`/`relative`/`normalizeString`（含 Windows 大小写折叠与
   `\\server\share` 设备路径）。这是唯一"因为 Go 没有 Node 内建"而产生的大块代码，行为由
   `render.spec.ts` 的 `renderUri` 9 个子测 + 2 条补充用例锁定；新增的 2 条（百分号解码/点段归一、`localhost`
   主机）是我加的边界补充，DSH 无对应断言。
4. **输出值的规范性**。`locations`/`hover` 的 canonical value 用 seam 类型
   `lsp.LspQueryResult` 直接序列化（`kind` + 字段），线格式由 `packages/lsp/lsp` 决定；本包只保证
   `kind` 分支选择与 DSH 相同（`TestRendersHoverContentAndPreservesItsRangeAndNull`、
   `TestKeepsAllAcquiredLocationsInTheCanonicalValueWhenPresentationIsCapped` 断言了整段 JSON）。
5. **`assertNever` 分支**。DSH 在输出 union 之外抛错；Go 用 `default:` 返回
   `unexpected tool-lsp result: %q`。seam 的 `Kind` 是开放字符串，故保留该分支。

## 已补齐

`tests/integration.spec.ts` 的第 3 例 `enforces the TOOL_TIMEOUT budget when
the server hangs` 已移植为 `TestIntegrationEnforcesTheToolTimeoutBudgetWhenTheServerHangs`：
`guard/timeout-policy`（`@deepseek-ai/dsh-tool-call-timeout-policy`）移植完成后，
该用例挂上真实策略行、真实 `lsp-stdio` + `subprocess-local` 与一个只应答
`initialize`、对 `textDocument/*` 保持静默的内联 server 子进程，断言模型侧收到
`ToolTimeoutError`/`TOOL_TIMEOUT` 且文案为 `timed out after 300ms`。

## 测试

```
go test -tags gtk3 -count=1 -p 1 ./packages/lsp/tool-lsp/        # ok
go test -tags gtk3 -race -count=1 -p 1 ./packages/lsp/tool-lsp/  # ok
```

DSH 共 48 个用例（render 24 + tool-lsp 20 个 `it`（`it.each` 展开后 22 项）+ load-path 1 +
integration 3），全部有对应 Go 断言（Go 侧 30 个测试函数，`TestRenderURI` 内 9 个子测、
`TestReturnsAStructuredInvalidArgsForBadCoordinates` 内 3 项覆盖展开的 `it.each`）。