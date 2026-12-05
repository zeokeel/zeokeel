status: done

# PARITY — packages/experimental/client-ui-office-frame-forwarding

DSH: `packages/experimental/client-ui-office-frame-forwarding`
(`@deepseek-ai/dsh-client-ui-office-frame-forwarding` v0.2.3-alpha.3). The Host half of the read-only
Office preview: a `officePreview` TypertRemoteService whose 16 operations open Session Office files in
the native Kit engine through `officeKit` and present them through `frameForwarding` channels. The
optional `dsh-office-frame-forwarding-bundle` inserts the Loader row `office-preview`; the browser
half (`src/client/**`) is **not** ported and ships from the published npm artifact.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `OfficePreview` service (documents by view key, one operation queue per view, orphan grace timers, engine failure handling, automatic reconnect budget, Remote registration) |
| `src/config.ts` | `config.go` — `ConfigSchema`/`Config`/`ResolveConfig` (same 14 fields, defaults and bounds; `fraction()` rejects NaN/Inf, as the DSH transform does) |
| `src/channel.ts` | `channel.go` — `asyncChannel`: single-consumer queue retaining items pushed before iteration (DSH `AsyncChannel`) |
| `src/render-limits.ts` | `render_limits.go` |
| `src/types.ts` | `types.go` — wire shapes and their JSON, including the union variants' exact keys |
| `@deepseek-ai/libreoffice-kit/editor` types (`EditorDocument`, `EditorInfo`, …) | `editor.go` (Go-only: the interactive Kit surface office-kit types only as ownership) |
| `package.json` | `package.go` (`PackageName`; Loader row → `Plugin{}`, `inject` = `fs`, `sandboxPolicy`) |
| `tests/host-session.host.spec.ts` | `host_session_test.go` — all 55 cases (including the two `test.each` tables and the Remote namespace/mode list) |
| `tests/channel.host.spec.ts` | `channel_test.go` — all 3 cases |
| `tests/helpers/**`, `tests/fixtures/**` | `helpers_test.go` (scripted `officeKit`, `frameForwarding` and `fs` doubles, manual clock, view queue helpers) |

Remote surface (namespace `officePreview`, service `officePreview`): `availability` unary;
`open`, `events`, `retain` streams with cancellation; `info`, `viewport`, `part`, `paint`,
`pagePreview`, `values`, `presentation`, `selection`, `command`, `input`, `reconnect`, `release`
unary. Names, params, reply shapes, stream frames, error codes (`office/document-expired`,
`office/frame-retry` with `reason`, `gateway/bad-request`, `gateway/internal`) and messages are DSH's
verbatim.

## Deviations

（按"功能与前端交互对齐、内部用 Go 写法"；以下不改变 Remote 线名、参数、结果、事件或文案。）

- Concurrency: DSH's promises on one event loop become one `enqueue` goroutine chain per view plus a
  mutex over records; `AbortSignal` becomes `context.Context`, and the open deadline uses the
  service's `clock` seam (DSH's `setTimeout`) so a test drives it deterministically.
- **Orphan grace period identity**: DSH compares the fired timer with `record.orphanTimer`. Go
  compares a per-record generation counter, because two `new(struct{})` allocations may share an
  address. Reattaching, retaining or closing bumps it, so a queued expiry still sees DSH's
  "timer was replaced" outcome. (This is the fix for
  `TestReattachingAheadOfAQueuedExpiryInvalidatesTheTimerAndAFailedOrphanCloseRetries`: with the
  pointer token the expiry queued before a reattachment still matched and closed the document the
  renderer had just reattached — a real product defect, not a test artifact.)
- `fraction()` accepts the integer forms a Go caller or a YAML/JSON decode can pass
  (`1`, `0`) and returns the `float64` the schema resolved; DSH numbers have one form. Before the
  fix the second (adapted-value) transform call rejected them, which made
  `TestOpeningForwardsCustomRenderWindowSettingsWithoutTileSettings` fail with `invalid config`.
- `documentInfo` validates the backend string before exposing geometry (`ganesh`/`graphite`), and
  `extname` reproduces Node's `path.extname` rules instead of using `path.Ext`.
- Kit's transient frame rejections are mapped to `office/frame-retry` by message text, exactly as
  DSH's adapter does; the message text is the only protocol.
- Coordinates and counters are validated as safe integers in `float64` before conversion, so a
  renderer-supplied `NaN`/fraction/overflow is rejected with DSH's message rather than silently
  truncated.

## 按产品决定不做（C 类）

- **Native Office rendering itself** needs the Desktop bridge: the `frameForwarding` receiver is a
  Node-API addon and the Wails shell provides no `sharedTexture`/`desktopFrameReceiver`
  (`packages/experimental/frame-forwarding/PARITY.md`), and office-kit needs a published LibreOffice
  Kit CLI/engine that this build does not ship. `DiscoverRuntime` therefore reports no native runtime
  unless the deployment provides one (`ZEOKEEL_OFFICE_KIT`), so `officePreview.availability` reports
  `local: false` and `open` rejects with DSH's own `Native Office preview is unavailable.`
  User-visible consequence: in a stock ZeoKeel install the Office preview tab never appears and
  documents stay ordinary attachments; a deployment that ships the Kit CLI gets the full read-only
  preview (all Host behaviour above is engine-agnostic and covered by the scripted Kit doubles).
- The viewer UI (`src/client/**`, `*.client.spec.ts(x)`) and the `locale/*.json` display strings come
  unchanged from the published npm package; copying them into Go would fork the frontend.

## 未移植（非宿主行为）

- `src/client/**`（编辑器接线、页面缩略图、演示、触摸选择、样式等浏览器半边）——由已发布前端产物提供。
  Host 侧只保留它调用的 16 个 Remote 方法与其形状。
- `tests/*.client.spec.ts(x)`、`tests/__snapshots__/**`（浏览器组件/doms 断言）、`tests/fixtures/**` 的
  浏览器 fixture：随上一条不移植；Host fixture 已在 `helpers_test.go` 重写。
- `README*.md`、`locale/*.json`、`tsconfig*.json`、`tsdown.config.ts`（构建/文案产物）。