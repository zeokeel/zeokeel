# 审计报告 · Agent 引擎 / 工具流水线 / LLM / 压缩

- 审计员：aud-agent（会话 `8b044e7b-b713-4b80-96da-589c9fb6e05f`）
- 日期：2026-12-06
- 作用域：`packages/core/**`（agent、agent-loop、agent-default-model、agent-tool-presentation、scope、session、system-prompt、tool-registry-native、tool-registry-ptc、tools）、`packages/llm/**`、`packages/compaction/**`、`packages/interaction/**`、`packages/guard/**`、`packages/context/**`
- 基线：`git log -1` = `21bd724`（master）。审计前后 `git status` 中本作用域无未提交改动；未修改任何产品源码。
- DSH 对照源：`frontend/node_modules/@deepseek-ai/dsh-*/src/*.ts`（本机真读，非凭记忆）
- 测试环境：`TMPDIR/GOTMPDIR=/data/zeokeel/.tmp/gotmp`、`GOCACHE=/data/zeokeel/.gocache`、`HOME=/data/zeokeel/.tmp/audagent/home`、`-tags purego`。临时复现测试写在包内 `zz_audit_repro_test.go`，跑完即删（已确认删除，工作树干净）。

---

## 结论摘要

**核心引擎与 LLM 层的移植质量高：ReAct 循环、token 累计、tool-pairing、retry 策略、deepseek 线格式、ask-user 均为忠实移植；但工具取消分类与压缩摘要的判别联合这两处与 DSH 存在实质偏差，其中 1 处（AbortError 分类）在真实 Go 代码路径上即可触发。**

计数：**P0 = 0，P1 = 3，P2 = 3，P3 = 2**

| # | 严重度 | 标题 | 状态 |
|---|---|---|---|
| 1 | P1 | `isUnclassifiedCancellation` 漏移植 DSH 的 `AbortError` 分支，tool 取消后丢失 `ABORTED` 身份 | 未声明偏差 |
| 2 | P1 | `SummaryData.LlmStreamCall` 用 bool 而非判别联合：可写出自己校验器拒绝的记录；`rawOutput: []` 被 `omitempty` 丢弃 | 未声明偏差 |
| 3 | P1 | MCP 工具多了一层 `TimeoutMs` 超时：DSH 的 `MCP_TIMEOUT` 被外层 `TOOL_TIMEOUT` 遮蔽 | 未声明偏差 |
| 4 | P2 | `TimeoutMs == 0` 与"未声明"不可区分（DSH 用 `undefined`） | 已声明（PARITY 有述）但语义不等价 |
| 5 | P2 | `failureSnapshot` 未校验 `requestId` | 未声明偏差（受类型保护） |
| 6 | P2 | PTC 自带 `isCancellation` 已认 `AbortError`，与 pipeline 版本不一致（同仓库两套语义） | 未声明偏差 |
| 7 | P3 | `tool-registry-ptc` 测试依赖可写 `HOME`，在只读 `$HOME` 环境下假红 | 测试缺陷 |
| 8 | P3 | `packages/core/session` 注释「persistence intentionally not implemented here」易误读为缺口 | 文档性 |

---

## 发现 1（P1）· `isUnclassifiedCancellation` 漏移植 `AbortError` 分支

### 位置
- ZeoKeel：`packages/core/tools/pipeline.go:887-895`（实现）、`:408-411`（dispatch 体调用点）、`:482-493`（`wrapperFailureResult` 调用点）
- DSH：`dsh-tools/src/pipeline.ts:782-790`（`isUnclassifiedCancellation`）、`:355`（dispatch 体）、`:412`（`wrapperFailureResult`）

### DSH 对照
```ts
// dsh-tools/src/pipeline.ts:782-790
function isUnclassifiedCancellation(error: unknown, signal: AbortSignal): boolean {
  if (errorInfo(error) !== undefined) return false
  try {
    return error === signal.reason || (error instanceof Error && error.name === 'AbortError')
  } catch { return false }
}
```
DSH 的判据是**三段或**：错误就是信号 reason，**或者错误是一个 `name === 'AbortError'` 的 Error**，或者可读取失败时不认。

Go 版（`pipeline.go:887`）：
```go
func isUnclassifiedCancellation(err error, signal context.Context) bool {
	if errorInfo(err) != nil { return false }
	if cause := context.Cause(signal); cause != nil && errors.Is(err, cause) { return true }
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
```
Go 把 DSH 的 `error.name === 'AbortError'` 分支替换成了 `errors.Is(err, context.Canceled/DeadlineExceeded)`。**在没有具体错误类型、也没有包装 context 错误时，Go 无法识别"名叫 AbortError 的裸错误"。**

关于 `errorInfo(error) !== undefined` 短路：**已移植**（`pipeline.go:888`）。但 Go 的 `errorInfo`（`:867-877`）要求错误**同时**实现 `ErrorName() string` 与 `ErrorCode() string` 两个方法，而 DSH 只判 `instanceof HarnessError`。这使得两侧的"有无身份"集合并不相同（见下）。

### 实际行为（真实复现）
在 `packages/core/tools` 内写临时测试（已删除），构造三种错误形状投喂真实 `ToolsService.Execute` 管线：

```
TestAudit_RealAbortShapes/plain_AbortError-named_(DSH_subprocess/fetch_shape)
    go=""            dsh="ABORTED"   match=false
TestAudit_RealAbortShapes/Go_subprocess-local_AbortError_(ErrorName_only,_no_ErrorCode)
    go=""            dsh="ABORTED"   match=false
```
（`go=""` 表示 `result.Error.Info == nil`，即结果没有 `{name,code}` 身份；DSH 会给出 `{name:'AbortError', code:TOOL_ABORTED}`。）

补充：调用点 `:408-411` 与 `:482-493` **两条路径都成立**，我分别用"工具体内取消后抛裸 AbortError"和"`tools/execute` 中间件取消后抛裸 AbortError"各复现一次，结果均为 `info=nil`：

```
wrapper bare AbortError => isError=true info=&{Message:The operation was aborted Info:<nil>}
```

### 差异
1. **信号缺失分支**：DSH 认 `error.name === 'AbortError'`；Go 只认 `errors.Is` 到 context 取消错误。任何"用自定义 error 类型/字符串/第三方 SDK AbortError 表达取消"的路径，Go 丢失 `ABORTED` 身份，模型看到的是无 code 的普通错误文本，`TOOL_ABORTED` / `TOOL_ABORTED_BEFORE_DISPATCH` 的分流随之失效。
2. **`errorInfo` 判据偏严**：Go 要求 `ErrorName` + `ErrorCode` 双方法，DSH 只要 `instanceof HarnessError`。仓库里确有 **`ErrorName` 有、`ErrorCode` 无** 的类型（如 `packages/subprocess/subprocess-local/spawn.go:61-66` 的 `AbortError`），Go 侧 `errorInfo` 对它返回 `nil` —— 恰好落进"无身份"分支，却又过不了 `errors.Is(context.Canceled)`，于是两头都不认。

### 可达性判定（逐个调用点）
| 调用点 | 可达性 | 说明 |
|---|---|---|
| `pipeline.go:409`（`dispatchToolBody` 的 `fail`） | **可达** | 只要工具 body 在调用方取消后返回一个非 context 包装的 AbortError 类错误。仓库内真实形状：`subprocess-local.AbortError`（`spawn.go:61`，`ErrorName` 有、`ErrorCode` 无）。 |
| `pipeline.go:483`（`wrapperFailureResult`） | **可达** | `tools/execute` 中间件（如 timeout/retry/sandbox 包装器）在调用方取消后抛裸 AbortError；已实测复现。 |

**这不是理论缺陷**：`subprocess-local.AbortError` 是 pre-aborted spawn 的正式错误类型（`spawn.go:80-82` 返回），任何 `bash`/`rg` 类工具在"取消后立即 spawn"时就会走到 `:409`。

### 复现
```go
// 临时测试（已删），包 packages/core/tools
ctx, cancel := context.WithCancel(context.Background())
def := echoTool(t, "echo", func(args echoArgs, _ *ToolExecution) (echoValue, error) {
    cancel()                                          // 调用方取消
    return echoValue{}, &HarnessAbort{msg: "aborted"} // 仅实现 ErrorName()
})
// Execute 后：result.Error.Info == nil；DSH 为 {AbortError, TOOL_ABORTED}
```

### 建议修法
在 `isUnclassifiedCancellation`（`pipeline.go:887`）补一个按名字识别的分支，与 `tool-registry-ptc` 已有实现（`ptc.go:204-208`）保持一致：

```go
var named interface{ ErrorName() string }
if errors.As(err, &named) && named.ErrorName() == "AbortError" {
    return true
}
```
同时把 `errorInfo`（`:867`）的接口断言拆成两个独立的可选断言（`ErrorName` 单独可得即算有身份，`ErrorCode` 缺失时给空串或用类型名兜底），以对齐 DSH「`instanceof HarnessError` 即有身份」的判据。补测试覆盖两条调用点。

**已声明偏差 or 未声明偏差：未声明偏差。** `pipeline.go:886` 的注释只写了「DSH: an `AbortError`」，未说明 Go 把该分支替换成了 `errors.Is`，任何读者都会误以为已等价。

---

## 发现 2（P1）· `SummaryData.LlmStreamCall` 用 bool 而非判别联合

### 位置
- ZeoKeel：`packages/compaction/compaction/types.go:44-65`（结构体）、`packages/compaction/compaction-basic/region.go:530-542`（写侧）、`packages/session/session-format-v0-to-v1/payload_validation.go:100-103`（拒绝侧）
- DSH：`dsh-compaction/src/types.ts:53-67`（判别联合）、`dsh-compaction-basic/src/region.ts:494-503`（`callRecord` 条件展开）、`dsh-compaction-basic/src/summarizer.ts:95-108`（`SummaryResult` 联合）

### DSH 对照
```ts
// dsh-compaction/src/types.ts:53-67
& (
  | { rawOutput: ContentBlock[]; llmStreamCall: true }
  | { rawOutput?: ContentBlock[]; llmStreamCall?: never }
)
```
DSH 用**判别联合**把两条语义互斥地绑死：标了 `llmStreamCall: true` 就**必须**带 `rawOutput`（且不能是 `undefined`）；不标时 `rawOutput` 可选。

DSH 写侧（`region.ts:494`）按联合分支决定字段存在性：
```ts
const callRecord = summarized.llmStreamCall === true
  ? { rawOutput: summarized.rawOutput, llmStreamCall: true as const }
  : summarized.rawOutput === undefined ? {} : { rawOutput: summarized.rawOutput }
```

Go 侧（`types.go:62-65`）把两条分支压成两个独立字段：
```go
RawOutput     []llm.ContentBlock `json:"rawOutput,omitempty"`
LlmStreamCall bool               `json:"llmStreamCall,omitempty"`
```

### 实际行为（真实复现）
写一个自定义 summarizer 返回 `LlmStreamCall: true, RawOutput: nil`，走真实 `CompactSurfaceRegion`，然后把落盘 JSON 送进 v0→v1 的 released-payload 校验器：

```
live record written: llmStreamCall=true rawOutput=[]
durable data JSON: {"compactionId":"...","summary":[...],"shadowedRange":{...},
                    "shadowedTokenCount":634,"provider":"p","model":"m","llmStreamCall":true}
v0->v1 released-payload validation of the Go-written record:
    compaction/summary 7 llmStreamCall requires rawOutput
```

**即：写侧成功落盘，读侧校验器拒绝这条自己写出的记录。** 这正是任务描述中的问题，已确认为真。

同一复现换成 `RawOutput: []llm.ContentBlock{}`（空数组而非 nil），结果**完全一样**（`rawOutput` 依旧被省略）：Go 的 `omitempty` 对 nil 与空 slice 一视同仁地丢弃；而 DSH 在"已标记"分支下会写出 `rawOutput: []`，校验器因 `undef` 为假而通过。**这是磁盘格式的字节级分歧，不只是内部类型问题。**

### 拒绝函数与触发条件（精确）
- **拒绝函数**：`packages/session/session-format-v0-to-v1/payload_validation.go:101-102` 的
  `if at("llmStreamCall") == true && undef(at("rawOutput")) { throwf("%s llmStreamCall requires rawOutput", label) }`
  经 `validation.go:261` → `AssertReleasedPayloadSemantics` 进入；调用方是迁移链 `v2-to-v3/payload.go:95`、`v1-to-v2/testing_validation.go:74` 等。
- **触发条件**：`compaction/summary.data` 同时满足 ①`llmStreamCall === true` ②`rawOutput` 键缺失（`undef`）。
- **"默认路径不可达"的结论成立，但理由不是类型安全**：生产环境只挂内置 summarizer（`compaction-basic/index.go:432-437`），而它 `RawOutput: rawOutput` 取自 `assembler.Blocks()`（`summarizer.go:161`），`summary` 又由 `summaryText(rawOutput)` 纯派生（`summarizer.go:226-236`），空输出会在 `summarizer.go:177-179` 直接报 "summarization produced no text summary content"。**所以默认路径碰不到**——但这是"恰好在上一跳被拦住"，不是类型系统保证；一旦有自定义/插件 summarizer（`RegionDependencies.Summarize` 是公开注入点，`region.go:26`），或 assembler 未来允许"有 text 无 block"的形状，就会写出坏记录。
- 关于"测试断言 `LlmStreamCall:true`"：`region_test.go:115`、`summarizer_test.go:101` 确实断言 true，但它们同时给了 `RawOutput: s.summary`，因此掩盖了 struct 无法表达"未标记分支"这件事；测试并未覆盖"true 但 rawOutput 为空/缺失"的组合。

### 差异
1. 类型层面**无法表达** DSH 的"未标记 summarizer"分支（`llmStreamCall?: never` + `rawOutput?`），写侧也就无法按分支条件展开字段；
2. `omitempty` 导致 `rawOutput: []` 丢失 → 与 DSH 磁盘字节不一致；
3. 写侧与读侧校验没有共享同一份不变量，形成"自写自拒"的洞。

### 建议修法
把两个字段合成判别联合语义，至少：
- 写侧照抄 DSH 的条件展开（`region.go:530`）：`LlmStreamCall` 为真时无条件写 `RawOutput`（含空数组 → 去掉 `omitempty`，改用 `*[]llm.ContentBlock` 以区分 nil 与 `[]`）；为假时按 `RawOutput != nil` 决定是否写；
- 或引入 `SummaryCallRecord` 判别结构（`Kind` + 负载）替代两个裸字段；
- 在 `compaction/types.go` 的校验/解码处补上与 `payload_validation.go:101` 相同的不变量，让写侧在落盘前就拒绝，而不是留到迁移期爆炸；
- 补测试：`LlmStreamCall=true + RawOutput=nil` 必须**写侧报错**；`=true + RawOutput=[]` 必须**落盘含 `rawOutput: []` 且读侧通过**。

**已声明偏差 or 未声明偏差：未声明偏差。** `types.go:44-46` 注释写「LlmStreamCall true … then RawOutput is required」，说明作者知道该不变量，但**只写在注释里**，没有实现，且 PARITY 未把"bool 取代判别联合"列为偏差。

---

## 发现 3（P1）· MCP 工具多一层超时，遮蔽 `MCP_TIMEOUT`

### 位置
- ZeoKeel：`packages/mcp/mcp-client/tools.go:244`（`TimeoutMs: timeoutMs` 写入工具定义）、`:198-201`（自建 `context.WithTimeout`）
- ZeoKeel 叠加点：`packages/guard/timeout-policy/index.go:48-56`（按 `Definition.TimeoutMs` 套外层 deadline）
- DSH：`dsh-mcp-client/src/tools.ts:431-452`（`createMcpToolDefinition` **不含** `timeoutMs`）、`:236-240`（超时只通过 SDK 的 `timeout` 选项传入）

### DSH 对照
DSH 的 MCP 工具定义（`tools.ts:437-451`）只有 `name / description / parameters / output / execute / projectContent`，**没有 `timeoutMs`**；超时完全由 SDK 调用的 `timeout: opts.toolCallTimeoutMs` 承担（`:239`），失败经 `mcpRequestError` 映射为 `MCP_TIMEOUT`。

Go 的 `tools.go:244` 额外把同一个 60s 预算写进了 `ToolDefinition.TimeoutMs`。由于 `timeout-policy` 在 `tools/execute` 瀑布上按 `Definition.TimeoutMs` 起 deadline（`index.go:48`），**外层 deadline 与内层 `context.WithTimeout` 同预算竞争**。

### 实际行为（真实复现）
用模拟"Go MCP 工具形状"（声明 `TimeoutMs`，且自身内层 deadline 映射为 `MCP_TIMEOUT`）在 `timeout-policy` 包里跑真实管线：

```
TestAudit_McpDoubleTimeout
    isError=true info=&{Name:ToolTimeoutError Code:TOOL_TIMEOUT Reason:}
    content=Error: tool call timed out after 100ms
```
外层 timeout-policy 赢了，报 `TOOL_TIMEOUT` / "tool call timed out after Xms"。DSH 在同一场景上报 `MCP_TIMEOUT` / "MCP request timed out"（`dsh-mcp-client/src/diagnostic.ts:58`）。

### 差异
模型与上层策略看到的是**错误的失败分类**：`TOOL_TIMEOUT` 是协作式工具预算的通用码，`MCP_TIMEOUT` 表示"请求超过 MCP 服务端预算、结果未知"。二者对重试决策与用户文案不同。且外层命中的概率不低于内层（同预算下 gravity 取决于计时起点，外层先起跑），因此这不是罕见竞态。

### 建议修法
删除 `tools.go:244` 的 `TimeoutMs: timeoutMs`，让超时只由内层 `context.WithTimeout`（`:200`）承担，与 DSH 一致；或在 `createMcpToolDefinition` 保留字段但把 `timeout-policy` 的 deadline 放宽一档（例如 `timeoutMs × 1.1`）以保证内层先触发。前者更符合"1:1 移植"。

**已声明偏差 or 未声明偏差：未声明偏差。**

---

## 发现 4（P2）· `TimeoutMs == 0` 与"未声明"不可区分

### 位置
- ZeoKeel：`packages/core/tools/contracts.go:75-77`（`TimeoutMs float64`）、`packages/guard/timeout-policy/index.go:48`（`== 0` 当无预算）
- DSH：`dsh-tools/src/contracts.ts:99`（`timeoutMs?: number`）、`dsh-tool-call-timeout-policy/src/index.ts:57-59`（`const timeoutMs = exec.definition?.timeoutMs` / `if (timeoutMs === undefined) return next()`）

### 实际行为
Go 用非指针 `float64`，`0` 同时表示"未声明"和"显式 0"。DSH 用 `undefined` 与 `0` 两个不同值，但**两侧的校验都把 `<= 0` 判为非法**：
- DSH `entries.ts:50-52`：`timeoutMs !== undefined && (… || timeoutMs <= 0)` → throw
- Go `entries.go:84-87`：`timeoutMs != 0 && (… || timeoutMs <= 0)` → throw

而 `assertToolDefinition` 是所有注册路径的必经关卡（`tools/index.go:302`、`tools/entries.go:220`），**因此显式 `timeoutMs: 0` 在两个实现里都进不了注册表**，运行期不可观测。

### 差异与结论
**语义上不等价（类型不可区分），但当前无可复现的观测差异** —— 属于"若将来有人用非 `DefineTool` 的构造路径塞入 0，行为会静默分歧"的潜在风险，而不是现存 bug。降级为 P2 并只作记录。

### 建议修法（低优先）
改为 `TimeoutMs *float64`（nil = 未声明），或为 `DefineToolOptions` 增加 `NoTimeout bool` 显式语义。若保持现状，应在 `contracts.go:75` 注释里写明"0 既是未声明也是内部哨兵，且只能由未声明产生"。

**已声明偏差 or 未声明偏差：部分已声明**（`schema.go:370` 注释「0 = none」），但未说明这与 DSH 的 `undefined` 不等价。

---

## 发现 5（P2）· `failureSnapshot` 未校验 `requestId`

### 位置
- ZeoKeel：`packages/llm/llm/adapter_failure.go:78-96`
- DSH：`dsh-llm/src/adapter-failure.ts:79-84`

### 对照
DSH 的校验域包含
```ts
(requestId !== undefined && (typeof requestId !== 'string' || requestId.length === 0))
```
（非法即整个 payload 作废）。Go 的 `failureSnapshot` 校验了 `Message`/`Code`/`Status`/`ProviderRetryAfterMs`/`OffloadImages`，**唯独跳过 `RequestID`**，直接 `cloneFailure` 透传。

### 实际行为
用表驱动测试探了全部校验项（已删除的临时测试）：

```
empty_message PASS  empty_code PASS  status_99 PASS  status_600 PASS  status_200 PASS
retryAfter_0 PASS  retryAfter_-1 PASS  retryAfter_1 PASS
offload_0 PASS  offload_2 PASS  requestId_set PASS
```
其余 10 项与 DSH 完全一致；`requestId` 项**无法构造非法值**，因为 Go 模型用 `RequestID ProviderRequestID`（string，`""` = 缺席，`types.go:48-49`），"存在但空"与"非字符串"都不可表示。因此**当前无可观测差异**，但由于 Go 侧从不校验、也不在 `cloneFailure` 里做任何归一，一旦该类型放宽（例如承载第三方 JSON 透传）就会接受 DSH 会拒绝的 payload。

### 建议修法
在 `failureSnapshot` 里补一条与 DSH 等价的判断（`RequestID` 非空时只允许非空 string —— 当前类型已隐含，加一行注释说明"由类型保证"即可），并把该差异写进 PARITY，避免后续把它误当遗漏。

**已声明偏差 or 未声明偏差：未声明偏差（但受类型保护、暂无危害）。**

---

## 发现 6（P2）· 同仓库两套取消语义：PTC 已认 `AbortError`，pipeline 不认

### 位置
- `packages/core/tool-registry-ptc/ptc.go:199-209`（`isCancellation`：**认** `ErrorName() == "AbortError"`）
- `packages/core/tools/pipeline.go:887-895`（**不认**）
- DSH 两处均认：`dsh-tool-registry-ptc/src/ptc.ts:158-160`、`dsh-tools/src/pipeline.ts:785`

### 实际行为
`ptc.go:204-208`：
```go
var named interface{ ErrorName() string }
if errors.As(err, &named) && named.ErrorName() == "AbortError" { return true }
```
这正是发现 1 中 `pipeline.go` 缺失的那段逻辑的**名字版**（DSH 的 `error.name === 'AbortError'` 在 Go 的对偶就是 `ErrorName() == "AbortError"`）。于是同一个仓库里，PTC 子调用能正确识别取消，而外层工具流水线不能 —— 同一语义两套判定。

### 差异与影响
- 行为不一致本身会误导后续修 bug 的人（PTC 的文件是"正确参考"）；
- PTC 判定也漏了 `errorInfo` 短路（DSH 的 `ptc.ts:159` 同样没有短路，这一点两侧一致），但与 `pipeline.go` 的偏严 `errorInfo` 组合后，跨层归因会漂移。

### 建议修法
发现 1 修好后，把取消判定抽成 `packages/core/tools` 的单一导出函数（`IsCancellation(err, signal)`），`ptc.go` 改为调用它，消除双实现。

**已声明偏差 or 未声明偏差：未声明偏差。**

---

## 发现 7（P3）· `tool-registry-ptc` 测试依赖可写 `$HOME`

### 位置
`packages/core/tool-registry-ptc/node_test.go:56-63`

### 实际行为
```go
if home, err := os.UserHomeDir(); err == nil { base = home }
dir, err := os.MkdirTemp(base, ".zeokeel-ptc-registry-test-")
```
在 `HOME=/root` 且 `/root` 只读的环境下，`go test ./packages/core/...` 假红：
```
--- FAIL: TestNodeRunsProgramsAgainstRegistryBindings
    node_test.go:86: mkdir /root/.zeokeel-ptc-registry-test-2510623224: read-only file system
```
把 `HOME` 指到可写目录后 **17.871s 全绿**（`ok github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc`）。

### 影响与建议
不是产品缺陷，但会污染审计/CI 结果（本轮已因此在首轮汇总里出现 `FAIL`）。建议改用 `t.TempDir()`，与本仓库其他包一致。

**已声明偏差 or 未声明偏差：测试缺陷，非移植偏差。**

---

## 发现 8（P3）· `SessionStore` 的「persistence intentionally not implemented here」易误读

### 位置
`packages/core/session/index.go:694-696`

### 实际行为
注释原文：「`SessionStore` is the in-memory session store (`ctx.sessions`). Persistence is intentionally not implemented here: the agent lifecycle attaches a session-log writer to each published session.」这与 DSH 的分层一致（持久化由 session-persistence-* 承担），**不是缺口**。但措辞"intentionally not implemented"在只读 grep 的审计视角下极易被误判为未接线。

### 建议
改成「Persistence is a separate concern (see `packages/session/session-persistence-*`); this store is the in-memory surface only.」

**已声明偏差 or 未声明偏差：文档性问题，非代码偏差。**

---

## 核对过且一致（抽样清单）

以下均逐行对照 DSH `.ts` 源，**未发现差异**（含关键不变量与边界）：

| 主题 | ZeoKeel | DSH | 结论 |
|---|---|---|---|
| ReAct 终止：max-tokens 粘性 | `agent-loop/agent.go:773-777` | `agent.ts:354-359` | 一致（`max-tokens` 一旦命中，后续正常完成的 step 不得降级） |
| ReAct 终止：无 tool-call → completed | `agent.go:1008-1016` | `agent.ts:564-567` | 一致 |
| **max-tokens 截断丢弃 tool-call** | `agent.go:1004-1006`（先判 `FinishMaxTokens` 直接返回，**在取 toolCalls 之前**） | `agent.ts:565`（同序） | 一致；顺序正确，不会执行被截断的半个 tool-call |
| 工具失败不杀整轮 | `tools/batch.go:84-104`（工具失败是 result；仅 `ToolBatchExecutionError` 上抛） | `batch.ts` 同 | 一致；`agent.go:1021-1031` 只透传 `batchErr.Cause` |
| tool_use/tool_result 配对 | `compaction/tool_pairing.go:91-140`、`:183-205` | `tool-pairing.ts:34-118` | 一致（含"surface seq 无事件"/"result 无前置 call"两种 corrupt 拒绝、增量缓存按 `replaceGeneration` 失效、尾部先校验后提交） |
| `validateSurfaceRegion` 拒绝条件 | `compaction-basic/region.go:346-386` | `region.ts:338-362` | 一致（4 条拒绝 + 2 条 pair 平衡，文案逐字相同） |
| retry 指数退避 + jitter | `llm-retry/index.go:105-110` | `index.ts:58-63` | 一致（`exponent = min(retry-1, 1024)`、双端 `min(maxDelay)` 夹紧） |
| retry `retryAfterMs` 分支 | `index.go:304-315` | `index.ts:224-235` | 一致（超 `maxDelayMs` 时 normal 放弃、always 退回本地退避） |
| `retryPolicyKey` 组成 | `index.go:117-126` | `index.ts:67-77` | 一致（normal 含排序后的 `retryableCodes`，always 不含；`retryableCodes==nil` 归一为 `[]`） |
| token-meter usage 归一 | `token-meter/turn_usage.go:114-171` | `turn-usage.ts:81-113` | 一致（`knownPrompt` 含 cache 读写、`totalTokens` 缺失时要求 cache 双桶齐全、`reasoningTokens <= outputTokens`） |
| token-meter 可选桶聚合 | `turn_usage.go:199-224`（`sumOptional` 全有才给） | `turn-usage.ts:126-` 同 | 一致 |
| deepseek `thinking` 块解析 | `llm-deepseek/translate.go:108-114`、`:161-168` | `translate.ts:52-53`、`:74-75` | 一致（native `thinking` → reasoning block；`thinking_delta` 追加） |
| deepseek `finish_reason` 映射 | `translate.go:205-215` | 对应 `stopReason` | 一致（stop / tool_calls / max_tokens，其余 malformed） |
| 流式首包超时 | 两侧均**无**独立首包 deadline | 同 | 一致（未擅自发明能力） |
| assembler 失败归一 | `llm/adapter_failure.go:24-43`、`:59-76` | `adapter-failure.ts:44-62` | 一致（`carried.Code == ownErrorCode` 才信任、panic 兜底、空 message 回落 "LLM adapter failed"） |
| failureSnapshot 其余 10 项校验域 | `adapter_failure.go:79-95` | `adapter-failure.ts:71-79` | 一致（仅 `requestId` 缺失，见发现 5） |
| `ask-user` timeout 语义 | `tool-ask-user/timed.go:17-21`、`:121-148` | `timed.ts:12-16`、`:34-43` | 一致（`-1` 合法、`pending` ≠ skipped、`AskTimed` 以 callId 作键） |
| `ask-user` id 唯一性 | `timed.go:24-30` | `timed.ts` 同 | 一致 |
| 上下文溢出 → 自动压缩重试 | `compaction-basic/index.go:558-600`（`CONTEXT_WINDOW_EXCEEDED` → `compactIfNeeded` → retry，`MaxOverflowRetries` 上限） | DSH 同 | 一致；且正确处理"摘要失败但 prune 已有持久进展"仍重试 |
| 取消后 body 必须收敛（不 abandon） | `pipeline.go:381-401`（先 fuse 信号，body 返回后才判 ABORTED） | `pipeline.ts:331-356` | 一致 |
| steering / interruption 接线 | `agent/types.go:62-63`、`agent-loop/agent.go:336-341`、`inbox.go:24-33`、`:187-` | DSH `inbox` 同 | 一致（`Steer/Foreflow/Inject` + `Interrupted` 队列与 `RestoreInterrupted` 均在用） |
| 未接线检查（grep TODO/FIXME） | 本作用域仅 `ptc.go:972`、`ts_types.go:269` 两处 DSH 自带 `FIXME (DSH)` 标注 | 同 | **未发现死代码或定义即弃的 service** |

### 测试实跑结果
```
go test -tags purego -count=1 ./packages/core/... ./packages/llm/... ./packages/compaction/... \
        ./packages/interaction/... ./packages/guard/... ./packages/context/...
```
除 `tool-registry-ptc` 因只读 `$HOME` 假红外**全部 ok**（`core/tools`、`llm-deepseek`、`llm-retry`、`token-meter`、`compaction-basic`、`compaction-image-offload`、`compaction-tool-result-pruner`、`interaction/tool-ask-user`、`guard/timeout-policy`、`context/agent-instructions` 等）。`tool-registry-ptc` 在 `HOME` 可写时 **17.871s 全绿**。

---

## 局限

1. **未做端到端线上验证**：全部结论基于单元/集成级复现与静态对照，未接真实 DeepSeek 后端跑完整会话；发现 3 的"MCP 外层超时先触发"用模拟工具形状论证（同预算、外层先起跑），未用真实 MCP server 计时确认。
2. **发现 2 的"默认路径不可达"依赖当前唯一 summarizer 的实现细节**（`summaryText` 纯派生 + 空判断）。若未来新增 summarizer 插件或 AI 摘要走不同投影，结论需重估。
3. **判别联合类缺陷的"字节格式"影响未能与其他 6 位审计员的应用层验证联动**（如 session v4 zstd 帧校验是否另有拦截），可能在写侧被别处掩盖。
4. `packages/core/agent-default-model`、`agent-tool-presentation`、`scope`、`system-prompt` 的预算/片段顺序只做了符号级与抽样核对，未做穷举的片段顺序一致性验证。
5. 本机 `HOME=/root` 不可写导致 `tool-registry-ptc` 首轮假红；已用 `HOME` 覆盖复测，但未修改该测试（不在授权写作用域）。
6. 未覆盖 concurrency/race 维度（`-race` 未跑，任务未要求；本作用域另有 RACE-SWEEP 文档覆盖）。