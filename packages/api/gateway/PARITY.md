status: done

# PARITY — packages/api/gateway

DSH: `packages/api/gateway` (`@deepseek-ai/dsh-api-gateway` v0.2.3-alpha.3), Host half.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service, dispatch, remote events), `invocation.go` (GatewayInvocation, UplinkDecoder, cancellableStream), `encode.go` (encodeRpcResult) |
| `src/access.ts` | `access.go` |
| `src/types.ts` | `types.go` |
| `src/remote-error-codes.ts` | `remote_error_codes.go` |
| `src/stream-protocol.ts` | `stream_protocol.go` |
| `src/stream-server.ts` | `stream_server.go` |
| `@deepseek-ai/dsh-typert-protocol` `remote-error.ts` (aliases of `packages/typert/protocol`) | `remote_error.go` |
| Typert `@Remote`/`@RemoteScope` (Go builders over `packages/typert/registry`) | `remote.go` |
| `tests/stream-protocol.host.spec.ts`, `tests/remote-event-protocol.host.spec.ts` | `stream_protocol_test.go` |
| `tests/gateway.host.spec.ts`, `tests/gateway-access.host.spec.ts`, `tests/strict-source.host.spec.ts` | `gateway_test.go` (selected cases) |
| `tests/stream-server.host.spec.ts`, `tests/gateway-stream.host.spec.ts`, `tests/echo-stream.host.spec.ts` | `stream_server_test.go` (selected cases), `readiness_test.go` (`appReady` gating cases) |
| `tests/peer.ts`, `tests/operator-connect-fixture.ts` | `harness_test.go` |

## 未移植

（无。`appReady` 就绪门控已移植，见下。）

## 未移植（非宿主行为）

- `src/client/**` 与所有 `*.client.spec.ts`（浏览器半边，前端用 DSH 的发布产物）。
- `tests/operator-connect.host.spec.ts`、`tests/authentication-provider.host.spec.ts`：依赖
  operator-connect（不在对标版本 0.2.3-alpha.3 的包清单里）与 DSH 的 TS loader——属测试机制。
- `tsdown.config.ts`（构建脚本）。

转发事件的端到端路径在 `packages/api/remotes/e2e_test.go`。

## Application readiness (ported)

DSH registers the `REMOTE_STREAM_MUX_PATH` upgrade route only once the launcher's `appReady` commits
(`listen()` runs from `ready.onReady`), so no stream may enter while the launcher is still activating
and auditing controllers; without an `appReady` service the route registers immediately. The Go code
reads `cmdline.AppReadyKey` on the `connection`+`webServer` context and mirrors that shape: the mux is
created inside `listen()`, the readiness `effect` cancels the subscription and sets a withdrawn flag on
dispose (a launcher commit may still hold the listener), and a later `listen()` failure (fiber already
inactive) is logged rather than thrown. An upgrade that arrives while the gate is closed finds no route
and `WebServer` destroys the socket (DSH does the same), so the client cannot open a stream.
Tests: `readiness_test.go` (`TestMuxAcceptsStreamsOnlyAfterApplicationReadiness` — gate closed, slow
boot, commit, then a real stream; `TestMuxWithdrawsPendingStartupSubscriptionOnUnload`).

## Registration API (replaces Typert)

Typert decorators and the build-time strict descriptor generator are not ported; `ctx.typert` is
`packages/typert/registry` (`registry.Of(ctx)`, per kernel root). A feature package registers Remote
methods with `Register(ctx, methods...)`, which projects each `Method` onto a
`protocol.InvocationDescriptor` (`Handler` = the `*Method`, id `<plugin>#<endpoint>`, Go decoders as
strict codecs with `go:` type symbols, undeclared type symbols `unknown`) in `typert.local`, so DSH's
descriptor validation and messages apply (`typert: local endpoint "x/y" is already registered`); unloading `ctx`
withdraws them and the endpoint then fails `gateway/definition-unavailable` (DSH `hasSeen`).
`Unary[A,R]` / `Stream[A,T]` build a `Method` from a typed handler; `A` is a struct whose
`remote:"name[,lookup[=key]][,optional][,wire=w]"` fields are the ordered parameters. A lookup
parameter's wire field comes from `DeclareLookup` (e.g. `agent` → `agentId`, `session` →
`sessionId`); `WithScope(key)` is `@RemoteScope` (wire from `DeclareContext`, receiver Context from
`RegisterContext`); `RegisterLookup`/`RegisterResource` are `ctx.typert.lookups`/`resources`;
`WithResources` is the marker's `resources` readers; `WithUplink[U]` the uplink codec. JSON
parameters decode with `encoding/json` into the field type (the strict codec): a type mismatch is
`gateway/input-invalid`. There is no SRC (signature-reflection) fallback, so `gateway/ambiguous-endpoint`
and `gateway/binding-invalid` are never produced.

## Deviations

1. **Unknown unary endpoints.** As in DSH, an endpoint no live or withdrawn method claims is not
   intercepted: Connection answers HTTP 404 `not found` (DSH Client folds it into
   `gateway/internal`). Over the mux, and through `Invoke`/`Stream`, it is
   `gateway/invocation-unavailable` `typert gateway: <ep>: no active Remote method exports this endpoint`.
2. **Remote access.** The access policy is the `remoteAccess` service of `packages/api/remote-access`
   (the port of DSH's `@deepseek-ai/dsh-api-remote-access`): the Gateway resolves it through
   `RemoteAccessKey` (name `remoteAccess`) and treats it as optional — when absent, every non-owner
   call and broadcast is denied with reason `no-allow` (DSH's decision without policies). A panicking
   policy is `policy-failed`.
3. **`ctx.invocation` is the call's `*Invocation` parameter.** DSH derives a call Context that
   shadows the root's `invocation` accessor with the call's `RemoteInvocation`, and Cordis binds it as
   the service's `this.ctx`. Go passes the same facts as `*gateway.Invocation`
   (`Request{Namespace,Method,Args}`, `Service`, `Peer`, `Signal`, `UplinkWindow()`, single-shot
   `Uplink()`), whose `Ctx` field is that receiver Context. Field and lifetime semantics are equal;
   the difference is that a non-handler method cannot ask "the current call" implicitly, so such
   helpers take the invocation as a parameter (`RemoteAccessService.Allows(inv, …)` — DSH's
   `remoteAccess.allows()` reads `this.ctx.invocation` instead). Every DSH reader of the invocation
   was ported that way, and the `nil` parameter is DSH's `undefined` branch. Full comparison:
   `packages/typert/protocol/PARITY.md` → 「`ctx.invocation` ↔ 调用期 `*gateway.Invocation`」.
4. **Signals.** `AbortSignal` is `context.Context` with `context.Cause` as the reason. Closing a
   stream (DSH `iterator.return()`) also cancels the method's `Invocation.Signal` with a "stream was
   closed" cause, because a Go handler blocked outside `yield` has no other way to learn it.
5. **Streams.** A stream handler runs on its own goroutine; `yield` hands one item over an unbuffered
   channel, so the method blocks until the carrier pulls (backpressure as with an async iterator).
6. **Binary results.** `Bytes` marks binary values; `encode.go` replaces each with `null` and emits
   an attachment at its JSON path (DSH `Uint8Array` extraction). Object key order is the Go JSON
   encoding order (struct field order, sorted map keys).
7. **Mux carrier.** `coder/websocket` replaces `ws`: compression is `permessage-deflate` with
   context takeover and a 1024-byte threshold; read limit 100 MiB (`ws` default); heartbeat pings
   every `websocketHeartbeatIntervalMs` and terminates after 2 missed pongs, counting any received
   frame or pong as activity (a slow write is not counted). WebServer closes an upgraded socket when
   its handler returns, so each connection is served on its upgrade handler goroutine.
8. **Argument order.** `unexpected` field lists keep wire order for HTTP/mux payloads; direct
   `Invoke` callers without a payload get them sorted.
9. **Event forwarding.** `TypertRemoteEventSource` returns a channel instead of an `AsyncIterable`;
   a waterfall Agent Context release is a kernel effect on the Agent's `cordis.Context`.
10. Resource reader kinds are iterated in sorted key order (DSH: object insertion order).
11. **Lossless-JSON checks** come from `packages/typert/protocol` (`IsRemoteJSONRaw` for wire bytes,
    as DSH imports `isRemoteJsonValue` from `@deepseek-ai/dsh-typert-protocol`);
    `IsRemoteJSONGoValue` only adds the Go-value marshal step before that check.
12. **Close ordering on the mux (`run`).** The generation closes under the
    connection mutex in one step (`open=false` plus the active-stream snapshot),
    then the socket is closed, the writer cancelled, and every frame still queued
    is failed before the streams are awaited. This is the Go answer to a real
    deadlock: because the writer can leave through `ctx.Done` with a terminal
    frame still queued, a producer waiting on that frame's result never settled
    and `run` never finished, so the gateway's WaitGroup blocked dispose and app
    exit forever (DSH is safe here only because `ws.send` always fires its
    callback). Covered by `TestMuxDisconnectInsideSendWindowSettlesTheProducer`
    (deterministic interleaving through the test-only `sendWindowHook`, empty in
    production) and `TestMuxDisconnectSettlesEveryProducer` (repeat disconnect
    stress).
13. **WebSocket Origin is not re-validated at upgrade**, matching DSH: Connection's
    admission already applied (Host/Origin trust, loopback + per-launch token),
    and DSH's `stream-server.ts` performs no Origin check either. The residual
    risk — another service on the same host can open a cross-origin socket and
    the browser sends `SameSite=Strict` cookies because `SameSite` ignores the
    port — is DSH's accepted risk, recorded here rather than silently fixed
    (decision D1: deviate only where Go cannot express DSH, or where a product
    decision says so). Revisit if a future DSH release adds the check.

## Go-only: the static descriptor table (`static.go`)

DSH's `./typert` artifacts are *values*: `typert-loader` registers a package's
generated `InvocationDescriptor`s into `ctx.typert.local` when its Loader entry
mounts, so an endpoint is a known name even while its Service is still pending
(`gateway/service-unavailable` at the receiver step, `src/index.ts`). Go has no
such artifact, so `Declare(pkg, methods...)` publishes each package's surface at
package load (see `static.go`) and the Gateway resolves a descriptor as
"live registry first, declared surface second" (`remoteTable.method`).

Receivers stay dynamic: `Bound`/`BoundStream` and `Receiver`/`MustReceiver`
resolve the owning service from the invocation's Context at call time, which is
exactly DSH's `receiverContext.get(descriptor.service)`. Registering the same
methods with `Register` from `Activate` is unchanged, so activation still
withdraws the endpoint and every live call keeps its pre-existing path.

A declared surface is claimed only when this root mounted the package's row:
`TypertGatewayService.method` asks the optional `loader` service (a plain
`cordis.Get`, not an inject) whether some entry names the declaring package and
has a fiber. That is DSH's "the descriptor enters `typert.local` with the module
graph": a row that is still Pending counts (its fiber exists), a package with no
row — a browser-only package, say — stays unclaimed and the transport answers
its plain `not found`, exactly as DSH answers 404 for a namespace whose package
is not in the Host graph. A composition without a Loader has no rows, so a
declared-but-not-live endpoint is unclaimed there too.

Two consequences worth knowing:

- A declared handler that runs after its service was unloaded would resolve a
  missing receiver; `Receiver` reports that as `gateway/service-unavailable`
  instead of panicking, so the answered envelope stays a Remote failure.
- The row check is per request, so a row mounted after the Gateway activated
  still claims its endpoints from the moment it mounts.
