# 事件载体（scope carrier）审计与修复（2026-12-03）

> 范围：`apps/`、`packages/`、`internal/`、`tools/` 全部非测试 Go 代码里**手工注册事件监听器**
> （`ctx.On` / `OnWithOptions` / `OnAsyncWith` / `OnWaterfall*`）并在回调里读 `args[0]`、`args[1]`
> 的地方，逐个对照该事件**真实 emit 形状**判定缺陷。
>
> 缺陷模式（已证实的同类真缺陷）：Go 内核没有 dispatch 接收者（`this`），**scope-filtered 的
> emit 把 scope carrier（`*scope.Scoped`）作为第一个参数**放进事件参数里，由监听侧助手
> （`scope.On`、`session.OnEvent`、`tools.OnResult`、`agent.OnXxx`）负责过滤并剥掉。
> 手工 `ctx.On` 直接读 `args[0]` 的监听器，在真实循环里读到的是 carrier，业务对象**永远**读不到
> —— 功能静默失效，只有"手工 `Emit`"的单元测试能通过。

## 1. 结论摘要

| 项 | 数 |
| --- | --- |
| 扫描到的监听器注册点（非测试、读 `args[i]`） | **49** 处（另有 9 处读 `args` 但已显式处理 carrier，见 §4.2） |
| 判定**真实缺陷** | **9 个注册点 / 10 个监听器 / 7 个包**（见 §2；`api/remotes` 的 1 个注册点同时服务 2 个事件） |
| 其中"同一包里两个监听器都坏" | 3 个包（tool-web、creation-recommendations、tool-subagent） |
| 判定非缺陷：事件本无 carrier | 32 处（§4.1） |
| 判定非缺陷：已用类型化助手/显式剥离 | 17 处（§4.2） |
| 新增助手 | 3 个（`tools.OnResultWithOptions`、`subagent.OnProviderAdded`、`subagent.OnProviderRemoved`） |
| 新增真实循环/真实管线测试 | 10 例（§3，另有 3 处旧"手工 emit"单测改到真实形状） |

**emit 侧形状一律未改**（任务要求）；所有修复都在监听侧。

## 2. 真实缺陷清单与修法

每个缺陷都用"修前失败、修后通过"的真实循环/真实管线测试证明（测试名见 §3）。
"修前现象"是回退修复后该测试的实际失败信息。

| # | 包 | 事件 | 回调读法 | 真实 emit 形状（证据） | 影响 | 修法 |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | `web/tool-web`（readiness.go） | `session/event` | `args[0]`→`*session.Session`、`args[1]`→`SessionEvent` | `(carrier, *Session, SessionEvent)`（`core/session/index.go` `emitEvent`） | Session 记录 `model/selection` / `request/header` / `agent-preset/selected` 后**永不重查** Web 工具可用性；只有 Agent 创建时查一次 | 改 `session.OnEvent`（修前现象：选择别的 provider 后 5s 内无第二次 check） |
| 2 | `web/tool-web`（readiness.go） | `agent/disposed` | `args[0]`→`agent.DisposedPayload` | `(carrier, DisposedPayload, *emitReport)`（`core/agent/index.go`） | 已销毁 Agent 的 readiness 记录**永不清理**（按 Agent 指针做 key 的 map 泄漏） | 改 `agent.OnDisposed`（修前现象：处置后 checks 里仍残留） |
| 3 | `client/ui-trajectory` | `tools/result`（DSH `{global:true}`） | `args[0]`→`*tools.ToolExecution`、`args[1]`→`*ToolExecutionResult` | `(carrier, *ToolExecution, ToolExecutionResult, *resultReport)`（`core/tools/pipeline.go` `notifyResult`） | `toolResults/watch` 轨迹面板在真实会话里**拿不到任何工具返回值**（Live 值恒 unavailable） | 新增 `tools.OnResultWithOptions`（可选 `Global`，统一剥 carrier），改用它（修前现象：真实工具调用后 `Watch` 返回 `Available:false`） |
| 4 | `document/tool-document` | `agent/created` | `args[0]`→`agent.CreatedPayload` | `(carrier, CreatedPayload)`（`core/agent/index.go` `SerialAsyncContext(..., entry.carrier, payload)`） | resume/fork 出来的 Agent **不再恢复** Office 工具声明（第三十七批只修了同包另外两个监听器） | 改 `agent.OnCreated`（修前现象：resume 后可见工具为空 `[]`） |
| 5 | `extensions/creation-recommendations` | `agent/created` | `args[0]`→`CreatedPayload` | 同上 | 打开/恢复会话时**不核对**个性化页面卡片的实际安装状态（卡片停在 creating/installing） | `agent.OnCreated`（修前现象：resume 后卡片仍是 `installing`） |
| 6 | 同上 | `agent/disposed` | `args[0]`→`DisposedPayload` | `(carrier, DisposedPayload, report)` | Agent 销毁时**不取消**它名下的 Creator 任务（后台创建泄漏、卡片永不转 interrupted） | `agent.OnDisposed`（修前现象：处置后 job.cancel 未被调用） |
| 7 | `client/product-analytics` | `session/event` | `args[1]`→事件、`args[0]`→会话 | `(carrier, *Session, SessionEvent)` | `context_compression` 埋点**永不产生**（DSH 用于统计手动/自动压缩） | 改 `session.OnEvent`，并用 `event.DecodeData` 读 `data.turn`（修前现象：真实手动压缩后无上报） |
| 8 | `subagent/tool-subagent` | `subagent/provider-added` | `args[0]`→`subagent.Provider` | `(carrier, Provider)`（`subagent/lifecycle.go` `emitLifecycle` →`scope.Emit`） | **后注册**的 subagent provider 不会挂载委派工具（插件先于 backend 加载即失效；只有已注册时 `GetProvider` 兜底那条路径能工作） | 新增 `subagent.OnProviderAdded`（修前现象：注册 provider 后 `tools.Get("subagent")==nil`） |
| 9 | 同上 | `subagent/provider-removed` | `args[0]`→`string` | `(carrier, string)`（同上） | provider 卸载后委派工具**不退役**（工具残留、调用必失败） | 新增 `subagent.OnProviderRemoved`（同一测试的退役断言） |
| 10 | `api/remotes`（`forwardScoped`） | `approval/request`、`user-questions/request`（`Mode: waterfall` 转发） | `args[0]`→`map[string]any` | `(carrier, payload, next)`（`core/agent/dispatch.go` `Waterfall` 显式前置 `d.carrier`） | 远端/非 owner Client **完全收不到**审批与提问请求（Host 侧一直走 next/兜底），远程审批与远程提问整条链路不可用 | 监听侧剥 carrier、按事件把结构体 payload 投影成 DSH 请求体、`asRemoteAgent` 适配 subject（修前现象：真实派发后 Client 侧 10s 收不到任何帧） |

### 2.1 顺带发现（同一函数内的第二处形状缺陷）

- `api/remotes`：修好 carrier 后仍转发不出去，因为该事件的 payload 是**结构体**
  （`userapproval.ApprovalRequestEvent` / `userquestions.AskUserQuestionRequestEvent`），而旧代码断言
  `map[string]any`。DSH 转发的是活对象，Go 只能投影：本仓库按 DSH 客户端可见字段名显式映射
  （`toolName`/`callId`/`reason`/`displayReason`，`questions`/`wait`），`agent`/`signal` 由
  `gateway.ProjectRemoteEventRequest` 单独取用。未在 allowlist 内的事件投影失败即 `TypeError`（fail-closed）。
- `client/product-analytics`：真实 `SessionEvent.Data` 是 `*sf.Object`，旧代码用反射按 map/struct 读
  `data.turn`，即使 carrier 修好也恒为 nil（永远判为 manual）。改用 `event.DecodeData(&map[string]any{})`。
- `client/ui-trajectory` 的旧单测用 `*ToolExecutionResult` 手工 emit，而真实 emit 传的是**值**
  `ToolExecutionResult`；旧监听器断言的也是指针 —— 两边同时错，测试自洽通过。本轮已把旧单测改到真实形状。
- `document/tool-document` 的旧 restore 用例走的是"先注册 Agent、后挂载行"的另一条路径（`GetAll` 直接读注册表），
  所以即便 `agent/created` 监听器完全失效，该用例仍全绿；新的 resume 用例把行放到 Agent 之前，才暴露缺陷。

## 3. 证据：真实循环 / 真实管线测试

| 包 | 测试 | 真实元件 |
| --- | --- | --- |
| `web/tool-web` | `TestReadinessFollowsTheRealSessionFeed`、`TestDisposalForgetsTheCheckedAgent`（`readiness_loop_test.go`） | 真 AgentLoop + 真 Session 存储 + 真 `model/selection` 追加 + 真 registry 销毁 |
| `client/ui-trajectory` | `TestRetainsResultsFromTheRealLoop`（`loop_test.go`） | 真 AgentLoop 一步工具调用 → 真 `tools` 管线 → 真 `tool/result` 事件；`Watch` 断言值 |
| `document/tool-document` | `TestRestoresAnOfficeDeclarationWhenAResumedAgentIsCreated`（`activation_loop_test.go`） | 真 AgentLoop + 真 jsonl 持久化 + 真 resume 事务；行先于 Agent 挂载，只有 `agent/created` 能恢复 |
| `extensions/creation-recommendations` | `TestResumingAnAgentConfirmsItsOwnCards`、`TestADisposedAgentStopsItsOwnCreationJob`（`agent_events_loop_test.go`） | 真 AgentLoop + 真 resume + 真卡片视图；真 registry 销毁 |
| `client/product-analytics` | `TestCollectsARealManualCompaction`（`compaction_loop_test.go`）、`TestCollectsLiveCompactionFromTheSessionFeed`（`index_test.go`） | 真 AgentLoop + 真 compaction-basic 手动压缩（`CompactNow`）+ 真 session 追加馈送 |
| `subagent/tool-subagent` | `TestAProviderRegisteredAfterLoadMountsAndRetiresTheTool`（`provider_events_test.go`） | 真 `subagents` registry 的 `RegisterProvider`/dispose（真 carrier 派发） |
| `api/remotes` | `TestForwardsARealApprovalRequest`（`forwarded_payload_test.go`）、`TestE2ELoginUnaryAndMux` | 真 `agent.Waterfall` 派发 + 真 `ApprovalRequestEvent` + 真 Gateway + 真 WebSocket mux |

每例都做过回退验证：回退修复 → 测试失败（现象见 §2 表格"修前现象"）→ 恢复修复 → 通过。

## 4. 扫描到的其余监听器（非缺陷）

### 4.1 事件本来就不带 carrier（32 处，回调读 `args[i]` 正确）

| 包 / 文件 | 事件 | emit 证据（无 carrier） |
| --- | --- | --- |
| `apps/desktop-host/operation_diagnostics.go` | `plugin-manager/operation` | `boot/plugin-manager` `ParallelAsync(name, operation)` |
| `fs/fs/events.go`（`OnObserved` 助手） | `fs/observed` | `EmitObserved` → `ctx.Emit(target, observation, actor)` |
| `api/workspace-files/changes.go`、`deliverables/workspace-changes` | `fs/observed`、`fs/*-intent` | 同上 / waterfall 直接传 `(target, actor)` |
| `session/session-telemetry-otel` | `feedback/committed` | `message-feedback` `ParallelAsync(SessionInspection)` |
| `session/session-telemetry`（`OnRecord` 助手） | `session-telemetry/record` | `coordinator` `Waterfall(EventRecord, []Value{record})` |
| `mcp/mcp-account` | `mcp-manager/status` | `mcp-manager` `ParallelAsync(name, status)` |
| `mcp/mcp-client`（2 处） | `credentials/reference-updated` / `record-updated` | `credentials` `fanOut` → `ctx.Emit(value)` |
| `credentials/authorization`、`account/deepseek-account` | `credentials/record-updated` | 同上 |
| `workspace/workspace`（`onParallel` 助手） | `workspace/session-stop|archived|unarchiving` | `ctx.Emit(name, request, call)` |
| `workflow/workflow`（`on` 助手） | `workflow/*` | `EmitWorkflowEvent(..., args..., report)` |
| `host/webserver/events.go`（3 处） | `web/authorize`、`web/index-inject`、`web/entry-url` | `ctx.Emit(table, peer)` / `ctx.Emit(baseURL, entries)` |
| `client/connection`、`client/ui-theme` | `web/request`、`web/index-inject` | 同上 |
| `core/tools/events.go`（`OnChange`） | `tools/change` | `notifyChange` → `ctx.Emit(EventChange)` |
| `sdk/server`（`schedule/resolve-agent`）、`test-support/llm-replay`、`session/session-title`、`session/session-checkpoint-policy` | `schedule/resolve-agent`、`llm/stream` | waterfall 直接传 `(sessionID)` / `[]Value{options}` |
| `session/working-directory`（`OnAccess` 助手）、`compaction/compaction`（`OnSummaryError` 助手） | `working-directory/access`、`compaction/summary-error` | 同包 waterfall 直接传 payload |
| `api/workspace-controller/feed.go` | `storage/domain-changed` | `storage-domain` `ctx.Emit(change)` |
| `fs/fs/events.go` `targetArg`、`deliverables` `intentArgs` | 同上 | 同上 |
| `api/remotes`（`Mode: emit` 各条） | 31 条 allowlist 内的 emit 事件 | 各 owner 包均 `ctx.Emit(...)` 无 carrier |

### 4.2 已用类型化助手或显式剥 carrier（17 处，正确）

| 位置 | 手段 |
| --- | --- |
| `core/session/plugin.go`（4 个 `scope.On` 助手）、`core/tools/events.go`（`Admit`+4 助手）、`core/agent/dispatch.go`（`admit`）、`core/scope/dispatch.go`、`core/tool-registry-ptc/runtime_types.go` | 助手内部剥 carrier |
| `core/system-prompt/index.go`、`interaction/permission-presets/index.go`、`core/tool-registry-ptc/ptc_calls.go`、`ptc-runtime/ptc-runtime-node/policy_processes.go`、`sdk/server/support.go` | 显式 `*scope.Scoped` 判断 + `scope.OnWithOptions(..., {Global:true})` |
| `api/session-controller`（`globalOn`）、`subagent/subagent`（`sessionEventArgs` 扫描参数）、`team/tool-agent-team`（`scope.On`）、`goal/goal/domain.go`（`coreagent.OnEmit`） | 兼容写法（非缺陷，见 §6.3） |

## 5. 新增/调整的助手与测试改动清单

- `core/tools/events.go`：新增 `OnResultWithOptions(ctx, options, listener)`；`OnResult` 变成它的语法糖。
- `subagent/subagent/lifecycle.go`：新增 `OnProviderAdded`、`OnProviderRemoved`（`scope.On`，剥 carrier）。
- `client/ui-trajectory/index_test.go`、`api/remotes/remote_events_test.go`、`e2e_test.go`：旧"手工 emit"改到真实形状
  （值 `ToolExecutionResult`、带 carrier 的 waterfall），因为这些单元测试原本只与旧监听器**自洽**，
  并不代表真实派发。
- `client/product-analytics/index.go`：删除只为结构体反射服务的 `structural`/`field`/`sessionIDOf`（改类型化读取后无引用）。

## 6. 遗留偏差与风险

1. **`subagent/provider-added` 的 emit 形状与 DSH 不同**：DSH 是全局 `ctx.emit('subagent/provider-added', provider)`（无 carrier），
   Go 侧经 `emitLifecycle`→`scope.Emit(ScopeTarget(nil, nil), ...)` 带了一个 nil-key carrier。按任务约束未改 emit 侧；
   对 root 上下文订阅方（现有全部订阅方）行为一致，但**带 scope 标签的订阅方**在 DSH 会收到、在本仓库收不到。建议后续单独评估。
2. **`api/remotes` 的请求体投影是 Go seam**：DSH 转发活对象，Go 必须显式投影。当前覆盖
   `approval/request`（`toolName/callId/reason/displayReason`）与 `user-questions/request`（`questions/wait`）。
   若未来在 allowlist 增加 scoped waterfall 事件且不扩展投影，该事件不会被转发（`TypeError`，fail-closed，不会误发）。
   另：`ApprovalRequestEvent` 等 payload 没有 json tag，所以投影必须显式而非 marshal。
3. **"手工 Emit 单测自洽失真"是系统性风险**：本轮在 ui-trajectory、tool-document、product-analytics、remotes
   都发现旧单测用与生产相反的参数形状。建议后续 review 规则：凡是事件监听器的测试，必须至少有一条走真实
   AgentLoop / 真实 tools 管线 / 真实 registry 派发。
4. `subagent/subagent/helpers.go` 的 `sessionEventArgs` 与 `api/session-controller` 的 `globalOn` 属"绕行"写法：
   功能正确（扫描参数找 Session；global 助手剥 carrier），但不是最小助手；建议后续统一改用 `session.OnEvent`，
   以免新增事件时再次误读参数位。
5. 本轮**未提交**（按要求），未改 `go.mod`/`go.sum`，未访问外网。验证时仓库内还有其它代理在改
   `third_party/*`、`apps/desktop` 等（`apps/desktop` 当时存在他人中间态的编译错误），
   全仓 `go vet -tags purego ./...` 除 `apps/desktop` 外为 0 输出；受影响包 `-race` 全绿。

## 7. 复现命令

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache
CGO_ENABLED=0 go vet -tags purego ./...
CGO_ENABLED=0 go test -tags purego -race -count=1 -p 1 \
  ./packages/core/tools ./packages/client/ui-trajectory ./packages/client/product-analytics \
  ./packages/document/tool-document ./packages/extensions/creation-recommendations \
  ./packages/web/tool-web ./packages/subagent/subagent ./packages/subagent/tool-subagent ./packages/api/remotes
go test ./apps/cli/
go run ./tools/dshinv -check
```