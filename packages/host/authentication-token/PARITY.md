status: done

# PARITY — packages/host/authentication-token

DSH: `packages/host/authentication-token` (`@deepseek-ai/dsh-host-authentication-token` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/browser-auth.ts` | `browser_auth.go` |
| `src/types.ts` | `types.go` |
| `tests/browser-auth.host.spec.ts` | `browser_auth_test.go` |
| `tests/browser-credentials.ts` | `fixtures_test.go` (`RecordCredentials`) |
| `tests/plugin.host.spec.ts` | `integration_test.go` (Web composition over real HTTP) |
| — | `connection.go` (consumer-side seams) |

## 未移植（非宿主行为）

- `tests/loader.host.spec.ts`（跑 DSH 的 TS 插件 loader）、`locale/*.json`、READMEs、`tsconfig.json`。

## Deviations

1. **Consumer-side seams.** `connection.go` aliases the owning packages' types
   (`ConnectionTrustRequest`, `AuthenticationProvider`, `PeerOptions` from
   `packages/client/connection`; `CredentialRecord`, `CredentialKey`, `RecordMutation` from
   `packages/credentials/credentials`; `ConnectPath`, `RemoteMuxPath` from connection/gateway) and
   keeps three narrow consumer interfaces — `Connection.CreatePeer`,
   `ConnectionAuthentication.Register`, `CredentialProvider.ModifyRecord` — under the DSH service
   keys `connection`, `connection.authentication`, `credentials`. The real services satisfy them.
   The generated browser-session payload is a `credentials.OrderedObject` (`{version, secret}` in
   DSH's key order) so credentials-local writes it byte-compatibly; `payloadMap` accepts it.
2. **Host/Origin fence.** DSH enforces Host/Origin/`Sec-Fetch-Site` trust in client-connection
   (`api-request-trust.ts`); the Go port of that package does it for real
   (`packages/client/connection/api_request_trust.go`, exercised end to end in
   `packages/api/remotes/e2e_test.go`). This package's own unit/integration tests still compose a
   fixture connection (`fixtures_test.go`) that mirrors it.
3. **Process owner.** The launch token is keyed by `ctx.Registry()` (one per kernel root), DSH's
   `ctx[Context.root]`.
4. **Remote mux socket.** Go upgrade handlers own the connection until they return; the API
   credential is revoked and the API Peer disposed when the downstream handler returns (DSH: on
   socket `close`). A second attach still gets the raw `409 conflict`.
5. **Clock.** `now` is a package variable so tests can pin time (DSH: `vi.useFakeTimers`).
6. Cookie format (`v1.`/`v2.` HMAC-SHA256, `dsh-auth-<b64url sha256(authority)>`), attributes,
   superseded-cookie expiry (16 retained), and every error/response text are verbatim.
