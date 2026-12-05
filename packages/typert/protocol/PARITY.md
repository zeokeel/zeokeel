status: done

# PARITY — @deepseek-ai/dsh-typert-protocol (DSH `packages/typert/protocol`)

No Loader row (library). Shared by `packages/typert/registry`, `packages/api/gateway` and
`packages/host/webserver` (whose `PeerID`/`Principal`/`PeerScope` are now aliases of these).

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go` (Peer/Principal, `Codec`, `InvocationDescriptor`, lookup/Context/resource providers, registry change types) |
| `src/remote-error.ts` | `remote_error.go` |
| `src/remote-access.ts` | `remote_access.go` |
| `src/principal.ts` | `principal.go` |
| `src/json-value.ts` | `json_value.go` |
| `src/owned-value.ts` | `owned_value.go` |
| `src/remote-info.ts` | `remote_info.go` (descriptor assembly only) |
| `src/index.ts` | `index.go` (segment grammar and `ValidateName` only) |
| `tests/principal` (in `remote-access.spec.ts`) | `protocol_test.go` `TestPrincipalOf`, `remote_access_test.go` |
| `tests/remote-error.spec.ts` | `protocol_test.go` `TestRemoteErrorOf` |
| `tests/json-value.spec.ts` | `json_value_test.go` |
| `tests/owned-value.spec.ts` | `owned_value_test.go` |
| `tests/remote-access.spec.ts` (resource shapes) | `remote_access_test.go` |
| `tests/remote-info.spec.ts` (factory) | `remote_info_test.go`, `protocol_test.go` `TestCreateTypertRemoteInfo` |
| `tests/protocol.spec.ts` (segment cases) | `protocol_test.go` `TestSegments` |

## Deviations

1. **No decorators.** `@Remote`, `@RemoteScope`, `TypertRemoteService`, `bindTypertRemote`, the
   versioned prototype marker and `remoteMethods()` do not exist in Go; Remote methods are declared
   with the Gateway's builders (`gateway.Unary`/`Stream`), which emit `InvocationDescriptor`s.
   `ctx.invocation` is likewise not an accessor: a Go Remote method receives the
   `gateway.Invocation` explicitly (see `packages/api/gateway`, and §`ctx.invocation` below). Type-level
   machinery (declaration-merge maps, `Client` facades, `RemoteStream<Out,In>` typing) has no
   counterpart.
2. **Codecs.** `Codec.Create` returns a minimal `Schema` (`Parse(any) (any, error)`) instead of a
   Zod type; `Decode`/`Encode` keep their roles. `InvocationDescriptor.Handler` is Go-only: the
   bound implementation the Gateway dispatches (DSH: `service[implementation ?? method]`).
3. **Optionals.** `undefined` fields are zero values (`""`, `nil`); `AcceptsUndefined` is a bool.
4. **Signals.** `PeerScope.Signal()` is a `context.Context`; `Dispose()` returns `error`.
5. **Order.** `CreateTypertRemoteInfo` assembles descriptors sorted by endpoint (DSH: object
   insertion order); the client assembles by endpoint name, so no consumer depends on it.
6. **Lossless JSON.** `IsRemoteJSONValue` accepts Go's typed slices, arrays and string-keyed maps
   when every element is lossless (DSH accepts any realm's plain arrays/records); `[]byte`/`[N]byte`
   are rejected because `encoding/json` would base64 them. `IsRemoteJSONRaw` validates an encoded
   document (Go-only helper used by the Gateway) with the same number rules.

## `ctx.invocation` ↔ 调用期 `*gateway.Invocation`（2026-12-03 结论）

DSH 的 `invocation`（`src/types.ts` 的 `Context` 成员 + `src/index.ts` 的 `provideInvocationAccessor`）
不是一个被 `provide` 的服务，而是**根 Context 上的 reflect accessor**：

1. 一棵树里第一个构造的 Remote Service 在**根**上注册 `accessor('invocation', { get: () => undefined })`，
   于是任何 Context 读 `ctx.invocation` 都得到 `undefined`，而不是 reflect 服务的
   "cannot get property" 错误；
2. 一次调用时，Gateway 派生一个**调用 Context**，把 `invocation` 遮蔽成该调用的 `RemoteInvocation`，并由
   Cordis 的 mixin 把这个 Context 绑成方法里的 `this.ctx`；所以方法体内 `this.ctx.invocation` 就是本次调用；
3. 因为它是 Context 上的属性，**调用期间同一 Context 派生链上的非 Remote 方法也能读到**——DSH 用了这一点：
   `packages/api/remote-access/src/index.ts` 的 `allows(resource)` 是普通方法，靠 `this.ctx.invocation`
   判断"当前这次调用"的端点与 principal，并显式把"没有调用"（`undefined`）当作 owner/放行。

Go 用调用期结构体 `gateway.Invocation` 表达同一事实（`packages/api/gateway/invocation.go`）：
`Request{Namespace, Method, Args}`、`Service`、`Peer`、`Signal`、`UplinkWindow()`、单次消费的 `Uplink()`，
逐字段对应 `RemoteInvocation`；多出的 `Ctx` 正是 DSH 里被 mixin 绑定的 `this.ctx`（`@RemoteScope`
方法收的是解析出的 scoped Context）。

**结论：字段与生命周期语义等价，访问方式不等价，且差异对线上与已移植代码均不可观察。**

| 面 | DSH | Go | 等价性 |
| --- | --- | --- | --- |
| 调用请求/服务键/peer/signal/uplink 窗口/uplink 单次消费 | `invocation.request/service/peer/signal/uplinkWindow/uplink()` | 同名字段与 `Uplink()`（第二次调用报错，下行结束时同样释放） | 等价 |
| 方法内读取 | `this.ctx.invocation` | handler 收到的 `*gateway.Invocation` 形参 | 等价 |
| 调用外的读取 | `undefined`（根 accessor） | 没有 accessor；`ctx.GetNamed("invocation")` 未命中 | **不可观察**：两侧都没有 handler 之外的读者；DSH 注册 accessor 只是为了不让读 `undefined` 抛错，而 Go 的 `GetNamed` 未命中本来就是 `(nil,false)`，没有这种错误形状 |
| 非 handler 方法读"当前调用" | 靠 Context 继承**隐式**可读（`remoteAccess.allows`） | 必须**显式**传入（`Allows(inv, resource)`、`session-controller`/`ui-session-status` 的 `allows(inv, …)` 转交自己 handler 的 invocation） | **行为等价**：handler 内传的是同一个指针；调用外传 `nil`，与 DSH 的 `undefined` 分支一致（owner/放行，`TestAllowsAndSnapshots` 固化）。差异只是 Go 无法提供"不传也能问当前调用"这一 DSH 语言便利，而本构建没有这样的消费者 |
| 并发调用 | 每次调用各自派生 Context 并绑定 `this.ctx` | 每次调用各自一个 `*Invocation` | 等价（都是 per-call 值，不跨界共享） |

可观察影响：无。前端看不到 `invocation`（不在任何 Remote 结果或事件里）；宿主侧每一个 DSH 读者都已在 Go 侧
以形参形式接上（`grep`：`subagent`、`session-controller`、`terminal-controller`、`remote-access`、
`deepseek-chat-import` 的读点全部是 handler 体内或由 handler 转交）。因此不需要把 `invocation` 造成服务。

## 未移植（非宿主行为）

- `src/index.ts` decorator machinery and its `tests/protocol.spec.ts` / `tests/remote-access.spec.ts`
  decorator cases (`@Remote`/`@RemoteScope` markers, export names, reader inference) — TypeScript
  decoration, replaced by Gateway builders (deviation 1).
- `src/remote-info.ts` client face (`NamedInput`, `ResultValue`, `input()`/`invoke()` and lazy
  projections) — generated browser code; the Host only needs descriptors.
- `tests/built-runtime.e2e.ts` — built-artifact e2e with no Go counterpart (no generator).
- Type-level declaration-merge maps and `Codec`'s zod create functions — TypeScript types.