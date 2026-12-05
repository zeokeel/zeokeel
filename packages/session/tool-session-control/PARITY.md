status: done

# PARITY — packages/session/tool-session-control

DSH: `packages/session/tool-session-control`
(`@deepseek-ai/dsh-tool-session-control` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tool-session-control` → `&Plugin{}` (name
`tool-session-control`, inject `tools`, `sessionController`,
`workspaceRegistry`). Registers `session_send_message`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `tests/tool-session-control.spec.ts` | `tool_session_control_test.go` (all 10 cases over the spec's fakes), `loop_test.go` (the two delivery cases over the REAL AgentLoop: `target.whenIdle()` and a real `agent/inbox/inserted` edge) |
| `locale/*`, `README*` | not ported (docs) |

## 已移植的行为

- Delivery to an ordinary Session in another directory: the controller's
  `resolveAgent` is consulted once, the message is steered to the resolved
  Agent with `agent-message` / `relay` / `senderSessionId` attribution and the
  `Session <id> sent a message: ` prefix, and the canonical result is
  `{"message_id": …}` rendered as JSON text. The caller's own Session receives
  nothing.
- Argument and identity rejections before activation: a blank message
  (`ToolArgsError` / `INVALID_ARGS`), a call without a calling Agent
  (`ToolContextUnavailableError` / `TOOL_CONTEXT_UNAVAILABLE`), and messaging
  itself (`SESSION_MESSAGE_SELF`).
- Archived targets are rejected before activation and again after the
  activation wait (`SESSION_MESSAGE_ARCHIVED`); the second check is what keeps
  an archive that lands mid-activation from being delivered.
- Controller failures: `session/agent-busy` becomes
  `SESSION_MESSAGE_SUBAGENT_OWNED` with the DSH message; every other coded
  failure keeps its name and code.
- Cancellation: the wait on `resolveAgent` stops at the caller's cancellation
  (`AbortError` / `ABORTED`) and nothing is delivered afterwards; a
  cancellation that lands after the inbox accepted the message keeps the
  delivery and reports the abort (no canonical value).
- An inbox write failure surfaces as the failure's own message.
- The presentation view, the parameter schema/required list, and unload.

## 偏离

1. **Service seams are resolved by name and asserted to interfaces**
   (`SessionController`, `WorkspaceRegistry`). The DSH spec substitutes fakes
   with `ctx.provide`; the kernel's typed service store cannot be overwritten
   by a different concrete type, so the package's `Activate` looks the two
   services up by their DSH names and the suite drives the same tool through
   `apply()` with fakes (the plugin's own wiring is covered by a separate
   "stays inactive without both services" test).
2. **A controller failure keeps its code through a HarnessError wrapper**
   (`dsherror.Named("RemoteError", message, code, cause)`): DSH rethrows the
   `RemoteError` and the registry reads `.code`, while Go's
   `protocol.RemoteError` exposes `Code` as a field with no `ErrorCode()`
   method, so the tool-result contract needs the wrapper. Recorded name/code
   and the cause chain are identical.
3. **`untilAborted` runs the resolution on a goroutine** and returns the
   caller's cancellation cause; the underlying resolution keeps its owner
   exactly as DSH's un-cancelled promise does. A late resolution is dropped.
4. The test Agent's `Steer` appends the loop's `user/message` event with the
   `append` surface intent, so the delivered message is asserted through the
   Session log the way the real loop records it.

## 未移植

无。DSH spec 的 `target.whenIdle()` / `agent/inbox/inserted` 编排已由
`loop_test.go` 用真实 `agentLoop`（`agent-loop-testkit`）补齐：投递后被投递
Agent 的真实 turn 领取消息，模型请求里能看到中转文本；取消在
`agent/inbox/inserted` 监听器里同步落地时仍保留投递并报告 `ABORTED`。

## 未移植（非宿主行为）

- `locale/*`, `README*`, TypeScript-only assertions and branded types.