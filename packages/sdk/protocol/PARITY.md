status: done

# PARITY — packages/sdk/protocol

DSH: `packages/sdk/protocol` (`@deepseek-ai/dsh-sdk-protocol` v0.2.3-alpha.3). Library package:
no Loader row, no config schema. This is the wire contract both SDK ends speak, so every field
name, method name, and error string is copied verbatim.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (package doc + `PackageName`; the re-export list has no Go equivalent) |
| `src/types.ts` | `types.go` |
| `src/transport.ts` | `transport.go` |
| `tests/transport.spec.ts` | `transport_test.go` (all 19 cases — DSH `transport.spec.ts` 的 19 个 `it`，逐条对应) |
| — | `types_test.go` (wire-shape assertions; DSH has no spec for `types.ts`) |

## Exported surface

- `LineTransport` (`jsonrpc`/`id`/`method`/`params` frames, `-32601`, `-32603`), `Peer`,
  `RequestHandler`, `NotificationHandler`, `ResponseError`, `AbortCause`.
- Sentinel errors `ErrTransportClosed`, `ErrInputClosed`, `ErrMalformedResponseMessage`;
  helpers `MethodNotFoundError`, `UnknownMethodError`, `NewInitializeResult`.
- Wire types: `InitializeParams/Result`, `SdkUserQuestionRequest`, `SdkUserQuestionResult`,
  `SdkUserQuestionCancelled`, `SessionPromptParams/Result`, `SdkEncodedImageBlock`,
  `SdkPromptContentBlock`, `SessionQueryParams/Result`, `SessionResumeParams`, `SessionWaitParams`,
  `SessionWorkingDirectoryParams/SetParams/Result`, `SessionEventNotification`,
  `SessionStatusNotification`, `SubagentStartedNotification`, `SubagentFinishedNotification`,
  `SessionQueryCompletedNotification`, `ApprovalRequestParams/Result`, `SdkRunStatus`.
- Method name constants plus `RequestMethods` / `NotificationMethods` / `HostRequestMethods` /
  `ClientRequestMethods` tables in DSH's declaration order (DSH's `HarnessSdk*RequestMap` types are
  compile-time maps; Go spells them as tables of names over the typed structs).

## References to other DSH types

`ContentBlock`/`ReasoningEffortId` → `packages/llm/llm`; `CommandExecution` →
`packages/interaction/commands`; `SessionEvent`/`SessionId` → `packages/core/session`;
`SubagentStopReason` → `packages/subagent/subagent`; `AskUserQuestionItem`/`Answer` →
`packages/interaction/user-questions`. The JSON shapes are those packages' DSH-order marshals, so no
shape is re-declared here.

## True defects found while porting

- Request handlers ran inline in the reader loop, so one long-lived request (an ACP or SDK
  `session/prompt`) blocked the transport: concurrent notifications (`session/cancel`), responses to
  server-initiated requests (a client's user-question or approval answer), and even further requests
  could never be read. DSH's `drainLines` runs `void this.handleLine(line)`, i.e. every handler is a
  promise the reader never awaits. The reader now starts each handler in its own goroutine, in
  arrival order, and contains panics as `-32603`.

## Deviations

1. **Node streams → `io.Reader`/`io.Writer`.** `Start()` launches one reader goroutine; notifications
   are dispatched in frame order on it, requests are answered from it (DSH's `void
   this.handleLine(line)` also runs request handlers outside the notification order). A blocked
   `Read` cannot be interrupted, so `Close()` marks the transport closed and rejects pending/future
   requests but leaves the reader goroutine parked until the stream ends; DSH's `off('data')` detaches
   immediately. Listeners still never close the caller's streams.
2. **`AbortSignal` → `context.Context`.** Cancelling removes the pending entry and rejects with
   `context.Cause(ctx)`. A non-`Error` abort reason has no Go analogue, so `AbortCause("…")` carries
   DSH's exact text `JSON-RPC request aborted: …`; a cancel without a cause rejects with
   `context.Canceled`.
3. **`flush()` barrier.** `io.Writer` has no write callback, so `Flush()` serializes against the write
   lock and then calls `Flush() error` when the output implements it (e.g. `*bufio.Writer`); with a
   plain writer there is nothing to wait for. The empty-byte barrier is not written to the stream.
4. **`StringDecoder`.** Go reads runes, not bytes, so the multibyte UTF-8 split the spec protects
   against cannot corrupt a frame; a final line without `\n` is dropped exactly like DSH's
   `drainLines()` (also covered by a test).
5. **`params` normalization** is preserved: absent/array/scalar params become `{}` for both handlers,
   and `notify(method)` omits the `params` member (`notificationFrame.MarshalJSON`).
6. **Response `result`.** DSH writes `result: undefined` as an absent member for a handler that
   returns `undefined`; Go writes `{}` because a JSON-RPC response needs a result member and the
   server's handlers never legitimately return undefined.
7. **Test double.** Node's `PassThrough` buffers writes; the tests use an equivalent in-memory
   buffered pipe (`memPipe`) instead of `io.Pipe`, whose unbuffered writes would block the
   no-reader cases the spec exercises.

## 未移植（非宿主行为）

- `src/index.ts`'s `export type` re-export list (Go exports the types directly).
- DSH's TypeScript-branded ids (`SessionId`, `CommandExecution['commandId']`) — the Go types carry the
  same wire strings.