status: done

# PARITY — packages/acp/acp

DSH: `packages/acp/acp` (`@deepseek-ai/dsh-acp` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-acp` (DSH plugin `name = 'acp'`), config
`{provider, model, sessionListPageSize}` with DSH's defaults, ACP protocol version 1.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `package.go` for the row) |
| `src/session.ts` | `session.go` |
| `src/content.ts` | `content.go` |
| `src/updates.ts` | `updates.go` |
| `src/model-control.ts` | `model-control.go` |
| `src/mcp.ts` | `mcp.go` |
| `src/codec.ts` | `codec.go` |
| `tests/codec.spec.ts`, `tests/content.spec.ts`, `tests/mcp.spec.ts` | `acp_test.go` (translation cases) |
| `tests/harness.ts` | `harness_test.go` (`makeBridgeHarness` equivalent: real tree, scripted adapter, in-memory pipes, permission answerer, attachment store) |
| — | `acp_test.go` end-to-end: a real tree (llm/session/projections/fs/tools/agents/loop/JSONL persistence) driven by a local ACP client over pipes: initialize → session/new → session/prompt → session/update chunks → session/list → session/close → session/resume |
| `tests/turns.spec.ts` | `turns_test.go` (13 cases: max-token text, image delivery and text/image/text order, ordered-drain gating, missing-image failure, failed turn, pre-step failure/reject, single-flight, request-signal cancellation, already-aborted request, running-turn cancel, idle cancel, unknown session) |
| `tests/bridge.spec.ts` | `bridge_test.go` (13 cases: capabilities, image advertising, version/authenticate, create+answer, canonical cwd, close isolation, cancel-during-close resume, resume-without-replay, active/wrong-workspace resume, unknown resume, list pagination and cursor validation, absolute cwd, model discovery/selection, unknown model choice, empty/unadvertised image prompts, resource links) |
| `tests/approval.spec.ts` | `approval_test.go` (all 5 cases over the real approval service) |
| `tests/multi-session.spec.ts` | `multi_session_test.go` (all 4 cases) |
| `tests/updates.spec.ts` | `updates_test.go` (all 3 cases) |
| `tests/model-control.spec.ts` | `model_control_test.go` (absent route/value types, synthesized route, reasoning descriptions, unadvertised effort) |
| `tests/dispose.spec.ts` | `dispose_test.go` (running-prompt disposal, ACP-only reload, idempotent session-less disposal) |
| `tests/edges.spec.ts` | not ported (see 未移植) |

## Exported surface

`Plugin` (row), `Config`/`ConfigSchema`/`Hooks`, `ProtocolVersion`, `AgentName`/`AgentVersion`,
method-name constants, `AcpSession` (`CreateAcpSession`, `ResumeAcpSession`,
`ConfigOptions`/`SetConfig`/`Prompt`/`Cancel`/`OnSessionEvent`/`OnInboxClaimed`/`OnAgentError`/
`OnAgentStatus`/`DrainUpdates`/`TopologyChanged`/`Close`), `AcpModelControl`,
`AdmitACPPrompt`, `AssistantBlockToACP`, `AssistantUpdates`, `ToolCallUpdate`, `ToolResultUpdate`,
`MountACPMCPServers`, `TurnEndToStopReason`, `AcpContentError`, `AcpMcpConfigError`,
`AcpModelConfigError`.

## Deviations

1. **`@agentclientprotocol/sdk` → the local JSON-RPC transport.** DSH builds the connection with
   the ACP SDK's `agent()`/`ndJsonStream`, which validates every frame with zod and maps `RequestError`
   to wire codes. Go speaks the same newline-delimited JSON-RPC through `packages/sdk/protocol`'s
   transport, checks only the fields the bridge consumes (`cwd`, `mcpServers`, `configId`, prompt
   blocks, cursor shape), and keeps ACP's codes (`-32602` invalid params, `-32603` internal). Unknown
   ACP methods answer invalid params instead of the SDK's `-32601` method-not-found.
2. **`sessions` service.** DSH injects `sessions` and flushes through `ctx.sessions.flush`. Go's
   `SessionStore.Flush` needs the session and `sessionPersistence` owns the durable write, so the row
   injects `sessionPersistence` and flushes there; `sessions` is read from the store when needed.
3. **Session adoption (`session/resume`) checks the persistence snapshot** rather than
   `persistence.stat(...)` returning `undefined`-style absence: a missing Session and a subagent
   Session are both rejected with DSH's texts.
4. **`prompt` admission is synchronous.** DSH's admission and settlement phases are promises raced
   against cancellation; Go runs admission inline (it is already bounded by content work) and settles
   in a goroutine with the same conditions (cancellation, output error, agent error, turn reason).
   The prompt request itself may be cancelled only through `session/cancel` or `session/prompt`'s
   request lifetime, which the Go transport exposes as the request context.
5. **Question of "already announced" images.** `supportsAcpImagePrompts` uses
   `attachment.ImageLimits().MediaTypes` and `llm.ResolveModelInfo`, like DSH.
6. **Permission requests** call `session/request_permission` with DSH's exact options
   (`allow-once`, `reject-once`); an unknown outcome is treated as `rejected` because DSH only grants
   on `allow-once`.
7. **`llm/adapters-updated`** is subscribed as an emit event; DSH's `topologyChanged` promise chain is
   the same ordered `config_option_update` notification.
8. **Config `stream` override** is a Go `Hooks` field instead of a config member, so the published
   schema stays exactly DSH's three fields.

9. **Request-lifetime cancellation needs the in-process signal.** `session/prompt`'s
   `requestSignal` is wired by `AcpSession.Prompt`; over the wire the Go transport does not
   implement JSON-RPC `$/cancelRequest`, so a client that abandons the request leaves the turn
   running. ACP's own `session/cancel` notification is the supported wire path (all bridge specs
   use it). `turns_test.go` exercises the request-signal path through the exported session API.
10. **Disposal order settles a running prompt as `end_turn`.** The ACP-owned Agent is created under
    the bridge context, so disposing the ACP fiber disposes the Agent through the context cascade
    before the connection cleanup runs; an in-flight prompt therefore settles from the aborted
    turn's own `turn/end` rather than `cancelled`. `session/close` (the DSH-documented path for a
    client) reports `cancelled` exactly. `dispose_test.go` asserts the DSH requirement through
    `session/close` and only asserts agent teardown for fiber disposal.
11. **Cancellation is scoped to the admitted prompt.** DSH's cancellation belongs to its in-flight
    record; Go passes the exact `inflightPrompt` into `cancelPromptOf`, so a request signal that
    fires after a prompt settled can never cancel the next prompt (found while porting
    `turns.spec.ts`).

## True defects found while porting

- An already-aborted `session/prompt` request still admitted its content: `context.AfterFunc` fires
  asynchronously, so the cancellation could land after the message was queued. `Prompt` now checks
  the request signal synchronously before admission (found while porting
  `turns.spec.ts`). Related: cancellation is scoped to the exact prompt (`cancelPromptOf`).
- `packages/sdk/protocol` dispatched request handlers inline in the reader loop, so a long
  `session/prompt` blocked the transport: `session/cancel`, client permission answers, and
  `session/update` acks could not be read (deadlock, reproduced by the turns specs). The reader now
  starts each handler in its own goroutine, in arrival order, exactly like DSH's
  `void this.handleLine(line)`, with panic containment mapping to `-32603`.

## 未移植

无（余下的注入式断言与"SDK 声明但 DSH 未注册"的方法见下两节：前者是测试机制差异，
后者按产品决定不做——DSH 的 bridge 也没有这些处理函数）。

本轮补齐（`injected_failures_test.go`，每条注释注明用例名）：
`edges.spec.ts` 的 `contains output conversion failure outside an ACP prompt` 的
`vi.spyOn(ctx.logger, 'warn')` 半边（Go 用内核 logger 的 exporter 断言
`acp: assistant output conversion failed: …`）、`turns.spec.ts` 的
`rejects a turn-start failure before the prompt is claimed`（Go 用 `Session.AddAppendVeto`
拒绝一次 `turn/start` 发布，等价 DSH 的 `vi.spyOn(session, 'append')`）、`bridge.spec.ts` 的
`reports durable image write failures as internal prompt failures`（`fakeAttachmentStore.failNextSave`
= `vi.spyOn(attachments, 'saveImages').mockRejectedValueOnce`，并断言同一 Session 随后可继续用）。

## 剩余断言式用例（测试机制差异，行为在模块边界已覆盖）

- `turns.spec.ts` 的 `rejects a later turn/start|turn/end append failure after an earlier completed turn`：
  需要一个可替换的 `ctx.subagents.waitForTreeWork` 联合点来在父轮结束后触发子轮；Go 的
  `ctx.subagents` 是具体 `*subagent.Runtime`（与 `bundle/headless` 的同一形状差异）。被钉住的行为
  （拒绝的 turn 事件让 prompt 失败且不重复跑模型）已由 `TestRejectsATurnStartFailureBeforeThePromptIsClaimed`
  覆盖。
- `bridge.spec.ts` 里其余注在具体服务上的用例（`sessionPersistence.stat`/`list` 拒绝、
  `agents.resume`/`create` 拒绝、`llm.resolveCallConfig`/`listModels`/`resolveModelInfo` 拒绝、
  `sessions.flush` 挂起、`agent.whenIdle` 拒绝）：Go 侧这些服务都是类型化的具体实现，
  拒绝要靠模块内 seam；同一失败形状（`session/not-found`、`session/agent-busy`、`internal` 断言）
  已由 `bridge_test.go`、`edges_test.go`、`model_control_test.go`、`dispose_test.go` 覆盖。
- `dispose.spec.ts` 的 `create` spy 两例（在创建中途处置）：同样需要替换 `agents.create`。

## Ported on 2026-12-03 (`edges_test.go`)

All five `edges.spec.ts` cases: committed reasoning/tool-lifecycle/usage ordering, events from agents
the bridge does not own, a bridge-owned Session driven by another in-process producer (another
`followup`), contained output-conversion failure, and a client that rejects update notifications.
The harness now advertises DSH's 1024-token context window and mounts `token-meter`, so
`usage_update` is produced exactly as in the spec.

## True defects found while porting (2026-12-03)

- **Contained-delivery failures were silent.** DSH logs `acp: assistant output conversion failed: …`,
  `acp: tool-call update delivery failed: …`, `acp: tool-result update delivery failed: …` and
  `acp: config-option update failed: …` (`errorChain` text) and records the assistant failure in the
  in-flight `outputError`; the Go port discarded the delivery error without logging and recorded
  `outputError` only for the conversion step. Both now match DSH (`session.go`'s `warn`/`warnFailure`).
- **Harness adapter metadata was dropped.** `scriptedAdapter`'s prepared call fell through to the
  embedded `MockAdapter`, so the context window and reasoning metadata DSH's `harness.ts` advertises
  never reached the prepared call (no `usage_update`, no effort route). The adapter now resolves
  through itself.

## 按产品决定不做

- `session/load`（DSH 自己也没有实现）、`session/set_mode` 家族、`session/delete`、`session/fork`、
  `providers/*`、`nes/*`、`logout`、`mcp/message`：ACP SDK 侧声明了，DSH 的 bridge 不注册处理函数，
  Go 同样不注册。
- dispose 失败的聚合：DSH 的 `dispose` 只在日志里体现，Go 的纤维处置已经把错误返回给调用方。

## True defect found on 2026-12-04 (with the injected-failure补测)

**Contained delivery failures were silent again.** `warn`/`warnFailure` existed but had no call
sites, so a contained `assistant/message` conversion failure, a `tool/call`/`tool/result` update
failure and a `config_option_update` failure were dropped without the `acp: …` warning DSH logs
(`src/session.ts:205/211/341/349/361`). The three event branches and `TopologyChanged` now log
DSH's text through `errorChain` (`llm.ErrorChain`), and
`TestEdgesWarnsWhenAnOutputConversionFailsOutsideAPrompt` pins it.
