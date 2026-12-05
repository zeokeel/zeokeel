status: done

# PARITY — packages/test-support/agent-loop-testkit

DSH `@deepseek-ai/dsh-agent-loop-testkit` (v0.2.3-alpha.3). This is **test
support**, not a product plugin: DSH exports it as `kind: package-library`
with no `src/index.ts` Loader row, so the Go port also registers no row and
is never imported by `apps/cli/plugins.go`. Consumers import it from other
packages' `_test.go` files.

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName`；无 `init()` 注册 |
| `src/index.ts` | `index.go` | `MountDependencies` / `MountHarness` / `Harness.Create` / `Harness.Claim` |
| `src/inbox.ts` | `inbox.go` | `CreateInboxStub` / `UnsupportedInbox` |
| `src/model.ts` | `model.go` | `UnsupportedModel` |
| `src/working-directory-fixture.ts` | `working_directory_fixture.go` | `ProvideWorkingDirectoryFixture` |
| `tests/agent-loop-testkit.spec.ts` | `testkit_test.go` | 全部 8 个用例（含 DSH 的 PTC `FixtureRuntime`，落在 `ptc_runtime_fixture.go`） |
| `../core/agent-loop/tests/mock-adapter.ts` | `mock_adapter.go` | DSH 放在 `core/agent-loop/tests/`、被各包 spec 直接 import 的共享脚本化 adapter；见偏离 5 |

`mountAgentLoopTestDependencies` → `MountDependencies(ctx, options)`：按 DSH
的固定顺序挂载 llm → sessions → sessionProjections → systemPrompt →（可选）
fs + workingDirectory → tools → native/ptc 根注册表 → agents，**不**挂
AgentLoop、不注册 adapter。`mountAgentLoopTestHarness` → `MountHarness`：
挂生产 `agentLoop`（`agents: []`）并暴露 `Create` / `Claim`（`Claim` 通过
驱动 Inbox 的 `Claim(target, turn)` 断言，与 DSH 的 `DriverInbox` 断言同义）。

## 未移植

无。

DSH 的 `Config` 类型/`InferArgs` 等 TypeScript 类型断言在 Go 里由泛型与结构体
承担，不单列。

## 未移植（非宿主行为）

- 无（该包本身就是宿主侧测试支撑，没有 `src/client/**`）。

## 偏离

1. **`UnsupportedInbox` / `UnsupportedModel` 用 panic 表达 DSH 的 `throw`。**
   Go 的 `Model.Select` 返回 `error`、`Inbox.Clear` 也返回 `error`，但 DSH 的
   占位实现是"第一次意外使用就抛"。为了保持"fail at the first unexpected
   dependency"的语义（而不是让调用方忽略返回的错误），占位实现 panic，文案
   照抄 DSH 原文（`this test Agent does not support Inbox mutations` /
   `this test Agent does not support model selection`）。
2. **`ProvideWorkingDirectoryFixture` 挂载真实的 `workingDirectory` 属主，而不是
   伪造一个对象。** DSH 用 `ctx.provide('workingDirectory', {...})` 提供普通对象；
   Go 的服务键是具体的 `*WorkingDirectoryService`，无法注入替身。因此该 helper
   在 `fs` + `sessionProjections` + `systemPrompt` 就绪后挂载真正的属主（缺 `fs`
   时先挂 `fs-local`），`defaultDirectory` 缺省取 `os.Getwd()`。`Get` 契约一致
   （Session header 的 cwd 或部署缺省值）；**`Ensure` 会做真实的目录校验**，而
   DSH 的 fixture 直接返回 `get()`。只读 `Get` 的消费者测试行为一致。
3. **PTC 并发上限非法时错误文案不同。** DSH 报 schemastery 的字段级
   `maxParallelSubCalls must be >= 1`；Go 内核只给出通用的 `invalid config`
   （HANDOFF §5 已记为内核待办）。拒绝行为一致，用例断言"ptc-tool-registry 行
   加载失败且为 invalid config"。
4. **`FixturePtcRuntime` 在 Go 侧放在本包**（DSH 放在 spec 文件里）。Go 的测试
   文件不能被别的包 import，而"用 PTC 模式挂前置服务"必须先有
   `ctx.ptcRuntime`，所以 fixture 与其挂载 helper（`MountFixturePtcRuntime`）
   一起导出；`app-shell` 等消费方不必再各自抄一遍。

5. **DSH 的 `core/agent-loop/tests/mock-adapter.ts` 落在本包（`mock_adapter.go`）。** Go 的
   `_test.go` 不能被别的包 import，而 DSH 有多个 spec 直接 import 该文件，所以共享的脚本化
   adapter 与它的 response helper 放在 test-support 里导出：`MockAdapter`（`Requests()`、
   `Remaining()`、`RetryPolicies`=`configureRetryPolicies`、`BeforePrepare`＝spec 里对
   `adapter.prepareCall` 的 spy 窗口）、`TextResponse`/`MaxTokensResponse`/`ToolCallResponse`/
   `ErrorResponse`、`ChunksEntry`/`ComputeEntry`/`ThrowEntry`（DSH `() => never`）/
   `HangEntry`/`HangSlowEntry`/`HangAfterEntry`。带 `Chunks` 且带 `Err` 的条目等价于 DSH 的
   `partialToolFailure`：先吐块再抛错。**注意**：`PrepareCall` 不能回调
   `llm.AdapterPrepareCall(a, …)`（它本身会再调 `PrepareCall`，会无限递归），所以按 llm 的默认实现
   内联：`AdapterResolveModel` + `PreparedCall{Stream: a.Stream}`。

## 别的包怎么用（最小示例）

```go
root := cordis.Root()
defer root.DisposeAll()
if err := agentlooptestkit.MountDependencies(root, nil); err != nil { t.Fatal(err) }
if _, err := llm.RegisterAdapter(root, []string{"mock"}, myAdapter); err != nil { t.Fatal(err) }
harness, err := agentlooptestkit.MountHarness(root)
agent, err := harness.Create(session.SessionID("case-1"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
```

结构替身（不跑 loop、只改队列）：

```go
stub := &coreagent.AgentOptions{}      // 测试对象自己的替身
inbox := agentlooptestkit.CreateInboxStub()   // 或 UnsupportedInbox()
```

## 测试

`go test -tags purego -count=1 -p 1 ./packages/test-support/agent-loop-testkit/`
→ ok（8 个用例）；`-race`（CGO_ENABLED=1，D24 的例外）→ ok。