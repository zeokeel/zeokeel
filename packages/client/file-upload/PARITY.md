status: done

# PARITY — packages/client/file-upload

DSH: `packages/client/file-upload` (`@deepseek-ai/dsh-client-file-upload` v0.2.3-alpha.3), Host half. Row registered; provides `fileUploads`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`FileUploads`, Remote `fileUploads/upload`, receipts, `session/event` and `session/disposed` listeners) |
| `src/http-route.ts` | `http_route.go` (`POST /api/session/uploadFileBinary`, streaming) |
| `src/protocol.ts` | `protocol.go` |
| `src/types.ts` | `types.go` (Host types) |
| `tests/*.host.spec.ts` | `e2e_test.go` (real webserver, connection, auth, typert, gateway, sessions, agents registry with stub Agents and commands; all five `file-upload-http.host.spec.ts` cases — one authenticated streaming POST, wrong method/media type/missing Session id, stored bytes + staged receipt, prompt image by media type, business failure with an absent name kept out of the service request — plus the command resolver ownership and `TestRawRouteFailureBranches`) |

## 未移植（非宿主行为）

- `src/client/**` 与 `tests/file-upload.client.spec.ts`（浏览器半边：拖放、上传进度、客户端
  编码）由已发布的 DSH 前端产物提供，按 CONVENTIONS §3 不移植。

## Deviations

- `Agent`, `agents` and the `agent` lookup are the real `packages/core/agent` types (`coreagent.Agent`, `coreagent.Key`, canonical `AgentLookup` declared there). Session events arrive through `session.OnEvent`/`session.OnDisposed`. A `user/message` retires receipts by decoding its `source.kind`/`source.rpcId` from the event JSON, because `llm.MessageSource` does not model `rpcId`.
- `commands` is the ported `packages/interaction/commands` (`commands.Key`); Inject is DSH's `['agents','attachments','commands','connection']`. The command file receipt resolver is registered at activation and its disposer is owned by a labelled effect (`RegisterFileReceiptResolver` returns an error instead of throwing on a second resolver; activation fails with it). The resolver returns `(attachment.FileAttachmentRef, bool)`.
- `WeakMap<Session>` becomes a map keyed by the session identity, cleared on `session/disposed`.
- `PromptFileBinding` uses `Commit()`/`Dispose()` instead of `Symbol.dispose`.
- The route's `gateway/internal` fallback (a non-Remote error from the service) is kept but is
  unreachable through the real composition: `attachment-local` classifies storage failures as
  `session/attachment-invalid` / `ATTACHMENT_WRITE_FAILED`, which `TestRawRouteFailureBranches`
  asserts. DSH's spec reaches the internal branch only through its fixture service.
