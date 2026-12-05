status: done

# PARITY — packages/client/ui-session-status (Host half)

DSH: `packages/client/ui-session-status` (`@deepseek-ai/dsh-client-ui-session-status` v0.2.3-alpha.3).
Only the Host half is ported; `src/client/**` ships as the embedded DSH build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (`SessionStatusService`) | `index.go` |
| `src/feed.ts` (`SessionReadFollower`) | `feed.go` |
| `src/types.ts`, `src/spec.ts` | `types.go` |
| `@deepseek-ai/dsh-session` / `-session-persistence` types | `seams.go` (typed bindings: `core/session` `Key`/`Get`, `sessionpersistence.Key`/`Stat`, `session/event` via `session.OnEvent`) |
| `tests/status.host.spec.ts` | `index_test.go` (real `sessions` store, fake `sessionPersistence`/`remoteAccess`, real `Append` feed; every spec case incl. the `service`/`Host` teardown pair, plus Remote through the Gateway) |
| — | `interop_test.go` (Go-only: `sessionStatus/follow` over the real gateway/services, byte-compared with `testdata/dsh/boot-empty-home.ndjson` record 30) |

## Go API

Loader row `@deepseek-ai/dsh-client-ui-session-status`; inject `remoteAccess`, `sessions`,
`sessionPersistence`, `typert` (as DSH); service `sessionStatus` (`Key`, `*SessionStatusService`:
`Mark(signal, sessionId, action)`, `Follow(*gateway.Invocation, yield)`); Remote `sessionStatus/mark`
(`sessionId`, `action`; strict union codec → `gateway/input-invalid`) and `sessionStatus/follow`
(stream). Error codes `session-status/not-found` (`{sessionId}`), `session-status/unavailable` (`{}`),
DSH texts.

## Deviations

1. `remoteAccess.allows`/`follow` use the remote-access port's `Allows(inv, resource)` and
   `Follow(inv, yield)` when the service has them; otherwise `allows` falls back to
   `gateway.RemoteAccess.Decide` (owner/outside a call: allowed) and no access change ends a stream.
2. Turn numbers are `float64` (JS numbers). Records keep insertion order like DSH's `Map`.
3. `String(cause)` in the unavailable message is rendered `Error: <message>`.
4. `session/event` payloads are read through `session.SessionEvent` (`Type`, `Data` as
   `sessionformat.Value` with `AsObject`/`AsNumber`/`AsString`), DSH's `event.type`/`event.data.turn`/
   `event.data.reason.kind`.

## 未移植（非宿主行为）

- `src/client/**` 与 `*.client.spec.ts(x)`（浏览器半边：状态徽标、acknowledge 控制器、视图）由已发布的
  DSH 前端产物提供，按 CONVENTIONS §3 不移植。