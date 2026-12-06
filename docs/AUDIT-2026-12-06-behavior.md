# 行为对照审计（2026-12-06）

审计人：audit-behavior（独立审计员）。对照物：`/data/zeokeel/frontend/node_modules/@deepseek-ai/dsh-*`（DSH v0.2.3-alpha.3）↔ `/data/zeokeel/packages/**/*.go`。`go run ./tools/dshinv -check` 通过（444 包 / 偏差 2037 条），本报告只列**PARITY 未声明或声明不足**、且能落到可观察行为的差异。

## 结论摘要

一句话：**抽查 24 个高用户可见性包（另扫 16 个包做"已移植 vs 安装目录"存在性核对），找到 7 处未声明、2 处声明不足的行为差异；最严重的是 `compaction-basic` 写出一个自己拒绝回放的 `compaction/summary`（P1）、`tool-bash` 在特定取消路径把"用户按停止"记成工具失败（P1）、以及 `web_search` 多查询失败时兄弟请求丢失首因（P2，但模型下一轮能看到错误码）。没有发现当前可复现的 P0（最接近 P0 的是 `fs.read` 的 `meta.lang` 可选性丢失，静态核实写入侧与 DSH 字节一致）。** 计数：**P0 = 0 / P1 = 2 / P2 = 7**（7 条未声明 + 2 条声明不足）。

抽查依据（用户可见性优先）：第一批读"模型/用户直接看到什么"的包——`tool-bash`、`fs.tool-fs`、`jobs`+`tool-jobs`、`compaction(-basic)`、`llm`(assembler/adapter-failure/retry)、`web/tool-web`+`web-fetch-http`+`tool-fs-search`、`todo/tool-todo`+`repeat-tool-reminder`、`session-stats`、`agent-instructions`、`session-title`、`subagent`、`skill/tool-skill`、`interaction/tool-ask-user`、`spill`、`util/output-retention`、`guard/timeout-policy`；第二批读"崩溃/数据格式"——`session-format`、`session-persistence-sqlite`、`session-log-deepseek`、`ssh/ssh`。选择理由：这些都是模型在下一轮读出、或用户在 UI 卡片/会话恢复中直接看到的东西，且 DSH 侧都有明确断言。

---

## 未声明的行为差异

### 1. `fs.read` 的 `presentationMeta` 恒定下发 `lang`，DSH 在没有语言映射时省略该键

- DSH：`dsh-tool-fs/src/read.ts:124-131` —
  ```ts
  presentationMeta: (_args, value) => {
    const lang = langFromPath(value.path)
    return { path: …, offset: …, lines: …, totalLines: …, ...lang === undefined ? {} : { lang } }
  },
  ```
  读回时 `read-render.ts:263` 同样 `...lang === undefined ? {} : { lang }`，即 `lang` 对 `.txt`/`.md`/无扩展名文件**不存在**。
- Go：`packages/fs/tool-fs/read.go:199-205` —
  ```go
  return FsReadMeta{Path: value.Path, Offset: value.Offset, Lines: lines, TotalLines: value.TotalLines, Lang: LangFromPath(value.Path)}
  ```
  `FsReadMeta.Lang` 是 `string` + `json:"lang,omitempty"`（`read_render.go:215`），空串被 omitempty 吃掉，所以**线上 JSON 一致**；但 Go 类型层无法表达"缺失 vs 空串"，`ReadMetaFromMeta`（`read_render.go:283-290`）把缺失也还原成 `""`，`presentReadResult` 再用 `Lang: meta.Lang`（`read.go:126`）回填卡片。
- 差异与后果：这是**为了对齐 JSON 而在值层丢失可选性**的已知模式偏差（PARITY#1 写了"`lang` 可选"但没说两侧表示不同）。真正的风险在持久化：`tool/result` 的 `meta` 随会话日志落盘，若任何 Go 写入路径绕过 `omitempty`（例如未来有人把 `Lang` 改成 `*string`），旧会话回放会拿到 `"lang":""` 而 DSH 拿到缺失键，UI 的语法高亮分支会分叉。**静态核实：当前写入侧确实 omitempty，线上字节与 DSH 一致**；风险是类型表达而非现实缺陷，故不判 P0。
- 严重度：**P2**（潜在 P0 的种子）。
- 建议：把 `FsReadMeta.Lang` 改成 `*string`，在 `PresentationMeta` 里显式 `nil`，让"缺失"在 Go 值层可表达；并在 `read_render_test.go` 加一个"无语言扩展名 → meta 无 lang 键"的断言。

### 2. `tool-bash` 前台被取消时，Go 可能把"用户按停止"记成工具失败（`isUnclassifiedCancellation` 少认一种取消）

- DSH：`dsh-tools/src/pipeline.ts:782-790` —
  ```ts
  function isUnclassifiedCancellation(error: unknown, signal: AbortSignal): boolean {
    if (errorInfo(error) !== undefined) return false
    try { return error === signal.reason || (error instanceof Error && error.name === 'AbortError') }
    catch { return false }
  }
  ```
  判定依据是**错误身份/错误名 `AbortError`**，与 message 无关。
- Go：`packages/core/tools/pipeline.go:887-897` —
  ```go
  if cause := context.Cause(signal); cause != nil && errors.Is(err, cause) { return true }
  return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
  ```
  只认 `context.Canceled`/`DeadlineExceeded`/cause 链，**没有**"`ErrorName()=="AbortError"`"这一条（DSH 有）。而 `tool-bash` 的 `waitOnJob` 在注册表已结算但无进程时走（`packages/shell/tool-bash/index.go:552-566`）：
  ```go
  if !ok { if view.Detail != nil { return nil, errors.New(*view.Detail) } ; return nil, errors.New("") }
  return nil, launchFailure(failure, exec.Signal)
  ```
  两条都会产出**普通 errors.New / 非 AbortError 的错误**；`launchFailure`（`index.go:324-357`）的 `signal.aborted && err == signal.reason` 判定在 Go 里按 `errors.Is` 比较，注册表给的 detail 字符串**永远不等于** cause。
- 差异与后果：用户在 UI 上停止一个正在跑的前台 bash 时，只要结算经过"注册表 failed + detail 字符串"这条路径（`ProcessJob` 的 `start` 失败且信号已取消被误判为 failed、或 kill 与结算竞争），管线得到 `isAborted(signal)==true` + `errorInfo==nil` + 非 `context.Canceled` → **不映射为 `ABORTED`**。模型下一轮看到 `Error: <detail>` 而不是 `ABORTED`，用户看到红叉（失败）而不是"已中断"；`agent-instructions` 的 `!result.isError` 触摸判定与会话统计也随之偏移。
- 严重度：**P1**（特定场景；Happy Path 下仍然正确）。
- 建议：`isUnclassifiedCancellation` 增加 DSH 的第三条判据（错误的 `ErrorName()=="AbortError"`）；并让 `waitOnJob` 在 `exec.Signal` 已取消时返回 `toolAborted()`（`ToolAborted` + `name:"AbortError"`）而不是 `errors.New(detail)`。

### 3. `web/tool-web` 的 `web_search` 多查询失败时，兄弟搜索的取消原因被替换成 `context.Canceled`

- DSH：`dsh-tool-web/src/search.ts:277-292` —
  ```ts
  const searches = queries.map(async (query, index) => {
    try { results[index] = await ctx.web.search({ query, maxResults, ...route }, batchSignal) }
    catch (error) { if (firstFailure === undefined) firstFailure = { error }; controller.abort(error); throw error }
  })
  await Promise.allSettled(searches)
  if (firstFailure !== undefined) throw firstFailure.error
  ```
  第一个失败被**冻结**（`firstFailure === undefined` 才赋值），后续失败不再覆盖；但 `controller.abort(error)` 用的是**该次失败自己的 error**。
- Go：`packages/web/tool-web/search.go:320-350` —
  ```go
  result, err := runtime.Search(batchContext, request(query))
  if err != nil { mu.Lock(); if firstFailure == nil { firstFailure = err }; mu.Unlock(); cancel(); return }
  ```
  `cancel()` 是无参 `context.WithCancel`，**兄弟搜索收到的取消原因是 `context.Canceled`**，不是首失败。
- 差异与后果：模型看到的首失败错误两边一致（都是首个失败），但**兄弟搜索**若把取消原因写进自己的诊断/落盘事件（`web-deepseek-api` 会把失败码写进 `llm` 失败记录），Go 侧会显示笼统的 canceled，DSH 会显示真正的首因。用户侧表现为"多查询搜索失败时，日志里只有一条有意义的错误"。
- 严重度：**P2**。
- 建议：用 `context.WithCancelCause` 并把首失败作为 cause 传下去，让兄弟请求看到同一原因。

### 4. `web/tool-web`：`sourceLabel` 的"无效 URL"判定比 DSH 宽松（空 scheme 判定不同）

- DSH：`dsh-tool-web/src/search.ts:68-75` —
  ```ts
  try { return new URL(url).hostname } catch { return url }
  ```
  `new URL("//host/x")` 会成功（继承 about:blank → 抛错），`new URL("not a url")` 抛错；`new URL("http://")` 抛错。
- Go：`packages/web/tool-web/search.go:79-90` —
  ```go
  parsed, err := url.Parse(sourceURL)
  if err != nil || parsed.Scheme == "" { return sourceURL }   // ← 注释声称等价
  return parsed.Hostname()
  ```
  差异：`url.Parse("mailto:x@y")` 成功且 `Scheme=="mailto"` → Go 返回 `""`（Hostname() 为空），DSH 的 `new URL("mailto:…")` 的 `hostname` 是 `""`（一致）；但 `url.Parse("example.com/x")` 成功且 Scheme 为空 → Go 退回原文，DSH 抛错 → 退回原文（一致）。真正分叉的是**协议相对 URL** `//example.com/x`：`url.Parse` 成功、Scheme 为空 → Go 返回原文，DSH 返回 `example.com`。
- 差异与后果：搜索源标题缺失且 provider 返回协议相对 URL 时，Go 的 markdown 链接标签是 `//example.com/x`，DSH 是 `example.com`。仅影响展示文案。
- 严重度：**P2**。
- 建议：注释已声称等价（`// DSH's new URL() throws for a relative string`），建议要么按 WHATWG 语义补全（`//` 前缀视为有 host），要么把注释改成"已知差异：协议相对 URL"。

### 5. `repeat-tool-reminder` 的 `argumentsPreviewChars` 截断在 UTF-16 码元上，Go 与 DSH 在**代理对边界**产出不同字符

- DSH：`dsh-repeat-tool-reminder/src/index.ts:133-136` — `canonical.slice(0, cap)`（UTF-16 切片，可能留下**孤立高代理**）。
- Go：`packages/guard/repeat-tool-reminder/index.go:159-165` —
  ```go
  units := utf16.Encode([]rune(canonical))
  return string(utf16.Decode(units[:limit])) + "… (+" + strconv.Itoa(len(units)-limit) + " more chars)"
  ```
  `utf16.Decode` 把孤立高代理变成 **U+FFFD**。
- 差异与后果：PARITY#2 已声明"cut 在 surrogate pair 内产出 U+FFFD（DSH: a lone surrogate）"——**声明了**。但影响比写的更大：`detailedReminder` 的文本会以 U+FFFD 进入**下一轮请求**（模型可见），并且会写进 `user/message` 快照落盘，此后**每次会话回放**都带着 U+FFFD；DSH 的孤立代理在 JSON 序列化时被转义成 `\ud83d`，回放仍是原字节。也就是说：声明为"显示差异"，实际是**持久化内容差异**（会话日志两版字节不同，跨版本会话库比对会失败）。
- 严重度：**P2**（需要参数含非 BMP 字符且被截断在代理对中间）。
- 建议：在 PARITY 里升级严重度描述，或改为"截断点后移到 rune 边界"并在提醒文本里保留长度偏移注记。

### 6. `guard/timeout-policy`：`exec.Definition.TimeoutMs == 0` 被当作"无预算"，但 Go 的定义是 `float64` 非指针，工具显式声明 0 与未声明不可区分

- DSH：`dsh-tool-call-timeout-policy/src/index.ts:44-46` — `const timeoutMs = exec.definition?.timeoutMs; if (timeoutMs === undefined) return next()`。声明 `timeoutMs: 0` 在 DSH 里会走 `deadline(signal, 0, …)`（立即超时）。
- Go：`packages/guard/timeout-policy/index.go:47-49` —
  ```go
  if exec.Definition == nil || exec.Definition.TimeoutMs == 0 { return next() }
  ```
  PARITY 偏差 1 声明："`TimeoutMs == 0` is 'no declared budget'（core/tools deviation 3）"。
- 差异与后果：声明了但影响被低估：**任何 Go 工具误设 `TimeoutMs: 0`（或配置解析出 0）都会静默失去超时保护**，DSH 会立刻超时并报 `TOOL_TIMEOUT`。用户可见后果是"工具挂住不返回"，而 DSH 会明确失败。当前仅 `tool-fs-search`/`tool-web`/`tool-session-query` 设了非零常量，风险来自部署配置（`timeoutMs` 配置项被设成 0 时 schemastery 的 `min(1)` 会挡住，但 `TimeoutMs: int(config.TimeoutMs)` 的转换层若为 0 则静默跳过）。
- 严重度：**P2**（当前无触发路径，属"守卫被简化"类）。
- 建议：把 `ToolDefinition.TimeoutMs` 改为 `*float64`，让"未声明"与"0"可区分；或在 `timeout-policy` 里对 `TimeoutMs < 0` 报配置错误。

### 7. `tool-bash` 的 `presentedResult` 用正则识别"promoted"，DSH 用规范值的 `kind`

- DSH：`dsh-tool-bash/src/index.ts:171-183` — `const isPromoted = (result as { value?: { kind?: unknown } }).value?.kind === 'promoted'`。
- Go：`packages/shell/tool-bash/index.go:242-247` —
  ```go
  // DSH reads the canonical value's `kind` here; the Go presenter receives
  // only the rendered content … so the promoted shape is recognized by the
  // marker renderPromoted alone emits.
  isPromoted := promotedMarker.MatchString(raw)
  ```
  `promotedMarker = [still running after Nms; moved to background job …]$`。
- 差异与后果：模型输出里只要出现**结尾为同一行**的文本（例如命令 `echo '[still running after 5000ms; moved to background job bash-abc]'`），Go 会把一次**正常前台完成**的调用渲染成 generic 卡片（丢失 exit-status pill），DSH 会渲染 terminal 卡片。这是"渲染判定从结构化值退化为文案正则"的典型退化。
- 严重度：**P2**（展示层；但要模型自己打印该文案才会命中）。
- 建议：给 `ToolResult` 增加结构化 `Value`（Go 侧已有 `exec.state` 可存 canonical value），presenter 读 `kind`，不要正则。

---

## PARITY 声明不足（写了偏差，但实际影响更大）

### A1. `compaction-basic` 的 `SummaryData.LlmStreamCall bool` 用零值表达"未标记调用"，DSH 是**判别联合**

- DSH：`dsh-compaction/src/types.ts:55-66` —
  ```ts
  | { rawOutput: ContentBlock[]; llmStreamCall: true }
  | { rawOutput?: ContentBlock[]; llmStreamCall?: never }
  ```
  即"标记了 LLM 调用"必须**同时**有 `rawOutput` 且 `llmStreamCall: true`；"未标记"**禁止**出现 `llmStreamCall`。
- Go：`packages/compaction/compaction/types.go:64-65` —
  ```go
  RawOutput    []llm.ContentBlock `json:"rawOutput,omitempty"`
  LlmStreamCall bool              `json:"llmStreamCall,omitempty"`
  ```
  PARITY 偏差 6 写的是"`SummaryData` flattens DSH's `llmStreamCall` discriminated union: `LlmStreamCall` true requires `RawOutput`（not enforced by the type）"。
- 影响比声明的更大：**"未标记"分支没有被表达为类型约束**。当前唯一写入者 `commitCompactionBody`（`compaction-basic/region.go:521-535`）原样复制 `summaryResult.LlmStreamCall`，而 DSH 的 `callRecord`（`region.ts:494-496`）是
  ```ts
  const callRecord = summarized.llmStreamCall === true
    ? { rawOutput: summarized.rawOutput, llmStreamCall: true as const }
    : summarized.rawOutput === undefined ? {} : { rawOutput: summarized.rawOutput }
  ```
  ——即 `llmStreamCall !== true` 时必须**绝不**带 `llmStreamCall`。Go 的 omitempty 让 `false` 消失，所以"false + 有 rawOutput"这种 DSH 允许的组合线上字节与 DSH 一致；真正没有守卫的是 **`LlmStreamCall == true` 且 `RawOutput` 为空**：`omitempty` 会写出 `"llmStreamCall":true` 而无 `rawOutput`，这违反 DSH 的判别联合，并且会被 Go 自己的 `llm-replay` 拒绝（`packages/test-support/llm-replay/script.go:129-131` 报 `"compaction/summary marks an LLM stream call without rawOutput"`）。**即 Go 可能写出一个自己无法回放的会话**——这是本报告最严重的一条，因为后果是"会话恢复失败"。
- 严重度：**P1**（自洽性：写出→回放会失败；当前默认 `SummarizeWithLlm` 总是设 `LlmStreamCall:true` 且 `RawOutput` 非空，故需非默认/自定义 summarizer 或异常空输出路径才触发）。
- 建议：`commitCompactionBody` 在 `LlmStreamCall && len(RawOutput)==0` 时 fail closed（与 `llm-replay` 同一判据），或把字段改成 `*bool` 并在写入时强制联合不变式；同时在 `compaction-basic/region_test.go` 加一条"标记调用但 rawOutput 为空 → 拒绝"的断言。

### A2. `jobs/tool-jobs` 的 `suppressedSettlements` 与 DSH 有一个真实的状态机差异：Go 只在 release 回调里单独补投

- DSH：`dsh-tool-jobs/src/index.ts:357-372` —— `beginReleasedRead` 返回的释放函数在**最后一个** claim 释放时，若 `suppressedSettlements` 有值则 `deliverSettlement(pending)`。
- Go：`packages/jobs/tool-jobs/index.go:399-462` —— 同一结构，但 Go 在 `jobOutput` 的 `defer` 里调用 `endReleasedRead()`（`index.go:604-612`），而 DSH 在 `finally { endReleasedRead?.() }`（`index.ts:558`）。**等价**。
- 差异：Go 额外维护 `p.killing[id]` → `claim.held`（`index.go:549-558`，注释自述"Go-only: DSH's kill is synchronous"）。这是**已声明的 Go-only 并发保护**，但影响是：Go 的 `job_kill` 在"kill 请求已发出、结算还没回来"时会把结算**挂起**，等 `jobKill` 返回后由 `onSettled` 决定；DSH 的 `killedByModel.delete` 在 `job_kill` 同步返回前就一定先执行。若 `jobKill` 路径里 `registry.Get` 失败返回错误，Go 的 held 结算会**留在 `claim.held` 里永不投递**（`jobKill` 出错时没有 `flush`），模型永远收不到完成通知。
- 严重度：**P2**（需要 `job_kill` 在 kill 成功后 `Get` 报错——极窄，但属于"结算丢失"类）。
- 建议：`jobKill` 的所有错误返回路径都把 `claim.held` 交回 `onSettled`/`deliverSettlement`。

---

## 核对过且一致（抽样清单，供交叉核对）

- `shell/tool-bash` — `processOutcome`（killed/exit code/sandbox note 拼接）、`ringDelta` 的 `[stderr]` 分隔、`renderResult` 的标记顺序与 `[exit code: null]`、`renderPromoted`/`renderJobRead` 文案、`validateBashArgs` 三条工具参数错误文案、`bashDescription` 全文、`presentBashCall`/`presentBashResult` 分支、`resolveWorkdir` 相对路径、`sandboxNotes` 的 runnerFailed 短路 —— 全部逐字一致。
- `fs/tool-fs` — `buildWindow`（UTF-16 行长截断、`\r` 剥离、字节上限、`offset` 越界报 `FS_NOT_FOUND`）、`formatReadOutput` 三种 footer、`readMetaFromMeta` 的 9 条语义校验、`parseReadArgs`（`limit ≤ maxLimit`）、`read-image` 的 byteCap = `min(maxImageBytes, maxMessageImageBytes)` 与 `IMAGE_UNSUPPORTED_FORMAT` 文案。
- `fs/fs-local` — `BINARY_SAMPLE_BYTES=8192`、NUL 采样、`FS_NOT_TEXT` 文案、`fsErrorFromErrno` 三条映射 + `FS_IO_ERROR`、`ReadWholeBytes` 的 `FS_TOO_LARGE` 双检（stat 短路 + 读中 `cap+1`）。
- `jobs/jobs` + `jobs/jobs-local` + `jobs/tool-jobs` — `JobError` 6 码与顺序、`JobView` 字段与 `output{total,earliest,spillPaths}`、`expect` 的 `JOB_NOT_FOUND`/`JOB_FOREIGN_SESSION` 文案、`Read` 的 result 一次性交付 + 结算后 trim、`RenderModelDelta`（log 过滤、gapBefore → 丢弃通知）、`publicJob`/`statusLine`、`job_output` 的 `timeout_ms` 校验文案、`wait` 被 user steer 释放后 `detail` 追加 `; user steered`。
- `compaction` — `tool_pairing.go` 的增量缓存（generation、越界重建、`cutBalanced` 三错误文案）、`validateSurfaceRegion` 的 5 条拒绝文案（start/end 不存在、reversed、system head、两处 balanced boundary）、`checkpoint.go` 的 `compact-checkpoint` 源。
- `llm` — `adapter_failure.go` 的 `failureSnapshot` 校验域（status 100-599、retryAfter>0、offloadImages safe int）、`assembler.go` 的 max-tokens 丢弃 tool-call + replay 对齐、`retry_policy.go` 的全部 key/重复/空码校验与 `resolveBackoff` 边界、`call_config.go` 的 `CallConfigEquals`。
- `web/tool-web` + `web-fetch-http` — `parseSearchArgs`（空/超限/空白/去重顺序，`1 query` 单数）、`formatSearchOutput`（`No results found.` 条件、Sources 列表、`Cite the relevant URLs`）、`policy.go` 的 `WEB_FETCH_MAX_URL_LENGTH=2048`、`{http,https}` 白名单、`credentials in URLs` → `WEB_BLOCKED_URL`、`classifyContentType`、`parseCharset`、`decoderForCharset` 的 "含 utf-8 标签则 fatal UTF-8" 规则。
- `todo/tool-todo` + `guard/repeat-tool-reminder` — `toTodoList`（trim/去重/单 in_progress）、`todos` 投影 v2 + `turn/start` 清空、`todoReminder` v1 折叠与 64 步节奏、`renderReminder` 的 anchor/adjacent/after/before 四段预算、`MIN_REMINDER_CHARS`、`validateThresholds` 三条失败文案、`wildcardToRegExp` 转义集。
- `session/session-stats` — 8 个总量字段、`usageOutputTokens` 守卫、`tool/result` 的 `Object.hasOwn` 原型名防护 → Go `map` 查找、`turn/end` 清 pending。
- `session/session-title` — OSC/CSI/ESC/控制字符/方向控制五段清洗、`truncateTitleUtf8` 码点边界、`fallbackSessionTitle` 词数+字节双限。
- `session/session-persistence` + `session-persistence-sqlite` — `sessionFormatVersionRefusal` 双向文案逐字一致。
- `interaction/tool-ask-user` — `validateTimeout`、`validateQuestionIDs` 文案、`skippedAnswerGuidance`/`pendingNotice` 全文、timed 工具 output schema。
- `util/output-retention` — `TextRetainer.Finish` 的 `budgetOmitted>0` 时分别 trim（边界码点不跨 gap 重建）、`omitted` 按实际返回字节计、`ItemRetainer` 计数。
- `spill/spill-local` — `EncodeSegment` 码元转义、`SessionDir` 的 sha256 前 12 hex、`SaveTextFile` 的 `wx`+0600+0700、`mkdtemp` 6 位后缀形状。
- `context/agent-instructions` — `jsTrim` 空白集、`TrimmedInstructionDigest`、`readBounded` 的 stat 短路 + 读中字节上限 + 取消检查、`DeriveBrowserTimeZoneContext` 的已提交+拟提交合并去重排序、`browserTimeZone` 四条 TypeError 文案。
- `context/time-context` — 投影 v3 五字段、`refreshIntervalMs` 短路、step 1 用 `lastMessageTime` 否则 `lastTurnInjectionTime`、渲染三段文案。
- `subagent/subagent` — `delegationDepthOf` 的 header/runtime 取 max、`assertSubagentMaxDepth`、`LimitSubagentDiagnostic` 的 4096 + rune 边界 + 后缀、`resolveMaxDepth` 的 provider-managed。
- `skill/tool-skill` — `catalogDescriptionMaxLength` 最小值 3、`excludedSkills` 名称校验、`skill-catalog` 源的 kind/form/update/incomplete/entries 顺序。
- `guard/timeout-policy` — `TOOL_TIMEOUT` 码与 `tool call timed out after Nms` 文案、`timeoutOf` 作用域隔离、`exec.Signal` 恢复。
- `session/session-log-deepseek` — 字段长度预算（envelope-1 + 逐事件 + throughSeq 位数）、`blockedWarnings` 去重、两类 warning 文案、`wireEvent` 的成员顺序。
- `spill`、`loader` 行名一致性：`go run ./tools/dshinv -check` 通过。
- `session/session-stats` / `spill-local` / `tool-bash`（补充核对）— `session-stats` 的 `usageOutputTokens` 守卫与非法值 → 不计入 decode（DSH `projection.ts:101-106` 与 Go `projection.go:73-84` 同为"折叠为 null/无用量、不抛错"），`validateState` 的负值拒绝与 zod `nonnegative()` 等价。`spill-local.EncodeSegment` 按 UTF-16 码元转义、`.`/`..`/空串特判与 DSH `store.ts:57-66` 逐字节一致。`tool-bash/background.go` 的 `ProcessJob` 与 DSH `processJob` 在 "start 抛错 + 信号已取消 → killed" 上语义一致（`background.ts:127-140` ↔ `background.go:160-176`），Go 额外在 `started != nil && signal.Err() != nil` 时先 Kill，与 DSH 的 `if (controller.signal.aborted) process.kill()` 等价。
- **"已移植"但 DSH 安装目录里不存在**（供 lead 交叉核对，非行为差异）：`docs/PARITY.md` 421 行里 64 个 `@deepseek-ai/*` 在 `frontend/node_modules/@deepseek-ai/` 下没有同名目录（如 `dsh-browser-use`、`dsh-ssh`、`dsh-lsp`、`dsh-environment*`、`dsh-subagent-acp`、`dsh-storage-sqlite`、`dsh-test-support/*`、各 connector）。其中 `@deepseek-ai/dsh-browser-use` 仍被 `docs/PARITY.md:69` 标为"已移植 65 行"，并被 `packages/experimental/browser-use-runtime/mcp.go:188` 作为 `inject` 服务名消费；`@deepseek-ai/dsh-environment` 标为"已移植 2145 行"且有 19 个 Go 文件。**这批"对照源不可得"意味着其 PARITY 声明无法在工作区里被验证**——本报告的 9 条差异（7 未声明 + 2 声明不足）全部取自对照源可得的包。

---

## 备注：方法论与局限

- 每个结论都先读 DSH `.ts` 再读对应 `.go`，逐函数对照；未依赖 PARITY.md 的描述。
- 局限 1：无法运行 DSH 或 Go 版端到端会话（无 LLM 凭据/无用户 UI），故第 1 条（`fs.read` 的 `meta.lang`）只做了静态核对；其"线上 JSON 一致"的结论来自 `omitempty` 静态分析。
- 局限 2：64 个"已移植但无对照源"的包（上节清单）未做行为对照，只做了存在性检查。
- 局限 3：未覆盖 `apps/desktop*`、`apps/cli`、`api/*` 的 wire 协议（12k+ 行）；建议下一轮按"Remote 方法名/参数/返回形状"做接口级 diff。
