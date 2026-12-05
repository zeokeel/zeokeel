status: done

# PARITY — packages/session-query/tool-session-list

DSH: `packages/session-query/tool-session-list` (`@deepseek-ai/dsh-tool-session-list`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-tool-session-list` → `&Plugin{}`；inject
`tools`、`sessions`、`sessionQuery`、`workspaceRegistry`、`sessionProjections`
（`sessionProjectionCache` 为可选，DSH 用 `ctx.get()`）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (78 行) | `index.go`（两个工具定义、`Apply`、`Plugin`） |
| `src/list.ts` (145 行) | `list.go`（`ResolvePage`、`ListWorkspaces`、`ListSessions`、`readListMetadata`）、`json.go`（`JSON.stringify` 等价物） |
| `tests/tool-session-list.spec.ts`（12 个 `it` + 1 个 `it.each`） | `tool_session_list_test.go`（13 例逐条对应 + `TestRendersRowsAsJSON`） |
| `package.json`、`locale/`、`README*.md` | 不移植（前端声明、文案与文档） |

## 逐条对照结论：行为等价

- **工具 schema**：`list_workspace`（仅 `limit`/`offset`）与 `list_session`
  （`workspace_id`、`archived`、`limit`、`offset`，顺序一致）；描述文案、`additionalProperties:false`、
  每个字段的 `required`、`title` 的 `oneOf: [string, null]`、`created_at`/`updated_at` 的 ISO 说明
  全部照抄 DSH 原文。
- **分页**：`DEFAULT_PAGE_LIMIT=20`、`MAX_PAGE_LIMIT=100`；`limit` 必须是 `1..100` 的安全整数，
  `offset` 必须是非负安全整数，否则 `ToolArgsError`/`INVALID_ARGS`，文案
  `limit must be an integer from 1 to 100`、`offset must be a non-negative safe integer` 逐字一致；
  分页在任何注册表/持久化读取**之前**解析（`TestRejectsInvalidPaginationWithInvalidArgs` 覆盖
  `0`、`101`、`1.5`、`-1`、`1.5`、`2^53` 六种）。切片语义等价 `Array.prototype.slice(offset, offset+limit)`。
- **查询语义**：`workspace_id` 缺省时走 `sessionQuery.listSessions`（语料头部枚举），给定时只读该
  workspace 的索引头部（不枚举语料、不列表持久化）；未知 `workspace_id` 抛
  `ToolArgsError`，文案 `workspace_id "…" is not registered; use list_workspace to find a workspace`。
  子代理会话（`origin == subagent`）在排序与分页**之前**按 `archived` 过滤。
- **元数据来源**：活会话读 `sessionProjections.snapshot(['title'])` +
  `sessionQuery.getListMetadata()`；冷会话读投影缓存的 `['title','sessionListMetadata']`，
  未命中再退回 `cachedPredecessorTitle`（只用 title，不用其活动时间）；缓存未挂载时退化为
  `createdAt` 与 `null` 标题。全程不 `open` 事件日志、不激活 agent（测试用拒绝 open 的
  header-only 持久化断言 `opens == 0`、`agents.list()` 为空）。
- **排序**：`updatedAt = max(createdAt, lastPromptAt ?? 0)` 降序，同值按 `session_id` 升序；
  pin 不影响顺序。`created_at`/`updated_at` 用 `toISOString()` 等价格式（`2006-01-02T15:04:05.000Z`）。
- **输出**：结果用 `JSON.stringify` 形态渲染成单个 text 块（无 HTML 转义、无尾随换行），
  空结果为 `[]`；字段顺序 `session_id,title,created_at,updated_at` / `workspace_id,title,path,created_at,updated_at`。
- **取消**：`signal.throwIfAborted()` 的两个位置（解析分页后、语料枚举后）都以 Go 的
  `context.Cause`/`Err` 复现；取消被工具管道归类为 `AbortError`/`ABORTED`。
- **presentCall / isConcurrencySafe**：两个工具都 `isConcurrencySafe = true`，`presentCall` 是
  `generic` + `kind:"read"`，标题 `List workspaces` / `List sessions`，`rawInput` 原样回传参数
  （`null` 时字段不出现，与 DSH 的 `{...rawInput !== undefined ? {rawInput} : {}}` 一致）。
- **释放**：工具注册挂在 fiber 上，dispose 后两个工具都从注册表消失。

## 偏差

1. **`Array.prototype.slice` → `page[T]()`**：`offset` 超过长度时返回空切片（非 nil，保证 JSON 是
   `[]` 而不是 `null`），与 DSH 的 `[]` 一致。`offset+limit` 溢出用边界判断处理。
2. **`Number.isSafeInteger`**：Go 用数学等价的 `isSafeInteger`（非 NaN/Inf、等于 Trunc、
   `|v| <= 2^53-1`），因为 JSON 解出的数值是 `float64`。
3. **`new Date(ms).toISOString()`**：用 `time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")`；
   JS 对 `|year| > 9999` 的扩展记法不实现（会话头时间不可能落在该区间）。
4. **`ctx.sessions.get()` / `ctx.get('sessionProjectionCache')`**：DSH 的 inject 保证必需服务存在，
   可选缓存用 `ctx.get()`；Go 侧必需服务缺失时返回明确错误（服务未挂载时的组合错误），可选缓存
   缺失时按 DSH 的 `undefined` 路径走。行为在已挂载的组合里完全等价。
5. **`JSON.stringify` 的 key 顺序**：由结构体字段顺序决定（`encoding/json` 按声明顺序输出），
   已用逐字节断言固定。

## 测试

```
go test -tags gtk3 -count=1 -p 1 ./packages/session-query/tool-session-list/  # ok
go test -tags gtk3 -race -count=1 -p 1 ./packages/session-query/tool-session-list/ # ok
```

DSH `tests/tool-session-list.spec.ts` 的 13 个用例全部有同名对应 Go 测试（`it.each` 的两项由同一
测试覆盖），另有 `TestRendersRowsAsJSON` 补充线格式断言。