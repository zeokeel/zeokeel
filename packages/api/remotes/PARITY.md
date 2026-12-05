status: done

# PARITY — packages/api/remotes

DSH: `packages/api/remotes` (`@deepseek-ai/dsh-api-remotes` v0.2.3-alpha.3), Host half.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/remote-events.ts` | `remote_events.go` (31 entries, same order and modes) |
| `src/types.ts` | `types.go` |
| `tests/remote-events.host.spec.ts` | `remote_events_test.go` |
| — | `e2e_test.go` (Go-only end-to-end composition) |

## 未移植（非宿主行为）

- `src/client/**`（浏览器半边，前端用 DSH 的发布产物）。
- `tests/built-lib.e2e.ts`：检查构建出的 JS lib 产物，不是宿主行为。
- `tsdown.config.ts`（构建脚本）。

## Deviations

1. **Carrier Agent.** DSH reads the scoped Agent from the waterfall's carrier (`carrierKeyOf(this)`,
   `@deepseek-ai/dsh-scope`, ported as `packages/core/scope`, but the Go forwarding path takes the
   Agent explicitly instead of reading a carrier) and requires `request.agent` to be that Agent. Go has no
   carrier receiver: a request with no `agent` delegates to `next()`; an `agent` that does not
   implement `remotes.Agent` (`ID()`, `Ctx()`) is refused with the DSH text
   `forwarded scoped event "<event>" must carry its Agent directly` (returned as the waterfall's
   error value).
2. **Waterfall chain.** Scoped events are listened to with `OnWaterfallAsync`; a Client result is
   returned as `json.RawMessage`, a rejection as the error value.
3. **Non-JSON emits.** DSH throws `forwarded host event "<e>" argument <i> is not lossless JSON data`
   to the emitter; a Go emit cannot fail, so the notification is dropped and that text is logged as a
   warning.
4. **Gateway slice.** The plugin injects `typertGateway` through `GatewayKey`, typed as the
   `RemoteEventRegistrar` slice, so tests can provide a probe (DSH tests do the same).
5. **Home.** `host.home` is `os.UserHomeDir()` (DSH `os.homedir()`).
