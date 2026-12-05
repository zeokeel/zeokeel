status: done

# PARITY — packages/client/ui-input-trigger

DSH: `packages/client/ui-input-trigger` (`@deepseek-ai/dsh-client-ui-input-trigger` v0.2.3-alpha.3).

Reason: **browser-only (no host code).** The Host entry (`src/index.ts`/`index.js` default `apply`) is an empty function with no Config, inject or service; `src/core/contract.ts`, `src/core/detect.ts`, `src/core/menu.ts`, `src/index.ts`, `src/types.ts` hold nothing that runs in the Host (any `types.ts`/`core/**` is browser-shared type or UI code). The browser half ships unchanged through `exports["./client"]` + the `dsh.client` manifest in the embedded DSH build. **No host code to port:** `internal/browseronly` registers this package with `registry.RegisterBrowserOnly`, a no-op plugin, so a profile row naming it mounts as an active fiber that does nothing — exactly DSH's empty `apply` — and packages/client/modules composes its browser half like any started `dsh.client` row.
