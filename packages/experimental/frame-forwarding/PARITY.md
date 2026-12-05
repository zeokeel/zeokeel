status: done

# PARITY — packages/experimental/frame-forwarding

DSH: `packages/experimental/frame-forwarding` (`@deepseek-ai/dsh-frame-forwarding` v0.2.3-alpha.3).
Optional bundle `dsh-office-frame-forwarding-bundle` (default off) mounts it; the Loader entry is
registered in `package.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service `frameForwarding`, Remote `frameForwarding/viewport` unary + `frameForwarding/events` stream with cancellation, claim of Desktop's `sharedTexture`, event queue + resynchronizing snapshot) |
| `src/config.ts` | `config.go` (Schemastery: `maxFrames` 3..16, `maxBytes` `'auto'` \| ≥4096, `requestTimeoutMs`, `maxPendingRequests`, `maxQueuedEvents`; `windowBudget`) |
| `src/types.ts` | `types.go` (wire shapes, JSON identical incl. omitted optional fields) |
| `src/host/forwarder.ts` | `host_forwarder.go` |
| `src/host/native.ts` | `host_native.go` |
| `src/host/service.ts` | `host_service.go` |
| `src/host/validation.ts` | `host_validation.go` |
| Node `os.totalmem()` | `totalmem_{linux,darwin,windows,other}.go` |
| `tests/forwarder.host.spec.ts` | `host_forwarder_test.go` — all 34 cases |
| `tests/service.host.spec.ts` | `index_test.go` — all 16 cases (the Remote surface case runs over the real gateway via `internal/gatewaytest`) |
| `tests/native.host.spec.ts` | `host_native_test.go` — all cases (build-record refusal table, absolute path, missing record, wrapping, pass-through, presentation-error parsing) through the `loadAddon` seam; plus one Go-only case (a compatible addon is refused without a Node-API runtime) |

All user-visible / wire strings (errors, warnings, capability reasons, closure reasons) are copied
verbatim from DSH.

## Deviations

（按"功能与前端交互对齐、内部用 Go 写法"的原则；以下均不改变 Remote 线名、参数、结果、事件或文案。）

- Concurrency: DSH relies on the single JS event loop. The Go forwarder serializes channel state
  under one mutex; receiver events that arrive while a call holds the lock are queued and drained
  in order, and listener callbacks are flushed after the lock is released, so listeners see the
  same event order DSH produces and may re-enter the forwarder. Promises become `*Future`
  (settle-once) or blocking calls; `AbortSignal` becomes `context.Context`.
- Listener panics are recovered and reported with the DSH console text
  (`Native channel event listener failed` / `Native channel warning listener failed`) — the Go
  analogue of a throwing listener.
- `frameForwarding.channel()` takes the consumer's `cordis.Context` explicitly (DSH binds it from
  the scope that read the service); disposing that scope closes the channel, as in DSH. A scope
  disposed while its channel opens gets the kernel's inactive/disposed error and the channel closes.
- `events` returns when replaced by a newer subscription, cancelled, or the plugin is disposed —
  the DSH async generator's three exits.
- Display adapter `null` is passed to the addon surface as the empty string.
- `maxBytes` is `MaxBytes{Auto|Bytes}` instead of `'auto' | number`; schema and wire value are
  unchanged.

## 按产品决定不做（C 类）

- **Loading the receiver addon** (`require(frame-forwarding.node)`, a Node-API module built by
  Desktop's Electron shell). A Go single binary has no Node-API runtime, and the ZeoKeel Wails shell
  provides neither `sharedTexture` nor `desktopFrameReceiver`. `loadAddon` therefore reports
  `Frame-forwarding receiver at <path> is a Node-API addon, which this Host cannot load` after the
  build-record checks (which are fully ported).
  User-visible consequence: in ZeoKeel `frameForwarding.capabilities()` reports
  `desktop-shared-texture-unavailable` (no Desktop provider) or `receiver-unavailable: …`, so the
  Office preview never uses native frames and falls back to its non-native path; the renderer's
  `frameForwarding/events` stream delivers an empty snapshot and `viewport` reports the channel
  unavailable — the same behaviour DSH shows on a Host without Desktop.

## 未移植（非宿主行为）

- `src/client/**`（浏览器半边：rx、mount、element-mount、presenters、wire）由已发布的 DSH 前端产物提供。
- `native/*.cc|*.h`（C++ 接收器与 Desktop 桥）属于 Desktop 构建产物。
- `tests/*.client.spec.ts`、`tests/*.e2e.ts`（需要真实原生接收器 / Electron）、`tests/backlog-harness.ts`、
  `tests/fake-sink.ts`、`tests/desktop-receiver.ts`、`tests/fixtures/**`。
