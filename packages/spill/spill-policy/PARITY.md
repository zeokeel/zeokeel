status: done

# PARITY — packages/spill/spill-policy

DSH: `packages/spill/spill-policy` (`@deepseek-ai/dsh-spill-policy` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (name `spill-policy`, inject `tools`, config `{maxInlineTokens?: number}`). Registers
two `prepend` middleware: `tools/post-execute` (bounds the accepted result) and
`tools/ptc-dispatch-log` (bounds the durable PTC log copy). Omitting `maxInlineTokens` mounts
nothing (disabled).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Apply`, `policy.retain`/`price`/`fullText`, both listeners) |
| `src/types.ts` | `types.go` (`spillOwner`) |
| `src/notice.ts` | `notice.go` (`FormatSpillNotice`, `HasSpillNotice`) |
| `src/retention.ts` | `retention.go` (`RetainContent`, `RetainedContent`) |
| `tests/notice.spec.ts` | `notice_test.go` |
| `tests/retention.spec.ts` | `retention_test.go` |
| `tests/spill-policy.spec.ts`, `tests/multimodal.spec.ts` (native cases) | `spill_policy_test.go` |
| `tests/spill-policy.spec.ts` (`tools/ptc-dispatch-log` cases) | `ptc_e2e_test.go`（真实 `core/tool-registry-ptc` + 脚本化运行时：超限子结果的 durable 副本被限长并留 spill locator、程序收到完整值；非文本子结果不 flatten、不落盘；限内副本原样；慢后端不阻塞程序值/后续 dispatch；持续慢后端下 log lane 有界；saveText 失败保留完整 durable 内容） |
| `tests/spill-policy.spec.ts` (`nested-call skip`) | `spill_policy_test.go`（`Parent` 令牌下的嵌套结果保持完整、只有外层可溢写） |

## Deviations

1. `RetainableBlock` is `llm.ContentBlock` narrowed by `retainable()`; text slicing runs on
   UTF-16 code units (`[]uint16`) so `String.length`/`slice` and the surrogate guard behave
   like JS.
2. The image price cache is keyed by the image block's canonical JSON, not by block identity
   (DSH `Map<ImageBlock, number>`). A route that prices two *identical* occurrences
   differently would reuse the first price; every shipped calculator prices by attachment, so
   the figures are unchanged. Documented because Go has no per-object identity for value
   blocks.
3. `spillOwner` reads the real `exec.Agent.Session().Header().ID` (DSH's structural
   `SpillPolicyExec` view); a nil agent/session is the "no session owner" case.
4. `Plugin.Activate` decodes `maxInlineTokens` as a float and then rejects non-integers with
   DSH's load-time message, because Go's decoder would otherwise reject `1.5` with a JSON
   error instead of `maxInlineTokens must be a non-negative integer`.
5. The `tools/post-execute` listener needs the dispatched result (`decision.content ??
   result.content`); `packages/core/tools/events.go` gained
   `OnPostExecuteWithOptions` (additive; `OnPostExecute` now delegates to it). Scope of the
   change: 6 added lines, no behaviour change for existing listeners.

## 未移植

无。

本轮补齐 `tests/multimodal.spec.ts` 的 MCP 准入半边与全部告警断言（`multimodal_mcp_test.go`）：
`retains ordered end images and saves readable image addresses among the complete text`、
`omits a middle image as a whole and leaves its address in the complete result`、
`keeps original images when their recovery paths cannot be resolved`（含
`preserves images after the execution filesystem is unmounted`）、
`keeps original images when the route has no visual token calculator`、
`preserves direct programmatic image results without an active model route`、
`preserves content when the image calculator loses an occurrence`。
MCP 侧用真 `mcp-client` 行对 httptest Streamable HTTP 服务器（`inspect` 返回 text/image 交替内容），
因此 `PrepareImageProjection` → `ProjectContent` → `tools/post-execute` 是产品里那条路径；
告警用内核 logger 的 exporter 捕获（DSH 的 `vi.spyOn(ctx.logger, 'warn')`）。
PTC 转发两例（`forwards omitted-image recovery only for successful PTC results`）已由
`ptc_e2e_test.go` 覆盖。

## PTC 调度面的两条形状差异（四条均已移植）

**PTC 调度类四条已全部移植**，其中两条按 Go 传输形状落地并写明差异：DSH 观察
`tool/ptc-dispatch-start` 事件断言"第三个 dispatch 未开始"，Go 传输没有该事件、且上界在提交后检查
（`for logWork > maxParallel`），因此可观察的上界是 cap+1（`TestASustainedSlowBackendBoundsTheDurableLogLane`
断言峰值 ≤ 2 且三次 dispatch 全部落盘）；"慢后端不阻塞程序值"用"第二个 binding 在首个 save 仍阻塞时已运行"
证明（`TestASlowSpillBackendNeverDelaysTheProgramValue`）。

## 本批修复的真缺陷（2026-12-03）

**镜像定价缓存被并发写（数据竞争）**：`policy.imageCosts` 是挂在 policy 上的 map，而
`tools/ptc-dispatch-log` 的追加任务在各自 goroutine 上并发执行 `retain` → `priceImages` 会重置并写同一
map；`-race` 下必然报告（新增的并行 dispatch 用例 `TestASustainedSlowBackendBoundsTheDurableLogLane`
首次暴露）。DSH 的 `Map` 处在单个同步 Node turn 内，本不会有并发。最小根因修复：把该 map 改为
`priceImages` 的**每次调用局部返回值**（`price(block, imageCosts)`、`RetainContent(..., price)`），
policy 不再持有可变状态；定价结果逐次一致（缓存本就每次重置，无行为变化）。

## 未移植（非宿主行为）

- The `loader export shape` case (no default export, `unwrapExports`) is a Cordis ESM loader
  detail with no Go counterpart: `registry.Register` provides the row name and `Inject` /
  `ConfigSchema` are Go interfaces.

## 本批修复的真缺陷（2026-12-04，随 MCP 准入补测暴露）

**HTTP 响应体在请求上下文释放后才被读（`mcp-client`）**：`McpGeneration.fetchFor` 里
`defer cancel()` 在 `defaultFetch` 返回时就释放了合并上下文，而响应体是流式的、由调用方
（`httpTransport.Send` 的 `io.ReadAll` / `readEventStream`）随后读取；于是 `tools/call`
偶发以 `context canceled` 失败（同一进程里约三成调用，重试即绿）。OAuth 路径早已用
`cancelOnClose` 包住 body，非 OAuth 路径漏了。修复：`fetchFor` 用同一个 `cancelOnClose`
把释放推迟到 body 关闭（`generation.go`）；`multimodal_mcp_test.go` 的 MCP 用例连跑 20 次全绿，
`mcp-client` 自己的 `-race -count=2` 全绿。
