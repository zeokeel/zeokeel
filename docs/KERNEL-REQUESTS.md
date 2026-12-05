# KERNEL-REQUESTS — "要改内核才 1:1"的缺口：可执行提案（K-1 / K-3 真缺口，K-2 复核后归零）

> **状态**：提案（proposal）。本文只描述改动，**不含任何代码/`go.mod` 变更**；本仓库工作区不因本文而改动
> （例外：K-1 与 K-2 已于 2026-12-03 按**仓库侧**方案落地，内核 0 行、`go.mod` 不动；见两节开头的状态行。
> K-1 的仓库侧方案只覆盖本包订阅的监听器，内核带失败通道的 `ParallelAsyncErr` 仍是 1:1 的完整解法）。
> K-3 是 **2026-12-03 新增的真缺口**（loader 的 `internal/commit`），本轮只写提案、未落内核。
> **对标**：DSH `v0.2.3-alpha.3`（commit `841f76d3`，只读检出 `$DSH_SRC`）；内核参照 `github.com/zeokeel/zeokeel-kernel@v0.1.3`（Go module cache，只读）。
> **流程（HANDOFF §7 D18）**：内核改动在 `github.com/zeokeel/zeokeel-kernel` 另开仓库、走 PR、打下一个 patch tag（`v0.1.4`），**打 tag / 推送内核发布前必须所有者同意一次**；本仓库随后升级 `go.mod`。
> **重要**：文中所有 Go 签名都是**草案，待内核维护者确认**；需要拍板的点集中在 §5。
> **行号约定**：文中的 `file:line` 取自 `adea8b81` 上的工作区快照（2026-12-03）；仓库正在被并发改动，**函数名/方法名是稳定锚点，行号仅供定位参考**，若发现漂移以函数名为准。

---

## 0. 结论摘要（先读这一节）

| 编号 | 事项 | 是否真的需要改内核 | 建议内核版本 | 本仓库工作量 | 详见 |
| --- | --- | --- | --- | --- | --- |
| **K-1** | `mcp-manager/status` 监听器失败对管理器不可见 | **是**（内核 `ParallelAsync` 丢弃监听器结果，且 `EventResult` 没有失败通道） | `v0.1.4`（patch，纯增量） | 1 个函数（`notifyStatus`）+ 1 个日志助手 + 2 条测试 | §1 |
| **K-2** | `fileReferences/list` 冷会话 resume（lookup 叠加） | **否 —— 复核后归零**（`typert` 的 `configure` 叠加能力在内核生态里已存在且已移植：`packages/typert/registry/service.go` 的 `LookupRegistry.Configure` / `ContextRegistry.ConfigureHost`） | 不动 | 约 20 行接线（`gateway.ConfigureLookup` + `ApiSessionAgentController.Initialize`）+ 7 条测试 | §2 |
| **K-3** | loader 的 `internal/commit`（程序化 `fiber.update()` 把 raw config 写回条目并上报 tree） | **是**（内核的 `internal/update` 钩子拿不到调用方的 raw config；`Fiber.RawConfig()` 在钩子运行期间仍是旧值） | 与 K-1 同批 `v0.1.4`（纯增量） | 1 个 `OnInternalCommit` 订阅（loader 侧，约 25 行）+ 2 条测试 | §3 |

一句话版本（K-3 见 §3）：

- **K-1 是真缺口**：DSH 的 `ctx.parallel(...)` 返回 `Promise`，监听器抛出即 reject 成一个 `AggregateError`，`mcp-manager` 用它把失败写进日志；Go 内核的 `ParallelAsync` 既没有返回值、`EventResult` 也没有 error 通道，所以管理器**结构上不可能**看到失败。同时本仓库已经为此写了一处 40 行的手工替代（`packages/workspace/workspace/index.go` 的 `parallelCall`/`parallel()`），这是这条缺口的第二个证据。
- **K-2 不是内核缺口**：`HANDOFF §5` 与 `packages/api/session-controller/PARITY.md` 写的"内核拒绝重复注册、没有替换/叠加 API"是**未经核实的推测**。`typert` 的 lookup 叠加（`configure` / `configureHost`）是与 DSH 逐行对应的移植，**已有测试**（`packages/typert/registry/service_spec_test.go:268-380`），并且 gateway 每次解析都实读活注册表，所以运行期叠加立刻生效。真正缺的只是本仓库的一处接线（DSH 里就是 `ApiSessionAgentController.initialize()` 的三个 `configure` 调用）。

### 0.1 这次核实的证据（可复现）

```bash
# K-2 的关键证据：叠加 API 已存在、已被测试、且本仓库已有调用方所需的服务依赖
grep -n "func (l \*LookupRegistry) Configure"      packages/typert/registry/service.go
grep -n "func (c \*ContextRegistry) ConfigureHost"  packages/typert/registry/service.go
grep -n "configured resolver wins\|resolver is already configured" packages/typert/registry/service_spec_test.go
grep -n "registry.ServiceName"                      packages/api/session-controller/index.go   # 已 inject typert，接线不需新 import

# K-2 的调用面：gateway 每次解析都读活注册表（不是快照）
grep -n "func (t \*remoteTable) lookup" -A 6 packages/api/gateway/remote.go
grep -n "provider := s.table.lookup(param.Lookup)"  packages/api/gateway/index.go

# K-1 的关键证据：内核丢弃监听器结果、EventResult 无 error 通道
grep -n "func (e \*Events) parallelAsyncScoped" -A 60 \
  /root/go/pkg/mod/github.com/zeokeel/zeokeel-kernel@v0.1.3/events.go
grep -n "type EventResult" -A 12 \
  /root/go/pkg/mod/github.com/zeokeel/zeokeel-kernel@v0.1.3/events.go

# K-1 的第二证据（本仓库的手工替代）：workspace 自己实现了 "collect failures" 的 parallel
grep -n "type parallelCall\|func (r \*WorkspaceRegistry) parallel" packages/workspace/workspace/index.go
```

---

## K-1 · `mcp-manager/status` 监听器失败的可见性

> **状态（2026-12-03）：已按仓库侧方案落地**，内核 0 行、`go.mod` 不动。落点：
> `packages/mcp/mcp-manager/status_gateway.go`（`OnStatus` 订阅 + `statusGateway.emit` 逐个 recover +
> `StatusListenerFailures` 聚合 + DSH 的逐成员日志展平）、`index.go` 的 `notifyStatus`/`dispatchStatus`；
> 测试 `status_gateway_test.go`（5 条）；`packages/mcp/mcp-manager/PARITY.md` 的偏差与测试节已同步。
> **为什么不是"从内核取监听器列表"**：内核没有这条通路——`Events.listenerSnapshot` 不导出，
> `internal/listener` 钩子只拿到 `ListenerRequest`（名字/owner/选项，**不含回调**）且只能替换回调，
> 异步注册还根本不经过该钩子；`internal/dispatch` 只拿到 `DispatchInfo`。因此无法枚举或包装内核监听器，
> 只能由本包自己驱动订阅者。**覆盖边界**：直接注册在内核总线上的监听器不进聚合（内核自己 contain
> 并写 slog），需要时把订阅改走 `OnStatus` 即可。以下保留提案原文作为内核侧 1:1 解法的背景与草案。

### 1.1 缺口

`packages/mcp/mcp-manager`（移植自 DSH `packages/mcp/mcp-manager`）在状态变化时以 **parallel 事件**广播 `mcp-manager/status(name, status)`。DSH 用 `ctx.parallel(...)` 的**返回值**来判断"有没有监听器失败"，并把失败写进日志；Go 内核的 `ParallelAsync` 是 `void`，失败被内核自己 `recover` 后交给 `slog`，**管理器拿不到任何信息**。

因此下面这条 DSH 可观察行为在本仓库不存在（不是"文案不同"，是**根本没有这条日志**）：

```
mcp-manager: a mcp-manager/status listener failed for "x"     ← DSH 第一条
<每个失败监听器的错误>                                          ← DSH 第二条起（见 §1.2.2 的展平）
```

`packages/mcp/mcp-manager/PARITY.md`「未移植」一节已经记录了这条，并把根因写成"内核的 `ParallelAsync` 不返回监听器结果"。**该描述是对的**，但不完整：即使内核愿意返回 `error`，**监听器本身也没有办法报告失败**——内核的 `EventResult` 只有 `Continue()` / `Bail(value)`，没有 error 通道（见 §1.3）。这是本提案的核心发现。

### 1.2 DSH 语义（三层，逐层都能落到具体行）

#### 1.2.1 `ctx.parallel` = `Promise.allSettled` + `AggregateError`

`vendor/cordis/src/events.ts:193-202`：

```ts
async parallel(...args: any[]) {
  const [thisArg, callbacks, name] = this._resolve('parallel', args)
  const results = await Promise.allSettled(callbacks.map(async callback => Reflect.apply(callback, thisArg, args)))
  const errors = results.filter((result): result is PromiseRejectedResult => result.status === 'rejected')
  if (!errors.length) return
  const label = typeof name === 'symbol' ? String(name) : `"${name}"`
  throw new AggregateError(errors.map(error => error.reason), `one or more listeners of event ${label} failed`)
}
```

要点（Go 侧必须逐条对齐）：

1. **不短路**：`allSettled`，一个监听器失败不影响其它监听器（内核现状已一致）。
2. **同步监听器也算**：`async callback => Reflect.apply(...)` 把同步抛出包成 rejection，所以同步监听器的抛出**同样计入** `errors`。
3. **错误顺序 = 注册顺序**：`callbacks.map(...)` + `allSettled` 保序。
4. **失败信息形状**：`AggregateError`，`message` = `one or more listeners of event "mcp-manager/status" failed`，`errors` = 成员错误（回调原因，原样透传：可以是 `RemoteError`、`Error`、任意抛出值）。
5. **无失败即 resolve**（不是抛空聚合）。

#### 1.2.2 日志展平：DSH 的 `logger.error(AggregateError)` 会拆成多条

`vendor/cordis/src/logger.ts:136-156`：

```ts
private _method(type: LoggerType, level: number): LoggerMethod {
  return (...args: any[]) => {
    if (args.length === 1 && args[0] instanceof Error) {
      if (args[0].cause) {
        this[type](args[0].cause)
      } else if (isAggregateError(args[0]) && args[0].errors.length) {
        args[0].errors.forEach(error => this[type](error))
        return
      }
    }
    ...
```

即 `logger.error(aggregate)` 在 `errors.length > 0` 时**逐个成员各写一条记录**（不是一条带 `{errors:[…]}` 的记录）。所以 DSH 的真实日志是：

```
mcp-manager: a mcp-manager/status listener failed for "x"
<成员 1 的错误文本>
<成员 2 的错误文本>
```

> 这一条很关键：`PARITY.md` 里"`{errors:[…]}` 聚合错误对象"的说法只对**非 logger 路径**（例如 workspace 把聚合错误插进 `%s` 里）成立；`mcp-manager` 走的是展平路径。Go 侧按"一条成员一行"实现才能对齐。

#### 1.2.3 `mcp-manager` 的发出点

`packages/mcp/mcp-manager/src/index.ts:549-573`：

```ts
private setStatus(name: string, status: McpManagedServerStatus): void {
  if (this.entries()[name] === undefined && !this.instances.has(name)) return
  const previous = this.statuses.get(name)
  if (previous !== undefined && deepEqualJson(previous, status)) return
  this.statuses.set(name, status)
  this.notifyStatus(name, status)
}

private notifyStatus(name: string, status: McpManagedServerStatus): void {
  if (this.stopped) return
  this.changed()                                        // 同步唤醒 watch 流
  void this.ctx.parallel('mcp-manager/status', name, status).catch((error: unknown) => {
    this.ctx.logger.error(`mcp-manager: a mcp-manager/status listener failed for "${name}"`)
    this.ctx.logger.error(error)
  })
}
```

注意 `void` + `.catch`：DSH 的 `notifyStatus` **不阻塞调用方**，失败在微任务里被消费（不会冒泡到生命周期）。

#### 1.2.4 同一缺口的其它调用方（说明这不是 mcp-manager 的特例）

| DSH 位置 | 用法 | 缺失后果（本仓库现状） |
| --- | --- | --- |
| `packages/boot/plugin-manager/src/index.ts:1466` | `void ctx.parallel('plugin-manager/operation', op).catch(_e => console.error('dsh plugin-manager: operation diagnostic delivery failed'))` | 诊断投递失败无日志 |
| `packages/workspace/workspace/src/index.ts:412`（archive） | `await ctx.parallel('workspace/session-archived', …)`，外层 `try/catch` → `logger.warn('Session archived, but archive follow-up admission failed: %s', error)` | 本仓库用**手工 shim** 绕过（见 §1.3 末） |
| `packages/workspace/workspace/src/index.ts:513-523`（`stopSessionActivity`） | `try { await ctx.parallel('workspace/session-stop', …) } catch (error) { const failures = error instanceof AggregateError ? error.errors : [error]; for (…) logger.warn('workspace: stopping session \'<id>\' for archive failed: ' + String(failure)) }` —— **直接在消费 `AggregateError.errors`** | 本仓库 shim 已近似实现（`index.go:598-600`） |
| `packages/workspace/workspace/src/index.ts:435`（unarchive） | `await ctx.parallel('workspace/session-unarchiving', …)`，**不 catch** → 失败上抛、归档撤销失败 | 同上（shim 已能返回 failures，语义接近） |
| `packages/feedback/message-feedback/src/index.ts:271` | `await ctx.parallel('feedback/committed', …)`，`try/catch` → `logger.warn('message-feedback: committed feedback observer failed', error)` | `ParallelAsync` 吞掉失败 → 不告警 |

所以 K-1 一旦落地，这几个包都可以顺势收敛（本文把它们列为"同批可选的采纳方"，不阻塞 K-1 验收）。

### 1.3 内核现状（缺口落在哪几行）

`zeokeel-kernel@v0.1.3`：

| 位置 | 现状 | 与 DSH 的差 |
| --- | --- | --- |
| `events.go:14-48`（`EventResult`） | 只有 `bail bool` + `value Value`；构造器只有 `Continue()` / `Bail(v)`；`IsBailed()`/`Value()` | **没有 error 通道**：监听器只能靠 `panic` 表达失败 |
| `events.go:221-230`（`callSyncListener`） | `recover` → `slog.Error("event listener panicked; dispatch continues")` → `Continue()` | 失败信息只进 slog，调用方不可见 |
| `events.go:232-243`（`callAsyncListener`） | 同上（`"async event listener panicked; dispatch continues"`） | 同上 |
| `events.go:281-322`（`parallelAsyncScoped`） | 同步监听器内联跑、异步监听器 `wg.Go` 并发跑，**结果全部丢弃**（`_ = callAsyncListener(...)`），无返回值 | 等价于 DSH 的 `allSettled` 但**丢掉 results** |
| `context.go:1208-1216`（`ParallelAsync` / `ParallelAsyncContext`） | `void` | DSH 返回 `Promise<void>`（失败 reject） |

本仓库已有的手工替代（K-1 的第二个证据）：`packages/workspace/workspace/index.go:153-232` 用一个"同步收集参与者、再并发执行、把 error 收集成 `[]error`"的 shim（`parallelCall` + `WorkspaceRegistry.parallel`）来模拟 DSH 的 `parallel`。这条 shim 存在的唯一原因就是内核没有等价能力；K-1 落地后它可以删掉（行为不变，代码少 40 行）。

### 1.4 建议的内核 API（草案 · 待内核维护者确认）

设计原则：**只增不改**——不动 `ParallelAsync` 的签名与语义（本仓库现有 4 处调用方、内核自带的 conformance 用例都依赖它），新增一个"带失败通道"的并行派发 + 一个 `EventResult` 构造器。

```go
// ---- events.go（新增，导出） ----

// ListenerLane names the dispatch lane a failure came from.
type ListenerLane uint8

const (
    LaneSync  ListenerLane = iota // a ListenerFunc (sync lane)
    LaneAsync                     // an AsyncListenerFunc (async lane)
)

func (l ListenerLane) String() string // "sync" / "async"

// ListenerFailure is one listener that reported a failure during one dispatch.
type ListenerFailure struct {
    Event string       // the dispatched event name
    Lane  ListenerLane // which lane the listener was registered on
    Index int          // 0-based position within the dispatch snapshot (registration order)
    Err   error        // the listener's failure (Fail() value or the recovered panic)
}

// ListenerAggregateError is the Go counterpart of the AggregateError that DSH's
// ctx.parallel() throws: the message is DSH's, the members are the listener
// failures in registration order.
type ListenerAggregateError struct {
    Event    string
    Failures []ListenerFailure
}

// Error returns DSH's AggregateError message:
// `one or more listeners of event "mcp-manager/status" failed`.
func (e *ListenerAggregateError) Error() string

// Describe returns the text of String(AggregateError) in DSH, i.e.
// `AggregateError: one or more listeners of event "…" failed`.
// Call sites that interpolate the error into a log line (DSH's `%s`) use this
// to stay byte-identical.
func (e *ListenerAggregateError) Describe() string

// Unwrap / Errors expose the member errors in registration order.
func (e *ListenerAggregateError) Unwrap() []error
func (e *ListenerAggregateError) Errors() []error

// AsListenerAggregateError is errors.As with the concrete type.
func AsListenerAggregateError(err error) (*ListenerAggregateError, bool)

// Fail reports a listener failure without panicking. Only the parallel lane
// consumes it; the serial/bail lanes ignore it (documented below).
func Fail(err error) EventResult

// Err returns the failure a listener reported through Fail, if any.
func (r EventResult) Err() error
```

```go
// ---- context.go（新增，导出） ----

// ParallelAsyncErr dispatches like ParallelAsync and aggregates every listener
// failure. It returns nil when every listener succeeded; otherwise a
// *ListenerAggregateError whose members are in registration order.
//
// Behaviour notes (all DSH-faithful):
//   - every listener runs to completion (no short-circuit);
//   - a panic counts as a failure and is NOT also written to slog;
//   - sync listeners still run inline in registration order before the async
//     goroutines are started (unchanged from ParallelAsync);
//   - ctx cancellation stops waiting, but listeners already running finish.
func (c Context) ParallelAsyncErr(name string, args ...Value) error

// ParallelAsyncErrContext is ParallelAsyncErr with cancellation.
func (c Context) ParallelAsyncErrContext(ctx context.Context, name string, args ...Value) error
```

**兼容性（现有调用方零改动）**

| 项 | 保证 |
| --- | --- |
| `ParallelAsync` / `ParallelAsyncContext` | 签名与行为**完全不变**：监听器 panic 仍逐条 `recover` + 一条 `slog`，派发继续；`Err()` 被忽略。本仓库 4 处调用方（`packages/mcp/mcp-manager/index.go`、`packages/boot/plugin-manager/index.go`、`packages/feedback/message-feedback/index.go`、`apps/desktop-host/operation_diagnostics.go`）不用改一行 |
| `EventResult` | 只增加一个字段与两个函数；零值仍是 `Continue()`，`Continue()`/`Bail()` 语义不变；`IsBailed()`/`Value()` 不变。`Err()` 与 `Bail()` 同时出现时：parallel 车道按失败处理（不做 bail 判断），`serial`/`bail` 车道忽略 `Err()` |
| 依赖 / Go 版本 | 不引入任何新依赖（`errors`、`fmt`、`strings` 足够）；不涉及 cgo |
| 其它内核语义 | `internal/dispatch` 钩子（`DispatchParallel`）保持在新路径上发出；`once` 监听器的移除时机不变；scope 过滤（`passes`）不变 |
| 版本策略 | patch：`v0.1.3 → v0.1.4`（纯增量，无破坏性变更） |

### 1.5 内核实现要点（给改内核的人的执行步骤）

1. `events.go`：把 `callSyncListener` / `callAsyncListener` 的 recover 主体抽成**返回 error 的内部函数**：

   ```go
   // returns the listener's failure: Fail() value, or the recovered panic.
   func invokeSyncListener(name string, cb ListenerFunc, args []Value) (EventResult, error)
   func invokeAsyncListener(ctx context.Context, name string, cb AsyncListenerFunc, args []Value) (EventResult, error)
   ```

   然后让现有 `callSyncListener`/`callAsyncListener` 变成"`invoke…` + 失败时写一条 slog + `Continue()`"的薄包装（保持原有 slog 文案与"派发继续"的语义），这样老路径一字不变。

2. `events.go`：新增 `EventResult.err error` 字段 + `Fail()`/`Err()` + `ListenerFailure`/`ListenerLane`/`ListenerAggregateError`（`Error()` 用 DSH 的文案 `fmt.Sprintf("one or more listeners of event %q failed", name)`；普通名字与 DSH 的 `"${name}"` 逐字节一致，含引号/控制字符时 Go 会转义，属可接受差异）。

3. `events.go`：新增 `parallelAsyncErrScoped(ctx, name, args, scope) error`，结构与 `parallelAsyncScoped` 平行：
   - 先按 `listenerSnapshot(name)` + `passes(...)` 过滤，**为每个监听器预留结果槽位**（`failures []*ListenerFailure` 或 `results []error`，长度 = 快照长度），这样异步并发也不会打乱"注册顺序"（DSH 的 `allSettled` 保序）；
   - 同步监听器内联执行：`res, err := invokeSyncListener(...)`；`err != nil` → 记入槽位（**不写 slog**）；`res.Err() != nil` 同样记入；
   - 异步监听器 `wg.Go` 并发执行，同上；
   - `once` 监听器在**派发前**按现状移除（与 `parallelAsyncScoped` 一致）；
   - `internal.emitDispatch(DispatchParallel, name, args)` 照发；
   - 结束后把非空的失败槽位收成 `Failures`，返回 `&ListenerAggregateError{Event: name, Failures: …}`（成员顺序 = 槽位顺序 = 注册顺序）。

4. `context.go`：新增 `ParallelAsyncErr` / `ParallelAsyncErrContext`（`c.inner == nil` 时返回 nil，与 `ParallelAsync` 的早退一致）。

5. `error.go`：如维护者希望统一诊断，可让 `ListenerAggregateError` 实现既有的诊断接口（本仓库不依赖，可选）。

6. 文档：`README.md` / `docs/` 里补一段"parallel 车道的失败通道"，并写明 `Err()` 在各车道的语义。

### 1.6 受影响的 ZeoKeel 侧改动（文件 / 函数级）

1. **`go.mod`**（第 10 行）：`github.com/zeokeel/zeokeel-kernel v0.1.3` → `v0.1.4`；同步 `go.sum`。*（本文不执行；须在内核 tag 发布且所有者同意后做）*

2. **`packages/mcp/mcp-manager/index.go`**
   - `notifyStatus`（当前 `:876-886`）：

     ```go
     func (m *McpServerManager) notifyStatus(name string, status McpManagedServerStatus) {
         m.mu.Lock()
         stopped := m.stopped
         m.mu.Unlock()
         if stopped {
             return
         }
         m.changed()
         // DSH `void ctx.parallel(...)`: 不阻塞调用方，失败在后台消费。
         m.statusEmits.Add(1)
         go func() {
             defer m.statusEmits.Done()
             if err := m.ctx.ParallelAsyncErr(EventStatus, name, status); err != nil {
                 logStatusListenerFailure(m.ctx, name, err)
             }
         }()
     }
     ```
   - 新增（同文件，紧挨 `DescribeError`）：

     ```go
     // logStatusListenerFailure mirrors DSH's notifyStatus catch block:
     //   logger.error(`mcp-manager: a mcp-manager/status listener failed for "${name}"`)
     //   logger.error(error)            // cordis 的 logger 把 AggregateError 展平成逐成员记录
     func logStatusListenerFailure(ctx cordis.Context, name string, err error) {
         ctx.Logger().Error(fmt.Sprintf("mcp-manager: a mcp-manager/status listener failed for %q", name), nil)
         if aggregate, ok := cordis.AsListenerAggregateError(err); ok {
             for _, member := range aggregate.Errors() {
                 ctx.Logger().Error(DescribeError(member), nil)
             }
             return
         }
         ctx.Logger().Error(DescribeError(err), nil)
     }
     ```
   - 新增字段 `statusEmits sync.WaitGroup` 到 `McpServerManager`（`index.go` 结构体，`stopped` 附近），并在 `Stop()`（当前 `:545`）末尾 `m.statusEmits.Wait()`——保证卸载时后台派发不泄漏 goroutine（DSH 里 `stopped` 提前 return 起到同样作用）。
   - 测试用的一次性等待（包内可见）：`func (m *McpServerManager) waitStatusEmits() { m.statusEmits.Wait() }`，只在 `*_test.go` 里用。

3. **`packages/mcp/mcp-manager/manager_test.go`**：新增 §1.8 里的两条用例。

4. **`packages/mcp/mcp-manager/PARITY.md`**：
   - 从「未移植」删除"`mcp-manager/status` 的监听器失败告警"整条；
   - 「偏差」改写为"日志为逐成员记录（与 DSH 的 logger 展平一致）；`notifyStatus` 仍在乐观派发（后台 goroutine），失败不影响生命周期"；
   - 「测试」补两条用例名。

5. **`docs/HANDOFF.md`**：§1 的"需内核改动才能 1:1 的两处"保留 K-1、删除 K-2（见 §2.6）；§5「内核」一节删除"emit 监听器失败时的警告措辞钩子"（已被 K-1 覆盖）。

6. **（可选，同批）其它采纳方**：`packages/workspace/workspace/index.go` 删掉 `parallelCall`/`parallel()` shim，改用 `ParallelAsyncErr`；`packages/boot/plugin-manager/index.go:657`、`packages/feedback/message-feedback/index.go:499` 按 DSH 的 catch 分支补 `logger` 告警。建议**单独一次提交**，不混进 K-1。

### 1.7 风险与回退

| 风险 | 评估 / 处理 |
| --- | --- |
| 内核 patch 引入回归（`ParallelAsync` 老语义） | 老路径只做"抽函数"重构，`callSyncListener`/`callAsyncListener` 的 slog 文案与"派发继续"语义**逐字保留**；靠既有 `TestCore031_ListenerPanicDoesNotAbortDispatch` / `TestCore031_AsyncListenerPanicIsContained` 兜底 |
| `EventResult` 加字段破坏零值语义 | 零值仍是 `Continue()`；全仓库 `EventResult{}` 字面量极少且等于 `Continue()`；内核 `go vet` + 全量 `go test ./...` 覆盖 |
| 同步监听器的 panic 不再进 slog（新 API 路径） | 这是**有意**的：DSH 不写日志，失败由调用方消费。老 `ParallelAsync` 仍写 slog。若维护者希望两者都保留，加 `ParallelAsyncErrOptions{LogPanics bool}`（见 §4-Q3） |
| 后台 goroutine 与 `Stop()` 竞争 | `statusEmits.Wait()` 在 `Stop()` 末尾；`stopped` 标志在派发前后各读一次，避免卸载后派发 |
| 日志量放大 | 只有在监听器失败时才会多行；正常路径零新增日志 |
| 回退 | ZeoKeel 侧：`git revert` 单个提交即可（`go.mod` 可留在 `v0.1.4`，因为纯增量）；内核侧：`v0.1.4` 保持向后兼容，ZeoKeel 可继续用 `v0.1.3` 的 `ParallelAsync`（K-1 的 ZeoKeel 改动会编译失败，故两者必须同批） |

### 1.8 验收测试

**内核仓库（`zeokeel-kernel`，`conformance/runtime/events_test.go`，沿用 `TestCore0xx_` 命名）**

1. `TestCore031_ParallelAsyncErrAggregatesEveryFailure`
   - 注册 4 个监听器：同步 `Fail(errors.New("sync boom"))`、同步 `panic("sync panic")`、异步 `Fail(errors.New("async boom"))`、异步正常；
   - 断言：`err != nil`；`AsListenerAggregateError` 成功；`Error()` == `one or more listeners of event "evt" failed`；`Describe()` 带 `AggregateError: ` 前缀；`Failures()` 长度 3、顺序 = 注册顺序、`Lane` 分别为 `LaneSync/LaneSync/LaneAsync`、`Index` 为 `0/1/2`；四个监听器都跑到了（正常那个计数为 1）。
2. `TestCore031_ParallelAsyncErrIsNilWhenEveryListenerSucceeds`
   - 两个 `Continue()` 监听器 → 返回 nil。
3. `TestCore031_ParallelAsyncIgnoresListenerFailures`
   - 同一组监听器走 **`ParallelAsync`**：返回值仍无（`void`），所有监听器都执行，`Fail()` 的结果被忽略，panic 仍写 slog——固化"老 API 零改动"。
4. `TestCore031_EventResultFailDoesNotBail`
   - `SerialAsync` / `Bail` 车道上 `Fail(err)` 被忽略（不 bail、不中断），保证 `Err()` 只属于 parallel 车道。
5. 回归：`TestCore031_ListenerPanicDoesNotAbortDispatch`、`TestCore031_AsyncListenerPanicIsContained`、`TestCore017_AsyncListenerRecycledWithOwner` 必须继续通过。

**ZeoKeel（`packages/mcp/mcp-manager/manager_test.go`）**

6. `TestStatusListenerFailureIsLogged`
   - 用 `fake_server_test.go` 的假服务挂载一台服务器；注册一个 `OnAsync("mcp-manager/status", …)` 监听器返回 `cordis.Fail(errors.New("status observer boom"))`，再注册一个正常监听器；
   - 触发一次状态变化 → 等待 `waitStatusEmits()`；
   - 断言内核日志（`cordis.LoggerService.Records()`，见 `packages/mcp/mcp-manager` 现有测试的日志夹具）依次包含：
     - `mcp-manager: a mcp-manager/status listener failed for "<server>"`
     - `status observer boom`
   - 且正常监听器命中 1 次、管理器状态仍为期望值（失败不影响生命周期）。
7. `TestStatusListenerPanicWithoutFailIsStillContained`
   - 老式 `panic` 监听器走 `ParallelAsync` 语义：状态变化不返回错误、其它监听器照跑（回归保护，防止把老路径一起改坏）。
8. 既有用例全绿：`TestMountListRestart`、`TestStatusWireShape`、`TestWatchStream`、`TestMountFailureKeepsTheManagerLockFree`（`CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./packages/mcp/mcp-manager`）。

---

## K-2 · `fileReferences/list` 的冷会话 resume（lookup 叠加）

> **状态（2026-12-03）：已按本节的仓库侧方案落地**，内核 0 行改动。落点：
> `packages/api/gateway/remote.go` 的 `ConfigureLookup`、`packages/api/session-controller/agent.go` 的
> `Initialize`/`resolveLookupAgent`/`resolveLookupSession`；测试 `configure_lookup_test.go`（4 条）与
> `agent_lookup_test.go`（5 条）；PARITY 与 HANDOFF §1/§5 已同步。以下保留提案原文作为背景与证据。

### 2.1 缺口

`fileReferences/list` 的 `agent` 参数是 **typert lookup**（wire 字段 `agentId`）。DSH 里 `SessionFileReferences` 直接声明 `list(agent: Agent, query, signal)`，`agent` 由 typert 在调用前解析；而 DSH 的 `ApiSessionAgentController.initialize()` 把 `agent`/`session` 两个 lookup 的 resolver **叠加**成"解析即 resume"。

本仓库的现状（`packages/api/session-controller/PARITY.md`「未移植」第 1 条）：`ApiSessionAgentController.Initialize()` 是空实现（`packages/api/session-controller/agent.go:176-188`），lookup 沿用 `core/agent`、`core/session` 注册的"只查 live 注册表"的解析器，于是：

- 冷会话（未持有 Agent）的 `fileReferences/list` 解析失败 → gateway 返回 `gateway/lookup-not-found`（`packages/api/gateway/index.go:686-698`）；若前端连 `agentId` 字段都没带，才会落到 handler 的兜底分支 `session/not-found`（`packages/api/session-controller/index.go:803-805`）。**PARITY 里写的"冷会话会得到 `session/not-found`"只对后者成立**，精确的现状是前者。
- DSH 的行为是：**同一个调用会把冷会话 resume 成 Agent**，只有"持久化里也不存在这个 Session"时才返回 `session/not-found`（`ApiSessionNotFound`）。

### 2.2 DSH 语义

`packages/api/session-controller/src/agent.ts:126-146`：

```ts
initialize(): void {
  const ctx = this.ctx
  ctx.typert.lookups.configure('agent', async (sessionId: SessionId) => {
    const found = await this.resolveAgent(sessionId)
    if ('error' in found) throw found.error
    return found.agent
  })
  ctx.typert.lookups.configure('session', async (sessionId: SessionId) => {
    const found = await this.resolveAgent(sessionId)
    if ('error' in found) throw found.error
    return found.agent.session
  })
  ctx.typert.contexts.configureHost('agent', async (sessionId: SessionId) => {
    const found = await this.resolveAgent(sessionId)
    if ('error' in found) throw found.error
    return found.agent.ctx
  })
}
```

调用时机：`packages/api/session-controller/src/index.ts:162-166`（`[Service.init]` 里 `new ApiSessionAgentController(ctx)` 之后立即 `initialize()`）。本仓库对应位置已是 `packages/api/session-controller/index.go:286`（`c.agents = NewApiSessionAgentController(ctx)` → `c.agents.Initialize()`），**顺序一致**。

`configure` 的语义（DSH `packages/typert/registry/src/service.ts:270-305`）：**不替换 provider，只替换它的 `resolve`**；provider 缺失时 resolver 单独存在不算 provider；同一 key 第二次 `configure` 报 `typert: lookup "x" resolver is already configured`；resolver 是 `ctx.effect`，随配置方 fiber 卸载撤回。

DSH 的验收用例（可逐条翻成 Go）：`packages/api/session-controller/tests/session-cold.host.spec.ts:414-452`
`deduplicates a cold resume across Agent and Session parameters`、`:456-510`（subagent 归属围栏）、`:513-540`（resume 后的围栏复检）。

### 2.3 核实结论：**内核不需要改**

| 能力 | DSH 位置 | 本仓库是否已有 | 证据 |
| --- | --- | --- | --- |
| lookup 的 resolver 叠加（`configure`） | `packages/typert/registry/src/service.ts:270-305` | **有**（逐行移植） | `packages/typert/registry/service.go:390-423`（`LookupRegistry.Configure`），`Get()` 在 `:352-366` 用 resolver 覆盖 `Resolve` |
| Context 的 Host resolver 叠加（`configureHost`） | `service.ts` 同段 | **有** | `packages/typert/registry/service.go:532-565`（`ContextRegistry.ConfigureHost`） |
| 叠加语义有测试 | DSH 单测 | **有** | `packages/typert/registry/service_spec_test.go:268-320`（"configured resolver wins"、"a resolver alone is no provider"、"第二次 configure 报错"、"provider 重载后 resolver 仍生效"）、`:355-380`（`ConfigureHost`） |
| 解析时读活注册表（运行期叠加立刻生效） | — | **是** | `packages/api/gateway/remote.go:166-172`（`remoteTable.lookup` → `Lookups().Get`），`packages/api/gateway/index.go:686` 每次调用都走这条路 |
| 注册表按内核 root 共享 | — | **是** | `packages/typert/registry/service.go:42-60`：`roots map[*cordis.Registry]*TypertRegistry`，`Of(ctx)` 按 `ctx.Registry()` 取；同一 root 下所有插件同一个注册表 |
| session-controller 能否直接调 | — | **能，且无需新 import、无环依赖** | `packages/api/session-controller/index.go:121` 已 inject `registry.ServiceName`；`packages/typert/registry` 只依赖 `protocol` + 内核 |
| provider 的单例拒绝（`Register` 重复报错） | `service.ts:307-345` | **有**（与 DSH 完全一致） | `service.go:425-470`（`LookupRegistry.Register`） |

结论：`PARITY.md` / `HANDOFF §5` 里"内核拒绝重复注册、没有替换/叠加 API"的表述，把 **`Register` 的单例语义**误当成了"没有叠加能力"。DSH 走的是 `configure`（不是 `register` 两次），而 `configure` 在本仓库已经可用、已被测试覆盖，只是 `ApiSessionAgentController.Initialize()` 没调用它。

因此 K-2 的"内核改动"= **0 行**。把它写进内核 PR 只会给维护者提交一份无消费者的 API，因此**不建议**（若所有者坚持，见 §2.8 的备选草案）。

### 2.4 建议的变更（本仓库；API 草案 · 待确认归属层）

**内核 API 变更：无（0 行，`go.mod` 不动）**——理由与证据见 §2.3。兼容性因此是"零风险"：没有新内核 API、没有版本升级、没有调用方改动。备选（若所有者坚持下沉内核）见 §2.8，**不推荐**。

> 层级判断：`configure` 是 **typert** 的能力（不是 cordis 内核的能力，内核里没有 lookup 概念）。本仓库最干净的做法是在 `packages/api/gateway` 暴露一层薄封装（消费者已经在用 `gateway.RegisterLookup`），session-controller 不直接摸 `registry.Of(...)`。

**新增（`packages/api/gateway/remote.go`，紧接 `RegisterLookup` 之后，约 `:352-365`）**

```go
// ConfigureLookup overrides one declared lookup's resolver while ctx is live
// (DSH `ctx.typert.lookups.configure`). The provider registered by the owning
// package stays; only its Resolve is replaced until ctx unloads.
// The key must be declared and must already have (or later get) a provider:
// a resolver alone resolves nothing.
func ConfigureLookup(
    ctx cordis.Context, key string, resolve func(context.Context, any) (any, error),
) (func(), error)

// ConfigureContext overrides one declared Context's Host resolver while ctx is
// live (DSH `ctx.typert.contexts.configureHost`).
func ConfigureContext(
    ctx cordis.Context, key string, resolve func(context.Context, any) (cordis.Context, bool, error),
) (func(), error)
```

实现要点：两者都只做"查声明 → 委托 `registry.Of(ctx).Lookups().Configure(ctx, key, protocol.LookupResolver(resolve))`"（`protocol.LookupResolver` 就是 `func(context.Context, any) (any, error)`，`packages/typert/protocol/types.go:241`；`Configure` 已做 key 校验与"第二次配置"拒绝），错误文案保持 `typert` 原文（`typert: lookup "x" resolver is already configured`）。`ConfigureContext` 同理委托 `Contexts().ConfigureHost(ctx, key, protocol.HostContextResolver(resolve))`。

**修改（`packages/api/session-controller/agent.go:176-188`）**

```go
// Initialize prepares Agent activation for the Remote surface.
//
// DSH configures the `agent`/`session` typert lookups and the `agent` Context to
// resolve through its resume path; the owning packages (`core/agent`,
// `core/session`) register the providers, so this only layers the resolver.
func (c *ApiSessionAgentController) Initialize() error {
    if _, err := gateway.ConfigureLookup(c.ctx, agent.AgentLookup.Key, c.resolveLookupAgent); err != nil {
        return err
    }
    if _, err := gateway.ConfigureLookup(c.ctx, session.SessionLookup.Key, c.resolveLookupSession); err != nil {
        return err
    }
    return nil // 或：gateway.ConfigureContext(c.ctx, agent.AgentContext.Key, c.resolveLookupContext)
}

// resolveLookupAgent resolves or resumes the Session behind a lookup identity.
// DSH: `resolveAgent` → throw found.error → return found.agent.
func (c *ApiSessionAgentController) resolveLookupAgent(_ context.Context, identity any) (any, error) {
    id, ok := wireSessionID(identity)          // 包内新增的私有助手（与 core/session 的 wireString 同义：只接受 string）
    if !ok {
        return nil, nil                        // 身份形状不认识 → gateway 报 lookup-not-found
    }
    found := c.ResolveAgent(session.SessionID(id))
    if found.Error != nil {
        return nil, found.Error                // RemoteError 由 gateway 原样透传（session/not-found、session/agent-busy…）
    }
    return found.Agent, nil
}

func (c *ApiSessionAgentController) resolveLookupSession(ctx context.Context, identity any) (any, error) {
    value, err := c.resolveLookupAgent(ctx, identity)
    if err != nil || value == nil {
        return nil, err
    }
    return value.(agent.Agent).Session(), nil
}
```

**关于 `agent` Context（`configureHost`）**：照抄无害，但当前**无观察者**——本仓库还没有任何 `gateway.WithScope(...)` 注册的方法（`grep -rn "WithScope(" packages/ | grep -v _test` 为空），所以这条可以先不做，记一条"待有 scoped Remote 时补"的注释即可。建议**先只做两个 lookup**，把改动面压到最小。

**关于 `fileReferences/list` 的空值兜底**（`index.go:803-805`）：DSH 没有这个分支（lookup 解析失败时 gateway 直接抛）。建议**保留但加注释**（wire 省略 `agentId` 时 DSH 会把 `undefined` 传进 provider，行为未定义；保留 `session/not-found` 更稳），并在 PARITY 偏差里写明这是 Go 侧的显式化。

### 2.5 受影响的改动清单（文件 / 函数级）

| # | 文件 | 函数 / 位置 | 改动 |
| --- | --- | --- | --- |
| 1 | `packages/api/gateway/remote.go` | 新增 `ConfigureLookup`、`ConfigureContext`（紧随 `RegisterLookup`，`:352-365` 之后） | 薄封装；错误文案沿用 `typert` 原文 |
| 2 | `packages/api/session-controller/agent.go` | `Initialize()`（`:176-188`） | 从空实现改为 `gateway.ConfigureLookup(...)` ×2 |
| 3 | `packages/api/session-controller/agent.go` | 新增 `resolveLookupAgent` / `resolveLookupSession` | 复用现有 `ResolveAgent`（含 resume 去重、subagent 围栏、`session/not-found`） |
| 4 | `packages/api/session-controller/index.go` | `:286`（`c.agents.Initialize()`） | **无需改**：调用时机已与 DSH 一致（`[Service.init]` 里紧随构造） |
| 5 | `packages/api/session-controller/index.go` | `fileReferenceArgs` + handler（`:780-812`） | 仅加注释（`args.Agent == nil` 只在 wire 省略 `agentId` 时出现） |
| 6 | `packages/core/agent/index.go`、`packages/core/session/plugin.go` | `gateway.RegisterLookup(...)`（`:205`、`:199`） | **不动**（provider 由拥有者注册，与 DSH 一致） |
| 7 | `packages/api/session-controller/PARITY.md` | 「未移植」第 1 条、偏差 1/2 | 删除该条；偏差 1 改为"lookup 解析走 resume（已对齐）"，补齐 `Initialize` 说明 |
| 8 | `docs/HANDOFF.md` | §1 的"需内核改动才能 1:1 的两处"、§5 的 `fileReferences/list` 冷解析条 | 删除 K-2；§1 只保留 K-1 |
| 9 | 无 | `go.mod` | **不动**（K-2 不涉及内核版本） |

### 2.6 风险与回退

| 风险 | 评估 / 处理 |
| --- | --- |
| 冷 resume 被 `@` 补全频繁触发（每次输入框补全都可能激活一整棵 Agent 插件树） | **DSH 行为完全相同**（`configure` 就是解析即 resume），且本仓库 `resolve()` 已有 `resumes`/`claims` 并发去重（`agent.go:160-200`）。若有性能顾虑，属于 DSH 侧的产品问题，不在移植范围 |
| resolver 拿不到取消信号 | `gateway.callLookupProvider` 传 `context.Background()`（`index.go:703-712`），与 DSH 的 `provider.resolve(value)`（无 signal）一致；不在本提案扩展 |
| 失败语义：resume 失败必须透传 `RemoteError` | `resolveLookupAgent` 直接返回 `found.Error`；gateway 只在"非 RemoteError"时才包成 `gateway/lookup-failed`（`index.go:690-698`，与 DSH `resolveParameter` 一致）→ `session/not-found` / `session/agent-busy` 原样上线 |
| resolver 生命周期 | 由 `SessionController` 的 fiber 拥有（`Configure` 内部 `ctx.EffectLabeled`），插件卸载即撤回——与 DSH 的 `ctx.effect` 一致 |
| 顺序/竞态：`Initialize` 早于 provider 注册 | `configure` 允许"resolver 先到、provider 后到"（`service_spec_test.go:306-320` 已覆盖） |
| 双重配置 | 同一 key 第二次 `configure` 会报 `typert: lookup "x" resolver is already configured`；`Initialize` 只在 `NewSessionController` 里调一次 |
| 回退 | 把 `Initialize()` 改回 `return nil` 即可（一处），行为回到今天的 `gateway/lookup-not-found`；无盘面/线上协议变化，无数据迁移 |

### 2.7 验收测试

**内核仓库**：无新增用例（本来就不改内核）。叠加语义的等价覆盖已在本仓库：`packages/typert/registry/service_spec_test.go:268-320`（resolver 覆盖、单独 resolver 不算 provider、重复 configure 报错、provider 重载后 resolver 仍生效）与 `:306-320`（resolver 先于 provider）。内核侧若要跑一遍防护，复跑既有 `TestCore010_ProviderUnloadAutoUnregistersService`、`TestCore017_AsyncListenerRecycledWithOwner` 即可（effect 生命周期同源），**不需要新测试**。

**ZeoKeel**

| 测试名 | 文件 | 断言 |
| --- | --- | --- |
| `TestConfigureLookupOverridesOnlyTheResolver` | `packages/api/gateway/remote_test.go` | provider 仍来自 `Register`，`Resolve` 被覆盖；`Resource`/wire 声明不变；disposer 撤回后回到原 resolver |
| `TestConfigureLookupRejectsASecondResolver` | 同上 | 第二次配置返回 `typert: lookup "agent" resolver is already configured` |
| `TestConfigureLookupIsWithdrawnOnContextUnload` | 同上 | 配置方 fiber 卸载后 resolver 撤回（provider 仍在） |
| `TestInitializeConfiguresTheAgentAndSessionLookups` | `packages/api/session-controller/agent_lookup_test.go` | `Initialize()` 后两个 key 的解析走 resume：冷会话解析得到 Agent / Session；resume 只发生一次（并发两次解析 → `resume` 计数 1）——对齐 DSH `session-cold.host.spec.ts:414` 的 `deduplicates a cold resume across Agent and Session parameters` |
| `TestColdFileReferenceLookupResumesThroughTheGateway` | 同上（或 `e2e_stream_test.go` 的 journey 支架） | 通过真实 gateway 调 `fileReferences/list`（`agentId` = 冷会话 id）→ provider 收到的是 resume 出来的 Agent；返回候选列表 |
| `TestLookupResumeKeepsTheSubagentOwnershipFence` | 同上 | 冷/热 subagent 会话 → `session/agent-busy`，且 `resume` 未被调用（对齐 `session-cold.host.spec.ts:456`） |
| `TestLookupResolveOfAnUnknownSessionReportsSessionNotFound` | 同上 | 持久化里不存在的 id → resolver 返回 `*gateway.RemoteError`，code `session/not-found`（gateway 透传，不包 `lookup-failed`） |

运行方式（与其它包一致）：`CGO_ENABLED=0 go test -tags purego -count=1 ./packages/api/gateway ./packages/api/session-controller`，再跑一次 `-race`（`CGO_ENABLED=1`）。

### 2.8 若所有者仍要求内核承担（备选草案，**不推荐**）

前提：把"命名解析槽的叠加"下沉成 cordis 的一等能力。这需要内核引入它今天完全没有的概念（内核只有 service/lookup 的服务读取，没有"lookup 注册表"），并且本仓库 `packages/typert/registry` 已经有等价实现，因此**只会产生一份无消费者的 API**。草案仅备所有者参考：

```go
// cordis/overlay.go（备选，不建议）
// Overlay installs an owned override for one named resolution slot. The slot is
// opaque to the kernel; only the holder interprets its values.
type OverlayFunc func(ctx context.Context, identity any) (any, error)

func (c Context) Overlay(name string, fn OverlayFunc) (*Disposer, error)
func (c Context) ResolveOverlaid(name string, base func(context.Context, any) (any, error)) func(context.Context, any) (any, error)
```

若采纳，`packages/typert/registry` 的 `Configure` 可以改为建在其上（不需要）；建议**不采纳**。

---

## K-3 · loader 的 `internal/commit`：程序化 `fiber.update()` 的 raw config 回写

> **状态（2026-12-03）：真缺口，未落地**。本仓库当前用 `loader.Entry.SaveConfig`（仅供嵌套树回写自己的 patch，
> 见 `third_party/include`）承担"树内写回"这一半；DSH 里 `internal/commit` 还承担**插件自己调用
> `ctx.fiber.update(config)` 时的持久化**，这一半在内核拿到 raw config 之前无法 1:1。

### 3.1 缺口

DSH `vendor/cordis/src/fiber.ts:800-812`（`Fiber.update`）在解析之后、重启之前发出：

```ts
const resolved = loaded ? fiber.resolveConfig(config) : undefined
if (!noSave) fiber.context.emit('internal/commit', fiber, config)   // ← caller 的 raw config
fiber.config = config
```

loader 的监听器（`vendor/loader/src/index.ts:133-141`）用它把**raw config**经 `schema.simplify` 归一后写回
`entry.options.config` 并 `tree.commit(...)`——这就是"插件改了 compat 配置 → 落到 profile 的 patch 文件"
这条链路的唯一入口（`cordis-entry-commit.spec.ts` 第 2 个用例的第一段：
`await fiber.update({ value: 2 })` → 期望恰好一条 report，`options.config.value === 2`）。

Go 内核的对等位置是 `fiber.go` 的 `resolveUpdate`：`internal/update` 钩子（`OnInternalUpdate`）拿到的
**是已经过 `internal/config` 插值 + schema 校验的 config**，不是调用方的 raw config；而
`Fiber.RawConfig()` 在钩子运行时仍返回**上一次**的 raw config（新值在终端的 `storeRawConfig` 才写入）。
于是 loader 无法实现这一半：

- 把"校验后的 config"写回 `entry.options.config` 会把 `!!js` 表达式固化成求值结果、并写入 schema 默认值
  （盘面字节与 DSH 不同，且下一次启动不再重新求值）；
- 不写回则程序化 update 完全丢失（profile patch 文件不会记录用户/插件改的配置）。

### 3.2 建议的内核 API（草案 · 待内核维护者确认）

只增不改：新增一个"提交钩子"，在 `resolveUpdate` 的第 1 步之前（与 DSH 同序：`resolveConfig` 之后、
`internal/update` 之前）以 **raw config** 调用。

```go
// ---- internal.go（新增，导出） ----

// CommitHook observes a raw config a caller is about to commit through
// Fiber.Update (Cordis `internal/commit`). raw is the caller's config, before
// interpolation and schema validation; noSave reports UpdateWithNoSave.
// Hooks run after resolveConfig succeeded and before the internal/update
// waterfall, in registration order.
type CommitHook func(f *Fiber, raw Value, noSave bool)

// OnCommit registers a commit hook (fiber-owned, like OnUpdate).
func (b *InternalBus) OnCommit(h CommitHook) *Disposer
```

```go
// ---- context.go（新增，导出） ----

// OnInternalCommit registers an internal/commit hook owned by this fiber.
func (c Context) OnInternalCommit(hook CommitHook) (*Disposer, error)
```

```go
// ---- fiber.go（resolveUpdate 内，第 0 步） ----
if !noSave {
    actx.events.Internal().emitCommit(handle, config, noSave)
}
```

**兼容性**：纯增量；不注册钩子时行为一字不变（`emitCommit` 空转），`go.mod` 不变，无 cgo 依赖。

**为什么不能只放宽 `UpdateHook`**：DSH 的 `internal/commit` 语义是"**任何** `fiber.update` 都要先落盘"
（包括携带 `noSave` 的区分），而 `internal/update` 是**可否决**的重启瀑布；把 raw config 塞进
`UpdateHook` 会让"被否决的 update 也写了盘"。两者是不同阶段的语义，合并会破坏 DSH 的
`noSave`/否决语义。

### 3.3 ZeoKeel 侧改动（内核落地后；本轮未做）

1. `third_party/loader/index.go` 的 `Plugin.Activate`（与 `WatchSelfDispose` 同一处）注册
   `ctx.OnInternalCommit(func(f, raw, noSave) { ... })`：
   跳过 `f.entry` 为空、`f.parent.fiber.entry == f.entry`（子插件）与 `noSave` 的情形（DSH 同一组过滤）；
   命中则 `entry.options["config"] = simplify(raw)` 后 `parent.Tree.commit(EntryChange{...legacy})`
   ——即 DSH 监听器的逐行对应。
2. `Entry.SaveConfig` 保留（它是"树载体自己写回 patch"的 Go 侧入口，DSH 里由同一监听器承担；
   两者并存不冲突：`SaveConfig` 不经过 kernel 的 update 通路）。
3. 测试：`third_party/loader/commit_test.go` 补 `cordis-entry-commit.spec.ts` 第 2 个用例的第一段
   （`fiber.update` → 恰好一条 report、`legacy` 无 `disabled`、`options.config` 为新值）。

### 3.4 验收（内核仓库）

- `TestCore0xx_CommitHookSeesTheRawConfig`：`child.update({value:2})` 时钩子收到 raw `{value:2}`（不是加了默认值的校验结果）、`noSave=false`；`UpdateWithNoSave` 时 `noSave=true` 且钩子**仍**被调用（DSH 也是先 emit 再判 noSave 由监听器自己跳过——若维护者希望内核直接跳过，需同步改 DSH 语义，**不建议**）。
- `TestCore0xx_CommitHookDoesNotRunOnAVetoedUpdate`：`internal/update` 否决时钩子已经跑过（与 DSH 同序），但 fiber 不重启。

---

## 4. 落地顺序与发布检查表

| 步骤 | 内容 | 前置 | 责任 |
| --- | --- | --- | --- |
| 1 | 把 §1.4 的签名发给内核维护者，确认 §4 的 Q1–Q3 | — | 提案人 |
| 2 | 内核仓库开 PR（K-1：`events.go`/`context.go`/`error.go` + 4 条 conformance） | 1 | 内核维护者 |
| 3 | 内核 `go test ./... && go test -race ./conformance/...`；`gofmt -l`；`go vet` | 2 | 内核维护者 |
| 4 | **所有者同意**后打 `v0.1.4`、推送 | 3 | 所有者 |
| 5 | 本仓库升级 `go.mod`/`go.sum` + §1.6 的改动 + 2 条测试 | 4 | 本仓库 |
| 6 | 本仓库 `go build -tags gtk3 ./... && go test -tags gtk3 ./packages/mcp/...`；`make parity` | 5 | 本仓库 |
| 7 | K-2（**不依赖内核**）：§2.5 的 1–5、7–8 + 7 条测试，可与 1–6 并行 | — | 本仓库 |
| 8 | 更新 `docs/HANDOFF.md` §1/§5 与两个 `PARITY.md`；`make wire-audit` 复跑 | 5,7 | 本仓库 |
| 9 | K-3：内核加 `internal/commit` 钩子（可与 K-1 同批），本仓库按 §3.3 接线 | 1,4 | 本仓库 |

K-1 与 K-2 **互不依赖**，可以分两次提交；K-2 可立刻做（不需要等内核）。

## 5. 待所有者 / 内核维护者确认

| # | 问题 | 提案人的建议 |
| --- | --- | --- |
| Q1 | `ListenerAggregateError.Error()` 是否带 `AggregateError: ` 前缀？ | 建议 `Error()` = DSH 的 `.message`（`one or more listeners of event "x" failed`），另给 `Describe()` 带前缀；需要 `%s` 插值的调用方用 `Describe()` |
| Q2 | 新增 API 命名（`ParallelAsyncErr` / `Fail` / `ListenerAggregateError`）是否符合内核既有风格？ | 若内核更愿意用 `ParallelAsyncResult` + 显式 `[]ListenerFailure`，语义不变，实现同 §1.5 |
| Q3 | 新路径上同步监听器的 panic 是否也要写一条 slog？ | 建议**不写**（DSH 不写，且会与调用方日志重复）；可选 `ParallelAsyncErrOptions{LogPanics: bool}` |
| Q4 | K-2 是否接受"内核不改、本仓库 20 行接线"的结论？ | 建议接受；并更正 `HANDOFF §5` 与 `session-controller/PARITY.md` 的表述（"内核拒绝重复注册"→"`Register` 单例，叠加走 `configure`，本仓库已有移植"） |
| Q5 | `agent` Context 的 `configureHost` 是否本轮就做？ | 建议本轮**不做**（无 `WithScope` 调用方），留注释 + PARITY 记录 |
| Q6 | K-1 的 ZeoKeel 侧 `notifyStatus` 用后台 goroutine（保 DSH 的 `void` 语义）还是同步调用？ | 建议后台 goroutine + `statusEmits` WaitGroup（避免在 `opMu` 内跑监听器） |

## 6. 只读参考索引（本文引用的位置）

**DSH（`v0.2.3-alpha.3`，commit `841f76d3`）**

| 位置 | 内容 |
| --- | --- |
| `vendor/cordis/src/events.ts:193-202` | `parallel` = `allSettled` + `AggregateError` |
| `vendor/cordis/src/logger.ts:73-77,136-156` | `isAggregateError` 与 `AggregateError` 展平 |
| `packages/mcp/mcp-manager/src/index.ts:549-573` | `setStatus` / `notifyStatus`（catch → 两条日志） |
| `packages/boot/plugin-manager/src/index.ts:1466` | `void parallel(...).catch(console.error)` |
| `packages/workspace/workspace/src/index.ts:405-440,513-523` | `await parallel(...)`（archive 捕获 warn / unarchive 上抛 / stopActivity） |
| `packages/feedback/message-feedback/src/index.ts:265-280` | `await parallel('feedback/committed')` + warn |
| `packages/api/session-controller/src/agent.ts:126-146` | `initialize()` 的三处 configure |
| `packages/api/session-controller/src/index.ts:162-190` | `[Service.init]` 顺序（含 `ctx.plugin(SessionFileReferences)`） |
| `packages/api/session-controller/src/file-references.ts:1-45` | `sessionFileReferences` 服务与 `@Remote list(agent, query, signal)` |
| `packages/typert/registry/src/service.ts:270-345` | `configure` / `register` 语义 |
| `packages/api/gateway/src/index.ts:1040-1093` | lookup 参数解析与错误映射 |
| `packages/api/session-controller/tests/session-cold.host.spec.ts:414-540` | 冷 resume / 围栏 / resume 后复检 |

**内核（`zeokeel-kernel@v0.1.3`，只读 module cache）**

| 位置 | 内容 |
| --- | --- |
| `events.go:14-48` | `EventResult`（无 error 通道） |
| `events.go:221-243` | `callSyncListener` / `callAsyncListener`（recover + slog） |
| `events.go:281-322` | `parallelAsyncScoped`（丢弃结果） |
| `context.go:1208-1216` | `ParallelAsync` / `ParallelAsyncContext` |
| `conformance/runtime/events_test.go:1026,1073` | `TestCore031_ListenerPanicDoesNotAbortDispatch` / `...AsyncListenerPanicIsContained` |

**本仓库（现状）**

| 位置 | 内容 |
| --- | --- |
| `packages/mcp/mcp-manager/index.go:838-856,876-886` | `setStatus` / `notifyStatus`（`ParallelAsync`，无失败可见性） |
| `packages/mcp/mcp-manager/index.go:1077-1088` | `DescribeError`（错误链文本化，可复用） |
| `packages/mcp/mcp-manager/PARITY.md`「未移植」 | K-1 的偏差记录（待改写） |
| `packages/workspace/workspace/index.go:153-232` | `parallelCall` + `parallel()` 手工 shim（K-1 的第二证据） |
| `packages/api/session-controller/agent.go:176-188` | `Initialize()` 空实现（K-2 的缺口） |
| `packages/api/session-controller/index.go:286` | `c.agents.Initialize()` 调用点（顺序已与 DSH 一致） |
| `packages/api/session-controller/index.go:780-812` | `fileReferenceArgs` / `fileReferences/list` |
| `packages/api/gateway/remote.go:166-172,352-365` | `remoteTable.lookup`（活注册表）/ `RegisterLookup`（缺 Configure 封装） |
| `packages/api/gateway/index.go:673-712` | lookup 解析与 `RemoteError` 透传 |
| `packages/typert/registry/service.go:42-60,352-366,390-423,425-470,532-565` | `Of(ctx)` / `Lookups().Configure` / `Contexts().ConfigureHost` |
| `packages/typert/registry/service_spec_test.go:268-320,355-380` | 叠加语义的既有测试（K-2 的核心证据） |
| `docs/HANDOFF.md` §1、§5（内核待办两条）、§7 D18 | 本提案的上下文与流程约束 |