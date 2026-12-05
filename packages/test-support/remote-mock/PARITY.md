status: done

# PARITY — packages/test-support/remote-mock

DSH `@deepseek-ai/dsh-remote-mock` (v0.2.3-alpha.3)。**测试支撑**：
`kind: package-library`、无 Loader 行、无 `dsh.client`，Go 侧不注册、不进
`apps/cli/plugins.go`。DSH 里它的用途是"给浏览器端（真实 client 插件）在没有 Host 的
情况下提供 Remote 应答"；Go 没有浏览器客户端（`client-runtime` 属阶段 4 及以后、且本轮
明示不做），所以 Go 版把**可复用的语义核**落到 `dispatch`/`open` 上，供任何"模拟 Host
Remote 面"的测试使用。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName`；无注册 |
| `src/remote-mock.ts` | `remote_mock.go` | `RemoteMock`：`Create`（带 `$events` ready 流）/ `Load` / `Unary` / `Stream` / `ModeOf` / `Endpoints` / `Dispatch` / `Open` / `Push`/`End`/`Fail` / `Opened` / `Drained` / `AssertNoUnmatched`；`Ok`/`Fail` 信封；`Table` |
| `src/streams.ts` | `streams.go` | `StreamHandle`（`Push`/`End`/`Fail`/`Signal`/`Uplink`）、`StreamScript`、`Frames`、`OpenStream`、内部 `mockStream`（队列 + 中止/取消语义；单读者只是约定，见偏离 3） |
| `src/log.ts` | `log.go` | `LoggedCall`/`LoggedStream`/`LoggedMiss`、`Calls`/`Streams`/`Requests`（默认排除 `$` 前缀）/`Unmatched` |
| `tests/{unary,rpc,streams}.spec.ts` | `remote_mock_test.go` | 14 个用例：值/处理器应答、缺规则与 teardown 报告、脚本流 + push/end、fail 与消费者取消、开流信号中止、`opened`/`drained` 同步、`$events` ready 帧与 requests 过滤、stream 声明 vs unary、脚本 panic、JSON 无损判定、缺省替换与 reload（含显式 nil）、调用记录 pending→answered/failed 与全局 seq、requests 顺序与 `$` 过滤、settle 后丢帧/重复 settle 幂等 |

## 未移植（非宿主行为）

- **`src/remote-proxy.ts` 的 `mock.remote.<namespace>.<method>` 动态代理。** 它是 JavaScript 属性魔法
  （`Proxy`）+ `@vitest/spy`（`mockResolvedValue(Once)`、`mockImplementation`、`.mock.calls`），
  依赖运行时 Proxy 与 vitest；Go 用 `Dispatch`/`Open` + 显式 `Unary(endpoint, value|handler)` 表达到
  同一件事。测试要排队应答时用 `UnaryHandler` 配合测试自己的状态。**这不是宿主行为**：本包整体是
  浏览器端测试支撑，宿主侧等价物是 `internal/gatewaytest`。
- **`streamHandle` / `streamMethod` 类型提升辅助**：把 async generator 提升成生成方法签名的纯
  TypeScript 类型层，Go 没有生成的方法签名需要伪造。
- vitest 原生 spy 面（`.mock.calls`、`mockClear`/`mockReset` 语义）。
- DSH 的"同一流上第二次并发读是 bug（抛错）"：Go 的 `mockStream` 用互斥量 + 条件变量，第二个读者
  只是拿到下一项或等待，不会抛错。测试支撑不需要这条断言（见偏离 3）。
- 浏览器端 `ClientConnectionRpc` 的 carrier 适配（`mock.rpc` 直接喂给 Connection
  安装器）——那是浏览器 client 的接线，Go 侧对应物是 `internal/gatewaytest`。

## 偏离

1. **`Dispatch`/`Open` 是显式调用**，不是 `mock.remote.x.y` 属性访问（见上）。
2. **`Open` 返回 `*mockStream`（`Next() (item, ok, err)`）而不是 `AsyncIterable`。**
   Go 的迭代器用显式调用；`ok == false && err == nil` 对应"流正常结束"，
   `err != nil` 对应"消费端读取被拒绝"，`Cancel()` 后读到 `ok == false`（与 DSH
   "consumer cancellation ends iteration without throwing"一致）。
3. **单读者契约。** DSH 的流只能有一个读者，第二次并发读抛错（"a second concurrent read is a bug"）。
   Go 的 `mockStream.Next()` 用互斥量排队，第二个读者只会拿到下一项或阻塞；`Cancel()` 之后读到
   `ok == false`。语义上仍是"消费者退出后丢帧"，只是不再断言单读者。
4. **`Drained` 用轮询（2ms）而不是条件变量通知。** 语义相同（"消费端把已 push 的
   都取走、未结束的流在等更多"），实现更简单；测试里等 2s 上限。
4. **`Frames`/`OpenStream` 接受 `[]any` 与 `nil`**（DSH 默认 `initial = []`）。
5. **信封用 Go 的 `Envelope` 结构**（`{ok, value}` / `{ok:false, error:{code,message,details}}`），
   而不是裸对象字面量；JSON 形状一致。
6. **`IsJSONLossless` 是 Go 补充**：DSH 的 `send()` 会拒绝非无损 JSON 项，Go 侧没有
   `RemoteStreamHandle.send`，所以把"是否无损"作为可单独断言的工具导出。

## 别的包怎么用（最小示例）

```go
mock := remotemock.Create(remotemock.MockOptions{})          // 自带 $events ready 流
mock.Load(remotemock.Table{
    Unary:  map[string]any{"settings/describe": remotemock.Ok(map[string]any{"writable": true})},
    Stream: map[string]remotemock.StreamScript{"session/follow": remotemock.OpenStream([]any{snapshot})},
})
value, err := mock.Dispatch(remotemock.RpcCall{Endpoint: "settings/describe", Args: []any{"locale"}})

stream, err := mock.Open(remotemock.RpcCall{Endpoint: "session/follow", Args: []any{request}})
mock.Push("session/follow", frame, func(args []any) bool { return args[0].(map[string]any)["sessionId"] == sid })
item, ok, err := stream.Next()
mock.End("session/follow", nil)
if err := mock.AssertNoUnmatched(); err != nil { t.Fatal(err) }
```

## 测试

`go test -tags purego -count=1 -p 1 ./packages/test-support/remote-mock/` → ok（14 个
用例：应答/处理器、缺规则与 teardown 报告、脚本流 + push/end、fail 与消费者取消、开流信号中止、
`opened`/`drained` 同步、`$events` ready 帧与 requests 过滤、stream 声明 vs unary、脚本 panic、
JSON 无损、缺省替换与 reload（含显式 nil）、调用记录状态、requests 顺序与 `$` 过滤、
settle 后丢帧）；`-race`（CGO_ENABLED=1）→ ok。