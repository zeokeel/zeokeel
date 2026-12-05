status: done

# PARITY — packages/client/ui-context-menu

DSH: `packages/client/ui-context-menu` (`@deepseek-ai/dsh-client-ui-context-menu` v0.2.3-alpha.3). Host half only; the browser half
(`src/client/**`, `*.tsx`) ships unchanged as the embedded DSH build and enters the boot graph through
packages/client/modules.

| DSH file | Go file |
| --- | --- |
| `src/index.ts`, `src/types.ts` (Config type) | index.go |
| `src/css-modules.d.ts`, `src/client/**` | — (browser) |

Loader row: `@deepseek-ai/dsh-client-ui-context-menu` (`Plugin`, `ConfigSchema() = Config`).

Tests: none (browser specs only); `schema_test.go` asserts `Config.toJSON()` equals the published npm build's
(`testdata/dsh-config.json`, dumped with node from `frontend/node_modules/@deepseek-ai/dsh-client-ui-context-menu/lib/index.js`).

## Deviations

None beyond the Go Loader's volatile handling (volatile fields arrive as `*cosmokit.Volatile`; a config change
re-runs the fiber via `Fiber.Update` instead of `loader/volatile-update`).
