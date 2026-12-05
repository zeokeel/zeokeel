status: done

# PARITY — packages/host/directory-picker-auto

DSH: `packages/host/directory-picker-auto` (`@deepseek-ai/dsh-host-directory-picker-auto` v0.2.3-alpha.3).
Loader row: profile `bundle/web-app` entry `directory-picker` → `@deepseek-ai/dsh-host-directory-picker-auto`.
Injects `webServer`, `connection`, `loader`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Mount`, `BackendPackages`, `SurfacePackages`), `package.go` |
| `src/resolve.ts` | `resolve.go` |
| `src/probe.ts` | `probe.go`, `probe_unix.go`, `probe_other.go` |
| `tests/resolve.spec.ts` | `resolve_test.go` |
| `tests/loader-composition.spec.ts` | `resolve_test.go` (mount/unmount/failed-mount subset) |

## Deviations

1. The client surface packages (`@deepseek-ai/dsh-client-ui-directory-picker-*`) have no Go plugin, so
   their Loader entries stay unresolved (no fiber; served by clientModules from the npm artifact).
   DSH fails when an entry has no fiber; Go fails only when the backend (or a registered surface)
   has none.
2. Unmount disposes each fiber after removing its entry synchronously (no async join).
3. Full `Activate` (webServer + connection composition) is not covered by a test; `Mount` and the
   resolver are.
