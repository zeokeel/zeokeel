status: skip

# PARITY — packages/client/store

DSH: `packages/client/store` (`@deepseek-ai/dsh-client-store` v0.2.3-alpha.3).

Reason: **browser-only.** DSH `src/index.ts` only re-exports `./client/index.ts` (the browser store); the package has no Loader row, no `dsh.client` manifest and no Host code. The browser build consumes it as a dependency of other client bundles.
