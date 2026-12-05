status: done

# PARITY — packages/client/connection

DSH: `packages/client/connection` (`@deepseek-ai/dsh-client-connection` v0.2.3-alpha.3), Host half.

| DSH file | Go file |
| --- | --- |
| `src/api-path.ts` | `api_path.go` |
| `src/api-request-trust.ts` | `api_request_trust.go` (+ `whatwg_url.go`) |
| `src/authentication.ts` | `authentication.go` |
| `src/connect-protocol.ts` | `connect_protocol.go` |
| `src/http-bridge.ts` | `http_bridge.go` |
| `src/index.ts` (Host entry) | `index.go`, `package.go` (`AssertImageBodyCapacity` = DSH `assertImageBodyCapacity`) |
| `src/loopback-hostname.ts` | `loopback_hostname.go` |
| `src/peer.ts` | `peer.go` |
| `src/recovery-config.ts` | `recovery_config.go` |
| `src/rpc-host.ts` | `rpc_host.go` |
| `src/rpc-schema.ts` | `rpc_schema.go` |
| `src/rpc.ts` (Host-relevant half) | `rpc.go`, `json_value.go` |
| `src/types.ts` | `types.go` |
| `tests/api-request-trust.host.spec.ts` | `api_request_trust_test.go` |
| `tests/authentication.host.spec.ts` | `authentication_test.go` |
| `tests/binary-rpc.host.spec.ts` | `binary_rpc_test.go` (Host framing only) |
| `tests/fetch-routes.host.spec.ts` | `fetch_routes_test.go` |
| `tests/http-bridge.host.spec.ts` | `http_bridge_test.go` |
| `tests/node-half.host.spec.ts` | `node_half_test.go` (see the audit table) |
| `tests/rpc-schema.host.spec.ts` | `rpc_schema_test.go` |
| `tests/web-authorization.host.spec.ts` | `web_authorization_test.go` |
| `tests/loopback-hostname.client.spec.ts` | `loopback_hostname_test.go`（宿主判定函数，浏览器 spec 用它） |
| `tests/recovery-config.client.spec.ts` | `recovery_config_test.go`（宿主侧解析同源） |
| — | `helpers_test.go` (composition fixtures) |

## 结论（1:1 功能面判定）

**done（宿主半边）。** 13 个宿主源文件一一对应且导出面齐全（`HostConnectionHandle` 的每个成员都在，
`ConnectPath`/`APIPath`/`DefaultMaxRequestBodyBytes`/`RequestEnvelopeHeadroomBytes`/`Config`/
`ConnectionRecoveryConfigSchema` 同名同义），`index.ts` 的 `apply` 逐行对齐（含三处
`assertImageBodyCapacity`、`inject(['connection.authentication'])` → `inject(['webServer'])` 的迟到载波
结构），宿主侧行为没有剩余未移植项。剩下的只有浏览器半边（CONVENTIONS §3 不移植）与「已在别的包断言」
的用例，逐条列在下面两张表里。

## 逐条复核：宿主 spec → Go 用例

| DSH 用例（文件） | Go 用例 | 状态 |
| --- | --- | --- |
| api-request-trust：markerless 走 Host 围栏 | `TestTrustMarkerlessRequestsHeldToHostFence` | 已移植 |
| 同上：loopback 各种写法（含端口） | `TestTrustLoopbackSpellings` | 已移植 |
| 同上：监听器自身绑定地址（无端口） | `TestTrustBindAddress` | 已移植 |
| 同上：拒绝 rebound Host | `TestTrustRefusesReboundHost` | 已移植 |
| 同上：Origin 按 Origin scheme 归一（HTTPS 默认端口） | `TestTrustComparesOriginUnderItsScheme` | 已移植 |
| 同上：声明式公网 authority（精确 host:port / 无端口任意端口） | `TestTrustDeclaredPublicAuthority` | 已移植 |
| 同上：WHATWG 归一（大小写、默认端口）匹配 Host/Origin/trusted | `TestTrustWHATWGNormalization` | 已移植 |
| 同上：loopback Host 上的跨源浏览器标记被拒 | `TestTrustRefusesCrossOriginMarkersOnLoopback` | 已移植 |
| 同上：同源（有无 Origin 都行） | `TestTrustAcceptsSameOrigin` | 已移植 |
| 同上：读 Fetch Headers 并保留「浏览器标记缺失」 | 每个用例都走 `http.Header`（偏离 1） | 等价覆盖 |
| 同上：`assertTrustedAuthority` 只收裸 authority | `TestAssertTrustedAuthority` | 已移植 |
| 同上：空白不得把精确端口放宽成任意端口 | `TestTrustWhitespaceNeverBroadensExactPort` | 已移植 |
| 同上：畸形/不受信 authority 被拒 | `TestTrustRefusesMalformedAuthorities` | 已移植 |
| authentication（11 个 `it` + 1 个 `it.each×2` = 12 个用例） | `authentication_test.go` 12 个用例（RPC 通道需要 WebServer、逐请求验证取第一个活 Peer、失败继续/disposer 注销、取消与已销毁 Peer、随插件作用域撤销、被前一个验证器撤销的 provider、request/socket 在验证中结束、owner 卸载后拒绝新活、自身验证中被撤销、无 transport、owner 在验证中被销毁、先撤销依赖的 Connection） | 已移植 |
| web-authorization（3 个） | `TestWebAuthorizationChecksAnonymousSourcesWithoutAuthenticating`、`TestWebAuthorizationAuthenticatesOncePerRequest`、`TestWebAuthorizationWithdrawsWithConnection` | 已移植 |
| binary-rpc：字节/元数据往返、已投影附件、嵌套/可选/根附件路径 | `TestBinaryRPCFramesBytesWhileJSONResultsAndErrorsStayJSON`、`TestBinaryRPCFramesProjectedAndNestedAttachments`（+ `TestBinaryRPCPreservesCompressionThroughBridge`） | 已移植（宿主 framing 一半） |
| binary-rpc：畸形 multipart、附件元数据、rpcId 不匹配、调用方取消后的迟到字节 | — | **浏览器解析器**行为（DSH 用其浏览器 RPC 客户端驱动），非宿主 |
| fetch-routes：5 个（分派/重复注册/非 owner Peer/Peer 主体与生命周期） | `fetch_routes_test.go` 5 个 | 已移植 |
| http-bridge：5 个（声明超限、断连中止、断连后丢弃字节、2.19 GiB 流式、早响应后关流） | `http_bridge_test.go` 6 个 | 已移植 |
| rpc-schema：4 个 | `rpc_schema_test.go` 3 个（transport error 折叠进内部失败、failure 两支、双向 envelope 与无值 success；rpcId 只收字符串由同一 schema 断言） | 已移植 |
| node-half：「connection node half」23 个 | 见下 | 已移植/等价覆盖 |
| node-half：「operator-scoped connect」8 个 | `packages/host/authentication-token`（`TestWebCompositionConnectExchangeIssuesAnAPICookieBehindTheSourceFence` 等）——`/connect` 路由与 operator 语义属 authentication-token，DSH 的 connection 也不注册它（`CONNECT_PATH` 只导出） | 已在别包覆盖 |
| node-half：「over a real HTTP server」1 个（每个方法在每种受信 authority 上都要鉴权） | `TestNodeHalfRequiresSessionForEveryMethodOnEveryTrustedAuthority`（Go 的所有 node-half 用例本来就跑在真实 HTTP 上） | 等价覆盖 |

### node-half 明细（2026-12-03 复核，三处由「跳过」改为已覆盖）

| DSH 用例 | Go 用例 | 状态 |
| --- | --- | --- |
| reports provider failures on custom RPC routes… | `TestNodeHalfReportsProviderFailuresOnCustomRoutes` | 已移植 |
| dispatches already admitted Peers without checking credentials again | `TestNodeHalfDispatchesAdmittedPeersWithoutCheckingCredentials`（**新增**：交给 `Fetch` 的 Peer 直接进路由、验证 provider 不被咨询；同一路由走网络则 401 且 provider 恰好被问一次） | 已移植 |
| runs request admission after authentication… | `TestNodeHalfRunsRequestAdmissionAfterAuthentication` | 已移植 |
| awaits delegated response transfer… | `TestNodeHalfAwaitsDelegatedResponseTransfer` | 已移植 |
| provides the carrier-neutral service without a Web server | `TestNodeHalfCarrierNeutralServiceWithoutWebServer` | 已移植 |
| accepts the bind address of a web carrier attached after Connection | `TestNodeHalfAcceptsACarrierAttachedAfterConnection`（**新增**：先挂 Connection、后挂 carrier，`/api` 由 `inject` 迟到注册，请求按该 carrier 的绑定地址放行） | 已移植 |
| uses the TLS default port for markerless exact-authority grants | `TestNodeHalfTLSDefaultPortForExactGrants`（对 `IsTrustedAPIRequest` 传 carrier 会传的 `https:`） | 等价覆盖 |
| marks the minted browser cookie Secure from the mounted listener protocol | authentication-token：`TestRejectsHTTPCookieReplayAfterEnablingTLSOnTheSameAuthority`（`; Secure` 断言） | 已在别包覆盖 |
| declares browser recovery timing as a synced field and injects nothing into served pages | `TestNodeHalfDeclaresRecoveryTimingWithoutInjectingIndexRows`（**新增**：解析后的 timing + `CollectIndexInjections` 为 0 行）+ `TestNodeHalfRecoveryTimingIsResolvedFromConfig` | 已移植 |
| rejects invalid recovery timing before acquiring Host resources | `TestNodeHalfRejectsInvalidRecoveryBeforeAcquiringResources` | 已移植 |
| reports allowsRemoteAuthorities from validated trustedHosts only | `TestNodeHalfAllowsRemoteAuthorities` | 已移植 |
| reserves enough default carrier capacity for the 200 MiB image batch | `TestNodeHalfDefaultCarrierCapacity` | 已移植 |
| fails loud when the carrier cap cannot hold the configured image batch | `TestNodeHalfFailsLoudWhenTheCarrierCapCannotHoldTheConfiguredImageBatch` | 已移植 |
| fails the load on a trustedHosts entry that is not a bare authority | `TestNodeHalfFailsLoadOnBadTrustedHost` | 已移植 |
| registers the API and connect HTTP routes and removes them with the fiber | `TestNodeHalfRegistersAPIRouteAndRemovesItWithFiber`（`/connect` 归 authentication-token，见上） | 已移植 |
| refuses an untrusted Host on any /api path before the bridge runs | `TestNodeHalfRefusesUntrustedHostBeforeBridge` | 已移植 |
| requires the same browser session for every method on every trusted authority | `TestNodeHalfRequiresSessionForEveryMethodOnEveryTrustedAuthority` | 已移植 |
| passes loopback and declared-authority requests through to the bridge | `TestNodeHalfPassesLoopbackAndDeclaredAuthorities` | 已移植 |
| shares its configured trust and authentication policy with sibling routes | `TestNodeHalfSharesTrustAndAuthenticationWithSiblings` | 已移植 |
| provides a disposable dedicated RPC channel | `TestNodeHalfDedicatedRPCChannel` | 已移植 |
| dispatches claimed /api endpoints and withdraws the claim | `TestNodeHalfDispatchesClaimedAPIEndpoints` | 已移植 |
| admits every trusted, authenticated request as the owner browser Peer and hands each call that Peer | `TestNodeHalfHandsEachCallItsAdmittedPeer` | 已移植 |
| applies the configured trust fence and JSON envelope checks to generic channels | `TestNodeHalfGenericChannelFenceAndEnvelopeChecks` | 已移植 |

## 未移植（非宿主行为）

- `src/client/**`（浏览器半边：`ClientConnectionRpc`、socket、generations、API helpers——前端用 DSH
  的发布产物），以及测试它的 `*.client.spec.ts`（`api-helpers`、`client-apply`、`connection`、
  `generation`、`socket`，含 `fake-generation.client.ts` / `synced-config.client.ts` 测试夹具）。
- `tests/browser-credentials.ts`（浏览器端凭据夹具）、READMEs、locale 文件、`tsconfig.json`、
  `tsdown.config.ts`、`tests/generated-*`。

## Image-batch carrier cap (ported)

`AssertImageBodyCapacity` is DSH's `assertImageBodyCapacity`: when the `attachments` service is
visible, `maxRequestBodyBytes` must hold `ceil(imageLimits.maxMessageImageBytes * 4 / 3)` plus
`RequestEnvelopeHeadroomBytes` (1 MiB) of envelope headroom, else the load fails with
`client-connection maxRequestBodyBytes (<n>) must be at least <required> for the configured aggregate
image limit`. It runs at the same three places as DSH: on the plugin Context before
`ConnectionAuthentication` is created, on the `webServer` Context before the `/api` route is
registered, and in an `attachments` injection for a store that mounts later (a no-op while the
service is absent). The shipped defaults hold (200 MiB aggregate images need 280668843 bytes, the
300 MiB default cap provides 314572800).
Tests: `node_half_test.go` `TestNodeHalfFailsLoudWhenTheCarrierCapCannotHoldTheConfiguredImageBatch`
(exact message, no route left behind), `TestNodeHalfAcceptsACarrierCapThatHoldsTheConfiguredImageBatch`
(boundary byte, store absent) and `TestNodeHalfRechecksTheCarrierCapWhenTheStoreMountsLater`
(the `attachments` injection runs the same check).

## Deviations

1. **Peer types.** `PeerId`, `Principal` and `PeerScope` are typert-protocol types in DSH. WebServer
   (which this package imports) already names them, so the single Go declaration stays in
   `packages/host/webserver/peer.go` and this package aliases them (`PeerID`, `Principal`,
   `PeerScope`, `OwnerPrincipal`, `OwnerPrincipal()` = DSH `{kind:'owner'}`). The concrete `Peer`
   (a child fiber of its owner whose cleanup cancels `Signal()` with `Peer <id> was disposed`)
   lives here.
2. **Cancellation.** `AbortSignal` is a `context.Context` throughout (request signal, Peer signal);
   `socket.destroyed` is `webserver.SocketState.Destroyed()`. A request whose context ended during
   provider verification is rejected with 401 rather than writing to a destroyed response.
3. **Owner Context is explicit.** DSH binds registrations to the Context that read
   `ctx.connection`; Go has no Context-bound service views, so `HandleRPC`, `InterceptRPC`,
   `RegisterFetch`, `CreatePeer` and `ConnectionAuthentication.Register` take the owner Context as
   their first argument. Disposers are synchronous `func()` (DSH: `() => Promise<void>`).
   `HostConnectionHandle` therefore exposes `HandleRPC`/`InterceptRPC`/`RegisterFetch` as methods
   instead of DSH's `rpc.handle`/`rpc.intercept`/`fetch.register` registry objects.
4. **Authentication providers** are `AuthenticationProvider` values; a panic is a verification
   failure (DSH: a thrown exception) and is logged as `Connection authentication provider failed`.
5. **WHATWG URL.** `whatwg_url.go` ports the parts of the WHATWG URL parser a special-scheme
   authority exercises (trimming, tab/newline stripping, userinfo, port normalisation and
   default-port removal, IPv4 number forms, IPv6 compression). IDNA/punycode is not implemented:
   a non-ASCII host fails to parse and is therefore never trusted.
6. **JSON encoding.** `MarshalJSValue` is `JSON.stringify` for Go values (no HTML escaping, no
   trailing newline). Envelopes (`ServerResponse`, `ConnectionRpcResult`, `ConnectionRpcFailure`)
   marshal in DSH member order; a nil success `Value` is the absent `value` field, `JSONNull` an
   explicit `null`; nil failure details encode as `{}`. `RpcID` is Go's `string` (DSH brands it),
   and the TS-only union aliases (`RpcMessage`、`RpcRequest`、`RpcResponse`) have no Go counterpart:
   the envelope structs are already disjoint by `type`.
7. **Envelope schemas.** zod is replaced by hand-written checks (`ParseClientRequest`,
   `ParseRpcFailure`, `ParseServerResponse`) that report zod-4-shaped issues for the fields the
   schemas check. Issue messages may differ from zod's in edge cases; codes and paths match.
8. **Multipart framing.** Binary results are framed like undici's `FormData` response: boundary
   `----formdata-undici-0<11 digits>`, parts `bytes-N` (`filename="blob"`,
   `application/octet-stream`) followed by the `metadata` field holding the envelope plus
   `"attachments":[{path,codec:"bytes",part}]`.
9. **Fetch shape.** A Fetch `Request` is an `*http.Request` resolved against `http://dsh.internal`;
   a Fetch `Response` is `webserver.Response{Status, Header, Body}`. `Bridge` writes headers, then
   copies the body in chunks with a flush, and drains without writing after the client disconnects
   (DSH: `write()` backpressure and `close` events).
10. **Config.** `Config` (and `ConnectionRecoveryConfigSchema`) are the DSH Schemastery schemas, so
    the Loader validates and default-fills the row exactly as DSH does and client-modules syncs
    `recovery` to the browser (`recovery` is the schema's only `.volatile()` field, and
    `packages/client/modules` publishes it as the row's `config`; checked against
    `testdata/dsh/boot-graph.json`). `ParseConfig` additionally accepts a nil or already-decoded
    `ConnectionConfig` (values handed in by Go callers rather than the Loader) and unwraps the
    schema's volatile references before its YAML round trip. Note Go's `cordis.Value` contract is
    JSON-shaped, so a caller passing a config value must pass `[]any` for `trustedHosts` (a
    `[]string` fails schema validation).

## Tests

- `node-half.host.spec.ts`: Go tests use the real WebServer over HTTP and a cookie fixture provider
  in place of authentication-token (importing it here would be an import cycle; its exchange and
  cookies are tested in its own package and in the Remote end-to-end test). Two former gaps are now
  real tests — the already-admitted-Peer dispatch
  (`TestNodeHalfDispatchesAdmittedPeersWithoutCheckingCredentials`) and the late carrier
  (`TestNodeHalfAcceptsACarrierAttachedAfterConnection`) — and the recovery case's
  `webserver/index-inject` half is asserted by `TestNodeHalfDeclaresRecoveryTimingWithoutInjectingIndexRows`.
  The TLS default port is checked against `IsTrustedAPIRequest` with the `https:` protocol a
  WebServer would pass.
- `binary-rpc.host.spec.ts` drives the Host through DSH's browser RPC client; the Go tests decode
  the multipart framing with `mime/multipart` and assert the metadata/attachment table bytes.
- `http-bridge.host.spec.ts`: "destroys a declared-oversize request" checks the 413 and
  `Connection: close` (net/http closes the connection; there is no `destroy()` to observe).
- `api-request-trust.host.spec.ts`: "reads Fetch Headers" is covered by every case (Go always reads
  `http.Header`).
- `recovery-config.client.spec.ts`: the `'15000'` string case is a Go type error; the YAML config
  path (`ParseConfig`) is checked instead, plus the schema JSON is fixed by
  `testdata/dsh/boot-graph.json`.